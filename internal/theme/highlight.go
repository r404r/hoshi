package theme

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Highlight is the portable subset of nvim_set_hl used by the terminal.
type highlight struct {
	FG      string `json:"fg"`
	BG      string `json:"bg"`
	Bold    bool   `json:"bold"`
	Reverse bool   `json:"reverse"`
	Link    string `json:"link"`
}

var rgbPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func (h highlight) validate() error {
	for _, s := range []string{h.FG, h.BG} {
		if s != "" && !strings.EqualFold(s, "NONE") && !rgbPattern.MatchString(s) {
			return fmt.Errorf("expected #RRGGBB or NONE")
		}
	}
	return nil
}

// Resolve links once, including links to user-defined groups. Never pass
// arbitrary terminal sequences through from a file.
func resolveGroups(groups map[string]highlight) error {
	visiting := map[string]bool{}
	var resolve func(string) error
	resolve = func(name string) error {
		h, ok := groups[name]
		if !ok || visiting[name] {
			return fmt.Errorf("missing or cyclic highlight link %q", name)
		}
		if err := h.validate(); err != nil {
			return fmt.Errorf("highlight %q: %w", name, err)
		}
		if h.Link != "" {
			visiting[name] = true
			if err := resolve(h.Link); err != nil {
				return err
			}
			delete(visiting, name)
			groups[name] = groups[h.Link]
		}
		return nil
	}
	for name := range groups {
		if err := resolve(name); err != nil {
			return err
		}
	}
	return nil
}

func colorSGR(v string, background bool) string {
	if v == "" || strings.EqualFold(v, "NONE") {
		return ""
	}
	rgb, _ := strconv.ParseUint(v[1:], 16, 24)
	prefix := 38
	if background {
		prefix = 48
	}
	return fmt.Sprintf("%d;2;%d;%d;%d", prefix, rgb>>16, (rgb>>8)&255, rgb&255)
}

type role struct {
	target  *string
	group   string
	channel string
}

// Keep the set of overridable fields explicit. Name is never a color role.
func roles(t *Theme) map[string]role {
	return map[string]role{
		"Foreground":       {&t.Foreground, "Normal", "fg"},
		"Background":       {&t.Background, "Normal", "bg"},
		"ScrollbarTrackBG": {&t.ScrollbarTrackBG, "Normal", "bg"},
		"OverlayFG":        {&t.OverlayFG, "NormalFloat", "fg"},
		"ComposerBG":       {&t.ComposerBG, "NormalFloat", "bg"},
		"NoticeFG":         {&t.NoticeFG, "NormalFloat", "fg"},
		"NoticeBG":         {&t.NoticeBG, "NormalFloat", "bg"},
		"CursorFG":         {&t.CursorFG, "Cursor", "fg"},
		"CursorBG":         {&t.CursorBG, "Cursor", "bg"},
		"VisualFG":         {&t.VisualFG, "Visual", "fg"},
		"VisualBG":         {&t.VisualBG, "Visual", "bg"},
		"SearchHighlight":  {&t.SearchHighlight, "Search", "style"},
		"FocusBG":          {&t.FocusBG, "CursorLine", "bg"},
		"ComposerFocusBG":  {&t.ComposerFocusBG, "CursorLine", "bg"},
		"MenuFG":           {&t.MenuFG, "Pmenu", "fg"},
		"MenuBG":           {&t.MenuBG, "Pmenu", "bg"},
		"MenuSelectedFG":   {&t.MenuSelectedFG, "PmenuSel", "fg"},
		"MenuSelectedBG":   {&t.MenuSelectedBG, "PmenuSel", "bg"},
		"BadgeFG":          {&t.BadgeFG, "PmenuSel", "fg"},
		"BadgeBG":          {&t.BadgeBG, "PmenuSel", "bg"},
		"ScrollbarThumbBG": {&t.ScrollbarThumbBG, "PmenuThumb", "bg"},
		"FooterFG":         {&t.FooterFG, "StatusLine", "fg"},
		"FooterBG":         {&t.FooterBG, "StatusLine", "bg"},
		"TabInactiveFG":    {&t.TabInactiveFG, "TabLine", "fg"},
		"TabInactiveBG":    {&t.TabInactiveBG, "TabLine", "bg"},
		"TabControlFG":     {&t.TabControlFG, "TabLine", "fg"},
		"TabControlBG":     {&t.TabControlBG, "TabLine", "bg"},
		"TabActiveFG":      {&t.TabActiveFG, "TabLineSel", "fg"},
		"TabActiveBG":      {&t.TabActiveBG, "TabLineSel", "bg"},
		"TabFillFG":        {&t.TabFillFG, "TabLineFill", "fg"},
		"TabFillBG":        {&t.TabFillBG, "TabLineFill", "bg"},
		"Tool":             {&t.Tool, "Function", "style"},
		"Prompt":           {&t.Prompt, "Function", "style"},
		"Accent":           {&t.Accent, "Keyword", "style"},
		"MarkdownMarker":   {&t.MarkdownMarker, "Keyword", "style"},
		"ToolAccent":       {&t.ToolAccent, "Special", "style"},
		"MarkdownCode":     {&t.MarkdownCode, "Special", "style"},
		"Muted":            {&t.Muted, "Comment", "style"},
		"MarkdownMuted":    {&t.MarkdownMuted, "Comment", "style"},
		"DiffContext":      {&t.DiffContext, "Comment", "style"},
		"UserMessage":      {&t.UserMessage, "DiagnosticInfo", "style"},
		"Info":             {&t.Info, "DiagnosticInfo", "style"},
		"Success":          {&t.Success, "DiagnosticOk", "style"},
		"Error":            {&t.Error, "DiagnosticError", "style"},
		"Warning":          {&t.Warning, "DiagnosticWarn", "style"},
		"MarkdownHeading":  {&t.MarkdownHeading, "Title", "style"},
		"MarkdownLink":     {&t.MarkdownLink, "Underlined", "style"},
		"MarkdownString":   {&t.MarkdownString, "String", "style"},
		"DiffAdded":        {&t.DiffAdded, "DiffAdd", "style"},
		"DiffRemoved":      {&t.DiffRemoved, "DiffDelete", "style"},
	}
}

func (r role) apply(h, normal highlight) {
	if h.Reverse {
		if h.FG == "" {
			h.FG = normal.FG
		}
		if h.BG == "" {
			h.BG = normal.BG
		}
		h.FG, h.BG = h.BG, h.FG
	}
	switch r.channel {
	case "bg":
		if h.BG != "" {
			*r.target = colorSGR(h.BG, true)
		}
	case "fg":
		if h.FG != "" {
			*r.target = colorSGR(h.FG, false)
		}
	default:
		var codes []string
		if h.Bold {
			codes = append(codes, "1")
		}
		if fg := colorSGR(h.FG, false); fg != "" {
			codes = append(codes, fg)
		}
		if bg := colorSGR(h.BG, true); bg != "" {
			codes = append(codes, bg)
		}
		*r.target = strings.Join(codes, ";")
	}
}

func (d definition) apply(parent Theme) (Theme, error) {
	if err := resolveGroups(d.Highlights); err != nil {
		return Theme{}, err
	}
	parent.Name = d.Name
	bindings := roles(&parent)
	normal := d.Highlights["Normal"]
	for _, r := range bindings {
		if h, ok := d.Highlights[r.group]; ok {
			r.apply(h, normal)
		}
	}
	for key, h := range d.Overrides {
		r, ok := bindings[key]
		if !ok || h.Link != "" {
			return Theme{}, fmt.Errorf("invalid override %q", key)
		}
		if err := h.validate(); err != nil {
			return Theme{}, fmt.Errorf("override %q: %w", key, err)
		}
		r.apply(h, normal)
	}
	return parent, nil
}
