package webchat

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/images"
	"github.com/iamcheyan/hoshi/internal/pimsg"
	"github.com/iamcheyan/hoshi/internal/store"
)

const maxUpload = 16 << 20

type Server struct {
	Provider, API                string
	PagePath                     string
	active                       sync.Map
	ASR                          SpeechToText
	TTS                          TextToSpeech
	History                      store.Store
	Backend                      chat.Backend
	LocalModelBackend            chat.Backend
	ListLocalModels              func(context.Context) ([]string, error)
	ListCatalog                  func(context.Context) ([]ModelEntry, error)
	ResolveModel                 func(context.Context, string, string) (ResolvedModel, error)
	ToggleFavoriteModel          func(string, bool) error
	EnsureLocalModel             func(context.Context, string, string) (bool, string, error)
	PrepareTools                 func(ctx context.Context, mode, workDir, baseSystem string, backend chat.Backend, model, provider, api string, approve func(context.Context, ToolApprovalRequest) error) ToolHarnessResult
	ListSkills                   func(workDir string) []SkillInfo
	ExpandSkill                  func(workDir, text string) (string, bool, error)
	ToolsStatus                  func(ctx context.Context, workDir string) ToolsStatusView
	UpdateToolsConfig            func(ToolsConfigUpdate) error
	Model, System                string
	ModelContextWindow           func(string) int
	Language                     string
	Thinking                     chat.Thinking
	FlashMode                    bool
	PiRunSettings                store.PiRunSettings
	MaxOutput, MaxEdge, MaxBytes int
	locks                        sync.Map
	localModels                  sync.Map
	sessionModels                sync.Map
	ListPiSessions               func() []store.Session
	LoadPiSession                func(string) (store.Session, error)
	UpdatePiSessions             func(bool) error
	UpdateThinking               func(chat.Thinking) error
	UpdateFlashMode              func(bool) error
	UpdateWebService             func(bool) error
	RestartWebService            func() error
	UpdateWebAutostart           func(bool) error
	PiSessionsEnabled            bool
	PiSessionsSetting            func() (bool, error)
	settingsMu                   sync.RWMutex
	WebAddress                   string
	WebEnabled                   bool
	WebAutostart                 bool
	voiceAudio                   sync.Map
	pendingApprovals             sync.Map
	sessionApprovedDirs          sync.Map
	steeringQueues               sync.Map
	organizationMu               sync.Mutex
	organization                 sessionOrganization
	indexMu                      sync.Mutex
	indexStarted, indexScanning  bool
	indexDirty                   bool
	indexLastScan                time.Time
	indexFailed                  bool
	indexHoshi, indexPi          []store.Session
	indexPaths                   map[string]string
}
type sessionView struct {
	Workspace   string     `json:"workspace"`
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Model       string     `json:"model"`
	Updated     string     `json:"updated,omitempty"`
	Pinned      bool       `json:"pinned,omitempty"`
	Folder      string     `json:"folder,omitempty"`
	Source      string     `json:"source,omitempty"`
	Empty       bool       `json:"empty,omitempty"`
	System      string     `json:"system,omitempty"`
	SystemLabel string     `json:"system_label,omitempty"`
	Harness     string     `json:"harness,omitempty"`
	Turns       []turnView `json:"turns,omitempty"`
}

type sessionOrganization struct {
	Pinned       map[string]bool   `json:"pinned"`
	Folders      map[string]string `json:"folders"`
	Groups       []string          `json:"groups"`
	Prompts      map[string]string `json:"prompts,omitempty"`
	PromptLabels map[string]string `json:"prompt_labels,omitempty"`
	Harness      map[string]string `json:"harness,omitempty"`
	Workspaces   map[string]string `json:"workspaces,omitempty"`
}
type attachmentView struct {
	Name   string `json:"name"`
	Format string `json:"format,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
	Size   int    `json:"size,omitempty"`
	URL    string `json:"url,omitempty"`
}

type turnView struct {
	User            string            `json:"user"`
	Assistant       string            `json:"assistant"`
	AssistantHTML   string            `json:"assistant_html"`
	Thinking        string            `json:"thinking,omitempty"`
	ThinkingHTML    string            `json:"thinking_html,omitempty"`
	Model           string            `json:"model"`
	Usage           *chat.Usage       `json:"usage,omitempty"`
	TokensPerSecond float64           `json:"tokens_per_second,omitempty"`
	Timestamp       string            `json:"timestamp"`
	Attachments     []attachmentView  `json:"attachments,omitempty"`
	ToolRounds      []toolRoundView   `json:"tool_rounds,omitempty"`
	Segments        []turnSegmentView `json:"segments,omitempty"`
}

type turnSegmentView struct {
	Kind  string         `json:"kind"`
	Text  string         `json:"text,omitempty"`
	HTML  string         `json:"html,omitempty"`
	Calls []toolCallView `json:"calls,omitempty"`
}

type toolRoundView struct {
	Text  string         `json:"text,omitempty"`
	Calls []toolCallView `json:"calls"`
}

type toolCallView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Result    string `json:"result"`
	Preview   string `json:"preview,omitempty"`
	Pending   bool   `json:"pending"`
	Failed    bool   `json:"failed"`
}

func makeTurnView(sessionID string, turnIndex int, turn store.Turn) turnView {
	view := turnView{
		User:          turn.User,
		Assistant:     turn.Assistant,
		AssistantHTML: renderMarkdown(turn.Assistant),
		Thinking:      turn.Thinking,
		Model:         turn.Model,
		Usage:         turn.Usage,
		Timestamp:     turn.Timestamp,
	}
	if len(turn.Attachments) > 0 {
		view.Attachments = make([]attachmentView, 0, len(turn.Attachments))
		for attIndex, a := range turn.Attachments {
			av := attachmentView{
				Name:   a.Name,
				Format: a.Format,
				Width:  a.Width,
				Height: a.Height,
				Size:   a.Size,
			}
			if sessionID != "" && (a.Data != "" || a.File != "") {
				av.URL = "/api/sessions/" + url.PathEscape(sessionID) + "/attachments/" + strconv.Itoa(turnIndex) + "/" + strconv.Itoa(attIndex)
			}
			view.Attachments = append(view.Attachments, av)
		}
	}
	if strings.TrimSpace(turn.Thinking) != "" {
		view.ThinkingHTML = renderMarkdown(turn.Thinking)
	}
	if turn.Usage != nil && turn.Elapsed > 0 && turn.Usage.OutputTokens > 0 {
		view.TokensPerSecond = float64(turn.Usage.OutputTokens) / turn.Elapsed.Seconds()
	}
	if len(turn.ToolRounds) > 0 {
		view.ToolRounds = make([]toolRoundView, 0, len(turn.ToolRounds))
		for _, round := range turn.ToolRounds {
			toolRound := toolRoundView{Text: round.Text, Calls: make([]toolCallView, 0, len(round.Calls))}
			for _, call := range round.Calls {
				toolRound.Calls = append(toolRound.Calls, toolCallView{ID: call.ID, Name: call.Name, Arguments: call.Arguments, Result: call.Result, Preview: call.Preview, Pending: call.Pending, Failed: call.Failed})
			}
			view.ToolRounds = append(view.ToolRounds, toolRound)
		}
	}
	appendTextSegment := func(text, html string) {
		if strings.TrimSpace(text) == "" {
			return
		}
		view.Segments = append(view.Segments, turnSegmentView{Kind: store.TurnPartText, Text: text, HTML: html})
	}
	appendToolSegment := func(calls []toolCallView) {
		if len(calls) == 0 {
			return
		}
		view.Segments = append(view.Segments, turnSegmentView{Kind: store.TurnPartTools, Calls: calls})
	}
	if len(turn.Parts) > 0 {
		for _, part := range turn.Parts {
			switch part.Kind {
			case store.TurnPartText:
				appendTextSegment(part.Text, renderMarkdown(part.Text))
			case store.TurnPartTools:
				if part.Round < 0 || part.Round >= len(view.ToolRounds) {
					continue
				}
				round := view.ToolRounds[part.Round]
				appendTextSegment(round.Text, renderMarkdown(round.Text))
				appendToolSegment(round.Calls)
			}
		}
	} else {
		for _, round := range view.ToolRounds {
			appendTextSegment(round.Text, renderMarkdown(round.Text))
			appendToolSegment(round.Calls)
		}
		appendTextSegment(turn.Assistant, view.AssistantHTML)
	}
	return view
}

var (
	pageGzipOnce  sync.Once
	pageGzipBytes []byte
)

func embeddedPageGzip() []byte {
	pageGzipOnce.Do(func() {
		var buf bytes.Buffer
		gw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		if err != nil {
			return
		}
		if _, err := io.WriteString(gw, page); err != nil {
			return
		}
		if err := gw.Close(); err != nil {
			return
		}
		pageGzipBytes = buf.Bytes()
	})
	return pageGzipBytes
}

func shouldInvalidateSessionIndex(r *http.Request) bool {
	if r.Method == http.MethodGet || !strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	p := r.URL.Path
	switch {
	case p == "/api/sessions" || p == "/api/folders" || strings.HasPrefix(p, "/api/folders/") || p == "/api/settings":
		return true
	case strings.HasPrefix(p, "/api/sessions/"):
		// Skip interactive endpoints that never alter the sidebar session list.
		if strings.Contains(p, "/approvals/") ||
			strings.HasSuffix(p, "/steer") ||
			strings.HasSuffix(p, "/generation") ||
			strings.HasSuffix(p, "/compact") ||
			strings.HasSuffix(p, "/model") {
			return false
		}
		return true
	default:
		return false
	}
}

func (s *Server) Handler() http.Handler {
	s.startSessionIndex()
	mux := http.NewServeMux()
	servePage := func(w http.ResponseWriter, r *http.Request) {
		// The page is embedded in the binary. PagePath remains for tests that
		// inject a fixture document.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if s.voiceModeAvailable() {
			w.Header().Set("X-Hoshi-Voice-Available", "true")
		}
		if s.PagePath != "" {
			data, err := os.ReadFile(s.PagePath)
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "Web chat page is unavailable")
				return
			}
			_, _ = w.Write(data)
			return
		}
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			if gz := embeddedPageGzip(); len(gz) > 0 {
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("Vary", "Accept-Encoding")
				_, _ = w.Write(gz)
				return
			}
		}
		_, _ = io.WriteString(w, page)
	}
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		servePage(w, r)
	})
	serveFavicon := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(faviconSVG)
	}
	mux.HandleFunc("GET /favicon.svg", serveFavicon)
	mux.HandleFunc("GET /favicon.ico", serveFavicon)
	mux.HandleFunc("GET /c/{id}", servePage)
	mux.HandleFunc("GET /api/sessions", s.listSessions)
	mux.HandleFunc("PATCH /api/sessions/{id}", s.updateSession)
	mux.HandleFunc("DELETE /api/sessions/{id}", s.deleteSession)
	mux.HandleFunc("GET /api/sessions/{id}/export", s.exportSession)
	mux.HandleFunc("GET /api/sessions/{id}/attachments/{turn}/{index}", s.getSessionAttachment)
	mux.HandleFunc("GET /api/folders", s.listFolders)
	mux.HandleFunc("POST /api/folders", s.createFolder)
	mux.HandleFunc("DELETE /api/folders/{name}", s.deleteFolder)
	mux.HandleFunc("POST /api/sessions", s.newSession)
	mux.HandleFunc("POST /api/sessions/{id}/fork", s.forkSession)
	mux.HandleFunc("POST /api/sessions/{id}/branch", s.branchSession)
	mux.HandleFunc("POST /api/sessions/{id}/compact", s.compactSession)
	mux.HandleFunc("POST /api/sessions/{id}/steer", s.steerSessionHandler)
	mux.HandleFunc("GET /api/sessions/{id}", s.getSession)
	mux.HandleFunc("POST /api/sessions/{id}/messages", s.sendMessage)
	mux.HandleFunc("POST /api/sessions/{id}/approvals/{approvalId}", s.resolveApprovalHandler)
	mux.HandleFunc("DELETE /api/sessions/{id}/generation", s.stopGeneration)
	mux.HandleFunc("POST /api/sessions/{id}/model", s.changeModel)
	mux.HandleFunc("GET /api/workspace/info", s.workspaceInfoHandler)
	mux.HandleFunc("GET /api/workspace/dirs", s.workspaceDirsHandler)
	mux.HandleFunc("POST /api/workspace/pick", s.workspacePickHandler)
	mux.HandleFunc("GET /api/workspace/files", s.workspaceFilesHandler)
	mux.HandleFunc("GET /api/workspace/skills", s.workspaceSkillsHandler)
	mux.HandleFunc("GET /api/workspace/diff", s.workspaceDiffHandler)
	mux.HandleFunc("POST /api/workspace/revert", s.workspaceRevertHandler)
	mux.HandleFunc("GET /api/tools/status", s.toolsStatusHandler)
	mux.HandleFunc("PATCH /api/tools/config", s.toolsConfigHandler)
	mux.HandleFunc("GET /api/models", s.listModels)
	mux.HandleFunc("POST /api/models/favorite", s.toggleModelFavorite)
	mux.HandleFunc("POST /api/models/start", s.startLocalModel)
	mux.HandleFunc("GET /api/settings", s.settings)
	mux.HandleFunc("PATCH /api/settings", s.updateSettings)
	mux.HandleFunc("POST /api/web/restart", s.restartWebService)
	mux.HandleFunc("GET /api/voice/status", s.voiceStatus)
	mux.HandleFunc("PATCH /api/voice/config", s.voiceUpdateConfig)
	mux.HandleFunc("POST /api/voice/setup", s.voiceSetup)
	mux.HandleFunc("POST /api/voice/preview", s.voicePreview)
	mux.HandleFunc("GET /api/voice/greeting", s.voiceGreeting)
	mux.HandleFunc("GET /api/sessions/{id}/voice/ws", s.voiceWS)
	mux.HandleFunc("GET /api/sessions/{id}/voice/haru/ws", s.voiceHaruWS)
	mux.HandleFunc("POST /api/sessions/{id}/voice", s.voiceTurn)
	mux.HandleFunc("GET /api/voice/audio/{key}", s.voiceAudioFile)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !localRequest(r) {
			http.Error(w, "local requests only", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; connect-src 'self' ws: wss:; img-src 'self' data: blob:; media-src 'self' data: blob:")
		mux.ServeHTTP(w, r)
		if shouldInvalidateSessionIndex(r) {
			s.invalidateSessionIndex()
		}
	})
}

func localRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = strings.Trim(r.Host, "[]")
	}
	if !strings.EqualFold(host, "localhost") {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return false
		}
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "http" || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
		if fetchSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); fetchSite != "" && fetchSite != "same-origin" && fetchSite != "none" {
			return false
		}
	}
	return true
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request) {
	sessions, piSessions, status := s.sessionIndexSnapshot(r.URL.Query().Get("refresh"))
	w.Header().Set("X-Hoshi-Index-Status", status)
	w.Header().Set("Cache-Control", "no-store")
	organization := s.loadOrganization()
	sort.SliceStable(sessions, func(i, j int) bool {
		return organization.Pinned[sessions[i].ID] && !organization.Pinned[sessions[j].ID]
	})
	out := make([]sessionView, 0, len(sessions))
	for _, item := range sessions {
		ws := organization.Workspaces[item.ID]
		if ws == "" {
			ws = item.Cwd
		}
		out = append(out, sessionView{ID: item.ID, Name: item.Name, Model: item.Model, Workspace: ws, Updated: item.Updated, Pinned: organization.Pinned[item.ID], Folder: organization.Folders[item.ID], Empty: item.Empty, Harness: organization.Harness[item.ID]})
	}
	if s.piEnabled() {
		for _, item := range piSessions {
			out = append(out, sessionView{ID: item.ID, Name: item.Name, Model: item.Model, Workspace: item.Cwd, Updated: item.Updated, Source: "pi", Empty: item.Empty})
		}
	}
	writeJSON(w, out)
}

func (s *Server) lockConversationSilent(id string) (store.Session, func(), error) {
	session, err := s.loadSession(id)
	if err != nil {
		return store.Session{}, nil, errors.New("Conversation not found")
	}
	value, _ := s.locks.LoadOrStore(session.ID, &sync.Mutex{})
	lock := value.(*sync.Mutex)
	if !lock.TryLock() {
		return store.Session{}, nil, store.ErrSessionBusy
	}
	release, err := s.History.TrySessionTurn(session)
	if err != nil {
		lock.Unlock()
		if errors.Is(err, store.ErrSessionBusy) {
			return store.Session{}, nil, err
		}
		return store.Session{}, nil, errors.New("Could not lock conversation")
	}
	unlock := func() { release(); lock.Unlock() }
	resolved := session.ID
	if session.Pi != nil {
		session, err = store.OpenPiPath(session.Pi.Path())
	} else {
		session, err = s.History.Load(resolved)
	}
	if err != nil || session.ID != resolved || session.ExternalPi {
		unlock()
		return store.Session{}, nil, errors.New("Conversation not found")
	}
	return session, unlock, nil
}

// lockConversation resolves aliases before locking, then reads the exact
// conversation again in case another writer finished during lookup.
func (s *Server) lockConversation(w http.ResponseWriter, id string) (store.Session, func()) {
	session, err := s.loadSession(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "Conversation not found")
		return store.Session{}, nil
	}
	value, _ := s.locks.LoadOrStore(session.ID, &sync.Mutex{})
	lock := value.(*sync.Mutex)
	if !lock.TryLock() {
		writeError(w, http.StatusConflict, store.ErrSessionBusy.Error())
		return store.Session{}, nil
	}
	release, err := s.History.TrySessionTurn(session)
	if err != nil {
		lock.Unlock()
		if errors.Is(err, store.ErrSessionBusy) {
			writeError(w, http.StatusConflict, err.Error())
		} else {
			writeError(w, http.StatusInternalServerError, "Could not lock conversation")
		}
		return store.Session{}, nil
	}
	unlock := func() { release(); lock.Unlock() }
	resolved := session.ID
	if session.Pi != nil {
		session, err = store.OpenPiPath(session.Pi.Path())
	} else {
		session, err = s.History.Load(resolved)
	}
	if err != nil || session.ID != resolved || session.ExternalPi {
		unlock()
		writeError(w, http.StatusNotFound, "Conversation not found")
		return store.Session{}, nil
	}
	return session, unlock
}

func (s *Server) updateSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if strings.HasPrefix(id, "pi-") {
		writeError(w, http.StatusForbidden, "Pi Agent sessions are read-only")
		return
	}
	var req struct {
		Name        *string `json:"name"`
		Pinned      *bool   `json:"pinned"`
		Folder      *string `json:"folder"`
		System      *string `json:"system"`
		SystemLabel *string `json:"system_label"`
		Workspace   *string `json:"workspace"`
		Harness     *string `json:"harness"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&req); err != nil {
		writeError(w, 400, "Invalid session update")
		return
	}
	session, unlock := s.lockConversation(w, id)
	if unlock == nil {
		return
	}
	defer unlock()
	stateChanged := false
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" || len([]rune(name)) > 200 || strings.IndexFunc(name, func(r rune) bool { return r < 32 }) >= 0 {
			writeError(w, 400, "Invalid session name")
			return
		}
		session.Name = name
		stateChanged = true
	}
	var nextWorkspace *string
	if req.Workspace != nil {
		raw := strings.TrimSpace(*req.Workspace)
		if raw == "" {
			empty := ""
			nextWorkspace = &empty
		} else {
			expanded := expandUserPath(raw)
			st, statErr := os.Stat(expanded)
			if statErr != nil || !st.IsDir() {
				writeError(w, 400, "Workspace directory does not exist")
				return
			}
			nextWorkspace = &expanded
			session.Cwd = expanded
			stateChanged = true
		}
	}
	var nextHarness *string
	if req.Harness != nil {
		mode := normalizeHarnessMode(*req.Harness)
		if mode == "" {
			writeError(w, 400, "Harness mode must be chat, readonly, or full")
			return
		}
		nextHarness = &mode
	}
	if stateChanged {
		if err := s.History.State(&session); err != nil {
			writeError(w, 500, "Could not update conversation")
			return
		}
	}
	if req.System != nil && len(*req.System) > 16384 {
		writeError(w, 400, "System prompt is too long")
		return
	}
	if err := s.updateOrganization(func(o *sessionOrganization) {
		if req.Pinned != nil {
			o.Pinned[id] = *req.Pinned
		}
		if req.Folder != nil {
			folder := strings.TrimSpace(*req.Folder)
			if folder == "" {
				delete(o.Folders, id)
			} else {
				o.Folders[id] = folder
			}
		}
		if nextWorkspace != nil {
			if *nextWorkspace == "" {
				delete(o.Workspaces, id)
			} else {
				o.Workspaces[id] = *nextWorkspace
			}
		}
		if nextHarness != nil {
			o.Harness[id] = *nextHarness
		}
		if req.System != nil {
			prompt := strings.TrimSpace(*req.System)
			if prompt == "" {
				delete(o.Prompts, id)
				delete(o.PromptLabels, id)
			} else {
				o.Prompts[id] = prompt
				if req.SystemLabel != nil {
					label := strings.TrimSpace(*req.SystemLabel)
					if label == "" {
						delete(o.PromptLabels, id)
					} else {
						o.PromptLabels[id] = label
					}
				}
			}
		} else if req.SystemLabel != nil {
			label := strings.TrimSpace(*req.SystemLabel)
			if label == "" {
				delete(o.PromptLabels, id)
			} else {
				o.PromptLabels[id] = label
			}
		}
	}); err != nil {
		writeError(w, 500, "Could not save conversation organization")
		return
	}
	organization := s.loadOrganization()
	ws := organization.Workspaces[id]
	if ws == "" {
		ws = session.Cwd
	}
	writeJSON(w, sessionView{
		ID:          session.ID,
		Name:        session.Name,
		Model:       session.Model,
		Workspace:   ws,
		Pinned:      organization.Pinned[id],
		Folder:      organization.Folders[id],
		System:      organization.Prompts[id],
		SystemLabel: organization.PromptLabels[id],
		Harness:     s.effectiveSessionHarness(organization, id),
	})
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if strings.HasPrefix(id, "pi-") {
		writeError(w, http.StatusForbidden, "Pi Agent sessions are read-only")
		return
	}
	session, unlock := s.lockConversation(w, id)
	if unlock == nil {
		return
	}
	defer unlock()
	s.clearSessionApprovals(id)
	s.clearSteering(id)
	err := s.deleteConversation(id, session)
	var cacheWarning *store.DeleteCacheError
	if err != nil && !errors.As(err, &cacheWarning) {
		if errors.Is(err, errAmbiguousSession) {
			writeError(w, http.StatusConflict, "Multiple conversations share this ID; deletion is unavailable")
		} else if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "Conversation not found")
		} else {
			writeError(w, http.StatusInternalServerError, "Could not delete conversation")
		}
		return
	}
	s.removeFromSessionIndex(id)
	// Deletion has succeeded even if optional organization cleanup fails.
	_ = s.updateOrganization(func(o *sessionOrganization) {
		delete(o.Pinned, id)
		delete(o.Folders, id)
		delete(o.Prompts, id)
		delete(o.PromptLabels, id)
		delete(o.Harness, id)
		delete(o.Workspaces, id)
	})
	if cacheWarning != nil {
		writeJSON(w, map[string]string{"warning": "cleanup_failed"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) exportSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if strings.HasPrefix(id, "pi-") && !s.piEnabled() {
		http.NotFound(w, r)
		return
	}
	var session store.Session
	var err error
	if strings.HasPrefix(id, "pi-") && s.LoadPiSession != nil {
		session, err = s.LoadPiSession(strings.TrimPrefix(id, "pi-"))
	} else {
		session, err = s.loadSession(id)
	}
	if err != nil {
		writeError(w, 404, "Conversation not found")
		return
	}
	dir, err := os.MkdirTemp("", "hoshi-session-export-")
	if err != nil {
		writeError(w, 500, "Could not export conversation")
		return
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "export.html")
	if err := s.History.ExportHTML(session, path); err != nil {
		writeError(w, 500, "Could not export conversation")
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		writeError(w, 500, "Could not read export")
		return
	}
	name := strings.NewReplacer("/", "-", "\\", "-", "\"", "").Replace(session.Name)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.html"`)
	_, _ = w.Write(data)
}

func (s *Server) listFolders(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.loadOrganization().Groups)
}

func (s *Server) createFolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil {
		writeError(w, 400, "Invalid folder")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len([]rune(name)) > 80 || strings.ContainsAny(name, "\\/\r\n") {
		writeError(w, 400, "Invalid folder name")
		return
	}
	if err := s.updateOrganization(func(o *sessionOrganization) {
		for _, existing := range o.Groups {
			if existing == name {
				return
			}
		}
		o.Groups = append(o.Groups, name)
	}); err != nil {
		writeError(w, 500, "Could not save folder")
		return
	}
	writeJSON(w, map[string]string{"name": name})
}

func (s *Server) deleteFolder(w http.ResponseWriter, r *http.Request) {
	name, _ := url.PathUnescape(r.PathValue("name"))
	if err := s.updateOrganization(func(o *sessionOrganization) {
		next := o.Groups[:0]
		for _, group := range o.Groups {
			if group != name {
				next = append(next, group)
			}
		}
		o.Groups = next
		for id, folder := range o.Folders {
			if folder == name {
				delete(o.Folders, id)
			}
		}
	}); err != nil {
		writeError(w, 500, "Could not save folder")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) effectiveSessionHarness(org sessionOrganization, id string) string {
	if s.PrepareTools == nil {
		return "chat"
	}
	if mode := normalizeHarnessMode(org.Harness[id]); mode != "" {
		return mode
	}
	return "readonly"
}

func (s *Server) newSession(w http.ResponseWriter, r *http.Request) {
	model := s.Model
	var resolved *ResolvedModel
	var customSystem, customLabel, customWorkspace, customHarness string
	if r.Body != nil {
		var req struct {
			Model       string `json:"model"`
			Key         string `json:"key"`
			System      string `json:"system"`
			SystemLabel string `json:"system_label"`
			Workspace   string `json:"workspace"`
			Harness     string `json:"harness"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&req); err == nil {
			customSystem = strings.TrimSpace(req.System)
			customLabel = strings.TrimSpace(req.SystemLabel)
			if len(customSystem) > 16384 {
				customSystem = customSystem[:16384]
			}
			if ws := strings.TrimSpace(req.Workspace); ws != "" {
				expanded := expandUserPath(ws)
				if st, err := os.Stat(expanded); err == nil && st.IsDir() {
					customWorkspace = expanded
				}
			}
			customHarness = normalizeHarnessMode(req.Harness)
			if req.Model != "" || req.Key != "" {
				if s.ResolveModel != nil {
					ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
					res, resolveErr := s.ResolveModel(ctx, strings.TrimSpace(req.Model), strings.TrimSpace(req.Key))
					cancel()
					if resolveErr == nil && res.Model != "" {
						model = res.Model
						resolved = &res
					}
				} else if req.Model != "" && req.Model != s.Model && s.ListLocalModels != nil {
					ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
					models, listErr := s.ListLocalModels(ctx)
					cancel()
					if listErr == nil && contains(models, req.Model) {
						model = req.Model
						s.localModels.Store(req.Model, struct{}{})
					}
				}
			}
		}
	}
	session := s.History.NewGeneral("New chat", model)
	if customWorkspace != "" {
		session.Cwd = customWorkspace
	}
	if err := s.History.State(&session); err != nil {
		writeError(w, 500, "Could not create conversation")
		return
	}
	if session.Pi != nil {
		if err := session.Pi.SaveEmpty(); err != nil {
			writeError(w, 500, "Could not create conversation")
			return
		}
	}
	if resolved != nil {
		s.sessionModels.Store(session.ID, *resolved)
	}
	if customSystem != "" || customWorkspace != "" || customHarness != "" {
		_ = s.updateOrganization(func(o *sessionOrganization) {
			if customSystem != "" {
				o.Prompts[session.ID] = customSystem
				if customLabel != "" {
					o.PromptLabels[session.ID] = customLabel
				}
			}
			if customWorkspace != "" {
				o.Workspaces[session.ID] = customWorkspace
			}
			if customHarness != "" {
				o.Harness[session.ID] = customHarness
			}
		})
	}
	org := s.loadOrganization()
	writeJSON(w, sessionView{
		ID:          session.ID,
		Name:        session.Name,
		Model:       session.Model,
		Workspace:   session.Cwd,
		Updated:     session.Updated,
		System:      customSystem,
		SystemLabel: customLabel,
		Harness:     s.effectiveSessionHarness(org, session.ID),
	})
}
func (s *Server) forkSession(w http.ResponseWriter, r *http.Request) {
	id, external := strings.CutPrefix(r.PathValue("id"), "pi-")
	if !external || !s.piEnabled() || s.LoadPiSession == nil || !s.History.Enabled || s.History.PiDir == "" {
		writeError(w, http.StatusNotFound, "Pi session not found")
		return
	}
	source, err := s.LoadPiSession(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "Pi session not found")
		return
	}
	fork, err := s.History.Fork(source, source.Name+" (fork from Pi)", source.Model)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not fork Pi session")
		return
	}
	writeJSON(w, sessionView{ID: fork.ID, Name: fork.Name, Model: fork.Model, Workspace: fork.Cwd})
}

func (s *Server) compactSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if strings.HasPrefix(id, "pi-") {
		writeError(w, http.StatusForbidden, "Pi sessions are read-only")
		return
	}
	session, unlock := s.lockConversation(w, id)
	if unlock == nil {
		return
	}
	defer unlock()
	if session.Pi != nil && !store.IsHoshiPiSession(session.Pi) {
		writeError(w, http.StatusForbidden, "Pi sessions are read-only")
		return
	}
	if session.Model == "" {
		session.Model = s.Model
	}
	_, request, piConversation := s.conversationRequest(session, "", nil)
	if piConversation == nil {
		writeJSON(w, map[string]any{"compacted": false, "reason": "unsupported"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	compacted, err := piConversation.Compact(ctx, request)
	if err != nil {
		writeError(w, http.StatusBadGateway, "Context compaction failed: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{"compacted": compacted})
}

func (s *Server) branchSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.History.Enabled {
		writeError(w, http.StatusServiceUnavailable, "Conversation history is unavailable")
		return
	}
	var req struct {
		Turn int `json:"turn"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil || req.Turn < 0 {
		writeError(w, http.StatusBadRequest, "Invalid turn index")
		return
	}
	var source store.Session
	var err error
	if strings.HasPrefix(id, "pi-") && s.piEnabled() && s.LoadPiSession != nil {
		source, err = s.LoadPiSession(strings.TrimPrefix(id, "pi-"))
		if err != nil {
			writeError(w, http.StatusNotFound, "Conversation not found")
			return
		}
	} else {
		var unlock func()
		source, unlock = s.lockConversation(w, id)
		if unlock == nil {
			return
		}
		defer unlock()
	}
	if req.Turn >= len(source.Turns) {
		writeError(w, http.StatusBadRequest, "Turn index out of range")
		return
	}
	name := strings.TrimSpace(source.Name)
	if name == "" || name == "New chat" {
		name = "Branch"
	} else {
		name = firstRunes(name+" (分支)", 48)
	}
	model := source.Model
	if model == "" {
		model = s.Model
	}
	var branched store.Session
	if source.Pi != nil && s.History.PiDir != "" {
		branched, err = s.History.Fork(source, name, model)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Could not branch conversation")
			return
		}
		if branched.Pi != nil && req.Turn+1 < len(source.Turns) {
			userIndex := 0
			for _, entry := range branched.Pi.ActiveBranch() {
				if entry.Type != "message" {
					continue
				}
				var msg pimsg.Message
				if json.Unmarshal(entry.Message, &msg) != nil || msg.Role != pimsg.RoleUser {
					continue
				}
				if userIndex == req.Turn+1 {
					if entry.ParentID != nil && *entry.ParentID != "" {
						_ = branched.Pi.Branch(*entry.ParentID)
					}
					break
				}
				userIndex++
			}
		}
	} else {
		branched = s.History.NewGeneral(name, model)
		branched.Cwd = source.Cwd
		if err := s.History.State(&branched); err != nil {
			writeError(w, http.StatusInternalServerError, "Could not create branched conversation")
			return
		}
		for i := 0; i <= req.Turn; i++ {
			if err := s.History.SaveTurn(&branched, source.Turns[i], nil); err != nil {
				writeError(w, http.StatusInternalServerError, "Could not copy conversation turns")
				return
			}
		}
	}
	// Preserve workspace, harness, persona, and folder metadata on the new branch.
	srcOrg := s.loadOrganization()
	ws := strings.TrimSpace(srcOrg.Workspaces[id])
	if ws == "" {
		ws = strings.TrimSpace(source.Cwd)
	}
	harness := s.effectiveSessionHarness(srcOrg, id)
	_ = s.updateOrganization(func(org *sessionOrganization) {
		if ws != "" {
			org.Workspaces[branched.ID] = ws
		}
		if harness != "" && s.PrepareTools != nil {
			org.Harness[branched.ID] = harness
		}
		if p := srcOrg.Prompts[id]; p != "" {
			org.Prompts[branched.ID] = p
		}
		if pl := srcOrg.PromptLabels[id]; pl != "" {
			org.PromptLabels[branched.ID] = pl
		}
		if f := srcOrg.Folders[id]; f != "" {
			org.Folders[branched.ID] = f
		}
	})
	writeJSON(w, sessionView{
		ID:        branched.ID,
		Name:      branched.Name,
		Model:     branched.Model,
		Workspace: ws,
		Harness:   harness,
	})
}

func (s *Server) piEnabled() bool {
	if s.PiSessionsSetting != nil {
		enabled, err := s.PiSessionsSetting()
		return err == nil && enabled
	}
	s.settingsMu.RLock()
	defer s.settingsMu.RUnlock()
	return s.PiSessionsEnabled
}

func (s *Server) getSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	if strings.HasPrefix(id, "pi-") && !s.piEnabled() {
		http.NotFound(w, r)
		return
	}
	if strings.HasPrefix(id, "pi-") && s.LoadPiSession != nil {
		session, err := s.LoadPiSession(strings.TrimPrefix(id, "pi-"))
		if err != nil {
			writeError(w, http.StatusNotFound, "Pi session not found")
			return
		}
		view := sessionView{ID: session.ID, Name: session.Name, Model: session.Model, Workspace: session.Cwd, Source: "pi"}
		for idx, turn := range session.Turns {
			view.Turns = append(view.Turns, makeTurnView(id, idx, turn))
		}
		writeJSON(w, view)
		return
	}
	session, err := s.loadSession(id)
	if err != nil {
		writeError(w, 404, "Conversation not found")
		return
	}
	organization := s.loadOrganization()
	ws := organization.Workspaces[session.ID]
	if ws == "" {
		ws = session.Cwd
	}
	view := sessionView{
		ID:          session.ID,
		Name:        session.Name,
		Model:       session.Model,
		Workspace:   ws,
		Updated:     session.Updated,
		Pinned:      organization.Pinned[session.ID],
		Folder:      organization.Folders[session.ID],
		System:      organization.Prompts[session.ID],
		SystemLabel: organization.PromptLabels[session.ID],
		Harness:     s.effectiveSessionHarness(organization, session.ID),
	}
	for idx, turn := range session.Turns {
		if turn.Status == "complete" || turn.Status == "interrupted" {
			view.Turns = append(view.Turns, makeTurnView(session.ID, idx, turn))
		}
	}
	writeJSON(w, view)
}

func (s *Server) getSessionAttachment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	turnIdx, err1 := strconv.Atoi(r.PathValue("turn"))
	attIdx, err2 := strconv.Atoi(r.PathValue("index"))
	if err1 != nil || err2 != nil || turnIdx < 0 || attIdx < 0 {
		http.NotFound(w, r)
		return
	}
	if strings.HasPrefix(id, "pi-") && !s.piEnabled() {
		http.NotFound(w, r)
		return
	}
	var session store.Session
	var err error
	if strings.HasPrefix(id, "pi-") && s.LoadPiSession != nil {
		session, err = s.LoadPiSession(strings.TrimPrefix(id, "pi-"))
	} else {
		session, err = s.loadSession(id)
	}
	if err != nil || turnIdx >= len(session.Turns) || attIdx >= len(session.Turns[turnIdx].Attachments) {
		http.NotFound(w, r)
		return
	}
	att := session.Turns[turnIdx].Attachments[attIdx]
	var raw []byte
	if att.Data != "" {
		raw, err = base64.StdEncoding.DecodeString(att.Data)
		if err != nil {
			http.NotFound(w, r)
			return
		}
	} else if att.File != "" && s.History.PiDir == "" && s.History.Root != "" {
		if !strings.HasPrefix(att.File, "attachments/") || strings.Contains(att.File, "..") {
			http.NotFound(w, r)
			return
		}
		root, openErr := os.OpenRoot(filepath.Join(s.History.Root, session.ID))
		if openErr != nil {
			http.NotFound(w, r)
			return
		}
		defer root.Close()
		raw, err = root.ReadFile(att.File)
		if err != nil {
			http.NotFound(w, r)
			return
		}
	} else {
		http.NotFound(w, r)
		return
	}
	mediaType := http.DetectContentType(raw)
	switch mediaType {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		switch strings.ToLower(att.Format) {
		case "png":
			mediaType = "image/png"
		case "jpg", "jpeg":
			mediaType = "image/jpeg"
		case "webp":
			mediaType = "image/webp"
		case "gif":
			mediaType = "image/gif"
		default:
			http.NotFound(w, r)
			return
		}
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(raw)
}
func (s *Server) sendMessage(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.PathValue("id"), "pi-") {
		writeError(w, http.StatusForbidden, "Pi sessions are read-only")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		writeError(w, 400, "Upload is too large or malformed")
		return
	}
	defer r.MultipartForm.RemoveAll()
	original := r.FormValue("message")
	if !utf8.ValidString(original) || len(original) > maxUpload {
		writeError(w, 400, "Message is invalid or too large")
		return
	}
	files := r.MultipartForm.File["files"]
	if len(files) > 10 {
		writeError(w, 400, "Attach at most 10 files")
		return
	}
	var imgs []chat.Image
	var content strings.Builder
	var names []string
	for _, header := range files {
		name := filepath.Base(strings.ReplaceAll(header.Filename, string(rune(92)), "/"))
		if name == "." || name == "" {
			writeError(w, 400, "Invalid file name")
			return
		}
		file, err := header.Open()
		if err != nil {
			writeError(w, 400, "Could not read uploaded file")
			return
		}
		data, readErr := io.ReadAll(io.LimitReader(file, maxUpload+1))
		_ = file.Close()
		if readErr != nil || len(data) > maxUpload {
			writeError(w, 400, "Each file must be 16 MiB or smaller")
			return
		}
		if isImage(name) {
			mediaType := http.DetectContentType(data)
			if mediaType != "image/png" && mediaType != "image/jpeg" {
				writeError(w, 400, "Files must be UTF-8 text or PNG/JPEG images")
				return
			}
			img, err := decodeImage(name, data, s.MaxEdge, s.MaxBytes)
			if err != nil {
				writeError(w, 400, "Could not decode uploaded image")
				return
			}
			imgs = append(imgs, img)
			names = append(names, name)
			continue
		}
		if !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
			writeError(w, 400, "Files must be UTF-8 text or PNG/JPEG images")
			return
		}
		fmt.Fprintf(&content, "%c<file path=%q>%c%s%c</file>%c", 10, name, 10, string(data), 10, 10)
		names = append(names, name)
	}
	text := original + content.String()
	fromTurnRaw := strings.TrimSpace(r.FormValue("from_turn"))
	keepTurnImages := r.FormValue("keep_turn_images") == "1"
	if strings.TrimSpace(text) == "" && len(imgs) == 0 && !(fromTurnRaw != "" && keepTurnImages) {
		writeError(w, 400, "Enter a message or attach a file")
		return
	}
	id := r.PathValue("id")
	session, unlock := s.lockConversation(w, id)
	if unlock == nil {
		return
	}
	defer unlock()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	s.active.Store(id, cancel)
	defer func() {
		s.active.Delete(id)
		s.clearSteering(id)
	}()
	if session.Pi != nil && !store.IsHoshiPiSession(session.Pi) {
		writeError(w, 403, "Pi sessions are read-only")
		return
	}
	if fromTurnRaw != "" {
		fromTurn, convErr := strconv.Atoi(fromTurnRaw)
		if convErr != nil || fromTurn < 0 {
			writeError(w, 400, "Invalid from_turn")
			return
		}
		if keepTurnImages && len(imgs) == 0 && fromTurn < len(session.Turns) {
			for _, att := range session.Turns[fromTurn].Attachments {
				if att.Data != "" {
					if raw, decErr := base64.StdEncoding.DecodeString(att.Data); decErr == nil && len(raw) > 0 {
						imgs = append(imgs, chat.Image{Name: att.Name, Format: att.Format, Data: raw, Width: att.Width, Height: att.Height})
					}
				} else if att.File != "" && s.History.PiDir == "" && s.History.Root != "" {
					if strings.HasPrefix(att.File, "attachments/") && !strings.Contains(att.File, "..") {
						if root, openErr := os.OpenRoot(filepath.Join(s.History.Root, session.ID)); openErr == nil {
							if raw, readErr := root.ReadFile(att.File); readErr == nil && len(raw) > 0 {
								imgs = append(imgs, chat.Image{Name: att.Name, Format: att.Format, Data: raw, Width: att.Width, Height: att.Height})
							}
							_ = root.Close()
						}
					}
				}
			}
		}
		if strings.TrimSpace(text) == "" && len(imgs) == 0 {
			writeError(w, 400, "Enter a message or attach a file")
			return
		}
		if session.Pi != nil {
			userIndex := 0
			for _, entry := range session.Pi.ActiveBranch() {
				if entry.Type != "message" {
					continue
				}
				var msg pimsg.Message
				if json.Unmarshal(entry.Message, &msg) != nil || msg.Role != pimsg.RoleUser {
					continue
				}
				if userIndex == fromTurn {
					if entry.ParentID == nil || *entry.ParentID == "" {
						session.Pi.ResetLeaf()
					} else if err := session.Pi.Branch(*entry.ParentID); err != nil {
						writeError(w, 500, "Could not branch conversation")
						return
					}
					break
				}
				userIndex++
			}
		} else if err := s.History.TruncateTurns(&session, fromTurn); err != nil {
			writeError(w, 500, "Could not truncate conversation")
			return
		}
	}
	if session.Model == "" {
		session.Model = s.Model
	}
	if s.EnsureLocalModel != nil {
		var key string
		if bound, ok := s.sessionModels.Load(session.ID); ok {
			res := bound.(ResolvedModel)
			key = res.Key
			if res.Local && !res.Running && res.CanAutoStart {
				_, _, _ = s.EnsureLocalModel(ctx, res.Model, res.Key)
			}
		} else if s.ResolveModel != nil {
			if res, err := s.ResolveModel(ctx, session.Model, key); err == nil {
				s.sessionModels.Store(session.ID, res)
				if res.Local && !res.Running && res.CanAutoStart {
					_, _, _ = s.EnsureLocalModel(ctx, res.Model, res.Key)
				}
			}
		}
	}
	org := s.loadOrganization()
	workDir := strings.TrimSpace(org.Workspaces[session.ID])
	if workDir == "" {
		workDir = strings.TrimSpace(session.Cwd)
	}
	if workDir == "" {
		workDir = defaultWebHomeDir()
	}
	if s.ExpandSkill != nil && strings.HasPrefix(strings.TrimSpace(text), "/skill:") {
		expanded, matched, expErr := s.ExpandSkill(workDir, text)
		if expErr != nil {
			writeError(w, http.StatusBadRequest, expErr.Error())
			return
		}
		if matched && strings.TrimSpace(expanded) != "" {
			text = expanded
		}
	}
	backend, request, piConversation := s.conversationRequest(session, text, imgs)
	if piConversation != nil {
		if _, err := piConversation.CompactIfNeeded(ctx, request); err != nil {
			writeError(w, http.StatusBadGateway, "Could not prepare session context")
			return
		}
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, canFlush := w.(http.Flusher)
	if !canFlush {
		writeError(w, http.StatusInternalServerError, "Streaming is unavailable")
		return
	}
	_, _ = io.WriteString(w, ": generating\n\n")
	flusher.Flush()
	var streamMu sync.Mutex
	var streamText strings.Builder
	var fullAssistantText strings.Builder
	var thinkingText strings.Builder
	var thinkingStarted time.Time
	var lastThinkingRender time.Time
	var lastDeltaRender time.Time
	thinkingDirty := false
	deltaDirty := false
	var liveRounds []store.ToolRound
	var liveParts []store.TurnPart
	segmentIdx := 0
	inToolRound := false
	streamErr := false
	const streamMarkdownInterval = 40 * time.Millisecond

	emitSSE := func(event string, payload any) error {
		streamMu.Lock()
		defer streamMu.Unlock()
		if streamErr {
			return errors.New("stream closed")
		}
		data, _ := json.Marshal(payload)
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
			streamErr = true
			return err
		}
		flusher.Flush()
		return nil
	}

	harnessMode := s.effectiveSessionHarness(org, session.ID)
	if reqMode := normalizeHarnessMode(r.FormValue("harness")); reqMode != "" && s.PrepareTools != nil {
		harnessMode = reqMode
	}
	request.Steering = func() []chat.Prompt {
		prompts := s.takeSteering(session.ID)
		for _, p := range prompts {
			_ = emitSSE("steering", map[string]any{"text": p.Text})
		}
		return prompts
	}
	s.settingsMu.RLock()
	flashActive := s.FlashMode
	s.settingsMu.RUnlock()
	if s.PrepareTools != nil && !flashActive && (harnessMode == "readonly" || harnessMode == "full") {
		prepared := s.PrepareTools(ctx, harnessMode, workDir, request.System, backend, request.Model, request.Provider, request.API, func(approveCtx context.Context, req ToolApprovalRequest) error {
			return s.waitApproval(approveCtx, session.ID, req, func(ar ToolApprovalRequest) error {
				return emitSSE("approval", ar)
			})
		})
		if len(prepared.Tools) > 0 {
			request.Tools = prepared.Tools
			request.System = prepared.System
			request.SerialTools = prepared.SerialTools
			request.ToolRichHandlerWithUpdates = prepared.Handler
			request.MaxToolRounds = prepared.MaxRounds
		}
	}

	resetStream := func() error {
		streamMu.Lock()
		defer streamMu.Unlock()
		streamText.Reset()
		fullAssistantText.Reset()
		thinkingText.Reset()
		thinkingStarted = time.Time{}
		lastThinkingRender = time.Time{}
		lastDeltaRender = time.Time{}
		thinkingDirty = false
		deltaDirty = false
		liveRounds = nil
		liveParts = nil
		segmentIdx = 0
		inToolRound = false
		if _, err := io.WriteString(w, "event: retry\ndata: {}\n\n"); err != nil {
			streamErr = true
			return err
		}
		flusher.Flush()
		return nil
	}
	persistRetry := request.OnRetry
	request.OnRetry = func(attempt, limit int, delay time.Duration) error {
		if persistRetry != nil {
			if err := persistRetry(attempt, limit, delay); err != nil {
				return err
			}
		}
		return resetStream()
	}
	request.OnContextRetry = resetStream
	request.OnThinking = func(chunk string) {
		if chunk == "" {
			return
		}
		streamMu.Lock()
		defer streamMu.Unlock()
		if streamErr {
			return
		}
		if thinkingStarted.IsZero() {
			thinkingStarted = time.Now()
		}
		thinkingText.WriteString(chunk)
		now := time.Now()
		payload := map[string]any{
			"text":       chunk,
			"elapsed_ms": now.Sub(thinkingStarted).Milliseconds(),
		}
		if lastThinkingRender.IsZero() || now.Sub(lastThinkingRender) >= streamMarkdownInterval {
			payload["html"] = renderMarkdown(thinkingText.String())
			lastThinkingRender = now
			thinkingDirty = false
		} else {
			thinkingDirty = true
		}
		data, _ := json.Marshal(payload)
		if _, err := fmt.Fprintf(w, "event: thinking\ndata: %s\n\n", data); err != nil {
			streamErr = true
			return
		}
		flusher.Flush()
	}
	if len(request.Tools) > 0 {
		request.OnToolCall = func(call chat.ToolCall) {
			streamMu.Lock()
			if !inToolRound {
				if deltaDirty && !streamErr {
					flushData, _ := json.Marshal(map[string]any{"text": "", "html": renderMarkdown(streamText.String()), "segment": segmentIdx})
					if _, err := fmt.Fprintf(w, "event: delta\ndata: %s\n\n", flushData); err != nil {
						streamErr = true
					} else {
						flusher.Flush()
					}
					deltaDirty = false
				}
				prevText := strings.TrimSpace(streamText.String())
				roundText := ""
				if prevText != "" {
					roundText = streamText.String()
				}
				streamText.Reset()
				lastDeltaRender = time.Time{}
				liveRounds = append(liveRounds, store.ToolRound{Text: roundText})
				liveParts = append(liveParts, store.TurnPart{Kind: store.TurnPartTools, Round: len(liveRounds) - 1})
				inToolRound = true
			}
			roundIdx := len(liveRounds) - 1
			liveRounds[roundIdx].Calls = append(liveRounds[roundIdx].Calls, store.ToolCallTrace{
				ID:        call.ID,
				Name:      call.Name,
				Arguments: call.Arguments,
				Pending:   true,
			})
			callIdx := len(liveRounds[roundIdx].Calls) - 1
			streamMu.Unlock()
			_ = emitSSE("tool_call", map[string]any{
				"round":     roundIdx,
				"index":     callIdx,
				"id":        call.ID,
				"name":      call.Name,
				"arguments": call.Arguments,
			})
		}
		request.OnToolUpdate = func(call chat.ToolCall, out chat.ToolOutput) {
			streamMu.Lock()
			roundIdx := len(liveRounds) - 1
			callIdx := -1
			if roundIdx >= 0 {
				for i := len(liveRounds[roundIdx].Calls) - 1; i >= 0; i-- {
					if liveRounds[roundIdx].Calls[i].ID == call.ID {
						liveRounds[roundIdx].Calls[i].Result = out.Text
						liveRounds[roundIdx].Calls[i].Preview = out.Preview
						callIdx = i
						break
					}
				}
			}
			streamMu.Unlock()
			if roundIdx >= 0 && callIdx >= 0 {
				_ = emitSSE("tool_update", map[string]any{
					"round":   roundIdx,
					"index":   callIdx,
					"id":      call.ID,
					"name":    call.Name,
					"result":  out.Text,
					"preview": out.Preview,
				})
			}
		}
		request.OnToolResult = func(call chat.ToolCall, elapsed time.Duration, out chat.ToolOutput, err error) {
			resText := out.Text
			if err != nil && strings.TrimSpace(resText) == "" {
				resText = err.Error()
			}
			failed := err != nil
			streamMu.Lock()
			roundIdx := len(liveRounds) - 1
			callIdx := -1
			if roundIdx >= 0 {
				for i := len(liveRounds[roundIdx].Calls) - 1; i >= 0; i-- {
					if liveRounds[roundIdx].Calls[i].ID == call.ID {
						liveRounds[roundIdx].Calls[i].Result = resText
						liveRounds[roundIdx].Calls[i].Preview = out.Preview
						liveRounds[roundIdx].Calls[i].Pending = false
						liveRounds[roundIdx].Calls[i].Failed = failed
						callIdx = i
						break
					}
				}
			}
			streamMu.Unlock()
			if roundIdx >= 0 && callIdx >= 0 {
				_ = emitSSE("tool_result", map[string]any{
					"round":      roundIdx,
					"index":      callIdx,
					"id":         call.ID,
					"name":       call.Name,
					"arguments":  call.Arguments,
					"result":     resText,
					"preview":    out.Preview,
					"failed":     failed,
					"elapsed_ms": elapsed.Milliseconds(),
				})
			}
		}
	}
	started := time.Now()
	result := backend.Send(ctx, request, func(chunk string) {
		streamMu.Lock()
		defer streamMu.Unlock()
		if streamErr {
			return
		}
		if inToolRound {
			inToolRound = false
			segmentIdx++
			streamText.Reset()
			lastDeltaRender = time.Time{}
			deltaDirty = false
		}
		if thinkingDirty && !streamErr {
			flushThink, _ := json.Marshal(map[string]any{
				"text":       "",
				"html":       renderMarkdown(thinkingText.String()),
				"elapsed_ms": time.Since(thinkingStarted).Milliseconds(),
			})
			if _, err := fmt.Fprintf(w, "event: thinking\ndata: %s\n\n", flushThink); err != nil {
				streamErr = true
				return
			}
			thinkingDirty = false
		}
		streamText.WriteString(chunk)
		fullAssistantText.WriteString(chunk)
		now := time.Now()
		payload := map[string]any{"text": chunk, "segment": segmentIdx}
		if lastDeltaRender.IsZero() || now.Sub(lastDeltaRender) >= streamMarkdownInterval {
			payload["html"] = renderMarkdown(streamText.String())
			lastDeltaRender = now
			deltaDirty = false
		} else {
			deltaDirty = true
		}
		data, _ := json.Marshal(payload)
		if _, err := fmt.Fprintf(w, "event: delta\ndata: %s\n\n", data); err != nil {
			streamErr = true
			return
		}
		flusher.Flush()
	})
	streamMu.Lock()
	if deltaDirty && !streamErr && streamText.Len() > 0 {
		flushData, _ := json.Marshal(map[string]any{"text": "", "html": renderMarkdown(streamText.String()), "segment": segmentIdx})
		if _, err := fmt.Fprintf(w, "event: delta\ndata: %s\n\n", flushData); err != nil {
			streamErr = true
		} else {
			flusher.Flush()
		}
		deltaDirty = false
	}
	if thinkingDirty && !streamErr && thinkingText.Len() > 0 {
		flushThink, _ := json.Marshal(map[string]any{
			"text":       "",
			"html":       renderMarkdown(thinkingText.String()),
			"elapsed_ms": time.Since(thinkingStarted).Milliseconds(),
		})
		if _, err := fmt.Fprintf(w, "event: thinking\ndata: %s\n\n", flushThink); err != nil {
			streamErr = true
		} else {
			flusher.Flush()
		}
		thinkingDirty = false
	}
	writeFailed := streamErr
	finalThinking := strings.TrimSpace(thinkingText.String())
	if tail := strings.TrimSpace(streamText.String()); tail != "" && len(liveRounds) > 0 {
		liveParts = append(liveParts, store.TurnPart{Kind: store.TurnPartText, Text: streamText.String()})
	}
	savedRounds := liveRounds
	savedParts := liveParts
	fallbackText := fullAssistantText.String()
	if len(savedRounds) > 0 {
		if inToolRound {
			fallbackText = ""
		} else {
			fallbackText = streamText.String()
		}
	}
	streamMu.Unlock()
	if r.Context().Err() != nil {
		return
	}
	if result.Text == "" {
		result.Text = fallbackText
	} else if len(savedRounds) > 0 && !inToolRound && strings.TrimSpace(streamText.String()) != "" && result.Text == fullAssistantText.String() {
		result.Text = streamText.String()
	}
	if result.Err != nil && ctx.Err() == nil {
		data, _ := json.Marshal(map[string]string{"error": result.Err.Error()})
		_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", data)
		flusher.Flush()
		return
	}
	if session.Name == "New chat" {
		title := strings.Join(strings.Fields(original), " ")
		if title == "" && len(names) > 0 {
			title = names[0]
		}
		if title != "" {
			session.Name = firstRunes(title, 48)
		}
	}
	status := "complete"
	if ctx.Err() != nil || result.StopReason == "interrupted" {
		status = "interrupted"
	}
	if status == "interrupted" {
		result.Usage = interruptedUsage(request, result)
	}
	turn := store.Turn{Model: session.Model, User: text, Assistant: result.Text, Thinking: finalThinking, Status: status, Usage: result.Usage, ToolRounds: savedRounds, Parts: savedParts, Elapsed: max(time.Nanosecond, time.Since(started))}
	if err := s.History.State(&session); err != nil {
		data, _ := json.Marshal(map[string]string{"error": "Could not update conversation"})
		_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", data)
		return
	}
	if session.Pi == nil {
		if err := s.History.SaveTurn(&session, turn, imgs); err != nil {
			data, _ := json.Marshal(map[string]string{"error": "Could not save conversation"})
			_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", data)
			return
		}
	}
	if writeFailed {
		return
	}
	if status == "interrupted" {
		_, _ = io.WriteString(w, "event: stopped\ndata: {}\n\n")
		return
	}
	_, _ = io.WriteString(w, "event: done\ndata: {}\n\n")
}

func interruptedUsage(request chat.Request, result chat.Result) *chat.Usage {
	var usage chat.Usage
	if result.Usage != nil {
		usage = *result.Usage
	}
	if usage.InputTokens <= 0 {
		usage.InputTokens = chat.EstimateInput(request)
	}
	if usage.OutputTokens <= 0 {
		usage.OutputTokens = chat.EstimateTextTokens(result.Text)
	}
	minimum := usage.InputTokens + usage.OutputTokens
	if usage.TotalTokens < minimum {
		usage.TotalTokens = minimum
	}
	return &usage
}

func (s *Server) conversationRequest(session store.Session, text string, images []chat.Image) (chat.Backend, chat.Request, *store.PiConversation) {
	backend := s.Backend
	provider, api := s.Provider, s.API
	modelName := session.Model
	contextWindow := 0
	if bound, ok := s.sessionModels.Load(session.ID); ok {
		res := bound.(ResolvedModel)
		if res.Backend != nil {
			backend = res.Backend
		}
		if res.Model != "" {
			modelName = res.Model
		}
		if res.Provider != "" {
			provider = res.Provider
		}
		if res.API != "" {
			api = res.API
		}
		contextWindow = res.ContextWindow
	} else if s.ResolveModel != nil && modelName != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		res, err := s.ResolveModel(ctx, modelName, "")
		cancel()
		if err == nil && res.Backend != nil {
			backend = res.Backend
			if res.Model != "" {
				modelName = res.Model
			}
			if res.Provider != "" {
				provider = res.Provider
			}
			if res.API != "" {
				api = res.API
			}
			contextWindow = res.ContextWindow
			s.sessionModels.Store(session.ID, res)
		}
	} else if _, installed := s.localModels.Load(session.Model); s.LocalModelBackend != nil && installed {
		backend, provider, api = s.LocalModelBackend, "openai", "openai-completions"
	}
	settings := store.MergePiRunSettings(s.PiRunSettings, store.LoadPiRunSettings(session.Cwd))
	s.settingsMu.RLock()
	thinking := s.Thinking
	flashMode := s.FlashMode && (session.Pi == nil || store.IsHoshiPiSession(session.Pi))
	s.settingsMu.RUnlock()
	systemPrompt := s.System
	if flashMode {
		thinking = chat.ThinkingOff
		flashPrompt := "Please answer concisely and directly. Avoid unnecessary explanations, filler text, or verbose elaboration. Be brief and to the point."
		if strings.TrimSpace(systemPrompt) != "" {
			systemPrompt = systemPrompt + "\n\n" + flashPrompt
		} else {
			systemPrompt = flashPrompt
		}
	}
	if customPrompt := strings.TrimSpace(s.loadOrganization().Prompts[session.ID]); customPrompt != "" {
		if strings.TrimSpace(systemPrompt) != "" {
			systemPrompt = systemPrompt + "\n\n" + customPrompt
		} else {
			systemPrompt = customPrompt
		}
	}
	request := chat.Request{BlockImages: settings.BlockImages(), Model: modelName, Text: text, System: systemPrompt, Images: images, Thinking: thinking, MaxOutput: s.MaxOutput, Provider: provider, API: api, Retry: chat.DefaultRetryPolicy()}
	var conversation *store.PiConversation
	if session.Pi != nil {
		if store.IsHoshiPiSession(session.Pi) {
			conversation = &store.PiConversation{Session: session.Pi, Backend: backend, Settings: settings, Isolated: flashMode}
			if contextWindow > 0 {
				conversation.Window = contextWindow
			} else if s.ModelContextWindow != nil {
				conversation.Window = s.ModelContextWindow(modelName)
			}
			conversation.Bind(&request)
			request.BeforeSettle = func(ctx context.Context) error {
				_, err := conversation.CompactIfNeeded(ctx, request)
				return err
			}
		} else {
			request.Context = session.Pi.Project().Messages
			request.ProjectContext = func() []pimsg.Message { return session.Pi.Project().Messages }
		}
	} else {
		for _, turn := range session.Turns {
			if flashMode {
				break
			}
			if (turn.Status == "complete" || turn.Status == "interrupted") && strings.TrimSpace(turn.User) != "" {
				assistant := turn.Assistant
				if turn.Status == "interrupted" && strings.TrimSpace(assistant) == "" {
					assistant = chat.InterruptedAssistantContext
				}
				if strings.TrimSpace(assistant) != "" {
					request.History = append(request.History, chat.Pair{User: turn.User, Assistant: assistant})
				}
			}
		}
	}
	return backend, request, conversation
}

func (s *Server) stopGeneration(w http.ResponseWriter, r *http.Request) {
	if cancel, ok := s.active.Load(r.PathValue("id")); ok {
		cancel.(context.CancelFunc)()
	}
	w.WriteHeader(http.StatusNoContent)
}

func contains(models []string, model string) bool {
	for _, candidate := range models {
		if candidate == model {
			return true
		}
	}
	return false
}

func (s *Server) listModels(w http.ResponseWriter, r *http.Request) {
	if s.ListCatalog != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		defer cancel()
		entries, err := s.ListCatalog(ctx)
		if err == nil {
			installed := make([]string, 0, len(entries))
			seen := make(map[string]bool, len(entries))
			currentKey := ""
			for _, e := range entries {
				if e.Current && currentKey == "" {
					currentKey = e.Key
				}
				if !seen[e.ID] {
					installed = append(installed, e.ID)
					seen[e.ID] = true
				}
			}
			writeJSON(w, map[string]any{
				"current":     s.Model,
				"current_key": currentKey,
				"installed":   installed,
				"models":      entries,
			})
			return
		}
	}
	models := []string{}
	if s.ListLocalModels != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		var err error
		models, err = s.ListLocalModels(ctx)
		if err != nil {
			models = []string{}
		} else {
			for _, model := range models {
				s.localModels.Store(model, struct{}{})
			}
		}
	}
	writeJSON(w, map[string]any{"current": s.Model, "installed": models})
}

func (s *Server) settings(w http.ResponseWriter, _ *http.Request) {
	s.settingsMu.RLock()
	thinking := s.Thinking
	flashMode := s.FlashMode
	s.settingsMu.RUnlock()
	writeJSON(w, map[string]any{
		"language":        s.Language,
		"model":           s.Model,
		"provider":        s.Provider,
		"thinking":        thinking,
		"flash_mode":      flashMode,
		"web_enabled":     s.WebEnabled,
		"web_address":     s.WebAddress,
		"web_autostart":   s.WebAutostart,
		"pi_sessions":     s.piEnabled(),
		"voice_available": s.voiceModeAvailable(),
		"home_dir":        defaultWebHomeDir(),
		"tools_available": s.PrepareTools != nil,
		"native_picker":   runtime.GOOS == "darwin",
	})
}

func (s *Server) updateSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PiSessions   *bool          `json:"pi_sessions"`
		WebEnabled   *bool          `json:"web_enabled"`
		WebAutostart *bool          `json:"web_autostart"`
		Thinking     *chat.Thinking `json:"thinking"`
		FlashMode    *bool          `json:"flash_mode"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil || req.PiSessions == nil && req.WebEnabled == nil && req.WebAutostart == nil && req.Thinking == nil && req.FlashMode == nil {
		writeError(w, 400, "Invalid settings update")
		return
	}
	result := map[string]any{}
	if req.PiSessions != nil {
		if s.UpdatePiSessions == nil {
			writeError(w, 503, "Pi session setting is read-only")
			return
		}
		if err := s.UpdatePiSessions(*req.PiSessions); err != nil {
			writeError(w, 500, "Could not save settings")
			return
		}
		s.settingsMu.Lock()
		s.PiSessionsEnabled = *req.PiSessions
		s.settingsMu.Unlock()
		result["pi_sessions"] = *req.PiSessions
	}
	if req.WebEnabled != nil {
		if s.UpdateWebService == nil {
			writeError(w, 503, "Web service setting is read-only")
			return
		}
		if err := s.UpdateWebService(*req.WebEnabled); err != nil {
			writeError(w, 500, "Could not save settings")
			return
		}
		s.WebEnabled = *req.WebEnabled
		result["web_enabled"] = *req.WebEnabled
	}
	if req.WebAutostart != nil {
		if s.UpdateWebAutostart == nil {
			writeError(w, http.StatusServiceUnavailable, "Web service autostart is unavailable")
			return
		}
		if err := s.UpdateWebAutostart(*req.WebAutostart); err != nil {
			writeError(w, 500, "Could not save WebChat autostart")
			return
		}
		s.WebAutostart = *req.WebAutostart
		result["web_autostart"] = *req.WebAutostart
	}
	if req.Thinking != nil {
		if !req.Thinking.Valid() {
			writeError(w, http.StatusBadRequest, "Thinking must be auto, on, or off")
			return
		}
		if s.UpdateThinking != nil {
			if err := s.UpdateThinking(*req.Thinking); err != nil {
				writeError(w, 500, "Could not save thinking setting")
				return
			}
		}
		s.settingsMu.Lock()
		s.Thinking = *req.Thinking
		s.settingsMu.Unlock()
		result["thinking"] = *req.Thinking
	}
	if req.FlashMode != nil {
		if s.UpdateFlashMode != nil {
			if err := s.UpdateFlashMode(*req.FlashMode); err != nil {
				writeError(w, 500, "Could not save flash mode")
				return
			}
		}
		s.settingsMu.Lock()
		s.FlashMode = *req.FlashMode
		s.settingsMu.Unlock()
		result["flash_mode"] = *req.FlashMode
	}
	writeJSON(w, result)
}

func (s *Server) restartWebService(w http.ResponseWriter, _ *http.Request) {
	if s.RestartWebService == nil {
		writeError(w, http.StatusServiceUnavailable, "Web service restart is unavailable")
		return
	}
	if err := s.RestartWebService(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]any{"restarting": true})
}

func (s *Server) changeModel(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.PathValue("id"), "pi-") {
		writeError(w, http.StatusForbidden, "Pi Agent sessions are read-only")
		return
	}
	var request struct {
		Model string `json:"model"`
		Key   string `json:"key"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request) != nil || (strings.TrimSpace(request.Model) == "" && strings.TrimSpace(request.Key) == "") {
		writeError(w, http.StatusBadRequest, "Invalid model selection")
		return
	}
	modelID := strings.TrimSpace(request.Model)
	modelKey := strings.TrimSpace(request.Key)
	var resolved *ResolvedModel
	if s.ResolveModel != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		res, err := s.ResolveModel(ctx, modelID, modelKey)
		cancel()
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		modelID = res.Model
		resolved = &res
	} else {
		isDefault := s.Model != "" && modelID == s.Model
		if !isDefault {
			if s.ListLocalModels == nil {
				writeError(w, http.StatusNotFound, "No installed local models are available")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			models, err := s.ListLocalModels(ctx)
			if err != nil || !contains(models, modelID) {
				writeError(w, http.StatusBadRequest, "Choose an installed local model")
				return
			}
		}
	}
	id := r.PathValue("id")
	session, unlock := s.lockConversation(w, id)
	if unlock == nil {
		return
	}
	defer unlock()
	session.Model = modelID
	if err := s.History.State(&session); err != nil {
		writeError(w, http.StatusInternalServerError, "Could not update conversation")
		return
	}
	if resolved != nil {
		s.sessionModels.Store(id, *resolved)
		writeJSON(w, map[string]any{
			"model":          resolved.Model,
			"key":            resolved.Key,
			"provider":       resolved.Provider,
			"context_window": resolved.ContextWindow,
			"local":          resolved.Local,
			"running":        resolved.Running,
			"can_auto_start": resolved.CanAutoStart,
		})
		return
	}
	if s.Model == "" || modelID != s.Model {
		s.localModels.Store(modelID, struct{}{})
	}
	writeJSON(w, map[string]string{"model": modelID})
}
func isImage(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".png" || ext == ".jpg" || ext == ".jpeg"
}
func decodeImage(name string, data []byte, edge, limit int) (chat.Image, error) {
	if edge <= 0 {
		edge = 1568
	}
	if limit <= 0 {
		limit = 1_500_000
	}
	file, err := os.CreateTemp("", "hoshi-upload-*")
	if err != nil {
		return chat.Image{}, err
	}
	path := file.Name()
	defer os.Remove(path)
	_, err = file.Write(data)
	closeErr := file.Close()
	if err != nil {
		return chat.Image{}, err
	}
	if closeErr != nil {
		return chat.Image{}, closeErr
	}
	imagePath := path + filepath.Ext(name)
	if err := os.Rename(path, imagePath); err != nil {
		return chat.Image{}, err
	}
	defer os.Remove(imagePath)
	img, err := images.Read(imagePath, edge, limit)
	if err != nil {
		return chat.Image{}, err
	}
	if base := filepath.Base(name); base != "" && base != "." && base != string(filepath.Separator) {
		img.Name = base
	}
	return img, nil
}
func firstRunes(value string, count int) string {
	runes := []rune(strings.Join(strings.Fields(value), " "))
	if len(runes) > count {
		return string(runes[:count])
	}
	return string(runes)
}
func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(value)
}
