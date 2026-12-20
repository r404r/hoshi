package theme

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestWatcherReloadsParentAndRecovers(t *testing.T) {
	dir := t.TempDir()
	old := Current()
	t.Cleanup(func() { LoadDir(t.TempDir()); SetTheme(old) })
	Set("default")
	w := Watcher{Dir: dir}
	now := time.Now()
	poll := func() bool { now = now.Add(time.Second); return w.Poll(now) }
	if poll() {
		t.Fatal("empty directory changed theme")
	}
	writeTheme(t, dir, "child", `{"name":"child","extends":"base"}`)
	writeTheme(t, dir, "base", `{"name":"base","extends":"blue"}`)
	if poll() || !Set("child") || Current().Background != Blue().Background {
		t.Fatal("discovery or selection failed")
	}
	writeTheme(t, dir, "base", `{"name":`)
	if poll() || Current().Background != Blue().Background {
		t.Fatal("bad parent should keep old palette")
	}
	writeTheme(t, dir, "base", `{"name":"base","extends":"kanagawa"}`)
	if w.Poll(now) || !poll() || Current().Name != "child" || Current().Background != Kanagawa().Background {
		t.Fatal("same name was not repainted after repair")
	}
	if poll() {
		t.Fatal("unchanged files repainted")
	}
	if err := os.Remove(filepath.Join(dir, "child.json")); err != nil {
		t.Fatal(err)
	}
	if !poll() || Current() != Default() {
		t.Fatal("deleted theme should fall back to default")
	}
	if _, ok := Lookup("child"); ok {
		t.Fatal("removed theme still selectable")
	}
}

func TestWatcherConcurrentReads(t *testing.T) {
	dir := t.TempDir()
	old := Current()
	t.Cleanup(func() { LoadDir(t.TempDir()); SetTheme(old) })
	w := Watcher{Dir: dir}
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 500 {
			Names()
			Lookup("nvim")
			Current()
		}
	})
	defer wg.Wait()
	for i := range 12 {
		writeTheme(t, dir, "nvim", fmt.Sprintf(`{"name":"nvim","highlights":{"Normal":{"fg":"#%06x"}}}`, i))
		w.Poll(time.Now().Add(time.Duration(i) * 2 * time.Second))
	}
}
