package backtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
)

// DistributionProof records a review of the exact provider revision and
// issuer notice. The caller keys reviews by provider source ID.
type DistributionProof struct {
	RowSHA256                          [32]byte
	Notice                             string
	AvailableAt                        time.Time
	Kind, Date, Source, New, Alternate string
	ExistingNewHoldersUnaffected       bool
}

func unaffectedDistribution(a marketdata.CorporateAction, tickers []string, pages []alpacarecord.CorporateActionSnapshot, asOf time.Time, p DistributionProof) bool {
	if a.SourceID == "" || p.Kind != a.Kind || p.Date != a.ExDate || !p.ExistingNewHoldersUnaffected || strings.TrimSpace(p.Notice) == "" || p.AvailableAt.IsZero() || p.AvailableAt.After(asOf) {
		return false
	}
	day, err := time.Parse(time.DateOnly, p.Date)
	if err != nil {
		return false
	}
	open := time.Date(day.Year(), day.Month(), day.Day(), 9, 30, 0, 0, gateZone)
	if p.AvailableAt.After(open) || a.KnownAt.After(open) {
		return false
	}
	if strings.TrimSpace(p.Source) == "" || strings.TrimSpace(p.New) == "" || !slices.Contains(tickers, p.New) || slices.Contains(tickers, p.Source) || slices.Contains(tickers, p.Alternate) || p.Source == p.Alternate {
		return false
	}
	// A second revision can change the roles without changing the parsed date.
	// Require every visible occurrence to match the reviewed bytes.
	found := false
	for _, page := range pages {
		for _, r := range page.Records {
			if r.SourceID != a.SourceID {
				continue
			}
			if (r.SHA256 != "" && r.SHA256 != hex.EncodeToString(p.RowSHA256[:])) || r.Kind != p.Kind || sha256.Sum256([]byte(r.OriginalJSON)) != p.RowSHA256 {
				return false
			}
			if !found && !matchesDistribution(r.OriginalJSON, a.SourceID, p) {
				return false
			}
			found = true
		}
	}
	return found
}

func matchesDistribution(raw, id string, p DistributionProof) bool {
	roles := map[string]string{"new_symbol": p.New}
	date := "ex_date"
	switch p.Kind {
	case "spin_offs":
		if p.Alternate != "" {
			return false
		}
		roles["source_symbol"] = p.Source
	case "unit_splits":
		if strings.TrimSpace(p.Alternate) == "" {
			return false
		}
		roles["old_symbol"] = p.Source
		roles["alternate_symbol"] = p.Alternate
		date = "effective_date"
	default:
		return false
	}
	// Reject repeated keys before decoding can overwrite a role or date.
	fields := map[string]json.RawMessage{}
	decoder := json.NewDecoder(strings.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] != nil {
			return false
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return false
		}
		fields[key] = value
		if strings.HasSuffix(key, "symbol") {
			var symbol string
			if json.Unmarshal(value, &symbol) != nil || symbol == "" || roles[key] != symbol {
				return false
			}
			delete(roles, key)
		}
	}
	var eventID, eventDate string
	if fields["ex_date"] != nil && fields["effective_date"] != nil {
		return false
	}
	return len(roles) == 0 && json.Unmarshal(fields["id"], &eventID) == nil && eventID == id && json.Unmarshal(fields[date], &eventDate) == nil && eventDate == p.Date
}
