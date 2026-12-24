package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/subprocess"
)

// This private entry point receives effective settings over an anonymous pipe.
// Settings and credentials never appear in process arguments or temporary files.
const webServiceCommand = "__hoshi_web_service"
const webServiceAutostartCommand = "__hoshi_web_service_autostart"

type webServiceLaunch struct {
	Settings store.Settings
	History  store.Store
	Model    string
	Language string
}

func runInternalWebService(args []string, out, stderr io.Writer) int {
	if len(args) != 1 {
		return 2
	}
	var launch webServiceLaunch
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 8<<20)).Decode(&launch); err != nil {
		fmt.Fprintln(stderr, "internal web service requires launch settings")
		return 2
	}
	cfg := launch.Settings
	if !cfg.History || !launch.History.Enabled || launch.Model == "" || args[0] != cfg.WebAddr {
		return 2
	}
	cfg, backend, err := webServiceBackendForModel(cfg, launch.Model)
	if err != nil {
		fmt.Fprintln(stderr, clean(err.Error()))
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	restart := func() error {
		if err := launchReplacementWebService(launch); err != nil {
			return err
		}
		go func() {
			time.Sleep(150 * time.Millisecond)
			stop()
		}()
		return nil
	}
	prefs := store.Store{Root: cfg.StateDir, Enabled: launch.History.Enabled}
	updateAutostart := func(enabled bool) error {
		if err := setWebServiceAutostart(cfg, enabled); err != nil {
			return err
		}
		return prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error { p.WebAutostart = &enabled; return nil })
	}
	server, listener, err := startWebService(cfg, launch.History, backend, launch.Model, launch.Language, cfg.WebAddr, restart, updateAutostart, cfg.WebAutostart)
	if err != nil {
		fmt.Fprintln(stderr, clean(err.Error()))
		return 1
	}
	defer listener.Close()
	if _, err := io.WriteString(out, "1"); err != nil {
		return 1
	}
	if err := runWebServiceUntil(ctx, server, listener); err != nil {
		return 1
	}
	return 0
}

func runInternalWebServiceAutostart(args []string, out, stderr io.Writer) int {
	if len(args) != 0 {
		return 2
	}
	cfg, err := store.Load(store.Options{})
	if err != nil || !cfg.History {
		fmt.Fprintln(stderr, "cannot load Hoshi settings for WebChat autostart")
		return 1
	}
	history := store.Store{Root: cfg.ConversationDir, PiDir: hoshiSessionDir("", cfg.PiSessionDir), Enabled: true, SaveImages: cfg.SaveImages}
	model := cfg.Model
	if model == "" {
		model = history.LastModel()
	}
	if model == "" {
		fmt.Fprintln(stderr, "WebChat autostart requires a configured model")
		return 1
	}
	cfg, backend, err := webServiceBackendForModel(cfg, model)
	if err != nil {
		fmt.Fprintln(stderr, clean(err.Error()))
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	launch := webServiceLaunch{Settings: cfg, History: history, Model: model, Language: cfg.Language}
	restart := func() error {
		if err := launchReplacementWebService(launch); err != nil {
			return err
		}
		go func() { time.Sleep(150 * time.Millisecond); stop() }()
		return nil
	}
	prefs := store.Store{Root: cfg.StateDir, Enabled: true}
	updateAutostart := func(enabled bool) error {
		if err := setWebServiceAutostart(cfg, enabled); err != nil {
			return err
		}
		return prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error { p.WebAutostart = &enabled; return nil })
	}
	server, listener, err := startWebService(cfg, history, backend, model, cfg.Language, cfg.WebAddr, restart, updateAutostart, true)
	if err != nil {
		fmt.Fprintln(stderr, clean(err.Error()))
		return 1
	}
	defer listener.Close()
	if err := runWebServiceUntil(ctx, server, listener); err != nil {
		return 1
	}
	return 0
}

func launchReplacementWebService(launch webServiceLaunch) error {
	payload, err := json.Marshal(launch)
	if err != nil {
		return err
	}
	cmd := exec.Command(webServiceExecutable(), webServiceCommand, launch.Settings.WebAddr)
	detachWebServiceProcess(cmd)
	cmd.Stdin = bytes.NewReader(payload)
	ready, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	subprocess.Isolate(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	var marker [1]byte
	if _, err := io.ReadFull(ready, marker[:]); err != nil || marker[0] != '1' {
		_ = cmd.Process.Kill()
		if err != nil {
			return err
		}
		return fmt.Errorf("replacement WebChat service failed to start")
	}
	return nil
}

func webServiceBackendForModel(cfg store.Settings, model string) (store.Settings, chat.Backend, error) {
	if cfg.Provider == "openai" {
		if models, err := chat.LoadPiModels(); err == nil {
			if m, ok := findBestPiModel(models, cfg.PiProvider, cfg.Endpoint, model); ok {
				resolved, resolveErr := cfg.WithOpenAIEndpoint(m.Endpoint)
				if resolveErr != nil {
					return cfg, nil, resolveErr
				}
				resolved.PiProvider = m.Provider
				backend, backendErr := chat.NewPiModelBackend(m, resolved.Stream, resolved.ResponseTimeout)
				if backendErr != nil {
					return cfg, nil, backendErr
				}
				return resolved, backend, nil
			}
		}
	}
	return cfg, webServiceBackend(cfg), nil
}

func webServiceBackend(cfg store.Settings) chat.Backend {
	switch cfg.Provider {
	case chat.XAIProvider:
		return chat.NewStoredXAI(cfg.StateDir, cfg.ResponseTimeout)
	case chat.CodexProvider:
		return chat.NewStoredCodex(cfg.StateDir, cfg.ResponseTimeout)
	case chat.NPUProvider:
		return chat.NewNPU(cfg.NPUModelDir, cfg.NPUPython, cfg.Stream)
	case "bedrock":
		return chat.NewBedrock(cfg.Region, cfg.Profile)
	default:
		return chat.NewOpenAIWithReadTimeout(cfg.Endpoint, cfg.Stream, cfg.ResponseTimeout)
	}
}

func (a *app) webServiceStatus() string {
	if state, err := readWebServiceState(a.cfg); err == nil && isWebServiceProcess(state) {
		return "Web service: running · " + webServiceDetails(state.Address)
	}
	return "Web service: stopped · " + webServiceDetails(a.cfg.WebAddr)
}
