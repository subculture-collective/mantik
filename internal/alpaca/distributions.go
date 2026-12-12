package alpaca

import (
	"context"
	"encoding/json"
	"maps"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
)

// DistributionTypes are the corporate actions that pay cash a share, so the
// raw price falls by about the amount on the ex-date.
var DistributionTypes = []string{"cash_dividend", "capital_gains_distribution"}

// Distribution is one cash payment a share: a cash dividend of any sub-type
// (ordinary, special, interest or return of capital) or a fund's capital-gain
// distribution, whose long- and short-term legs are added. Amount is exact
// decimal text. Currency is the record's ISO code; Alpaca leaves it empty for
// USD or when it does not know it.
type Distribution struct {
	Kind     string `json:"kind"`
	SourceID string `json:"source_id"`
	Symbol   string `json:"symbol"`
	ExDate   string `json:"ex_date"`
	Amount   string `json:"amount"`
	Currency string `json:"currency,omitempty"`
}

// Distributions retains and reads the whole market's cash dividends and
// capital-gain distributions that Alpaca processes from start through end,
// both dates included and at most 31 dates apart, following every page. Alpaca
// processes a distribution on its pay date, which can be weeks after its
// ex-date. It returns the distributions and the number of responses read.
// Every response is kept in the journal before it is read.
func (j *Journal) Distributions(ctx context.Context, c *Client, start, end string) ([]Distribution, int, error) {
	return readMarketActions(ctx, j, c, Query{Capability: "distributions", Start: start, End: end}, distributions, func(d Distribution) string { return d.SourceID })
}

// distributions reads one page. A record without an ID, a ticker, an ex-date
// or a positive amount cannot be placed on a stock's prices: Alpaca returns
// early records that lack fields, and some name their security only by CUSIP.
// Such a record stays in the journal unread.
func distributions(raw string) ([]Distribution, string, error) {
	groups, next, err := corporateActionPage(raw)
	if err != nil {
		return nil, "", err
	}
	out := []Distribution{}
	for _, kind := range slices.Sorted(maps.Keys(groups)) {
		legs := []string{"rate"}
		switch kind {
		case "cash_dividends":
		case "capital_gains_distributions":
			legs = []string{"long_term_rate", "short_term_rate"}
		default:
			continue
		}
		for _, fields := range groups[kind] {
			d := Distribution{Kind: kind, SourceID: textField(fields, "id"), Symbol: textField(fields, "symbol"), ExDate: textField(fields, "ex_date"), Currency: textField(fields, "currency")}
			amount, ok := distributionAmount(fields, legs)
			if !ok || d.SourceID == "" || len(d.SourceID) > 128 || !symbolPattern.MatchString(d.Symbol) || !shareActionDate.MatchString(d.ExDate) {
				continue
			}
			d.Amount = amount
			out = append(out, d)
		}
	}
	return out, next, nil
}

// distributionAmount adds the legs that are JSON numbers, to 10 decimals. It
// fails when a leg is another type or negative, or the sum rounds to zero or
// does not fit a float64.
func distributionAmount(fields map[string]json.RawMessage, legs []string) (string, bool) {
	sum := new(big.Rat)
	for _, leg := range legs {
		raw := strings.TrimSpace(string(fields[leg]))
		if raw == "" || raw == "null" {
			continue
		}
		var n json.Number
		if raw[0] == '"' || json.Unmarshal([]byte(raw), &n) != nil {
			return "", false
		}
		// The float check bounds the exponent before the exact parse.
		f, err := strconv.ParseFloat(n.String(), 64)
		if err != nil || f < 0 {
			return "", false
		}
		if f == 0 {
			continue
		}
		v, ok := new(big.Rat).SetString(n.String())
		if !ok {
			return "", false
		}
		sum.Add(sum, v)
	}
	text := strings.TrimSuffix(strings.TrimRight(sum.FloatString(10), "0"), ".")
	if f, _ := sum.Float64(); text == "0" || math.IsInf(f, 0) {
		return "", false
	}
	return text, true
}
