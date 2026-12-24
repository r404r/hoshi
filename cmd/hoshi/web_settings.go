package main

import (
	"errors"
	"os"
	"strings"
	"time"

	"github.com/iamcheyan/hoshi/internal/store"
)

// setWebServiceEnabled starts or stops the bundled web chat service and keeps
// the saved preference in step. It is a default feature, so no plugin lookup
// is involved; failures leave both the running service and the preference as
// they were.
func (a *app) setWebServiceEnabled(enabled bool) error {
	if enabled {
		if !a.cfg.History {
			return errors.New("web chat requires conversation history")
		}
		cfg := a.cfg
		cfg.WebEnabled = true
		if err := startDetachedWebService(cfg, a.history, a.backend, a.session.Model, a.lang); err != nil {
			return err
		}
	} else if err := stopDetachedWebService(a.cfg); err != nil {
		return err
	}
	if err := a.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error {
		p.WebEnabled = &enabled
		p.WebAddr = a.cfg.WebAddr
		return nil
	}); err != nil {
		if enabled {
			_ = stopDetachedWebService(a.cfg)
		}
		return err
	}
	a.cfg.WebEnabled = enabled
	return nil
}

// restartWebService waits for the old listener to close before launching a replacement.
func (a *app) restartWebService() error {
	if !a.cfg.History || !a.history.Enabled {
		return errors.New("web chat requires conversation history")
	}
	if strings.TrimSpace(a.session.Model) == "" {
		return errors.New("web service requires a configured model")
	}
	state, err := readWebServiceState(a.cfg)
	if errors.Is(err, os.ErrNotExist) {
		return a.setWebServiceEnabled(true)
	}
	if err != nil {
		return err
	}
	if err := stopDetachedWebService(a.cfg); err != nil {
		return err
	}
	deadline := time.Now().Add(7 * time.Second)
	for isWebServiceProcess(state) {
		if time.Now().After(deadline) {
			process, findErr := os.FindProcess(state.PID)
			if findErr == nil {
				_ = process.Kill()
			}
			killDeadline := time.Now().Add(2 * time.Second)
			for isWebServiceProcess(state) && time.Now().Before(killDeadline) {
				time.Sleep(25 * time.Millisecond)
			}
			if isWebServiceProcess(state) {
				return errors.New("web service did not stop in time")
			}
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	return a.setWebServiceEnabled(true)
}
