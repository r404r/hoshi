package theme

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/iamcheyan/hoshi/internal/fsutil"
)

const cacheSuffix = ".hoshi.json"

type cachedTheme struct {
	Dependencies map[string]string `json:"dependencies,omitempty"`
	Fingerprint  string            `json:"fingerprint"`
	Definition   definition        `json:"definition"`
}

func cacheDir() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "hoshi", "themes", "nvim"), nil
}

// Hash only the selected plugin. A colorscheme can delegate its entire
// implementation to Lua or autoload files without changing its entry point.
func fingerprint(root string) (string, error) {
	hash := sha256.New()
	fmt.Fprintf(hash, "hoshi-nvim-v1\x00%s\x00", root)
	for _, sub := range []string{"colors", "lua", "autoload"} {
		dir := filepath.Join(root, sub)
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				if path == dir && errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
			if !entry.Type().IsRegular() || (filepath.Ext(path) != ".lua" && filepath.Ext(path) != ".vim") {
				return nil
			}
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			defer file.Close()
			fmt.Fprintf(hash, "%s\x00", path)
			_, err = io.Copy(hash, file)
			return err
		})
		if err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func writeCache(path string, record cachedTheme) error {
	dir := filepath.Dir(path)
	if err := fsutil.MkdirPrivate(dir); err != nil {
		return err
	}
	tmp, err := fsutil.PrivateTemp(dir, ".theme-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(record)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return fsutil.Replace(tmp.Name(), path)
}

// Match only discovered roots, never paths supplied by a cache file.
func dependencyKey(name string) (string, error) {
	mu.RLock()
	dir := neovimRoots[name]
	mu.RUnlock()
	if dir == "" {
		return "", fmt.Errorf("missing theme dependency %q", name)
	}
	return fingerprint(dir)
}

func cachedPalette(path, name, key string) (Theme, bool) {
	var rec cachedTheme
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || readThemeJSON(path, &rec) != nil {
		return Theme{}, false
	}
	if rec.Fingerprint != key || rec.Definition.Name != name || len(rec.Definition.Highlights) == 0 {
		return Theme{}, false
	}
	for id, want := range rec.Dependencies {
		if got, err := dependencyKey(id); err != nil || got != want {
			return Theme{}, false
		}
	}
	pal, err := rec.Definition.apply(Default())
	return pal, err == nil
}

func loadNeovim(root, name string, force bool) (Theme, error) {
	dir, dirErr := cacheDir()
	path := filepath.Join(dir, strings.TrimPrefix(name, NeovimPrefix)+cacheSuffix)
	key, hashErr := fingerprint(root)
	if dirErr == nil && hashErr == nil && !force {
		if pal, ok := cachedPalette(path, name, key); ok {
			return pal, nil
		}
	}
	record, err := importNeovim(root, name)
	if err != nil {
		return Theme{}, err
	}
	pal, err := record.Definition.apply(Default())
	if err != nil {
		return Theme{}, err
	}
	record.Fingerprint = key
	for id := range record.Dependencies {
		record.Dependencies[id], err = dependencyKey(id)
		if err != nil {
			break
		}
	}
	// A read-only cache should not block interactive selection. Explicit
	// refresh commands do need to know whether the snapshot was published.
	if err = errors.Join(err, dirErr, hashErr); err == nil {
		err = writeCache(path, record)
	}
	if force && err != nil {
		return Theme{}, err
	}
	return pal, nil
}

// UpdateCache only touches generated cache files. A bulk refresh revisits
// previously selected themes and prunes entries for uninstalled plugins.
func UpdateCache(clear bool, selected string) (int, error) {
	dir, err := cacheDir()
	if err != nil {
		return 0, err
	}
	var names []string
	if selected != "" {
		if !strings.HasPrefix(selected, NeovimPrefix) || !schemeName.MatchString(strings.TrimPrefix(selected, NeovimPrefix)) {
			return 0, fmt.Errorf("expected nvim:<scheme>, got %q", selected)
		}
		names = []string{selected}
	} else {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		for _, entry := range entries {
			id, ok := strings.CutSuffix(entry.Name(), cacheSuffix)
			if ok && entry.Type().IsRegular() && schemeName.MatchString(id) {
				names = append(names, NeovimPrefix+id)
			}
		}
	}
	count := 0
	var problems []error
	for _, name := range names {
		mu.RLock()
		root := neovimRoots[name]
		mu.RUnlock()
		if clear || (selected == "" && root == "") {
			path := filepath.Join(dir, strings.TrimPrefix(name, NeovimPrefix)+cacheSuffix)
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				problems = append(problems, err)
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if err := os.Remove(path); err != nil {
				problems = append(problems, err)
				continue
			}
		} else {
			if root == "" {
				return 0, fmt.Errorf("Neovim theme %q is not installed", name)
			}
			if _, err := loadNeovim(root, name, true); err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", name, err))
				continue
			}
		}
		count++
	}
	return count, errors.Join(problems...)
}
