package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/theme"
)

// A snapshot is authoritative and monotonically versioned by the host. Polling
// retries transient failures and coalesces changes without an unbounded queue.
type tabThemeSnapshot struct {
	Version uint64 `json:"version"`
	Name    string `json:"name"`
}

func (c *tabController) pollThemeFiles() {
	c.themeMu.Lock()
	defer c.themeMu.Unlock()
	if c.themeFiles.Poll(time.Now()) {
		c.themeName = theme.Current().Name
		c.themeVersion++
	}
}

func (c *tabController) setTabTheme(name string) bool {
	c.themeMu.Lock()
	defer c.themeMu.Unlock()
	_, ok := theme.Canonical(name)
	if !ok {
		c.themeFiles.Refresh()
		_, ok = theme.Canonical(name)
	}
	if !ok {
		return false
	}
	palette, err := theme.Resolve(name)
	if err != nil {
		return false
	}
	if c.sourceApp != nil {
		if err := c.sourceApp.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error {
			p.Theme = palette.Name
			return nil
		}); err != nil {
			return false
		}
	}
	c.themeVersion++
	c.themeName = palette.Name
	theme.SetTheme(palette)
	return true
}
func (c *tabController) writeTabTheme(w http.ResponseWriter) {
	c.themeMu.Lock()
	defer c.themeMu.Unlock()
	if c.themeVersion == 0 {
		c.themeVersion = 1
		c.themeName = theme.Current().Name
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(tabThemeSnapshot{c.themeVersion, c.themeName})
}

type tabThemeReceiver struct {
	latest  atomic.Pointer[tabThemeSnapshot]
	applied uint64
}

func startTabThemeReceiver(ctx context.Context) *tabThemeReceiver {
	if !tabEnabled() {
		return nil
	}
	r := &tabThemeReceiver{}
	go func() {
		client := &http.Client{Timeout: time.Second}
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+os.Getenv("HOSHI_TAB_ENDPOINT")+"/theme", nil)
			if err == nil {
				req.Header.Set("Authorization", "Bearer "+os.Getenv("HOSHI_TAB_TOKEN"))
				if resp, err := client.Do(req); err == nil {
					var snap tabThemeSnapshot
					if resp.StatusCode == http.StatusOK && json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1024)).Decode(&snap) == nil && snap.Version > 0 {
						if _, ok := theme.Canonical(snap.Name); ok {
							r.latest.Store(&snap)
						}
					}
					resp.Body.Close()
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return r
}

// apply is called only by the terminal's input owner, never by the network
// goroutine. It must not emit another host event.
func (r *tabThemeReceiver) apply(a *app) bool {
	if r == nil {
		return false
	}
	snap := r.latest.Load()
	if snap == nil || snap.Version <= r.applied {
		return false
	}
	r.applied = snap.Version
	if theme.Current().Name == snap.Name {
		a.cfg.Theme = snap.Name
		return false
	}
	if _, ok := theme.Canonical(snap.Name); !ok {
		return false
	}
	palette, err := theme.Resolve(snap.Name)
	if err != nil {
		a.problem(err)
		return false
	}
	a.cfg.Theme = snap.Name
	theme.SetTheme(palette)
	a.repaintFrame()
	return true
}
