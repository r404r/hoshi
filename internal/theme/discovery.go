package theme

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

const NeovimPrefix = "nvim:"

// Preserve case for :colorscheme on case-sensitive filesystems. Only names
// safe to display, complete, and use as a single path component are accepted.
var schemeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,95}$`)

var neovimRoots map[string]string // guarded by mu, keys include nvim:

func nvimDirs() (string, string) {
	home, _ := os.UserHomeDir()
	app := os.Getenv("NVIM_APPNAME")
	if !schemeName.MatchString(app) {
		app = "nvim"
	}
	base := func(key, fallback string) string {
		if dir := os.Getenv(key); filepath.IsAbs(dir) {
			return dir
		}
		if home == "" {
			return ""
		}
		return filepath.Join(home, fallback)
	}
	dataApp := app
	cfg, data := base("XDG_CONFIG_HOME", ".config"), base("XDG_DATA_HOME", ".local/share")
	if runtime.GOOS == "windows" {
		if os.Getenv("XDG_CONFIG_HOME") == "" {
			cfg = base("LOCALAPPDATA", "AppData/Local")
		}
		if os.Getenv("XDG_DATA_HOME") == "" {
			data = base("LOCALAPPDATA", "AppData/Local")
			dataApp += "-data"
		}
	}
	if cfg == "" || data == "" {
		return "", ""
	}
	return filepath.Join(cfg, app), filepath.Join(data, dataApp)
}

// Search only known installation layouts. Never start the editor, evaluate
// init.lua, or use the working directory during discovery.
func discover(cfg, data string) map[string]string {
	found := map[string]string{}
	add := func(root string) {
		if !filepath.IsAbs(root) {
			return
		}
		entries, _ := os.ReadDir(filepath.Join(root, "colors"))
		for _, entry := range entries {
			ext := filepath.Ext(entry.Name())
			if (ext != ".vim" && ext != ".lua") || !entry.Type().IsRegular() {
				continue
			}
			id := strings.TrimSuffix(entry.Name(), ext)
			if !schemeName.MatchString(id) {
				continue
			}
			key := NeovimPrefix + id
			if _, ok := found[key]; !ok {
				found[key] = root
			}
		}
	}
	children := func(dir string, visit func(string)) {
		if !filepath.IsAbs(dir) {
			return
		}
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
				visit(filepath.Join(dir, e.Name()))
			}
		}
	}
	add(cfg)
	children(filepath.Join(data, "lazy"), add)
	site := filepath.Join(data, "site")
	add(site)
	for _, base := range []string{cfg, site} {
		children(filepath.Join(base, "pack"), func(pack string) {
			children(filepath.Join(pack, "start"), add)
			children(filepath.Join(pack, "opt"), add)
		})
	}
	return found
}

func DiscoverNeovim() {
	roots := discover(nvimDirs())
	mu.Lock()
	neovimRoots = roots
	mu.Unlock()
}

// Available includes unloaded candidates. Names and Lookup remain pure
// palette operations and never execute a plugin.
func Available() []string {
	names := Names()
	var candidates []string
	mu.RLock()
	for name := range neovimRoots {
		candidates = append(candidates, name)
	}
	mu.RUnlock()
	sort.Strings(candidates)
	return append(names, candidates...)
}

func Source(name string) string {
	if strings.HasPrefix(name, NeovimPrefix) {
		return "nvim"
	}
	if _, ok := builtins[name]; ok {
		return "builtin"
	}
	return "custom"
}
