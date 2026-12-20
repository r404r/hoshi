package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	pisession "github.com/iamcheyan/hoshi/internal/session"
	"github.com/iamcheyan/hoshi/internal/subprocess"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpConfig struct {
	Servers map[string]json.RawMessage `json:"mcpServers"`
}
type mcpServerConfig struct {
	Type         string            `json:"type"`
	Command      string            `json:"command"`
	Args         []string          `json:"args"`
	Cwd          string            `json:"cwd"`
	Env          map[string]string `json:"env"`
	URL          string            `json:"url"`
	Headers      map[string]string `json:"headers"`
	Enabled      *bool             `json:"enabled"`
	Timeout      int               `json:"timeout"`
	Exposure     string            `json:"exposure"`
	Description  string            `json:"description"`
	ToolExposure mcpExposureRules  `json:"toolExposure,omitempty"`
}

type mcpExposureRule struct{ pattern, exposure string }
type mcpExposureRules []mcpExposureRule

func (r *mcpExposureRules) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return errors.New("invalid toolExposure")
	}
	seen := map[string]bool{}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		pattern, ok := key.(string)
		if !ok || seen[pattern] {
			return errors.New("invalid toolExposure key")
		}
		seen[pattern] = true
		var value string
		if err := dec.Decode(&value); err != nil {
			return err
		}
		*r = append(*r, mcpExposureRule{pattern, value})
	}
	_, err = dec.Token()
	return err
}

func (r mcpExposureRules) effective(name, fallback string) string {
	for _, rule := range r {
		if rule.pattern == name {
			return rule.exposure
		}
	}
	for _, rule := range r {
		parts := strings.Split(rule.pattern, "*")
		if len(parts) == 1 {
			continue
		}
		pattern := "^" + regexp.QuoteMeta(parts[0])
		for _, part := range parts[1:] {
			pattern += ".*" + regexp.QuoteMeta(part)
		}
		if matched, _ := regexp.MatchString(pattern+"$", name); matched {
			return rule.exposure
		}
	}
	return fallback
}

type mcpTool struct {
	session *mcp.ClientSession
	name    string
	timeout time.Duration
}
type mcpManager struct {
	deferredMu  sync.Mutex
	sessions    []*mcp.ClientSession
	tools       map[string]mcpTool
	definitions []chat.ToolDefinition
	resources   map[string]mcpTool
	discovered  []mcpDiscovered
	deferred    map[string]chat.ToolDefinition
	active      map[string]bool
}

type mcpDiscovered struct {
	def      chat.ToolDefinition
	tool     mcpTool
	exposure string
}

var mcpName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
var mcpUnsafe = regexp.MustCompile(`[^A-Za-z0-9_]`)

// Project configuration is opt-in and cannot grant its own trust.
func readMCPConfig(path, cwd string, report func(error)) mcpConfig {
	cfg := mcpConfig{Servers: map[string]json.RawMessage{}}
	read := func(path string) (mcpConfig, bool) {
		var c mcpConfig
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return c, false
		}
		if err != nil {
			report(errors.New("MCP: cannot read config"))
			return c, false
		}
		if json.Unmarshal(data, &c) != nil || c.Servers == nil {
			report(errors.New("MCP: invalid config"))
			return c, false
		}
		return c, true
	}
	if pi, ok := read(filepath.Join(pisession.AgentDir(), "mcp.json")); ok {
		cfg = pi
	}
	if user, ok := read(path); ok {
		for existing := range cfg.Servers {
			for name := range user.Servers {
				if strings.ReplaceAll(existing, "-", "_") == strings.ReplaceAll(name, "-", "_") {
					delete(cfg.Servers, existing)
					break
				}
			}
		}
		for name, raw := range user.Servers {
			cfg.Servers[name] = raw
		}
	}
	if os.Getenv("HOSHI_TRUST_PROJECT_MCP") != "1" {
		return cfg
	}
	project, ok := read(filepath.Join(cwd, ".pi", "mcp.json"))
	if !ok {
		return cfg
	}
	names := make([]string, 0, len(project.Servers))
	for name := range project.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	seen := map[string]bool{}
	for _, name := range names {
		normalized := strings.ReplaceAll(name, "-", "_")
		if seen[normalized] {
			report(fmt.Errorf("MCP %s: server name collision", name))
			continue
		}
		seen[normalized] = true
		var entry map[string]json.RawMessage
		if json.Unmarshal(project.Servers[name], &entry) != nil || entry == nil {
			report(fmt.Errorf("MCP %s: invalid project configuration", name))
			continue
		}
		if _, hasAuth := entry["auth"]; hasAuth {
			report(fmt.Errorf("MCP %s: project auth is not supported", name))
			continue
		}
		oldName := ""
		for n := range cfg.Servers {
			if strings.ReplaceAll(n, "-", "_") == normalized {
				oldName = n
				break
			}
		}
		_, command := entry["command"]
		_, url := entry["url"]
		_, typ := entry["type"]
		raw := project.Servers[name]
		if !command && !url && !typ {
			if oldName == "" {
				report(fmt.Errorf("MCP %s: override has no user server", name))
				continue
			}
			valid := true
			for key := range entry {
				if key != "enabled" && key != "exposure" && key != "toolExposure" {
					valid = false
				}
			}
			var base map[string]json.RawMessage
			if !valid || json.Unmarshal(cfg.Servers[oldName], &base) != nil || base == nil {
				report(fmt.Errorf("MCP %s: invalid project override", name))
				continue
			}
			for key, value := range entry {
				base[key] = value
			}
			raw, _ = json.Marshal(base)
		}
		if oldName != "" {
			delete(cfg.Servers, oldName)
		}
		cfg.Servers[name] = raw
	}
	return cfg
}

func loadMCP(ctx context.Context, path, cwd string, report func(error)) *mcpManager {
	cfg := readMCPConfig(path, cwd, report)
	return loadMCPConfig(ctx, cfg, cwd, report)
}

func mcpConfigFingerprint(userPath, cwd string) string {
	h := sha256.New()
	writePart := func(label string, data []byte) {
		_, _ = fmt.Fprintf(h, "%s:%d:", label, len(data))
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}
	writeFile := func(label, path string) {
		data, err := os.ReadFile(path)
		if err != nil {
			writePart(label+":missing", nil)
			return
		}
		writePart(label, data)
	}
	writePart("cwd", []byte(cwd))
	writePart("trust", []byte(os.Getenv("HOSHI_TRUST_PROJECT_MCP")))
	env := subprocess.Environment(os.Environ())
	slices.Sort(env)
	for _, entry := range env {
		writePart("env", []byte(entry))
	}
	writeFile("pi", filepath.Join(pisession.AgentDir(), "mcp.json"))
	writeFile("user", userPath)
	if os.Getenv("HOSHI_TRUST_PROJECT_MCP") == "1" {
		writeFile("project", filepath.Join(cwd, ".pi", "mcp.json"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (a *app) ensureMCP(ctx context.Context, userPath, cwd string) *mcpManager {
	key := mcpConfigFingerprint(userPath, cwd)
	a.mcpMu.Lock()
	defer a.mcpMu.Unlock()
	if a.mcp != nil && a.mcpKey == key {
		if a.mcpSessionID != a.session.ID {
			a.mcp.resetActive()
			a.mcpSessionID = a.session.ID
		}
		return a.mcp
	}
	if a.mcp != nil {
		a.mcp.Close()
		a.mcp = nil
		a.mcpKey = ""
		a.mcpSessionID = ""
	}
	manager := loadMCP(ctx, userPath, cwd, a.problem)
	if ctx.Err() != nil {
		manager.Close()
		return manager
	}
	a.mcp = manager
	a.mcpKey = key
	a.mcpSessionID = a.session.ID
	return manager
}

func (a *app) closeMCP() {
	a.mcpMu.Lock()
	defer a.mcpMu.Unlock()
	if a.mcp != nil {
		a.mcp.Close()
		a.mcp = nil
		a.mcpKey = ""
		a.mcpSessionID = ""
	}
}

func loadMCPConfig(ctx context.Context, cfg mcpConfig, cwd string, report func(error)) *mcpManager {
	m := &mcpManager{tools: make(map[string]mcpTool), resources: make(map[string]mcpTool), deferred: map[string]chat.ToolDefinition{}, active: map[string]bool{}}
	names := make([]string, 0, len(cfg.Servers))
	for n := range cfg.Servers {
		names = append(names, n)
	}
	sort.Strings(names)
	seen := map[string]bool{}
	type serverResult struct {
		manager *mcpManager
		errors  []error
	}
	results := make([]chan serverResult, len(names))
	for i, name := range names {
		if !mcpName.MatchString(name) {
			report(fmt.Errorf("MCP %s: invalid server name", name))
			continue
		}
		normalized := strings.ReplaceAll(name, "-", "_")
		if seen[normalized] {
			report(fmt.Errorf("MCP %s: server name collision", name))
			continue
		}
		seen[normalized] = true
		results[i] = make(chan serverResult, 1)
		go func(name string, result chan serverResult) {
			var problems []error
			server := loadMCPSingle(ctx, mcpConfig{Servers: map[string]json.RawMessage{name: cfg.Servers[name]}}, cwd, func(err error) { problems = append(problems, err) })
			result <- serverResult{server, problems}
		}(name, results[i])
	}
	type discovered struct {
		server   string
		def      chat.ToolDefinition
		tool     mcpTool
		exposure string
	}
	var tools []discovered
	counts := map[string]int{}
	for i, result := range results {
		if result == nil {
			continue
		}
		r := <-result
		for _, err := range r.errors {
			report(err)
		}
		m.sessions = append(m.sessions, r.manager.sessions...)
		for name, resource := range r.manager.resources {
			m.resources[name] = resource
		}
		for _, item := range r.manager.discovered {
			tools = append(tools, discovered{names[i], item.def, item.tool, item.exposure})
			counts[item.def.Name]++
		}
	}
	used := map[string]bool{}
	for name := range counts {
		used[name] = true
	}
	for _, entry := range tools {
		name := entry.def.Name
		if counts[name] > 1 {
			sum := sha256.Sum256([]byte(entry.server + "\x00" + entry.tool.name))
			base := name + "_" + hex.EncodeToString(sum[:6])
			name = base
			for suffix := 2; used[name]; suffix++ {
				name = fmt.Sprintf("%s_%d", base, suffix)
			}
			used[name] = true
		}
		entry.def.Name = name
		m.tools[name] = entry.tool
		if entry.exposure == "deferred" {
			m.deferred[name] = entry.def
		} else {
			m.definitions = append(m.definitions, entry.def)
		}
	}
	if len(m.tools) > 0 {
		m.definitions = append(m.definitions, mcpDiscoverDefinition, mcpOrchestrateDefinition)
	}
	if len(m.deferred) > 0 {
		m.definitions = append(m.definitions, mcpSearchDefinition)
	}
	addMCPResourceDefinitions(m)
	return m
}

func loadMCPSingle(ctx context.Context, cfg mcpConfig, cwd string, report func(error)) *mcpManager {
	m := &mcpManager{tools: make(map[string]mcpTool), resources: make(map[string]mcpTool)}
	seen := map[string]bool{}
	for name := range cfg.Servers {
		if ctx.Err() != nil {
			break
		}
		fail := func(reason string) { report(fmt.Errorf("MCP %s: %s", name, reason)) }
		if !mcpName.MatchString(name) {
			fail("invalid server name")
			continue
		}
		normalized := strings.ReplaceAll(name, "-", "_")
		if seen[normalized] {
			fail("server name collision")
			continue
		}
		seen[normalized] = true
		var c mcpServerConfig
		dec := json.NewDecoder(strings.NewReader(string(cfg.Servers[name])))
		dec.DisallowUnknownFields()
		if dec.Decode(&c) != nil {
			fail("invalid or unsupported configuration")
			continue
		}
		if c.Enabled != nil && !*c.Enabled {
			continue
		}
		if c.Exposure != "" && c.Exposure != "direct" && c.Exposure != "hidden" && c.Exposure != "deferred" {
			fail("only direct, deferred or hidden exposure is supported")
			continue
		}
		validRules := true
		for _, rule := range c.ToolExposure {
			if rule.exposure != "direct" && rule.exposure != "hidden" && rule.exposure != "deferred" {
				validRules = false
			}
		}
		if !validRules {
			fail("only direct, deferred or hidden tool exposure is supported")
			continue
		}
		if c.Exposure == "hidden" && len(c.ToolExposure) == 0 {
			continue
		}
		if (c.Command == "") == (c.URL == "") || c.Timeout < 0 {
			fail("invalid transport or timeout")
			continue
		}
		timeout := time.Duration(c.Timeout) * time.Second
		if timeout == 0 {
			timeout = 60 * time.Second
		}
		var transport mcp.Transport
		if c.Command != "" {
			if c.Type != "" && c.Type != "stdio" {
				fail("invalid transport type")
				continue
			}
			expandHome := func(s string) string {
				if strings.HasPrefix(s, "~/") {
					h, _ := os.UserHomeDir()
					return filepath.Join(h, s[2:])
				}
				return s
			}
			args := make([]string, len(c.Args))
			for i, s := range c.Args {
				args[i] = expandHome(s)
			}
			cmd := exec.Command(expandHome(c.Command), args...)
			configureMCPProcess(cmd)
			cmd.Dir = cwd
			if c.Cwd != "" {
				cmd.Dir = expandHome(c.Cwd)
				if !filepath.IsAbs(cmd.Dir) {
					cmd.Dir = filepath.Join(cwd, cmd.Dir)
				}
			}
			cmd.Env = mcpEnvironment(cmd.Environ(), c.Env)
			transport = mcpProcessTransport{cmd: cmd}
		} else {
			u, e := url.Parse(c.URL)
			if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || (c.Type != "" && c.Type != "http" && c.Type != "streamable-http") {
				fail("invalid HTTP transport")
				continue
			}
			headers := http.Header{}
			for k, v := range c.Headers {
				headers.Set(k, subprocess.ExpandEnv(v))
			}
			if headers.Get("Authorization") != "" {
				if oauthPath, err := mcpOAuthPath(c.URL); err == nil {
					if _, err := os.Stat(oauthPath); err == nil {
						fail("OAuth conflicts with Authorization header")
						continue
					}
				}
			}
			httpClient, err := mcpOAuthClient(c.URL, mcpHeaders{headers: headers, base: http.DefaultTransport})
			if err != nil {
				fail("cannot load OAuth session")
				continue
			}
			transport = &mcp.StreamableClientTransport{Endpoint: c.URL, HTTPClient: httpClient, MaxRetries: -1}
		}
		client := mcp.NewClient(&mcp.Implementation{Name: "hoshi", Version: "1"}, nil)
		cctx, cancel := context.WithTimeout(ctx, timeout)
		type connectResult struct {
			session *mcp.ClientSession
			err     error
		}
		result := make(chan connectResult)
		go func() {
			session, err := client.Connect(cctx, transport, nil)
			select {
			case result <- connectResult{session, err}:
			case <-cctx.Done():
				if session != nil {
					_ = session.Close()
				}
			}
		}()
		var session *mcp.ClientSession
		var e error
		select {
		case r := <-result:
			session, e = r.session, r.err
		case <-cctx.Done():
			e = cctx.Err()
		}
		cancel()
		if e != nil {
			fail("connection failed")
			continue
		}
		m.sessions = append(m.sessions, session)
		if c.Exposure != "hidden" && session.InitializeResult().Capabilities.Resources != nil {
			m.resources[name] = mcpTool{session, "", timeout}
		}
		var discovered []mcpDiscovered
		collision := false
		lctx, lcancel := context.WithTimeout(ctx, timeout)
		if session.InitializeResult().Capabilities.Tools != nil {
			for tool, e := range session.Tools(lctx, nil) {
				if e != nil {
					collision = true
					break
				}
				if c.ToolExposure.effective(tool.Name, c.Exposure) == "hidden" {
					continue
				}
				n := "mcp__" + normalized + "__" + mcpUnsafe.ReplaceAllString(tool.Name, "_")
				schema, ok := tool.InputSchema.(map[string]any)
				if !ok || n == "mcp__"+normalized+"__" {
					collision = true
					break
				}
				discovered = append(discovered, mcpDiscovered{chat.ToolDefinition{Name: n, Description: tool.Description, Parameters: schema, Sequential: true}, mcpTool{session, tool.Name, timeout}, c.ToolExposure.effective(tool.Name, c.Exposure)})
			}
		}
		lcancel()
		if collision {
			fail("tool discovery failed or tool names collide")
			delete(m.resources, name)
			_ = session.Close()
			m.sessions = m.sessions[:len(m.sessions)-1]
			continue
		}
		m.discovered = append(m.discovered, discovered...)
	}
	return m
}

func addMCPResourceDefinitions(m *mcpManager) {
	if len(m.resources) > 0 {
		for _, spec := range []struct {
			name, description string
			required          []string
		}{
			{"list_mcp_resources", "List MCP resources", nil},
			{"list_mcp_resource_templates", "List MCP resource templates", nil},
			{"read_mcp_resource", "Read an MCP resource", []string{"server", "uri"}},
		} {
			schema := map[string]any{"type": "object", "properties": map[string]any{"server": map[string]any{"type": "string"}, "uri": map[string]any{"type": "string"}, "cursor": map[string]any{"type": "string"}}}
			if len(spec.required) > 0 {
				schema["required"] = spec.required
			}
			m.definitions = append(m.definitions, chat.ToolDefinition{Name: spec.name, Description: spec.description, Parameters: schema, Sequential: true})
		}
	}
}

func mcpEnvironment(base []string, overrides map[string]string) []string {
	result := make([]string, 0, len(base)+len(overrides))
	for _, item := range base {
		key, _, _ := strings.Cut(item, "=")
		replaced := false
		for override := range overrides {
			if key == override || (runtime.GOOS == "windows" && strings.EqualFold(key, override)) {
				replaced = true
				break
			}
		}
		if !replaced {
			result = append(result, item)
		}
	}
	for key, value := range overrides {
		result = append(result, key+"="+subprocess.ExpandEnv(value))
	}
	return subprocess.Environment(result)
}

type mcpProcessTransport struct{ cmd *exec.Cmd }

func (t mcpProcessTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	c, err := (&mcp.CommandTransport{Command: t.cmd, TerminateDuration: time.Second}).Connect(ctx)
	if err != nil {
		return nil, err
	}
	return wrapMCPConnection(c, t.cmd), nil
}

type mcpHeaders struct {
	headers http.Header
	base    http.RoundTripper
}

func (h mcpHeaders) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodDelete {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		r = r.Clone(ctx)
	} else {
		r = r.Clone(r.Context())
	}
	r.Header = r.Header.Clone()
	for k, v := range h.headers {
		r.Header[k] = v
	}
	return h.base.RoundTrip(r)
}
func (m *mcpManager) Close() {
	for _, s := range m.sessions {
		_ = s.Close()
	}
}
func (m *mcpManager) call(ctx context.Context, call chat.ToolCall) (chat.ToolOutput, error) {
	if call.Name == "mcp_discover" {
		return m.discover(call)
	}
	if call.Name == "mcp_orchestrate" {
		return m.orchestrate(ctx, call)
	}
	if call.Name == "tool_search" {
		return m.search(call)
	}
	if strings.HasPrefix(call.Name, "list_mcp_resource") || call.Name == "read_mcp_resource" {
		return m.callResource(ctx, call)
	}
	result, err := m.callMCPResult(ctx, call)
	if err != nil {
		return chat.ToolOutput{}, err
	}
	b, err := json.Marshal(result)
	if err != nil {
		return chat.ToolOutput{}, err
	}
	out := chat.ToolOutput{Text: string(b), StructuredError: result.IsError}
	if result.IsError {
		return out, errors.New("MCP tool returned an error")
	}
	return out, nil
}

// callMCPResult retains the complete protocol result, including isError, for
// callers that need to handle tool errors as values rather than Go errors.
func (m *mcpManager) callMCPResult(ctx context.Context, call chat.ToolCall) (*mcp.CallToolResult, error) {
	t, ok := m.tools[call.Name]
	if !ok {
		return nil, errors.New("unknown MCP tool")
	}
	var args map[string]any
	decoder := json.NewDecoder(strings.NewReader(call.Arguments))
	decoder.UseNumber()
	if decoder.Decode(&args) != nil || args == nil {
		return nil, errors.New("invalid MCP arguments")
	}
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	// A server may withdraw tools after discovery. Never invoke a stale tool
	// when it advertises list-change notifications, even within the same turn.
	if caps := t.session.InitializeResult().Capabilities.Tools; caps != nil && caps.ListChanged {
		found := false
		for tool, err := range t.session.Tools(ctx, nil) {
			if err != nil {
				return nil, fmt.Errorf("MCP tool list refresh failed: %w", err)
			}
			if tool.Name == t.name {
				found = true
			}
		}
		if !found {
			return nil, errors.New("MCP tool is no longer available")
		}
	}
	result, err := t.session.CallTool(ctx, &mcp.CallToolParams{Name: t.name, Arguments: args})
	if err != nil {
		return nil, fmt.Errorf("MCP tool call failed: %w", err)
	}
	return result, nil
}

// callResource exposes only resources from explicitly enabled, non-hidden servers.
func (m *mcpManager) callResource(ctx context.Context, call chat.ToolCall) (chat.ToolOutput, error) {
	var args struct {
		Server string `json:"server"`
		URI    string `json:"uri"`
		Cursor string `json:"cursor"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
		return chat.ToolOutput{}, errors.New("invalid MCP resource arguments")
	}
	if call.Name == "read_mcp_resource" && (args.Server == "" || args.URI == "" || strings.HasPrefix(args.URI, "ui://")) {
		return chat.ToolOutput{}, errors.New("server and non-UI uri required")
	}
	if args.Cursor != "" && args.Server == "" {
		return chat.ToolOutput{}, errors.New("cursor requires server")
	}
	names := make([]string, 0, len(m.resources))
	if args.Server != "" {
		if _, ok := m.resources[args.Server]; !ok {
			return chat.ToolOutput{}, errors.New("unknown MCP resource server")
		}
		names = append(names, args.Server)
	} else {
		for name := range m.resources {
			names = append(names, name)
		}
		sort.Strings(names)
	}
	items := []any{}
	next := ""
	for _, name := range names {
		t := m.resources[name]
		c, cancel := context.WithTimeout(ctx, t.timeout)
		if call.Name == "read_mcp_resource" {
			result, err := t.session.ReadResource(c, &mcp.ReadResourceParams{URI: args.URI})
			cancel()
			if err != nil {
				return chat.ToolOutput{}, fmt.Errorf("MCP resource read failed: %w", err)
			}
			for _, v := range result.Contents {
				if strings.HasPrefix(v.MIMEType, "text/html;profile=mcp-app") || strings.HasPrefix(v.URI, "ui://") {
					return chat.ToolOutput{}, errors.New("MCP App resources are not supported")
				}
			}
			b, err := json.Marshal(map[string]any{"server": name, "uri": args.URI, "contents": result.Contents})
			return chat.ToolOutput{Text: string(b)}, err
		}
		cursor := args.Cursor
		for {
			if call.Name == "list_mcp_resources" {
				r, err := t.session.ListResources(c, &mcp.ListResourcesParams{Cursor: cursor})
				if err != nil {
					cancel()
					return chat.ToolOutput{}, fmt.Errorf("MCP resource list failed: %w", err)
				}
				for _, v := range r.Resources {
					if !strings.HasPrefix(v.URI, "ui://") && !strings.HasPrefix(v.MIMEType, "text/html;profile=mcp-app") {
						items = append(items, map[string]any{"server": name, "resource": v})
					}
				}
				next = r.NextCursor
			} else {
				r, err := t.session.ListResourceTemplates(c, &mcp.ListResourceTemplatesParams{Cursor: cursor})
				if err != nil {
					cancel()
					return chat.ToolOutput{}, fmt.Errorf("MCP template list failed: %w", err)
				}
				for _, v := range r.ResourceTemplates {
					if !strings.HasPrefix(v.URITemplate, "ui://") && !strings.HasPrefix(v.MIMEType, "text/html;profile=mcp-app") {
						items = append(items, map[string]any{"server": name, "resourceTemplate": v})
					}
				}
				next = r.NextCursor
			}
			if args.Server != "" || next == "" {
				break
			}
			if next == cursor {
				cancel()
				return chat.ToolOutput{}, errors.New("MCP server repeated resource cursor")
			}
			cursor = next
		}
		cancel()
	}
	key := "resources"
	if call.Name == "list_mcp_resource_templates" {
		key = "resourceTemplates"
	}
	result := map[string]any{key: items}
	if args.Server != "" {
		result["server"] = args.Server
		if next != "" {
			result["nextCursor"] = next
		}
	}
	b, err := json.Marshal(result)
	return chat.ToolOutput{Text: string(b)}, err
}
