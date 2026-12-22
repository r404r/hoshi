package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
)

func runXAIAuth(args []string, state string, in *os.File, out, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "Usage: hoshi auth xai login|status|logout")
		return 2
	}
	switch args[0] {
	case "login":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		if err := cliDeviceLogin(ctx, in, out, state, "xAI", chat.XAILogin); err != nil {
			fmt.Fprintln(stderr, clean(err.Error()))
			return 1
		}
		fmt.Fprintln(out, "xAI sign-in complete.")
		return 0
	case "status":
		logged, expiry, err := chat.XAITokenStatus(state)
		if err != nil {
			fmt.Fprintln(stderr, clean(err.Error()))
			return 1
		}
		if !logged {
			fmt.Fprintln(out, "xAI: not signed in")
		} else {
			fmt.Fprintln(out, "xAI: signed in")
			if !expiry.IsZero() {
				fmt.Fprintf(out, "Access token expires: %s\n", expiry.Local().Format(time.RFC3339))
			}
		}
		return 0
	case "logout":
		if err := chat.DeleteXAIToken(state); err != nil {
			fmt.Fprintln(stderr, clean(err.Error()))
			return 1
		}
		fmt.Fprintln(out, "xAI credentials removed.")
		return 0
	default:
		fmt.Fprintln(stderr, "Usage: hoshi auth xai login|status|logout")
		return 2
	}
}
func (a *app) loginXAI() {
	err, cancelled := a.deviceLogin(chat.XAILogin, a.cfg.StateDir, "xAI")
	if cancelled {
		a.line(a.tr("已取消 xAI 登录。", "xAI sign-in cancelled.", "xAI ログインをキャンセルしました。"))
		return
	}
	if err != nil {
		a.problem(err)
		return
	}
	a.line("xAI sign-in complete. Choose xAI in /model.")
}
func (a *app) useXAI(model string) error {
	if err := a.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error {
		p.Provider, p.PiProvider, p.XAIModel = chat.XAIProvider, "", model
		return nil
	}); err != nil {
		return err
	}
	a.cfg.Provider, a.cfg.PiProvider, a.cfg.Endpoint, a.cfg.Model = chat.XAIProvider, chat.XAIProvider, chat.XAIEndpoint, model
	a.backend = chat.NewStoredXAI(a.cfg.StateDir, a.cfg.ResponseTimeout)
	a.history = a.defaultHistory()
	a.resumeDefault = nil
	if a.session.ExternalPi || a.sessionSnapshot {
		return nil
	}
	a.setActiveSession(a.history.New(a.tr("未命名", "Untitled", "無題"), model))
	a.session.Cwd = a.cwd()
	if a.session.Pi != nil {
		if _, err := a.session.Pi.AppendModelChange(chat.XAIProvider, model); err != nil {
			return err
		}
	}
	return nil
}
