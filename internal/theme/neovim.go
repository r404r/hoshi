package theme

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/iamcheyan/hoshi/internal/subprocess"
)

// Canonical validates identifiers for preferences and config without loading
// any plugins. Neovim's file names are case-sensitive.
func Canonical(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if strings.HasPrefix(name, NeovimPrefix) {
		mu.RLock()
		_, ok := neovimRoots[name]
		mu.RUnlock()
		if ok {
			return name, true
		}
		return "default", false
	}
	t, ok := Lookup(name)
	return t.Name, ok
}

// Resolve is for explicit selection and startup only, never completion, config
// parsing or rendering. Callers keep the previous palette on import failure.
func Resolve(name string) (Theme, error) {
	name = strings.TrimSpace(name)
	if !strings.HasPrefix(name, NeovimPrefix) {
		pal, _ := Lookup(name)
		return pal, nil
	}
	mu.RLock()
	root := neovimRoots[name]
	mu.RUnlock()
	if root == "" {
		return Theme{}, fmt.Errorf("Neovim theme %q is not installed", name)
	}
	pal, err := loadNeovim(root, name, false)
	if err != nil {
		return Theme{}, fmt.Errorf("cannot load %s: %w", name, err)
	}
	return pal, nil
}

// Data is passed via argv, never interpolated into Ex or Lua code. -l keeps
// the invoking terminal separate from the editor and exits on Lua errors.
const importScript = `
local root, scheme, output = arg[1], arg[2], arg[3]
vim.o.termguicolors = true
vim.opt.runtimepath:prepend(root)
-- Resolve an otherwise missing Lua module from a same-named theme plugin.
-- Never source unrelated plugins or their startup scripts.
local installed = vim.json.decode(table.concat(vim.fn.readfile("roots.json")))
local deps = vim.empty_dict()
table.insert(package.loaders, function(module)
  if not module:match("^[%w_-]+$") then return end
  local id = "nvim:" .. module
  local dir = installed[id]
  if not dir or dir == root then return end
  for _,suffix in ipairs({".lua", "/init.lua"}) do
    local path = dir .. "/lua/" .. module .. suffix
    if vim.fn.filereadable(path) == 1 then
      vim.opt.runtimepath:append(dir)
      deps[id] = ""
      return assert(loadfile(path))
    end
  end
end)
-- Some variants require the base scheme to initialize shared options.
-- Retry only when the base entry point belongs to this exact plugin.
local ok, err = pcall(vim.cmd.colorscheme, scheme)
if not ok then
  local base = scheme:match("^(.+)[-_][^-_]+$")
  local function present(ext)
    return base and vim.fn.filereadable(root.."/colors/"..base..ext)==1
  end
  if not (present(".vim") or present(".lua")) then error(err) end
  vim.cmd.colorscheme(base)
  vim.cmd.colorscheme(scheme)
end
local groups = {}
for i=4,#arg do
  local key = arg[i]
  local raw = vim.api.nvim_get_hl(0, {name=key, link=false, create=false})
  local attrs = {}
  for _,k in ipairs({"fg", "bg"}) do
    if raw[k] then attrs[k] = string.format("#%06X", raw[k]) end
  end
  if key == "Normal" and not raw.bg then attrs.bg = "NONE" end
  if raw.bold then attrs.bold=true end
  if raw.reverse then attrs.reverse=true end
  if next(attrs) then groups[key]=attrs end
end
assert(vim.fn.writefile({vim.json.encode({definition={name="nvim:"..scheme,highlights=groups},dependencies=deps})},output)==0)
`

func importNeovim(root, name string) (cachedTheme, error) {
	var empty cachedTheme
	nvim, err := exec.LookPath("nvim")
	if err != nil {
		return empty, errors.New("Neovim is unavailable on PATH")
	}
	work, err := os.MkdirTemp("", "hoshi-nvim-*")
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(work)
	mu.RLock()
	roots, err := json.Marshal(neovimRoots)
	mu.RUnlock()
	if err != nil {
		return empty, err
	}
	if err := os.WriteFile(filepath.Join(work, "roots.json"), roots, 0600); err != nil {
		return empty, err
	}
	output := filepath.Join(work, "result.json")
	args := []string{"--clean", "--headless", "-i", "NONE", "-n", "-l", "-", root, strings.TrimPrefix(name, NeovimPrefix), output}
	var groups []string
	for _, r := range roles(&Theme{}) {
		groups = append(groups, r.group)
	}
	slices.Sort(groups)
	args = append(args, slices.Compact(groups)...)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, nvim, args...)
	cmd.Dir = work
	cmd.Env = append(subprocess.Environment(cmd.Environ()), "XDG_CACHE_HOME="+work, "XDG_STATE_HOME="+work)
	cmd.Stdin = strings.NewReader(importScript)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return empty, ctx.Err()
		}
		return empty, fmt.Errorf("Neovim --clean failed (%w), check the plugin's dependencies or export from your editor", err)
	}
	var record cachedTheme
	if err := readThemeJSON(output, &record); err != nil || record.Definition.Name != name || len(record.Definition.Highlights) == 0 {
		return empty, errors.New("no valid highlight data returned")
	}
	return record, nil
}
