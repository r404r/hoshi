package webchat

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/subprocess"
)

// ToolApprovalRequest describes a tool action waiting for interactive approval in WebChat.
type ToolApprovalRequest struct {
	ID                string `json:"id"`
	Tool              string `json:"tool"`
	Target            string `json:"target"`
	Reason            string `json:"reason"`
	ScopeDir          string `json:"scope_dir,omitempty"`
	CanSessionApprove bool   `json:"can_session_approve,omitempty"`
}

// SkillInfo describes a local CLI skill discoverable from WebChat's / menu.
type SkillInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Location    string `json:"location,omitempty"`
}

// MCPServerStatus reports one configured MCP server's state to WebChat.
type MCPServerStatus struct {
	Name      string `json:"name"`
	ToolCount int    `json:"tool_count"`
	Enabled   bool   `json:"enabled"`
	Error     string `json:"error,omitempty"`
}

// ToolsStatusView reports runtime availability of web_search and MCP servers.
type ToolsStatusView struct {
	WebSearchConfigured bool              `json:"web_search_configured"`
	WebSearchEnabled    bool              `json:"web_search_enabled"`
	MCPServers          []MCPServerStatus `json:"mcp_servers"`
}

// ToolsConfigUpdate toggles optional tools live from WebChat.
type ToolsConfigUpdate struct {
	WebSearchEnabled *bool            `json:"web_search_enabled,omitempty"`
	MCPServers       map[string]bool  `json:"mcp_servers,omitempty"`
}

// DiffFileView describes one changed or untracked file in the workspace.
type DiffFileView struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	Added     int    `json:"added"`
	Deleted   int    `json:"deleted"`
	Diff      string `json:"diff"`
	Untracked bool   `json:"untracked,omitempty"`
}

// WorkspaceDiffView summarizes current Git changes in the active workspace.
type WorkspaceDiffView struct {
	IsGit        bool           `json:"is_git"`
	Branch       string         `json:"branch,omitempty"`
	TotalAdded   int            `json:"total_added"`
	TotalDeleted int            `json:"total_deleted"`
	Files        []DiffFileView `json:"files"`
}

// ToolHarnessResult carries the CLI-reused tool definitions, system prompt, and handler
// prepared for one WebChat turn.
type ToolHarnessResult struct {
	Tools       []chat.ToolDefinition
	System      string
	SerialTools bool
	Handler     chat.ToolRichHandlerWithUpdates
	MaxRounds   int
}

type approvalDecision struct {
	allow bool
	scope string
}

type pendingApproval struct {
	sessionID string
	scopeDir  string
	canScope  bool
	decision  chan approvalDecision
}

type steeringQueue struct {
	mu      sync.Mutex
	prompts []chat.Prompt
}

type workspaceInfo struct {
	Path    string `json:"path"`
	Display string `json:"display"`
	Name    string `json:"name"`
	IsHome  bool   `json:"is_home"`
	Exists  bool   `json:"exists"`
	IsGit   bool   `json:"is_git"`
	Branch  string `json:"branch,omitempty"`
	Dirty   bool   `json:"dirty,omitempty"`
}

func normalizeHarnessMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "chat":
		return "chat"
	case "readonly", "plan":
		return "readonly"
	case "full", "build":
		return "full"
	default:
		return ""
	}
}

func defaultWebHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Clean(home)
}

func expandUserPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home := defaultWebHomeDir(); home != "" {
			if p == "~" {
				return home
			}
			return filepath.Clean(filepath.Join(home, p[2:]))
		}
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func formatWorkspaceDisplay(path string) (display, name string, isHome bool) {
	clean := filepath.Clean(path)
	home := defaultWebHomeDir()
	if home != "" {
		if clean == home {
			return "~", "~", true
		}
		if strings.HasPrefix(clean, home+string(filepath.Separator)) {
			rel := strings.TrimPrefix(clean, home)
			return "~" + filepath.ToSlash(rel), filepath.Base(clean), false
		}
	}
	return filepath.ToSlash(clean), filepath.Base(clean), false
}

func parseGitBranchHeader(line string) string {
	h := strings.TrimSpace(strings.TrimPrefix(line, "##"))
	if h == "" {
		return ""
	}
	if rest, ok := strings.CutPrefix(h, "No commits yet on "); ok {
		h = rest
	} else if rest, ok := strings.CutPrefix(h, "Initial commit on "); ok {
		h = rest
	}
	if idx := strings.Index(h, "..."); idx >= 0 {
		h = h[:idx]
	}
	if idx := strings.Index(h, " ["); idx >= 0 {
		h = h[:idx]
	}
	return strings.TrimSpace(h)
}

func inspectWorkspace(ctx context.Context, raw string) workspaceInfo {
	target := expandUserPath(raw)
	if target == "" {
		target = defaultWebHomeDir()
	}
	if target == "" {
		return workspaceInfo{}
	}
	display, name, isHome := formatWorkspaceDisplay(target)
	info := workspaceInfo{
		Path:    target,
		Display: display,
		Name:    name,
		IsHome:  isHome,
	}
	st, err := os.Stat(target)
	if err != nil || !st.IsDir() {
		return info
	}
	info.Exists = true
	gitCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	// Single git invocation yields repo detection, branch name, and tracked dirty state.
	cmd := subprocess.CommandContext(gitCtx, "git", "-C", target, "status", "-b", "--porcelain=v1", "--untracked-files=no")
	if out, err := cmd.Output(); err == nil {
		rawLines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
		if len(rawLines) > 0 && strings.HasPrefix(rawLines[0], "##") {
			info.IsGit = true
			info.Branch = parseGitBranchHeader(rawLines[0])
			for _, l := range rawLines[1:] {
				if strings.TrimSpace(l) != "" {
					info.Dirty = true
					break
				}
			}
		}
	}
	return info
}

func (s *Server) workspaceInfoHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, inspectWorkspace(r.Context(), r.URL.Query().Get("path")))
}

func (s *Server) workspaceDirsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	target := expandUserPath(r.URL.Query().Get("path"))
	if target == "" {
		target = defaultWebHomeDir()
	}
	st, err := os.Stat(target)
	if err != nil || !st.IsDir() {
		writeError(w, http.StatusNotFound, "Directory not found")
		return
	}
	display, name, isHome := formatWorkspaceDisplay(target)
	info := workspaceInfo{
		Path:    target,
		Display: display,
		Name:    name,
		IsHome:  isHome,
		Exists:  true,
	}
	entries, err := os.ReadDir(info.Path)
	if err != nil {
		writeError(w, http.StatusForbidden, "Could not read directory")
		return
	}
	type dirEntry struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	dirs := make([]dirEntry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		isDir := entry.IsDir()
		if !isDir && entry.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(filepath.Join(info.Path, name)); err == nil && st.IsDir() {
				isDir = true
			}
		}
		if isDir {
			dirs = append(dirs, dirEntry{Name: name, Path: filepath.Join(info.Path, name)})
		}
	}
	sort.Slice(dirs, func(i, j int) bool {
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})
	parent := filepath.Dir(info.Path)
	if parent == info.Path {
		parent = ""
	}
	writeJSON(w, map[string]any{
		"current": info,
		"parent":  parent,
		"home":    defaultWebHomeDir(),
		"dirs":    dirs,
	})
}

func (s *Server) workspacePickHandler(w http.ResponseWriter, r *http.Request) {
	if runtime.GOOS != "darwin" {
		writeError(w, http.StatusNotImplemented, "Native folder picker is only available on macOS")
		return
	}
	var req struct {
		Current string `json:"current"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req)
	}
	start := expandUserPath(req.Current)
	if start == "" {
		start = defaultWebHomeDir()
	}
	script := `POSIX path of (choose folder with prompt "Select workspace folder")`
	if start != "" {
		if st, err := os.Stat(start); err == nil && st.IsDir() {
			escaped := strings.ReplaceAll(start, `\`, `\\`)
			escaped = strings.ReplaceAll(escaped, `"`, `\"`)
			script = `POSIX path of (choose folder with prompt "Select workspace folder" default location (POSIX file "` + escaped + `"))`
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	out, err := subprocess.CommandContext(ctx, "osascript", "-e", script).CombinedOutput()
	if err != nil {
		msg := strings.ToLower(string(out))
		if strings.Contains(msg, "user canceled") || strings.Contains(msg, "-128") {
			writeJSON(w, map[string]any{"cancelled": true})
			return
		}
		writeError(w, http.StatusInternalServerError, "Could not open folder picker")
		return
	}
	chosen := strings.TrimSpace(string(out))
	if chosen == "" {
		writeJSON(w, map[string]any{"cancelled": true})
		return
	}
	writeJSON(w, inspectWorkspace(r.Context(), chosen))
}

type cachedFileIndex struct {
	files []string
	at    time.Time
}

var (
	fileIndexMu    sync.Mutex
	fileIndexCache = map[string]cachedFileIndex{}
)

const fileIndexTTL = 15 * time.Second

func listWorkspaceFilesCached(target string) []string {
	now := time.Now()
	fileIndexMu.Lock()
	if cached, ok := fileIndexCache[target]; ok && now.Sub(cached.at) < fileIndexTTL {
		files := cached.files
		fileIndexMu.Unlock()
		return files
	}
	fileIndexMu.Unlock()

	skipDirs := map[string]bool{
		".git": true, "node_modules": true, "dist": true, "build": true,
		".venv": true, "venv": true, "__pycache__": true, "target": true,
		"vendor": true, ".next": true, ".cache": true, "Library": true,
	}
	isHome := target == defaultWebHomeDir()
	maxDepth := 6
	if isHome {
		maxDepth = 2
	}
	files := make([]string, 0, 256)
	const maxScanned = 2500
	_ = filepath.WalkDir(target, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || path == target {
			return nil
		}
		rel, err := filepath.Rel(target, path)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		name := d.Name()
		if d.IsDir() {
			if skipDirs[name] || (strings.HasPrefix(name, ".") && name != ".github") {
				return filepath.SkipDir
			}
			if strings.Count(relSlash, "/")+1 > maxDepth {
				return filepath.SkipDir
			}
			return nil
		}
		files = append(files, relSlash)
		if len(files) >= maxScanned {
			return fs.SkipAll
		}
		return nil
	})

	fileIndexMu.Lock()
	if len(fileIndexCache) >= 16 {
		clear(fileIndexCache)
	}
	fileIndexCache[target] = cachedFileIndex{files: files, at: now}
	fileIndexMu.Unlock()
	return files
}

func (s *Server) workspaceFilesHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	target := expandUserPath(r.URL.Query().Get("path"))
	if target == "" {
		target = defaultWebHomeDir()
	}
	st, err := os.Stat(target)
	if err != nil || !st.IsDir() {
		writeJSON(w, map[string]any{"files": []string{}})
		return
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	allFiles := listWorkspaceFilesCached(target)
	const maxResults = 25
	if q == "" {
		n := min(len(allFiles), maxResults)
		writeJSON(w, map[string]any{"files": allFiles[:n]})
		return
	}
	type scoredFile struct {
		path  string
		score int
	}
	var scored []scoredFile
	for _, rel := range allFiles {
		lowPath := strings.ToLower(rel)
		if !strings.Contains(lowPath, q) {
			continue
		}
		base := lowPath
		if idx := strings.LastIndex(lowPath, "/"); idx >= 0 {
			base = lowPath[idx+1:]
		}
		score := 3
		switch {
		case base == q:
			score = 0
		case strings.HasPrefix(base, q):
			score = 1
		case strings.Contains(base, q):
			score = 2
		}
		scored = append(scored, scoredFile{path: rel, score: score})
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score < scored[j].score
		}
		if len(scored[i].path) != len(scored[j].path) {
			return len(scored[i].path) < len(scored[j].path)
		}
		return scored[i].path < scored[j].path
	})
	if len(scored) > maxResults {
		scored = scored[:maxResults]
	}
	matches := make([]string, len(scored))
	for i, sf := range scored {
		matches[i] = sf.path
	}
	writeJSON(w, map[string]any{"files": matches})
}

func newApprovalID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Server) approvalScopeKey(req ToolApprovalRequest) string {
	dir := strings.TrimSpace(req.ScopeDir)
	if dir == "" && strings.TrimSpace(req.Target) != "" && req.Tool != "shell" {
		dir = filepath.Dir(req.Target)
	}
	if dir == "" {
		return ""
	}
	return filepath.Clean(dir)
}

func (s *Server) isSessionDirApproved(sessionID, scopeDir string) bool {
	if sessionID == "" || scopeDir == "" {
		return false
	}
	val, ok := s.sessionApprovedDirs.Load(sessionID)
	if !ok {
		return false
	}
	entry := val.(*sync.Map)
	_, allowed := entry.Load(filepath.Clean(scopeDir))
	return allowed
}

func (s *Server) approveSessionDir(sessionID, scopeDir string) {
	if sessionID == "" || scopeDir == "" {
		return
	}
	val, _ := s.sessionApprovedDirs.LoadOrStore(sessionID, &sync.Map{})
	val.(*sync.Map).Store(filepath.Clean(scopeDir), true)
}

func (s *Server) clearSessionApprovals(sessionID string) {
	if sessionID != "" {
		s.sessionApprovedDirs.Delete(sessionID)
	}
}

func (s *Server) waitApproval(ctx context.Context, sessionID string, req ToolApprovalRequest, emit func(ToolApprovalRequest) error) error {
	if req.ID == "" {
		req.ID = newApprovalID()
	}
	scopeDir := s.approvalScopeKey(req)
	if req.CanSessionApprove && scopeDir != "" && s.isSessionDirApproved(sessionID, scopeDir) {
		return nil
	}
	req.ScopeDir = scopeDir
	ch := make(chan approvalDecision, 1)
	s.pendingApprovals.Store(req.ID, pendingApproval{
		sessionID: sessionID,
		scopeDir:  scopeDir,
		canScope:  req.CanSessionApprove && scopeDir != "",
		decision:  ch,
	})
	defer s.pendingApprovals.Delete(req.ID)
	if err := emit(req); err != nil {
		return err
	}
	select {
	case dec := <-ch:
		if !dec.allow {
			return errors.New(req.Tool + " was denied by user")
		}
		if dec.scope == "session_dir" && req.CanSessionApprove && scopeDir != "" {
			s.approveSessionDir(sessionID, scopeDir)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Server) resolveApprovalHandler(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	approvalID := r.PathValue("approvalId")
	var req struct {
		Allow bool   `json:"allow"`
		Scope string `json:"scope"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req) != nil {
		writeError(w, http.StatusBadRequest, "Invalid approval response")
		return
	}
	val, ok := s.pendingApprovals.Load(approvalID)
	if !ok {
		writeError(w, http.StatusNotFound, "Approval request not found or expired")
		return
	}
	pending := val.(pendingApproval)
	if pending.sessionID != sessionID {
		writeError(w, http.StatusForbidden, "Approval does not belong to this session")
		return
	}
	scope := "once"
	if req.Allow && req.Scope == "session_dir" && pending.canScope {
		scope = "session_dir"
	}
	select {
	case pending.decision <- approvalDecision{allow: req.Allow, scope: scope}:
	default:
	}
	writeJSON(w, map[string]any{"ok": true, "allow": req.Allow, "scope": scope})
}

func (s *Server) enqueueSteering(sessionID, text string) int {
	val, _ := s.steeringQueues.LoadOrStore(sessionID, &steeringQueue{})
	q := val.(*steeringQueue)
	q.mu.Lock()
	defer q.mu.Unlock()
	q.prompts = append(q.prompts, chat.Prompt{Text: text})
	return len(q.prompts)
}

func (s *Server) takeSteering(sessionID string) []chat.Prompt {
	val, ok := s.steeringQueues.Load(sessionID)
	if !ok {
		return nil
	}
	q := val.(*steeringQueue)
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.prompts) == 0 {
		return nil
	}
	out := append([]chat.Prompt(nil), q.prompts...)
	q.prompts = nil
	return out
}

func (s *Server) clearSteering(sessionID string) {
	s.steeringQueues.Delete(sessionID)
}

func (s *Server) steerSessionHandler(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, running := s.active.Load(id); !running {
		writeError(w, http.StatusConflict, "Conversation is not currently generating")
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req) != nil {
		writeError(w, http.StatusBadRequest, "Invalid steering payload")
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		writeError(w, http.StatusBadRequest, "Steering text is required")
		return
	}
	count := s.enqueueSteering(id, text)
	writeJSON(w, map[string]any{"ok": true, "queued": count})
}

func (s *Server) workspaceSkillsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.ListSkills == nil {
		writeJSON(w, map[string]any{"skills": []SkillInfo{}})
		return
	}
	dir := expandUserPath(r.URL.Query().Get("path"))
	if dir == "" {
		dir = defaultWebHomeDir()
	}
	skills := s.ListSkills(dir)
	if skills == nil {
		skills = []SkillInfo{}
	}
	writeJSON(w, map[string]any{"skills": skills})
}

func (s *Server) toolsStatusHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.ToolsStatus == nil {
		writeJSON(w, ToolsStatusView{MCPServers: []MCPServerStatus{}})
		return
	}
	dir := expandUserPath(r.URL.Query().Get("path"))
	if dir == "" {
		dir = defaultWebHomeDir()
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	status := s.ToolsStatus(ctx, dir)
	if status.MCPServers == nil {
		status.MCPServers = []MCPServerStatus{}
	}
	writeJSON(w, status)
}

func (s *Server) toolsConfigHandler(w http.ResponseWriter, r *http.Request) {
	if s.UpdateToolsConfig == nil {
		writeError(w, http.StatusNotImplemented, "Tool runtime configuration is unavailable")
		return
	}
	var req ToolsConfigUpdate
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req) != nil {
		writeError(w, http.StatusBadRequest, "Invalid tools config")
		return
	}
	if err := s.UpdateToolsConfig(req); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.toolsStatusHandler(w, r)
}

func splitGitDiffByFile(raw string) map[string]string {
	out := map[string]string{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var curPath string
	var curBuf strings.Builder
	flush := func() {
		if curPath == "" {
			return
		}
		text := curBuf.String()
		if len(text) > 24<<10 {
			text = text[:24<<10] + "\n... (diff truncated)"
		}
		out[curPath] = text
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			flush()
			curBuf.Reset()
			curPath = ""
			// Parse "diff --git a/foo b/bar" (or quoted paths)
			rest := strings.TrimPrefix(line, "diff --git ")
			if idx := strings.LastIndex(rest, " b/"); idx >= 0 {
				curPath = strings.Trim(rest[idx+3:], `"`)
			}
		} else if curPath == "" && strings.HasPrefix(line, "+++ b/") {
			curPath = strings.Trim(strings.TrimPrefix(line, "+++ b/"), `"`)
		}
		curBuf.WriteString(line)
		curBuf.WriteByte('\n')
	}
	flush()
	return out
}

func (s *Server) workspaceDiffHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	target := expandUserPath(r.URL.Query().Get("path"))
	if target == "" {
		target = defaultWebHomeDir()
	}
	summaryOnly := r.URL.Query().Get("summary") == "1"
	st, err := os.Stat(target)
	if err != nil || !st.IsDir() {
		writeJSON(w, WorkspaceDiffView{IsGit: false, Files: []DiffFileView{}})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// Single git status -b call handles repo detection, branch name, and file list.
	statusCmd := subprocess.CommandContext(ctx, "git", "-C", target, "status", "-b", "--porcelain=v1", "-uall")
	statusOut, err := statusCmd.Output()
	if err != nil {
		writeJSON(w, WorkspaceDiffView{IsGit: false, Files: []DiffFileView{}})
		return
	}
	rawStatusLines := strings.Split(strings.TrimRight(string(statusOut), "\r\n"), "\n")
	if len(rawStatusLines) == 0 || !strings.HasPrefix(rawStatusLines[0], "##") {
		writeJSON(w, WorkspaceDiffView{IsGit: false, Files: []DiffFileView{}})
		return
	}
	branch := parseGitBranchHeader(rawStatusLines[0])
	lines := rawStatusLines[1:]
	if len(lines) == 0 {
		writeJSON(w, WorkspaceDiffView{IsGit: true, Branch: branch, Files: []DiffFileView{}})
		return
	}
	info := workspaceInfo{Path: target, Exists: true, IsGit: true, Branch: branch}
	numstat := map[string][2]int{}
	// Single numstat against HEAD covers both staged and unstaged tracked changes;
	// fallback to unstaged + cached when HEAD doesn't exist yet (unborn repo).
	numstatOut, numErr := subprocess.CommandContext(ctx, "git", "-C", info.Path, "diff", "HEAD", "--numstat").Output()
	if numErr != nil {
		out1, _ := subprocess.CommandContext(ctx, "git", "-C", info.Path, "diff", "--numstat").Output()
		out2, _ := subprocess.CommandContext(ctx, "git", "-C", info.Path, "diff", "--cached", "--numstat").Output()
		numstatOut = append(out1, '\n')
		numstatOut = append(numstatOut, out2...)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(numstatOut)), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) < 3 {
			continue
		}
		a, _ := strconv.Atoi(fields[0])
		d, _ := strconv.Atoi(fields[1])
		p := filepath.ToSlash(fields[2])
		cur := numstat[p]
		cur[0] += a
		cur[1] += d
		numstat[p] = cur
	}

	var diffsByFile map[string]string
	if !summaryOnly {
		allDiff, diffErr := subprocess.CommandContext(ctx, "git", "-C", info.Path, "diff", "HEAD").Output()
		if diffErr != nil || len(allDiff) == 0 {
			allDiff, _ = subprocess.CommandContext(ctx, "git", "-C", info.Path, "diff").Output()
		}
		diffsByFile = splitGitDiffByFile(string(allDiff))
	}

	view := WorkspaceDiffView{
		IsGit:  true,
		Branch: info.Branch,
		Files:  []DiffFileView{},
	}
	for _, line := range lines {
		if len(line) < 4 {
			continue
		}
		code := line[:2]
		rel := strings.TrimSpace(line[3:])
		if idx := strings.Index(rel, " -> "); idx >= 0 {
			rel = strings.TrimSpace(rel[idx+4:])
		}
		rel = strings.Trim(rel, `"`)
		if rel == "" {
			continue
		}
		untracked := code == "??"
		stLabel := "M"
		switch {
		case untracked || strings.Contains(code, "A"):
			stLabel = "A"
		case strings.Contains(code, "D"):
			stLabel = "D"
		case strings.Contains(code, "R"):
			stLabel = "R"
		}
		df := DiffFileView{
			Path:      filepath.ToSlash(rel),
			Status:    stLabel,
			Untracked: untracked,
		}
		if untracked {
			full := filepath.Join(info.Path, filepath.FromSlash(rel))
			if data, err := os.ReadFile(full); err == nil {
				if len(data) > 16<<10 {
					data = data[:16<<10]
				}
				rawLines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
				df.Added = len(rawLines)
				if !summaryOnly {
					var b strings.Builder
					b.WriteString("+++ b/" + df.Path + "\n")
					for _, rl := range rawLines {
						b.WriteString("+" + rl + "\n")
					}
					df.Diff = b.String()
				}
			}
		} else {
			if counts, ok := numstat[df.Path]; ok {
				df.Added = counts[0]
				df.Deleted = counts[1]
			}
			if !summaryOnly {
				df.Diff = diffsByFile[df.Path]
			}
		}
		view.TotalAdded += df.Added
		view.TotalDeleted += df.Deleted
		view.Files = append(view.Files, df)
		if len(view.Files) >= 50 {
			break
		}
	}
	writeJSON(w, view)
}

func (s *Server) workspaceRevertHandler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
		File string `json:"file"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req) != nil {
		writeError(w, http.StatusBadRequest, "Invalid revert request")
		return
	}
	target := expandUserPath(req.Path)
	file := filepath.Clean(filepath.FromSlash(strings.TrimSpace(req.File)))
	if target == "" || file == "" || file == "." || filepath.IsAbs(file) || strings.HasPrefix(file, "..") {
		writeError(w, http.StatusBadRequest, "Invalid file path")
		return
	}
	info := inspectWorkspace(r.Context(), target)
	if !info.Exists || !info.IsGit {
		writeError(w, http.StatusBadRequest, "Workspace is not a Git repository")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	cmd := subprocess.CommandContext(ctx, "git", "-C", info.Path, "checkout", "--", filepath.ToSlash(file))
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		writeError(w, http.StatusBadRequest, "Could not revert file: "+msg)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "file": filepath.ToSlash(file)})
}
