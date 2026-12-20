// Package theme defines Hoshi's terminal color roles.
//
// A theme stores raw SGR parameters ("1;35", "38;5;110") rather than complete
// escape sequences, so callers keep control of the reset they emit. The active
// theme is process-wide UI state: it is set once at startup and may change at
// runtime from /theme.
package theme

import (
	"sort"
	"strings"
	"sync"
)

// Theme is one complete UI palette. Every field is an SGR parameter string
// without the surrounding escape sequence; an empty value means "terminal
// default".
type Theme struct {
	Name string

	// Chrome: prompts, headings, hints and status text.
	Prompt      string
	UserMessage string
	Accent      string
	Info        string
	Muted       string
	Success     string
	Error       string
	Warning     string

	// Tool output: ordinary tool names and the XERJ/semantic-search accent.
	Tool       string
	ToolAccent string

	// Markdown reply rendering.
	MarkdownMuted   string
	MarkdownMarker  string
	MarkdownHeading string
	MarkdownLink    string
	MarkdownCode    string
	MarkdownString  string

	// File change preview.
	DiffAdded   string
	DiffRemoved string
	DiffContext string

	// FocusBG paints the selected row in the reader; NoticeFG/NoticeBG fill a
	// floating notification; FooterFG/FooterBG paint the pinned status bar.
	// Background fills the full-screen surface; empty leaves the terminal
	// default. Only full-screen themes set it.
	Foreground string
	CursorFG   string
	CursorBG   string
	VisualFG   string
	VisualBG   string
	// SearchHighlight styles search hits and their result counters.
	SearchHighlight string
	// OverlayFG paints floating cards such as context details. BadgeFG/BadgeBG
	// paint the reading-mode label at the bottom edge.
	OverlayFG       string
	BadgeFG         string
	BadgeBG         string
	MenuFG          string
	MenuBG          string
	MenuSelectedFG  string
	MenuSelectedBG  string
	Background      string
	FocusBG         string
	ComposerBG      string
	ComposerFocusBG string
	// Scrollbar colors are background SGR roles, selected independently by each theme.
	ScrollbarTrackBG string
	ScrollbarThumbBG string
	NoticeFG         string
	NoticeBG         string
	FooterFG         string
	FooterBG         string
	// Tab chrome is independent of menu selection. Empty backgrounds inherit the document.
	TabInactiveFG string
	TabInactiveBG string
	TabActiveFG   string
	TabActiveBG   string
	TabFillFG     string
	TabFillBG     string
	TabControlFG  string
	TabControlBG  string
}

// Default keeps Hoshi's original accents on a black document surface.
func Default() Theme {
	const (
		documentFG = "38;2;255;255;255"
		documentBG = "48;2;0;0;0"
		tabBarFG   = "38;2;170;170;170"
		tabBarBG   = "48;2;48;48;48"
	)
	return Theme{
		Name:   "default",
		Prompt: "1;35", UserMessage: "38;5;153", Accent: "1;35", Info: "36", Muted: "90",
		Success: "32", Error: "31", Warning: "33",
		Tool: "36", ToolAccent: "35",
		MarkdownMuted: "38;5;248", MarkdownMarker: "38;5;141", MarkdownHeading: "38;5;221",
		MarkdownLink: "38;5;111", MarkdownCode: "38;5;114", MarkdownString: "38;5;186",
		DiffAdded: "32", DiffRemoved: "31", DiffContext: "90",
		Foreground: documentFG, Background: documentBG,
		CursorFG: "30", CursorBG: "47", VisualFG: "30", VisualBG: "47",
		SearchHighlight: "30;48;2;255;215;0",
		OverlayFG:       "37", BadgeFG: "30", BadgeBG: "102",
		MenuFG: "37", MenuBG: "48;2;24;24;24", MenuSelectedFG: "30", MenuSelectedBG: "47",
		FocusBG: "48;2;48;48;48", ComposerBG: "48;2;32;32;32", ComposerFocusBG: "48;2;60;60;60", NoticeFG: "38;2;230;236;230", NoticeBG: "48;2;48;64;52",
		ScrollbarTrackBG: "48;2;18;18;18", ScrollbarThumbBG: "48;2;255;255;0",
		TabInactiveFG: tabBarFG, TabInactiveBG: tabBarBG,
		TabActiveFG: documentFG, TabActiveBG: documentBG,
		TabFillFG: tabBarFG, TabFillBG: tabBarBG,
		TabControlFG: "38;2;224;226;234", TabControlBG: tabBarBG,
	}
}

// Blue follows Vim's built-in blue colorscheme: a dark background with blue
// chrome, yellow headings and statement text, cyan types and links, and blue
// status/selection surfaces.
func Blue() Theme {
	return Theme{
		Name:            "blue",
		SearchHighlight: "38;2;0;0;135;48;2;255;215;0",
		Prompt:          "1;38;5;39", UserMessage: "38;5;153", Accent: "1;38;5;39", Info: "38;5;51", Muted: "38;5;110",
		Success: "38;5;84", Error: "38;5;203", Warning: "38;5;226",
		Tool: "38;5;45", ToolAccent: "38;5;33",
		MarkdownMuted: "38;5;110", MarkdownMarker: "38;5;33", MarkdownHeading: "38;5;226",
		MarkdownLink: "38;5;45", MarkdownCode: "38;5;87", MarkdownString: "38;5;117",
		DiffAdded: "38;5;231;48;5;19", DiffRemoved: "38;5;231;48;5;53", DiffContext: "38;5;110",
		Foreground: "38;2;255;215;0", CursorFG: "30", CursorBG: "48;2;255;215;0", VisualFG: "38;2;255;255;255", VisualBG: "48;5;30", OverlayFG: "38;2;255;255;255", BadgeFG: "30", BadgeBG: "48;5;30", Background: "48;2;0;0;135",
		MenuFG: "38;2;255;255;255", MenuBG: "48;2;0;0;135",
		MenuSelectedFG: "38;2;0;0;135", MenuSelectedBG: "48;2;255;255;255",
		FocusBG: "48;2;0;95;175", ComposerBG: "48;2;0;35;125", ComposerFocusBG: "48;2;0;95;175", NoticeFG: "38;2;255;255;255", NoticeBG: "48;2;0;135;135",
		ScrollbarTrackBG: "48;2;0;0;170", ScrollbarThumbBG: "48;2;95;255;255",
		FooterFG: "38;2;255;215;0", FooterBG: "48;2;0;0;135",
		TabInactiveFG: "38;2;170;170;170", TabInactiveBG: "48;2;0;0;170",
		TabActiveFG: "38;2;95;255;255", TabActiveBG: "48;2;0;0;135",
		TabFillFG: "38;2;170;170;170", TabFillBG: "48;2;0;0;170",
		TabControlFG: "38;2;255;255;85", TabControlBG: "48;2;0;0;170",
	}
}

// Kanagawa adapts the kanagawa.nvim Wave palette to Hoshi's terminal roles.
func Kanagawa() Theme {
	const (
		sumiInk0     = "22;22;29"
		sumiInk3     = "31;31;40"
		sumiInk4     = "42;42;55"
		sumiInk5     = "54;54;70"
		waveBlue1    = "34;50;73"
		waveBlue2    = "45;79;103"
		winterGreen  = "43;51;40"
		winterRed    = "67;36;43"
		fujiWhite    = "220;215;186"
		oldWhite     = "200;192;147"
		oniViolet    = "149;127;184"
		crystalBlue  = "126;156;216"
		springViolet = "147;138;169"
		springBlue   = "127;180;202"
		waveAqua     = "122;168;159"
		springGreen  = "152;187;108"
		carpYellow   = "230;195;132"
		roninYellow  = "255;158;59"
		waveRed      = "228;104;118"
	)
	return Theme{
		Name:             "kanagawa",
		SearchHighlight:  "38;2;" + sumiInk3 + ";48;2;" + carpYellow,
		Prompt:           "1;38;2;" + crystalBlue,
		UserMessage:      "38;2;" + springBlue,
		Accent:           "1;38;2;" + oniViolet,
		Info:             "38;2;" + springBlue,
		Muted:            "38;2;" + springViolet,
		Success:          "38;2;" + springGreen,
		Error:            "38;2;" + waveRed,
		Warning:          "38;2;" + roninYellow,
		Tool:             "38;2;" + waveAqua,
		ToolAccent:       "38;2;" + crystalBlue,
		MarkdownMuted:    "38;2;" + springViolet,
		MarkdownMarker:   "38;2;" + oniViolet,
		MarkdownHeading:  "38;2;" + carpYellow,
		MarkdownLink:     "38;2;" + springBlue,
		MarkdownCode:     "38;2;" + waveAqua,
		MarkdownString:   "38;2;" + springGreen,
		DiffAdded:        "38;2;" + springGreen + ";48;2;" + winterGreen,
		DiffRemoved:      "38;2;" + waveRed + ";48;2;" + winterRed,
		DiffContext:      "38;2;" + springViolet,
		Foreground:       "38;2;" + fujiWhite,
		CursorFG:         "38;2;" + sumiInk3,
		CursorBG:         "48;2;" + fujiWhite,
		VisualFG:         "38;2;" + fujiWhite,
		VisualBG:         "48;2;" + waveBlue2,
		OverlayFG:        "38;2;" + fujiWhite,
		BadgeFG:          "38;2;" + fujiWhite,
		BadgeBG:          "48;2;" + waveBlue1,
		Background:       "48;2;" + sumiInk3,
		MenuFG:           "38;2;" + fujiWhite,
		MenuBG:           "48;2;" + waveBlue1,
		MenuSelectedFG:   "38;2;" + fujiWhite,
		MenuSelectedBG:   "48;2;" + waveBlue2,
		FocusBG:          "48;2;" + sumiInk5,
		ComposerBG:       "48;2;" + sumiInk4,
		ComposerFocusBG:  "48;2;" + sumiInk5,
		ScrollbarTrackBG: "48;2;" + sumiInk0,
		ScrollbarThumbBG: "48;2;" + springViolet,
		NoticeFG:         "38;2;" + oldWhite,
		NoticeBG:         "48;2;" + sumiInk0,
		FooterFG:         "38;2;" + oldWhite,
		FooterBG:         "48;2;" + sumiInk0,
		TabInactiveFG:    "38;2;200;192;147", TabInactiveBG: "48;2;31;31;40",
		TabActiveFG: "38;2;220;215;186", TabActiveBG: "48;2;45;79;103",
		TabFillFG: "38;2;200;192;147", TabFillBG: "",
		TabControlFG: "38;2;230;195;132", TabControlBG: "",
	}
}

var builtins = map[string]Theme{"default": Default(), "blue": Blue(), "kanagawa": Kanagawa()}
var catalog = builtins

// Names lists available themes in stable order, default first.
func Names() []string {
	mu.RLock()
	defer mu.RUnlock()
	names := make([]string, 0, len(catalog))
	for name := range catalog {
		if name != "default" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return append([]string{"default"}, names...)
}

// Lookup resolves a theme name case-insensitively.
func Lookup(name string) (Theme, bool) {
	mu.RLock()
	defer mu.RUnlock()
	palette, ok := catalog[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return Default(), false
	}
	return palette, true
}

var (
	mu      sync.RWMutex
	current = Default()
)

// Current returns the active theme. Rendering code may call it per row.
func Current() Theme {
	mu.RLock()
	defer mu.RUnlock()
	return current
}

// Set activates a named theme and reports whether the name is known.
func Set(name string) bool {
	found, ok := Lookup(name)
	if !ok {
		return false
	}
	SetTheme(found)
	return true
}

// SetTheme activates an explicit palette.
func SetTheme(t Theme) {
	mu.Lock()
	current = t
	mu.Unlock()
}
