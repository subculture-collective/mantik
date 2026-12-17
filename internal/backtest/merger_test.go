package backtest

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
)

func TestHistoryMergerRoles(t *testing.T) {
	at := time.Date(2025, 2, 12, 12, 0, 0, 0, time.UTC)
	calendar := []string{"2025-02-13", "2026-12-14"}
	for _, tc := range []struct {
		kind, terms string
		ok          bool
	}{
		{"cash_mergers", `"rate":14`, true},
		{"stock_mergers", `"old_rate":1,"new_rate":2`, true},
		{"cash_mergers", `"rate":0`, false},
		{"cash_mergers", `"rate":14,"alternate_symbol":"ABC"`, false},
		{"stock_mergers", `"old_rate":1,"new_rate":2,"cash":3`, false},
	} {
		r := alpacarecord.CorporateActionRecord{Kind: tc.kind, SourceID: "m", OriginalJSON: `{"id":"m","acquirer_symbol":"XYZ","acquiree_symbol":"ABC","effective_date":"2025-02-13",` + tc.terms + `}`}
		p := page(calendar[0], calendar[1], "", nil, at, r)
		p.Symbols = []string{"XYZ", "ABC"}
		basket := map[string][]string{"buyer": {"XYZ"}, "target": {"ABC"}}
		actions, c, err := HistoryActions(calendar, basket, []alpacarecord.CorporateActionSnapshot{p}, at)
		if err != nil || c.Complete || len(actions["buyer"])+len(actions["target"]) != 0 || len(c.Assets[1].Refused) != 1 || (len(c.Assets[0].Excluded) == 1) != tc.ok {
			t.Fatalf("%s: %+v %v", tc.terms, c, err)
		}
	}
}

func TestMergerWindowAndReceipts(t *testing.T) {
	calendar := []string{"2025-02-13", "2026-12-14"}
	basket := map[string][]string{"buyer": {"XYZ"}}
	early := time.Date(2025, 2, 12, 12, 0, 0, 0, time.UTC)
	late := early.AddDate(2, 0, 0)
	snapshot := func(date, rate string, at time.Time) alpacarecord.CorporateActionSnapshot {
		return page(calendar[0], calendar[1], "", nil, at, alpacarecord.CorporateActionRecord{Kind: "cash_mergers", SourceID: "m", OriginalJSON: `{"id":"m","acquirer_symbol":"XYZ","acquiree_symbol":"ABC","effective_date":"` + date + `","rate":` + rate + `}`})
	}
	first := snapshot(calendar[0], "14", early)
	revision := snapshot(calendar[0], "15", late)
	for _, tc := range []struct {
		pages    []alpacarecord.CorporateActionSnapshot
		cut      time.Time
		complete bool
	}{
		{[]alpacarecord.CorporateActionSnapshot{first, revision}, early, true},
		{[]alpacarecord.CorporateActionSnapshot{first, revision}, late, false},
		{[]alpacarecord.CorporateActionSnapshot{first, first}, late, true},
		{[]alpacarecord.CorporateActionSnapshot{snapshot("2025-02-12", "0", late)}, late, true},
		{[]alpacarecord.CorporateActionSnapshot{snapshot("2026-12-15", "0", late)}, late, true},
		{[]alpacarecord.CorporateActionSnapshot{snapshot(calendar[0], "14", late)}, late, false},
		{[]alpacarecord.CorporateActionSnapshot{snapshot(calendar[1], "14", late)}, late, false},
		{[]alpacarecord.CorporateActionSnapshot{snapshot("bad", "14", early)}, late, false},
	} {
		_, c, err := HistoryActions(calendar, basket, tc.pages, tc.cut)
		if err != nil || c.Complete != tc.complete {
			t.Fatalf("%+v: %+v %v", tc, c, err)
		}
	}
	if _, c, err := GateActions(calendar, basket, []alpacarecord.CorporateActionSnapshot{first}, early); err != nil || c.Complete {
		t.Fatal("original reader changed")
	}
	if _, _, err := HistoryActions(calendar, basket, []alpacarecord.CorporateActionSnapshot{first, snapshot(calendar[0], "14", time.Time{})}, late); err == nil {
		t.Fatal("missing receipt accepted")
	}
}
