package bluesky

import (
	"regexp"
	"slices"
	"strings"
)

var cashtagPattern = regexp.MustCompile(`(^|[^A-Za-z0-9_])\$([A-Za-z]{1,6}(?:\.[A-Za-z])?)\b`)

// ExtractSymbols finds sorted unique watched symbols asserted via Bluesky
// tag facets, $TICKER cashtags, or uppercase whole-word tokens (for tickers
// of 2+ characters). Single-character symbols require an explicit $ prefix to
// avoid matching common English words like "A" or "I".
func ExtractSymbols(text string, facets []Facet, watched []string) []string {
	if len(watched) == 0 {
		return []string{}
	}
	allowed := make(map[string]bool, len(watched))
	for _, sym := range watched {
		allowed[sym] = true
	}
	found := map[string]bool{}
	for _, f := range facets {
		for _, feat := range f.Features {
			if feat.Type == "app.bsky.richtext.facet#tag" {
				tag := strings.ToUpper(strings.TrimPrefix(strings.TrimSpace(feat.Tag), "$"))
				if allowed[tag] {
					found[tag] = true
				}
			}
		}
	}
	for _, m := range cashtagPattern.FindAllStringSubmatch(text, -1) {
		sym := strings.ToUpper(m[2])
		if allowed[sym] {
			found[sym] = true
		}
	}
	tokens := strings.FieldsFunc(text, func(r rune) bool {
		return !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-')
	})
	for _, tok := range tokens {
		tok = strings.Trim(tok, ".-")
		if len(tok) >= 2 && allowed[tok] {
			found[tok] = true
		}
	}
	out := make([]string, 0, len(found))
	for sym := range found {
		out = append(out, sym)
	}
	slices.Sort(out)
	return out
}

// ExtractCashtags finds the sorted unique symbols a post names explicitly:
// $TICKER cashtags in its text and tag facets written with a $. Hashtags and
// bare uppercase words are not candidates, because ordinary words such as
// #AI or NOW are also listed tickers.
func ExtractCashtags(text string, facets []Facet) []string {
	found := map[string]bool{}
	for _, f := range facets {
		for _, feat := range f.Features {
			if tag := strings.TrimSpace(feat.Tag); feat.Type == "app.bsky.richtext.facet#tag" && strings.HasPrefix(tag, "$") {
				if m := cashtagPattern.FindStringSubmatch(tag); m != nil && len(m[0]) == len(tag) {
					found[strings.ToUpper(m[2])] = true
				}
			}
		}
	}
	for _, m := range cashtagPattern.FindAllStringSubmatch(text, -1) {
		found[strings.ToUpper(m[2])] = true
	}
	out := make([]string, 0, len(found))
	for sym := range found {
		out = append(out, sym)
	}
	slices.Sort(out)
	return out
}
