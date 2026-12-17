package backtest

import (
	"errors"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// HistoryActions keeps GateActions available for replay. Review mergers
// separately so a changed role cannot disappear in source-ID deduplication.
func HistoryActions(calendar []string, symbols map[string][]string, pages []alpacarecord.CorporateActionSnapshot, asOf time.Time) (map[string][]marketdata.CorporateAction, strategygate.ActionCoverage, error) {
	return HistoryActionsWithProof(calendar, symbols, pages, asOf, nil)
}

// HistoryActionsWithProof applies reviewed distribution roles only to offline corrections.
func HistoryActionsWithProof(calendar []string, symbols map[string][]string, pages []alpacarecord.CorporateActionSnapshot, asOf time.Time, proofs map[string]DistributionProof) (map[string][]marketdata.CorporateAction, strategygate.ActionCoverage, error) {
	ordinary := make([]alpacarecord.CorporateActionSnapshot, 0, len(pages))
	seen := map[string]alpacarecord.CorporateActionRecord{}
	revised := map[string]bool{}
	mergers := []alpacarecord.CorporateActionSnapshot{}
	for _, p := range pages {
		if p.AvailableAt.After(asOf) {
			continue
		}
		records := p.Records
		p.Records = nil
		for _, r := range records {
			if prev, ok := seen[r.SourceID]; ok && (prev.Kind != r.Kind || prev.OriginalJSON != r.OriginalJSON) {
				revised[r.SourceID] = true
			}
			seen[r.SourceID] = r
			if r.Kind != "cash_mergers" && r.Kind != "stock_mergers" {
				p.Records = append(p.Records, r)
				continue
			}
			if p.AvailableAt.IsZero() {
				return nil, strategygate.ActionCoverage{}, errors.New("merger snapshot lacks availability")
			}
			m := p
			m.Records = []alpacarecord.CorporateActionRecord{r}
			mergers = append(mergers, m)
		}
		ordinary = append(ordinary, p)
	}
	actions, c, err := GateActionsWithDistributionProof(calendar, symbols, ordinary, asOf, proofs)
	if err != nil {
		return actions, c, err
	}
	for i := range c.Assets {
		asset := &c.Assets[i]
		// A page queried for either party may identify both holdings.
		versions, duplicates, _, err := latestAlpacaActions(mergers, asset.Symbols)
		if err != nil {
			return actions, c, err
		}
		asset.Duplicates += duplicates
		for _, v := range versions {
			a := v.action
			ex, dateErr := time.Parse(time.DateOnly, a.ExDate)
			open := time.Date(ex.Year(), ex.Month(), ex.Day(), 9, 30, 0, 0, gateZone)
			switch {
			case revised[a.SourceID]:
				asset.Refused = append(asset.Refused, excluded(a, "conflicting_merger_revisions"))
			case dateErr == nil && (a.ExDate < calendar[0] || a.ExDate > calendar[len(calendar)-1]):
				asset.Excluded = append(asset.Excluded, excluded(a, v.read.Reason))
			case !a.KnownAt.After(open) && marketdata.UnaffectedBuyer(seen[a.SourceID], asset.Symbols, a.ExDate):
				asset.Excluded = append(asset.Excluded, excluded(a, "unaffected_merger_acquirer"))
			default:
				asset.Refused = append(asset.Refused, excluded(a, v.read.Reason))
			}
		}
		if len(asset.Refused) > 0 {
			c.Complete = false
		}
	}
	return actions, c, nil
}
