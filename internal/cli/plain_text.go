package cli

import "git.subcult.tv/subculture-collective/mantik/internal/words"

// plainText makes outside text safe for a terminal. Line breaks and tabs
// become spaces; control and invisible direction characters are dropped.
func plainText(s string) string { return words.Plain(s) }
