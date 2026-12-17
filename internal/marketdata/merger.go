package marketdata

import (
	"encoding/json"
	"regexp"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
)

var mergerTicker = regexp.MustCompile(`^[A-Z][A-Z0-9.-]*$`)

// UnaffectedBuyer accepts only a single, explicit form of consideration.
// Unknown fields can describe additional rights, identifiers or payments.
func UnaffectedBuyer(r alpacarecord.CorporateActionRecord, tickers []string, date string) bool {
	var f map[string]json.RawMessage
	if json.Unmarshal([]byte(r.OriginalJSON), &f) != nil || r.SourceID == "" || text(f, "id") != r.SourceID || (r.SHA256 != "" && r.SHA256 != alpacarecord.Digest(r.OriginalJSON)) {
		return false
	}
	buyer, target := text(f, "acquirer_symbol"), text(f, "acquiree_symbol")
	if !mergerTicker.MatchString(buyer) || !mergerTicker.MatchString(target) || !slices.Contains(tickers, buyer) || slices.Contains(tickers, target) {
		return false
	}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return false
	}
	for _, key := range []string{"ex_date", "effective_date"} {
		if _, ok := f[key]; ok && text(f, key) != date {
			return false
		}
	}
	rates := []string{"rate"}
	switch r.Kind {
	case "stock_mergers":
		rates = []string{"old_rate", "new_rate"}
	case "cash_mergers":
	default:
		return false
	}
	for _, key := range rates {
		if _, ok := positive(string(f[key])); !ok {
			return false
		}
		delete(f, key)
	}
	for _, key := range []string{"id", "acquirer_symbol", "acquiree_symbol", "ex_date", "effective_date"} {
		delete(f, key)
	}
	return len(f) == 0
}
