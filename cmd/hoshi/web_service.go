package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/subprocess"
	"github.com/iamcheyan/hoshi/internal/webchat"
)

func startWebService(cfg store.Settings, history store.Store, backend chat.Backend, model, lang string, addr string, restart func() error, updateAutostart func(bool) error, autostart bool) (*http.Server, net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || !strings.EqualFold(host, "localhost") && (net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback()) {
		return nil, nil, errors.New("web chat must bind to localhost or a loopback IP address")
	}
	localModel := chat.NewOpenAIWithReadTimeout("http://localhost:11434/v1/chat/completions", cfg.Stream, cfg.ResponseTimeout)
	voice := webchat.NewLocalVoice()
	cwd, _ := os.Getwd()
	piRoots := piSessionRoots(cwd)
	prefs := store.Store{Root: cfg.StateDir, Enabled: history.Enabled}
	runtimePrefs, _ := prefs.RuntimePreferences()
	flashMode := runtimePrefs.WebFlashMode != nil && *runtimePrefs.WebFlashMode
	provider := piProviderForSettings(cfg)
	modelMgr := newWebModelManager(cfg, prefs, backend, model, localModel)
	toolRuntime := newWebToolRuntime(cfg)
	server := &http.Server{Addr: addr, Handler: (&webchat.Server{Provider: provider, API: piProviderAPI(provider), PiRunSettings: cfg.PiRun, ASR: voice, TTS: voice, History: history, Backend: backend, LocalModelBackend: localModel, ListLocalModels: localModel.ListModels, ListCatalog: modelMgr.ListCatalog, ResolveModel: modelMgr.ResolveModel, ToggleFavoriteModel: modelMgr.ToggleFavorite, EnsureLocalModel: modelMgr.EnsureLocalModel, PrepareTools: toolRuntime.PrepareTools, ListSkills: toolRuntime.ListSkills, ExpandSkill: toolRuntime.ExpandSkill, ToolsStatus: toolRuntime.ToolsStatus, UpdateToolsConfig: toolRuntime.UpdateToolsConfig, ListPiSessions: func() []store.Session {
		var sessions []store.Session
		for _, root := range piRoots {
			sessions = append(sessions, listPiWebSessions(root)...)
		}
		return sessions
	}, LoadPiSession: func(id string) (store.Session, error) {
		for _, root := range piRoots {
			if s, err := loadPiSession(root, id); err == nil {
				return s, nil
			}
		}
		return store.Session{}, os.ErrNotExist
	}, UpdatePiSessions: func(enabled bool) error {
		return prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error { p.WebPiSessions = &enabled; return nil })
	}, PiSessionsSetting: func() (bool, error) {
		p, err := prefs.RuntimePreferences()
		if err != nil {
			return false, err
		}
		if p.WebPiSessions != nil {
			return *p.WebPiSessions, nil
		}
		return cfg.WebPiSessions, nil
	}, UpdateThinking: func(mode chat.Thinking) error {
		return prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error { p.Thinking = string(mode); return nil })
	}, UpdateFlashMode: func(enabled bool) error {
		return prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error { p.WebFlashMode = &enabled; return nil })
	}, RestartWebService: restart, UpdateWebAutostart: updateAutostart, PiSessionsEnabled: cfg.WebPiSessions, WebAddress: addr, WebEnabled: cfg.WebEnabled, WebAutostart: autostart, Model: model, ModelContextWindow: func(id string) int { return configuredContextWindow(cfg, id) }, Language: lang, System: appendSystemInstruction(cfg.System, styleInstruction(cfg.Style)), Thinking: cfg.Thinking, FlashMode: flashMode, MaxOutput: cfg.MaxOutput, MaxEdge: cfg.MaxEdge, MaxBytes: cfg.MaxBytes}).Handler(), ReadHeaderTimeout: 5 * time.Second}
	server.RegisterOnShutdown(toolRuntime.Close)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	return server, listener, nil
}

func runWebServiceUntil(ctx context.Context, server *http.Server, listener net.Listener) error {
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func webServiceDetails(addr string) string { return fmt.Sprintf("http://%s/", addr) }

func webServiceStatePath(cfg store.Settings) string {
	return filepath.Join(cfg.StateDir, "web-service.json")
}

type webServiceState struct {
	PID     int    `json:"pid"`
	Address string `json:"address"`
}

func saveWebServiceState(cfg store.Settings, state webServiceState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.StateDir, 0700); err != nil {
		return err
	}
	return os.WriteFile(webServiceStatePath(cfg), append(data, '\n'), 0600)
}

func readWebServiceState(cfg store.Settings) (webServiceState, error) {
	data, err := os.ReadFile(webServiceStatePath(cfg))
	if err != nil {
		return webServiceState{}, err
	}
	var state webServiceState
	err = json.Unmarshal(data, &state)
	return state, err
}

func webServiceRunning(cfg store.Settings) bool {
	state, err := readWebServiceState(cfg)
	if err != nil || state.PID < 1 {
		return false
	}
	return isWebServiceProcess(state)
}

func webServiceExecutable() string {
	executable, err := os.Executable()
	if err != nil {
		return "hoshi"
	}
	return executable
}

func startDetachedWebService(cfg store.Settings, history store.Store, backend chat.Backend, model, lang string) error {
	if !cfg.History {
		return errors.New("web service requires conversation history")
	}
	if strings.TrimSpace(model) == "" {
		return errors.New("web service requires a configured model")
	}
	if webServiceRunning(cfg) {
		return nil
	}
	payload, err := json.Marshal(webServiceLaunch{Settings: cfg, History: history, Model: model, Language: lang})
	if err != nil {
		return err
	}
	cmd := exec.Command(webServiceExecutable(), webServiceCommand, cfg.WebAddr)
	subprocess.Isolate(cmd)
	detachWebServiceProcess(cmd)
	cmd.Stdin = bytes.NewReader(payload)
	ready, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	started := make(chan bool, 1)
	go func() {
		var marker [1]byte
		_, err := io.ReadFull(ready, marker[:])
		started <- err == nil && marker[0] == '1'
	}()
	select {
	case ok := <-started:
		if !ok {
			_ = cmd.Process.Kill()
			return errors.New("web service failed to start (check model, history, and listen address)")
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		return errors.New("web service startup timed out")
	}
	if err := saveWebServiceState(cfg, webServiceState{PID: cmd.Process.Pid, Address: cfg.WebAddr}); err != nil {
		_ = cmd.Process.Kill()
		return err
	}
	return nil
}

func stopDetachedWebService(cfg store.Settings) error {
	state, err := readWebServiceState(cfg)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !isWebServiceProcess(state) {
		return errors.New("cannot verify web service process identity; refusing to signal PID")
	}
	process, err := os.FindProcess(state.PID)
	if err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		err = process.Kill()
	} else {
		err = process.Signal(os.Interrupt)
	}
	if err != nil {
		return err
	}
	_ = os.Remove(webServiceStatePath(cfg))
	return nil
}
