package bluesky

import (
	"slices"
	"testing"
)

func tags(values ...string) []Facet {
	f := Facet{}
	for _, v := range values {
		f.Features = append(f.Features, FacetTag{Type: "app.bsky.richtext.facet#tag", Tag: v})
	}
	return []Facet{f}
}

func TestExtractCashtags(t *testing.T) {
	for name, c := range map[string]struct {
		text   string
		facets []Facet
		want   []string
	}{
		"cashtags":                {text: "$NVDA $CSCO and $brk.b", want: []string{"BRK.B", "CSCO", "NVDA"}},
		"bare words are ignored":  {text: "NOW is the time, AI and NVDA", want: []string{}},
		"hashtags are ignored":    {text: "#AI #NVDA", facets: tags("AI", "NVDA"), want: []string{}},
		"cashtag facets":          {text: "see facets", facets: tags("$AAPL", "$aapl", "$TOO.LONG", "$X1"), want: []string{"AAPL"}},
		"prices are not tickers":  {text: "up $5 to $120.50", want: []string{}},
		"a word before is needed": {text: "US$NVDA", want: []string{}},
	} {
		if got := ExtractCashtags(c.text, c.facets); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
