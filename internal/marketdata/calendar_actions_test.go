package marketdata

import (
	"slices"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
)

// page is one retained, journal-acquired terminal page for SPY over a span of
// process dates, fetched after the span closed.
func page(id, start, end string, records ...alpacarecord.CorporateActionRecord) alpacarecord.CorporateActionSnapshot {
	requested := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	return alpacarecord.CorporateActionSnapshot{CaptureID: id, RequestedAt: &requested, AvailableAt: requested.Add(time.Minute), Contract: alpacarecord.CorporateActionContract, Symbols: []string{"SPY", "QQQ"}, Start: start, End: end, PageState: "terminal_page_only", Records: records}
}

var coverageClock = time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)

func TestCalendarActionsCoverDividendsAndSplitsOnce(t *testing.T) {
	dividend := `{"id":"d1","symbol":"SPY","rate":1.7458,"special":false,"foreign":false,"process_date":"2026-02-27","ex_date":"2026-02-02","payable_date":"2026-02-27"}`
	snapshots := []alpacarecord.CorporateActionSnapshot{
		page("p2", "2026-02-11", "2026-04-30",
			record("cash_dividends", "d1", dividend),
			record("reverse_splits", "r1", `{"id":"r1","symbol":"SPY","new_rate":1,"old_rate":10,"process_date":"2026-03-02","ex_date":"2026-03-02"}`),
			// The same dividend again under another provider ID.
			record("cash_dividends", "d2", `{"id":"d2","symbol":"SPY","rate":1.745800,"process_date":"2026-02-27","ex_date":"2026-02-02","payable_date":"2026-02-27"}`),
			// Outside the calendar, another ticker, and a name change.
			record("cash_dividends", "d3", `{"id":"d3","symbol":"SPY","rate":1,"process_date":"2026-04-30","ex_date":"2026-04-01","payable_date":"2026-04-30"}`),
			record("spin_offs", "x1", `{"id":"x1","source_symbol":"QQQ","new_symbol":"NEW","process_date":"2026-02-20","ex_date":"2026-02-20"}`),
			record("name_changes", "n1", `{"id":"n1","old_symbol":"SPY","new_symbol":"SPYX","process_date":"2026-02-20"}`),
		),
		// An overlapping page repeats the dividend byte for byte.
		page("p1", "2025-12-01", "2026-02-27", record("cash_dividends", "d1", dividend)),
		// A page fetched before its span closed proves nothing about the span.
		func() alpacarecord.CorporateActionSnapshot {
			p := page("early", "2026-04-01", "2026-05-31")
			early := time.Date(2026, 5, 15, 0, 0, 0, 0, time.UTC)
			p.RequestedAt = &early
			return p
		}(),
	}
	c, actions := CalendarActions("asset-spy", "SPY", "2026-01-02", "2026-03-31", 30, coverageClock, snapshots, nil)
	if !c.Covered() || c.Dividends != 1 || c.Splits != 1 || !slices.Equal(c.Duplicates, []string{"d2"}) || !slices.Equal(c.Captures, []string{"p1", "p2"}) || c.Ignored != 1 || c.ProcessStart != "2025-12-03" || c.ProcessEnd != "2026-04-30" {
		t.Fatalf("%+v", c)
	}
	ny := func(day int, month time.Month) time.Time { return time.Date(2026, month, day, 5, 0, 0, 0, time.UTC) }
	want := []CorporateAction{
		{SourceID: "d1", Kind: "cash_dividend", ExDate: "2026-02-02", PayDate: "2026-02-27", Amount: "1.7458", KnownAt: ny(2, time.February)},
		{SourceID: "r1", Kind: "split", ExDate: "2026-03-02", From: "10", To: "1", KnownAt: ny(2, time.March)},
	}
	if !slices.Equal(actions, want) {
		t.Fatalf("%+v", actions)
	}
	// The derived actions adjust bars like any other.
	if _, err := Adjust("asset-spy", nil, actions, coverageClock); err != nil {
		t.Fatal(err)
	}
}

func TestCalendarActionsRefuseIncompleteOrUnclassifiableEvidence(t *testing.T) {
	inKind := record("spin_offs", "x1", `{"id":"x1","source_symbol":"SPY","new_symbol":"NEW","process_date":"2026-02-20","ex_date":"2026-02-20"}`)
	noPay := record("cash_dividends", "d9", `{"id":"d9","symbol":"SPY","rate":0.139146,"process_date":"2026-02-20","ex_date":"2026-02-20"}`)
	foreign := record("cash_dividends", "d8", `{"id":"d8","symbol":"SPY","rate":0.5,"foreign":true,"process_date":"2026-03-20","ex_date":"2026-03-02","payable_date":"2026-03-20"}`)
	// Paid 74 days after its ex-date, beyond the declared 30-day lag.
	late := record("cash_dividends", "d7", `{"id":"d7","symbol":"SPY","rate":0.5,"process_date":"2026-03-20","ex_date":"2026-01-05","payable_date":"2026-03-20"}`)
	whole := func(records ...alpacarecord.CorporateActionRecord) []alpacarecord.CorporateActionSnapshot {
		return []alpacarecord.CorporateActionSnapshot{page("all", "2025-12-01", "2026-05-31", records...)}
	}
	manual := page("manual", "2025-12-01", "2026-05-31")
	manual.RequestedAt = nil
	later := page("later", "2025-12-01", "2026-05-31")
	later.AvailableAt = coverageClock.Add(time.Hour)
	partial := page("partial", "2025-12-01", "2026-05-31")
	partial.PageState = "more_pages_unavailable"
	for name, tc := range map[string]struct {
		snapshots  []alpacarecord.CorporateActionSnapshot
		exclusions []ActionExclusion
		reasons    []string
	}{
		"missing":  {nil, nil, []string{"alpaca_source_missing"}},
		"unproven": {[]alpacarecord.CorporateActionSnapshot{manual, later, partial}, nil, []string{"alpaca_source_missing"}},
		"gap": {[]alpacarecord.CorporateActionSnapshot{page("a", "2025-12-01", "2026-01-31"), page("b", "2026-02-10", "2026-04-29")}, nil,
			[]string{"alpaca_process_span_gap:2026-02-01..2026-02-09", "alpaca_process_span_incomplete:2026-04-30..2026-04-30"}},
		"unclassifiable":   {whole(inKind, noPay, foreign), nil, []string{"alpaca_unsupported_action_kind:spin_offs:x1", "alpaca_unsupported_cash_dividend:d8", "dividend_without_pay_date:d9"}},
		"lag too short":    {whole(late), nil, []string{"process_lag_exceeded:d7"}},
		"excluded":         {whole(inKind, noPay), []ActionExclusion{{"asset-spy", "x1", "XLRE-style distribution in kind"}, {"asset-spy", "d9", "share ratio reported as cash"}}, []string{}},
		"stale exclusion":  {whole(), []ActionExclusion{{"asset-spy", "gone", "reviewed"}}, []string{"exclusion_unmatched:gone"}},
		"unexplained":      {whole(noPay), []ActionExclusion{{"asset-spy", "d9", " "}}, []string{"exclusion_without_reason:d9"}},
		"other asset only": {whole(noPay), []ActionExclusion{{"asset-qqq", "d9", "reviewed"}}, []string{"dividend_without_pay_date:d9"}},
	} {
		t.Run(name, func(t *testing.T) {
			c, actions := CalendarActions("asset-spy", "SPY", "2026-01-02", "2026-03-31", 30, coverageClock, tc.snapshots, tc.exclusions)
			if !slices.Equal(c.Reasons, tc.reasons) || c.Covered() != (len(tc.reasons) == 0) || len(actions) != 0 {
				t.Fatalf("%+v %+v", c, actions)
			}
			if name == "excluded" && (len(c.Excluded) != 2 || c.Excluded[0].SourceID != "d9" || c.Excluded[1].Reason != "XLRE-style distribution in kind") {
				t.Fatalf("exclusions not recorded: %+v", c.Excluded)
			}
		})
	}
	if c, _ := CalendarActions("asset-spy", "SPY", "2026-01-02", "2026-03-31", MaxActionProcessLagDays+1, coverageClock, nil, nil); !slices.Equal(c.Reasons, []string{"coverage_window_invalid"}) {
		t.Fatal(c)
	}
}
