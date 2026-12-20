package theme

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNeovimDiscovery(t *testing.T) {
	dir := t.TempDir()
	cfg, data := filepath.Join(dir, "cfg"), filepath.Join(dir, "data")
	for _, file := range []string{
		"cfg/colors/blue.vim", "data/lazy/a/colors/blue.lua",
		"data/lazy/a/colors/dupe.vim", "data/lazy/a/colors/dupe.lua",
		"data/lazy/b/colors/dupe.lua", "data/site/pack/foo/start/x/colors/Mixed-1.lua",
		"data/site/pack/foo/opt/y/colors/opt.vim", "data/site/colors/local.vim",
		"data/lazy/a/colors/a b.vim", "data/lazy/a/colors/no.txt", "data/lazy/a/colors/.hidden.lua",
		"data/lazy/a/test/colors/nested.vim",
	} {
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("error('must not run')"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	roots := discover(cfg, data)
	if len(roots) != 5 || roots["nvim:blue"] != cfg || roots["nvim:dupe"] != filepath.Join(data, "lazy", "a") || roots["nvim:Mixed-1"] == "" || roots["nvim:opt"] == "" || roots["nvim:local"] == "" {
		t.Fatal(roots)
	}
	if len(discover("", "")) != 0 {
		t.Fatal("relative discovery")
	}
}
