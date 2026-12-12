// Package words writes plain text for readers: it cleans text that came from
// outside, counts things and says how long ago or how far away a time is. The
// terminal app and the overview use the same words.
package words

import (
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Plain makes outside text safe to show. Line breaks and tabs become spaces;
// control and invisible direction characters are dropped.
func Plain(s string) string {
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

// Sentence writes an error as a sentence: capitalised, with a full stop.
func Sentence(text string) string {
	text = Plain(text)
	if text == "" {
		return text
	}
	text = strings.ToUpper(text[:1]) + text[1:]
	if !strings.ContainsAny(text[len(text)-1:], ".!?") {
		text += "."
	}
	return text
}

// Compact shortens a number: 1.2K, 3.4M. "—" is an unknown number.
func Compact(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "—"
	}
	for _, unit := range []struct {
		size float64
		name string
	}{{1e12, "T"}, {1e9, "B"}, {1e6, "M"}, {1e3, "K"}} {
		if math.Abs(v) >= unit.size {
			return strconv.FormatFloat(v/unit.size, 'f', 1, 64) + unit.name
		}
	}
	return strconv.FormatFloat(v, 'f', 0, 64)
}

// Plural counts things: "1 problem", "2 problems".
func Plural(n int, name string) string {
	text := Compact(float64(n)) + " " + name
	if n != 1 {
		text += "s"
	}
	return text
}

// Ago says how long ago something happened.
func Ago(d time.Duration) string {
	switch {
	case d < 2*time.Second:
		return "just now"
	case d < time.Minute:
		return d.Truncate(time.Second).String() + " ago"
	case d < time.Hour:
		return strings.TrimSuffix(d.Truncate(time.Minute).String(), "0s") + " ago"
	case d < 48*time.Hour:
		return strings.TrimSuffix(d.Truncate(time.Hour).String(), "0m0s") + " ago"
	}
	return Plural(int(d.Hours()/24), "day") + " ago"
}

// Until says how far away a time is.
func Until(d time.Duration) string {
	switch {
	case d <= 0:
		return "now"
	case d < time.Hour:
		return "in " + Plural(int(d.Minutes())+1, "minute")
	case d < 48*time.Hour:
		return "in " + Plural(int(d.Hours()), "hour")
	}
	return "in " + Plural(int(d.Hours()/24+0.5), "day")
}
