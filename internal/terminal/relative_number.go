package terminal

import (
	"strconv"
	"strings"

	"github.com/iamcheyan/hoshi/internal/theme"
)

func relativeLineNumberLabel(row, cursor int) string {
	if row == cursor {
		return strconv.Itoa(row + 1)
	}
	return strconv.Itoa(abs(row - cursor))
}

func relativeGutterWidth(rows int) int {
	return max(2, len(strconv.Itoa(max(1, rows)))) + 1
}

// Resolve wrapping and gutter width together. Only grow the gutter during a
// pass: even a renderer whose row count is not monotonic then terminates with
// enough room for every label at the chosen width.
func relativeContentWidth(width int, countRows func(int) int) (int, int) {
	gutter := relativeGutterWidth(0)
	for {
		content := max(1, width-gutter)
		needed := relativeGutterWidth(countRows(content))
		if needed <= gutter {
			return content, gutter
		}
		gutter = needed
	}
}

func renderRelativeLineNumber(row, cursor, width int, color bool) string {
	label := relativeLineNumberLabel(row, cursor)
	text := strings.Repeat(" ", max(0, width-1-len(label))) + label + " "
	if color {
		role := theme.Current().Muted
		if row == cursor {
			role = theme.Current().Accent
		}
		if role != "" {
			return "\x1b[" + role + "m" + text + "\x1b[0m"
		}
	}
	return text
}

func renderLineNumberMarker(marker string, width int, color bool) string {
	text := strings.Repeat(" ", max(0, width-1-len(marker))) + marker + " "
	if color {
		if role := theme.Current().Muted; role != "" {
			return "\x1b[" + role + "m" + text + "\x1b[0m"
		}
	}
	return text
}
func appendCountDigit(current int, digit rune) int {
	if digit < '0' || digit > '9' || current == 0 && digit == '0' {
		return current
	}
	if current > 1000000 {
		return current
	}
	return min(1000000, current*10+int(digit-'0'))
}

func effectiveCount(count int) int {
	if count <= 0 {
		return 1
	}
	return count
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
