package backtest

import (
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
)

func TestDistributionCoverage(t *testing.T) {
	for _, tc := range []struct{ kind, date, source, newSymbol, alternate, raw string }{
		{"spin_offs", "2025-02-24", "WDC", "SNDK", "", `{"id":"event","source_symbol":"WDC","new_symbol":"SNDK","ex_date":"2025-02-24","new_rate":0.333333333}`},
		{"unit_splits", "2026-02-11", "CYBR", "PANW", "M26CNT069", `{"id":"event","old_symbol":"CYBR","new_symbol":"PANW","alternate_symbol":"M26CNT069","effective_date":"2026-02-11","rate":2.2005}`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			day, _ := time.Parse(time.DateOnly, tc.date)
			at := day.Add(-time.Hour)
			clock := day.Add(24 * time.Hour)
			r := alpacarecord.CorporateActionRecord{Kind: tc.kind, SourceID: "event", OriginalJSON: tc.raw}
			p := page(tc.date, tc.date, "", nil, at, r, r)
			p.Symbols = []string{tc.source, tc.newSymbol}
			if tc.alternate != "" {
				p.Symbols = append(p.Symbols, tc.alternate)
			}
			proof := DistributionProof{sha256.Sum256([]byte(tc.raw)), "synthetic notice", at, tc.kind, tc.date, tc.source, tc.newSymbol, tc.alternate, true}
			check := func(name string, tickers []string, review DistributionProof, want bool, pages ...alpacarecord.CorporateActionSnapshot) {
				t.Helper()
				actions, c, err := GateActionsWithDistributionProof([]string{tc.date}, map[string][]string{"asset": tickers}, pages, clock, map[string]DistributionProof{"event": review})
				if err != nil || c.Complete != want || len(actions["asset"]) != 0 || len(c.Assets) != 1 {
					t.Fatalf("%s: %+v %v %v", name, c, actions, err)
				}
				a := c.Assets[0]
				if want {
					if len(a.Excluded) != 1 || a.Excluded[0].SourceID != "event" || a.Excluded[0].Reason != "existing_new_symbol_unaffected" || a.Duplicates != 1 || a.RuleClocks != 0 {
						t.Fatal(name, a)
					}
				} else if len(a.Refused) != 1 || a.Refused[0].SourceID != "event" {
					t.Fatal(name, a)
				}
			}
			target := []string{tc.newSymbol}
			check("reviewed", target, proof, true, p)
			check("source", []string{tc.source}, proof, false, p)
			check("ambiguous aliases", p.Symbols, proof, false, p)
			if tc.alternate != "" {
				check("alternate", []string{tc.alternate}, proof, false, p)
			}
			bad := proof
			bad.ExistingNewHoldersUnaffected = false
			check("no entitlement finding", target, bad, false, p)
			bad = proof
			bad.AvailableAt = clock
			check("late review", target, bad, false, p)
			late := p
			late.AvailableAt = clock
			check("late receipt", target, proof, false, late)
			revised := p
			revised.Records = []alpacarecord.CorporateActionRecord{r}
			revised.Records[0].OriginalJSON += " "
			check("revision", target, proof, false, p, revised)
			revised.AvailableAt = clock.Add(time.Second)
			check("future revision", target, proof, true, p, revised)
			for _, raw := range []string{strings.Replace(tc.raw, "{", `{"new_symbol":"OTHER",`, 1), strings.Replace(tc.raw, tc.date, "", 1), strings.Replace(tc.raw, "{", `{"other_symbol":"OTHER",`, 1)} {
				changed := r
				changed.OriginalJSON = raw
				variant := p
				variant.Records = []alpacarecord.CorporateActionRecord{changed}
				bad = proof
				bad.RowSHA256 = sha256.Sum256([]byte(raw))
				check("invalid mapping or date", target, bad, false, variant)
			}
			_, original, err := GateActions([]string{tc.date}, map[string][]string{"asset": target}, []alpacarecord.CorporateActionSnapshot{p}, clock)
			if err != nil || original.Complete || len(original.Assets[0].Refused) != 1 {
				t.Fatal(original, err)
			}
		})
	}
}
