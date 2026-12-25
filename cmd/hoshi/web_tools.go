package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/images"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/webchat"
)

// webToolRuntime bridges Hoshi CLI's tool harness, Skills, web_search, MCP servers,
// and subagent progress streaming into WebChat without duplicating CLI logic.
type webToolRuntime struct {
	cfg              store.Settings
	mu               sync.Mutex
	mcpLoadMu        sync.Mutex
	webSearchEnabled bool
	disabledMCP      map[string]bool
	mcpMgr           *mcpManager
	mcpKey           string
	mcpErrors        map[string]string
}

func newWebToolRuntime(cfg store.Settings) *webToolRuntime {
	return &webToolRuntime{
		cfg:              cfg,
		webSearchEnabled: cfg.Search.Enabled,
		disabledMCP:      map[string]bool{},
		mcpErrors:        map[string]string{},
	}
}

func (r *webToolRuntime) mcpUserConfigPath() string {
	if configDir, err := os.UserConfigDir(); err == nil && configDir != "" {
		return filepath.Join(configDir, "hoshi", "mcp.json")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "hoshi", "mcp.json")
	}
	return ""
}

func (r *webToolRuntime) Close() {
	r.mcpLoadMu.Lock()
	defer r.mcpLoadMu.Unlock()
	r.mu.Lock()
	mgr := r.mcpMgr
	r.mcpMgr = nil
	r.mcpKey = ""
	r.mcpErrors = map[string]string{}
	r.mu.Unlock()
	if mgr != nil {
		mgr.Close()
	}
}

func (r *webToolRuntime) ensureMCP(ctx context.Context, cwd string) (*mcpManager, map[string]string) {
	userPath := r.mcpUserConfigPath()
	key := mcpConfigFingerprint(userPath, cwd)

	// Fast path: cache hit without blocking on MCP subprocess startup.
	r.mu.Lock()
	if r.mcpMgr != nil && r.mcpKey == key {
		mgr := r.mcpMgr
		errs := make(map[string]string, len(r.mcpErrors))
		for k, v := range r.mcpErrors {
			errs[k] = v
		}
		r.mu.Unlock()
		return mgr, errs
	}
	r.mu.Unlock()

	// Slow path: serialize MCP startup outside r.mu so config reads/writes never block.
	r.mcpLoadMu.Lock()
	defer r.mcpLoadMu.Unlock()

	r.mu.Lock()
	if r.mcpMgr != nil && r.mcpKey == key {
		mgr := r.mcpMgr
		errs := make(map[string]string, len(r.mcpErrors))
		for k, v := range r.mcpErrors {
			errs[k] = v
		}
		r.mu.Unlock()
		return mgr, errs
	}
	r.mu.Unlock()

	errs := map[string]string{}
	mgr := loadMCP(ctx, userPath, cwd, func(err error) {
		if err == nil {
			return
		}
		msg := err.Error()
		name := "mcp"
		if rest, ok := strings.CutPrefix(msg, "MCP "); ok {
			if n, detail, ok2 := strings.Cut(rest, ":"); ok2 {
				name = strings.TrimSpace(n)
				msg = strings.TrimSpace(detail)
			}
		}
		errs[name] = msg
	})
	if ctx.Err() != nil {
		mgr.Close()
		return nil, errs
	}

	r.mu.Lock()
	old := r.mcpMgr
	r.mcpMgr = mgr
	r.mcpKey = key
	r.mcpErrors = errs
	copyErrs := make(map[string]string, len(errs))
	for k, v := range errs {
		copyErrs[k] = v
	}
	r.mu.Unlock()
	if old != nil {
		old.Close()
	}
	return mgr, copyErrs
}

func (r *webToolRuntime) ListSkills(workDir string) []webchat.SkillInfo {
	dir := strings.TrimSpace(workDir)
	if dir == "" {
		dir, _ = os.UserHomeDir()
	} else {
		dir = expandPath(dir)
	}
	skills, _ := scanSkills(dir)
	out := make([]webchat.SkillInfo, 0, len(skills))
	for _, s := range skills {
		out = append(out, webchat.SkillInfo{
			Name:        s.Name,
			Description: s.Description,
			Location:    s.Path,
		})
	}
	return out
}

func (r *webToolRuntime) ExpandSkill(workDir, text string) (string, bool, error) {
	dir := strings.TrimSpace(workDir)
	if dir == "" {
		dir, _ = os.UserHomeDir()
	} else {
		dir = expandPath(dir)
	}
	skills, _ := scanSkills(dir)
	return expandSkillCommand(text, skills)
}

func (r *webToolRuntime) ToolsStatus(ctx context.Context, workDir string) webchat.ToolsStatusView {
	dir := strings.TrimSpace(workDir)
	if dir == "" {
		dir, _ = os.UserHomeDir()
	} else {
		dir = expandPath(dir)
	}
	userPath := r.mcpUserConfigPath()
	cfg := readMCPConfig(userPath, dir, func(error) {})
	r.mu.Lock()
	wsEnabled := r.cfg.Search.Enabled && r.webSearchEnabled
	disabled := make(map[string]bool, len(r.disabledMCP))
	for k, v := range r.disabledMCP {
		disabled[k] = v
	}
	r.mu.Unlock()

	view := webchat.ToolsStatusView{
		WebSearchConfigured: r.cfg.Search.Enabled,
		WebSearchEnabled:    wsEnabled,
		MCPServers:          []webchat.MCPServerStatus{},
	}
	if len(cfg.Servers) == 0 {
		return view
	}
	mgr, errs := r.ensureMCP(ctx, dir)
	toolCounts := map[string]int{}
	if mgr != nil {
		for _, def := range mgr.definitions {
			if rest, ok := strings.CutPrefix(def.Name, "mcp__"); ok {
				if srv, _, ok2 := strings.Cut(rest, "__"); ok2 {
					toolCounts[srv]++
				}
			}
		}
	}
	names := make([]string, 0, len(cfg.Servers))
	for name := range cfg.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		view.MCPServers = append(view.MCPServers, webchat.MCPServerStatus{
			Name:      name,
			ToolCount: toolCounts[name],
			Enabled:   !disabled[name],
			Error:     errs[name],
		})
	}
	return view
}

func (r *webToolRuntime) UpdateToolsConfig(upd webchat.ToolsConfigUpdate) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if upd.WebSearchEnabled != nil && r.cfg.Search.Enabled {
		r.webSearchEnabled = *upd.WebSearchEnabled
	}
	for name, enabled := range upd.MCPServers {
		if enabled {
			delete(r.disabledMCP, name)
		} else {
			r.disabledMCP[name] = true
		}
	}
	return nil
}

// newWebToolHarness reuses Hoshi CLI's exact workspaceTools, fullTools, subagent,
// revision-aware edit/write, shell execution, and path authorization rules,
// scoped safely per session workDir via context.Context so concurrent WebChat
// sessions never share or mutate process-global os.Chdir().
func newWebToolHarness(cfg store.Settings) func(ctx context.Context, mode, workDir, baseSystem string, backend chat.Backend, model, provider, api string, approve func(context.Context, webchat.ToolApprovalRequest) error) webchat.ToolHarnessResult {
	return newWebToolRuntime(cfg).PrepareTools
}

func (r *webToolRuntime) PrepareTools(ctx context.Context, mode, workDir, baseSystem string, backend chat.Backend, model, provider, api string, approve func(context.Context, webchat.ToolApprovalRequest) error) webchat.ToolHarnessResult {
	cfg := r.cfg
	if mode != store.HarnessReadOnly && mode != store.HarnessFull {
		return webchat.ToolHarnessResult{System: baseSystem}
	}
	dir := strings.TrimSpace(workDir)
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dir = home
		}
	} else {
		dir = expandPath(dir)
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = filepath.Clean(abs)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return webchat.ToolHarnessResult{System: baseSystem}
	}

	isFull := mode == store.HarnessFull
	r.mu.Lock()
	searchOn := cfg.Search.Enabled && r.webSearchEnabled
	disabledMCP := make(map[string]bool, len(r.disabledMCP))
	for k, v := range r.disabledMCP {
		disabledMCP[k] = v
	}
	r.mu.Unlock()

	tools := append(slices.Clone(workspaceTools), subagentTool)
	if searchOn {
		tools = append(tools, webSearchTool)
	}
	if isFull {
		tools = append(tools, fullTools...)
	}

	var mcpMgr *mcpManager
	mcpToolAllowed := map[string]bool{}
	if isFull {
		mcpCfg := readMCPConfig(r.mcpUserConfigPath(), dir, func(error) {})
		if len(mcpCfg.Servers) > 0 {
			mcpCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			mcpMgr, _ = r.ensureMCP(mcpCtx, dir)
			cancel()
			if mcpMgr != nil {
				for _, def := range mcpMgr.definitions {
					if rest, ok := strings.CutPrefix(def.Name, "mcp__"); ok {
						if srv, _, ok2 := strings.Cut(rest, "__"); ok2 && disabledMCP[srv] {
							continue
						}
					}
					tools = append(tools, def)
					mcpToolAllowed[def.Name] = true
				}
			}
		}
	}

	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	readOutside := cfg.ReadOutside
	system := workspaceSystemPromptForDir(dir, baseSystem, names, false, false, readOutside, isFull, 0, 32)

	homeDir, _ := os.UserHomeDir()
	resolvedHome := ""
	if homeDir != "" {
		if res, err := filepath.EvalSymlinks(homeDir); err == nil {
			resolvedHome = filepath.Clean(res)
		} else {
			resolvedHome = filepath.Clean(homeDir)
		}
	}
	resolvedRoot := dir
	if res, err := filepath.EvalSymlinks(dir); err == nil {
		resolvedRoot = filepath.Clean(res)
	}
	isHomeWorkspace := resolvedHome != "" && resolvedRoot == resolvedHome

	authorize := func(callCtx context.Context, call chat.ToolCall) error {
		switch call.Name {
		case "write", "edit":
			obj, err := fullToolObject(call.Arguments)
			if err != nil {
				return err
			}
			rawPath, err := fullToolString(obj, "path")
			if err != nil {
				return err
			}
			absPath, err := resolveToolAbs(callCtx, rawPath)
			if err != nil {
				return err
			}
			target, err := resolveAuthorizationPath(absPath)
			if err != nil {
				return err
			}
			if expected, ok := callCtx.Value(editTargetKey{}).(string); ok && expected != target {
				return errEditRace
			}
			reason := ""
			sensitive := isSensitiveUserPath(resolvedHome, target)
			rel, relErr := filepath.Rel(resolvedRoot, target)
			if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				reason = "write outside the workspace"
			} else if sensitive {
				reason = "write to sensitive user configuration"
			} else if isHomeWorkspace {
				reason = "write directly in home directory"
			}
			if reason != "" {
				if approve == nil {
					return fmt.Errorf("%s requires approval (%s)", call.Name, reason)
				}
				return approve(callCtx, webchat.ToolApprovalRequest{
					Tool:              call.Name,
					Target:            target,
					Reason:            reason,
					ScopeDir:          filepath.Dir(target),
					CanSessionApprove: !sensitive,
				})
			}
		case "shell":
			if isHomeWorkspace {
				cmdText := ""
				if obj, err := fullToolObject(call.Arguments); err == nil {
					cmdText, _ = fullToolString(obj, "command")
				}
				if approve == nil {
					return errors.New("shell command in home directory requires approval")
				}
				return approve(callCtx, webchat.ToolApprovalRequest{
					Tool:              "shell",
					Target:            strings.TrimSpace(cmdText),
					Reason:            "shell command in home directory",
					CanSessionApprove: false,
				})
			}
		}
		return callCtx.Err()
	}

	subTools := subagentReadTools(tools)
	subAllowed := make(map[string]bool, len(subTools))
	for _, t := range subTools {
		subAllowed[t.Name] = true
	}
	limits := normalToolLimits
	limits.allowOutside = readOutside

	handler := func(callCtx context.Context, call chat.ToolCall, update func(chat.ToolOutput)) (chat.ToolOutput, error) {
		scopedCtx := withToolWorkDir(callCtx, dir)
		if call.Name == "subagent" && backend != nil && len(subTools) > 0 {
			subLimits := limits
			subLimits.readChars = min(subLimits.readChars, subagentMaxToolBytes)
			subLimits.lsChars = min(subLimits.lsChars, subagentMaxToolBytes)
			subLimits.findChars = min(subLimits.findChars, subagentMaxToolBytes)
			subLimits.grepChars = min(subLimits.grepChars, subagentMaxToolBytes)
			var stepMu sync.Mutex
			var steps []string
			emitStep := func(line string) {
				if update == nil {
					return
				}
				stepMu.Lock()
				steps = append(steps, line)
				if len(steps) > 12 {
					steps = steps[len(steps)-12:]
				}
				text := strings.Join(steps, "\n")
				stepMu.Unlock()
				update(chat.ToolOutput{Text: text})
			}
			child := chat.Request{
				Model:         model,
				Provider:      provider,
				API:           api,
				MaxOutput:     cfg.MaxOutput,
				MaxToolRounds: subagentMaxRounds - 1,
				Thinking:      chat.ThinkingOff,
				SerialTools:   false,
				Tools:         slices.Clone(subTools),
				System:        "Investigate the delegated task and return a concise summary with relevant file and line references. When multiple read-only lookups are needed, issue tool calls in parallel.",
				OnToolCall: func(subCall chat.ToolCall) {
					emitStep("▸ " + formatSubagentStep(subCall))
				},
				OnToolResult: func(subCall chat.ToolCall, elapsed time.Duration, _ chat.ToolOutput, err error) {
					mark := "✓"
					if err != nil {
						mark = "✕"
					}
					emitStep(fmt.Sprintf("%s %s (%dms)", mark, formatSubagentStep(subCall), elapsed.Milliseconds()))
				},
				ToolHandler: func(subCtx context.Context, subCall chat.ToolCall) (string, error) {
					if !subAllowed[subCall.Name] {
						return "", errors.New("tool is unavailable to the subagent")
					}
					if subCall.Name == "web_search" && searchOn {
						return (&app{cfg: cfg}).runWebSearch(subCtx, subCall.Arguments)
					}
					return workspaceToolHandlerWithLimits(withToolWorkDir(subCtx, dir), subCall, subLimits)
				},
			}
			out, _, err := runSubagent(scopedCtx, backend, child, call.Arguments, subagentTimeout)
			return out, err
		}
		if call.Name == "web_search" {
			if !searchOn {
				return chat.ToolOutput{}, errors.New("web_search is disabled")
			}
			text, err := (&app{cfg: cfg}).runWebSearch(scopedCtx, call.Arguments)
			return chat.ToolOutput{Text: text}, err
		}
		if mcpMgr != nil && mcpToolAllowed[call.Name] {
			if !isFull {
				return chat.ToolOutput{}, errors.New("MCP tools require full mode")
			}
			return mcpMgr.call(scopedCtx, call)
		}
		if call.Name == "write" || call.Name == "edit" || call.Name == "shell" {
			if !isFull {
				return chat.ToolOutput{}, errors.New("write and shell tools require full mode")
			}
			return fullToolHandlerWithProgress(scopedCtx, call, authorize, update)
		}
		if call.Name == "read" || call.Name == "read_file" {
			var args struct {
				Path string `json:"path"`
			}
			if json.Unmarshal([]byte(call.Arguments), &args) == nil && strings.TrimSpace(args.Path) != "" {
				if resolved, _, err := resolveToolPath(resolvedRoot, args.Path, false, readOutside); err == nil {
					if mime := images.ImageMIME(resolved); mime != "" {
						img, err := images.Read(resolved, cfg.MaxEdge, cfg.MaxBytes)
						if err != nil {
							return chat.ToolOutput{}, err
						}
						return chat.ToolOutput{
							Text:   fmt.Sprintf("Loaded image %s (%dx%d, %s).", filepath.Base(resolved), img.Width, img.Height, mime),
							Images: []chat.Image{img},
						}, nil
					}
				}
			}
		}
		text, err := workspaceToolHandlerWithLimits(scopedCtx, call, limits)
		return chat.ToolOutput{Text: text}, err
	}

	return webchat.ToolHarnessResult{
		Tools:       tools,
		System:      system,
		SerialTools: isFull,
		Handler:     handler,
		MaxRounds:   64,
	}
}

func formatSubagentStep(call chat.ToolCall) string {
	var args map[string]any
	_ = json.Unmarshal([]byte(call.Arguments), &args)
	target := ""
	for _, k := range []string{"path", "pattern", "query", "command"} {
		if s, ok := args[k].(string); ok && strings.TrimSpace(s) != "" {
			target = strings.TrimSpace(s)
			if len(target) > 64 {
				target = target[:63] + "…"
			}
			break
		}
	}
	if target != "" {
		return call.Name + " " + target
	}
	return call.Name
}

func isSensitiveUserPath(resolvedHome, target string) bool {
	if resolvedHome == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(resolvedHome, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	slash := filepath.ToSlash(rel)
	for _, prefix := range []string{".ssh", ".aws", ".gnupg", ".netrc", ".config/hoshi"} {
		if slash == prefix || strings.HasPrefix(slash, prefix+"/") {
			return true
		}
	}
	return false
}
