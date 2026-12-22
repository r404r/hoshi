package tabstate

// Icon is a vetted terminal glyph and its stable machine-readable identifier.
type Icon struct {
	ID, Glyph string
}

var Icons = []Icon{
	{"star", "󰓎"}, {"code", "󰅩"}, {"terminal", "󰆍"},
	{"rocket", "󰑮"}, {"search", "󰍉"}, {"file", "󰈙"},
	{"idea", "󰌵"}, {"branch", "󰘬"}, {"folder", "󰉋"},
	{"settings", "󰒓"}, {"book", "󰂺"}, {"globe", "󰖟"},
	{"bug", "󰃤"}, {"check", "󰄬"}, {"chat", "󰭹"}, {"cloud", "󰅟"},
}

func RandomIcon(seed byte) string { return Icons[int(seed)%len(Icons)].ID }

func IconGlyph(id string) string {
	for _, icon := range Icons {
		if icon.ID == id {
			return icon.Glyph
		}
	}
	return ""
}
