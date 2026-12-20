package theme

import (
	"errors"
	"maps"
	"os"
	"strings"
	"time"
)

// Watcher is driven by the UI owner. No goroutine or platform-specific
// notification API is required. Only parse JSON when the directory changes.
type Watcher struct {
	Dir   string
	next  time.Time
	files map[string]os.FileInfo
}

func sameFile(a, b os.FileInfo) bool {
	return a.ModTime() == b.ModTime() && a.Size() == b.Size() && os.SameFile(a, b)
}

// Poll reports changes to the active palette, not merely its name.
func (w *Watcher) Poll(now time.Time) bool {
	if w == nil || w.Dir == "" || now.Before(w.next) {
		return false
	}
	w.next = now.Add(time.Second)
	return w.Refresh()
}

// Refresh also handles a child selecting a newly added file before the host tick.
func (w *Watcher) Refresh() bool {
	if w == nil || w.Dir == "" {
		return false
	}
	entries, err := os.ReadDir(w.Dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false
	}
	files := map[string]os.FileInfo{}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return false
		}
		files[entry.Name()] = info
	}
	if w.files != nil && maps.EqualFunc(files, w.files, sameFile) {
		return false
	}
	w.files = files
	old := Current()
	// Diagnostics are emitted at startup. Don't print over an interactive frame.
	_ = publish(w.Dir, entries, true)
	return old != Current()
}
