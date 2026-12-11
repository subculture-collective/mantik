package cli

import (
	"strings"
	"unicode"
)

// plainText makes outside text safe for a terminal. Line breaks and tabs
// become spaces; control and invisible direction characters are dropped.
func plainText(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == unicode.ReplacementChar:
			return -1
		}
		return r
	}, s)), " ")
}
