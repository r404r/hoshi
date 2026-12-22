package kkp

import (
	"strconv"
	"strings"
)

func report(seq string) bool {
	return strings.HasPrefix(seq, "\x1b[?") && strings.HasSuffix(seq, "u") && decimal(seq[3:len(seq)-1]) >= 0
}

func decimal(s string) int {
	n, err := strconv.ParseUint(s, 10, 16)
	if err != nil || strconv.Itoa(int(n)) != s {
		return -1
	}
	return int(n)
}

// Keep the two prompt-only shortcuts as CSI-u through the tab multiplexer.
// Convert other flag-1 keys to the forms understood by the existing handlers.
func legacy(seq string) string {
	if len(seq) < 4 || !strings.HasPrefix(seq, "\x1b[") {
		return seq
	}
	end := seq[len(seq)-1]
	if !strings.ContainsRune("uABCDHF~", rune(end)) {
		return seq
	}
	code, mods, has := strings.Cut(seq[2:len(seq)-1], ";")
	n := decimal(code)
	if n < 0 {
		return seq
	}
	mask := 0
	if has {
		m := decimal(mods)
		if m < 1 || m > 256 {
			return seq
		}
		mask = (m - 1) &^ 192
	}
	if end == 'u' {
		switch mask {
		case 0:
			if n == 27 || n == 13 || n == 9 || n == 127 {
				return string(rune(n))
			}
		case 4:
			if n >= 'a' && n <= 'z' && n != 'j' {
				return string(rune(n - 'a' + 1))
			}
			if n >= 91 && n <= 95 {
				return string(rune(n - 64))
			}
			if n == 32 {
				return "\x00"
			}
		case 2:
			if n >= 'a' && n <= 'z' {
				return "\x1b" + string(rune(n))
			}
		}
		if n != 13 || mask == 1 {
			return seq
		}
	}
	if mask == 0 {
		return "\x1b[" + code + string(end)
	}
	return "\x1b[" + code + ";" + strconv.Itoa(mask+1) + string(end)
}
