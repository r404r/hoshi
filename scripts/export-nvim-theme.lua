-- Run inside Neovim after applying the colorscheme and any local overrides.
local M = {}
local uv = vim.uv or vim.loop
local groups = {
  "Normal", "NormalFloat", "Cursor", "Visual", "Search", "CursorLine",
  "Pmenu", "PmenuSel", "PmenuThumb", "StatusLine", "TabLine", "TabLineSel",
  "TabLineFill", "Function", "Keyword", "Special", "Comment", "DiagnosticInfo",
  "DiagnosticOk", "DiagnosticError", "DiagnosticWarn", "Title", "Underlined",
  "String", "DiffAdd", "DiffDelete",
}

local function highlights()
  local result = {}
  for _, name in ipairs(groups) do
    local raw = vim.api.nvim_get_hl(0, { name = name, link = false, create = false })
    local attrs = {}
    for _, key in ipairs({ "fg", "bg" }) do
      if raw[key] then
        attrs[key] = string.format("#%06X", raw[key])
      end
    end
    if name == "Normal" and not raw.bg then attrs.bg = "NONE" end
    if raw.bold then attrs.bold = true end
    if raw.reverse then attrs.reverse = true end
    if next(attrs) then result[name] = attrs end
  end
  return result
end

local function write_atomic(path, data)
  local fd, tmp = assert(uv.fs_mkstemp(path .. ".XXXXXX"))
  local n, err = uv.fs_write(fd, data, 0)
  local closed, close_err = uv.fs_close(fd)
  if n ~= #data or not closed then
    uv.fs_unlink(tmp)
    error(err or close_err or "short write")
  end
  local ok, rename_err = uv.fs_rename(tmp, path)
  if not ok then
    uv.fs_unlink(tmp)
    error(rename_err)
  end
end

function M.export(name)
  name = name or "nvim"
  assert(type(name) == "string" and #name <= 64 and name:match("^[a-z0-9][a-z0-9_-]*$"),
    "Invalid Hoshi theme name")
  assert(name ~= "default" and name ~= "blue" and name ~= "kanagawa", "Reserved Hoshi theme name")
  local root = vim.env.XDG_CONFIG_HOME
  if not root or root == "" then root = vim.fn.expand("~/.config") end
  local dir = root .. "/hoshi/themes"
  vim.fn.mkdir(dir, "p", 448)
  local path = dir .. "/" .. name .. ".json"
  local data = vim.json.encode({ name = name, highlights = highlights() })
  write_atomic(path, data .. "\n")
  return path
end

-- Optional integration. Re-sourcing the config replaces the previous callback.
function M.setup()
  local group = vim.api.nvim_create_augroup("HoshiThemeSync", { clear = true })
  local pending = false
  local function schedule_export()
    if pending then return end
    pending = true
    vim.schedule(function()
      pending = false
      local ok, err = pcall(M.export)
      if not ok then vim.notify("Hoshi theme export failed: " .. tostring(err), vim.log.levels.WARN) end
    end)
  end
  vim.api.nvim_create_autocmd("ColorScheme", { group = group, callback = schedule_export })
  schedule_export()
end

return M
