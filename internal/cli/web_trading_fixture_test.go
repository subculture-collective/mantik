package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/programme"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"git.subcult.tv/subculture-collective/mantik/internal/strategyidentity"
	"git.subcult.tv/subculture-collective/mantik/internal/web"
)

// TestWebTradingFixture writes what the service answers for Trading's Windows,
// Tests, Ideas and Decisions, and the rows each terminal pane makes of it. The
// web app's tests read both files and expect its own sections to give the same
// rows, order and tones. Run with UPDATE_WEB_FIXTURES=1 to rewrite them.
func TestWebTradingFixture(t *testing.T) {
	now := time.Date(2026, 12, 12, 20, 44, 0, 0, time.UTC)
	day := 24 * time.Hour
	window := func(id, strategy string, declared time.Time, start, end, deadline time.Time, change func(*forward.Declaration)) forward.Record {
		d := forward.Declaration{
			ID: id, Family: "family-a", GateID: "gate-" + id, BookID: "book-1", SleeveID: "sleeve-1", StrategyID: "strategy-" + strategy,
			Spec:        strategyidentity.Spec{Name: strategy, Version: "v2", Params: map[string]string{"lookback": "20"}, Data: []string{"daily_bars"}, Warmup: 20},
			Benchmark:   forward.Benchmark{StrategyID: "benchmark-spy", Spec: strategyidentity.Spec{Name: "buy-and-hold-spy", Version: "v1"}},
			WindowStart: start, WindowEnd: end, OutcomeDeadline: deadline,
			MaxHoldingSeconds: int64(5 * day / time.Second), EligibilityTTLSeconds: int64(60 * day / time.Second),
			MinSessions: 30, MinIndependentDecisions: 1500, MinimumNetExcess: "0.01", MaximumDrawdown: "0.2", MaxSearchTrials: 40,
		}
		if change != nil {
			change(&d)
		}
		return forward.Record{Schema: "forward-declaration-v3", Declaration: d, DeclaredAt: declared, SearchTotal: 3, SHA256: "ab" + id}
	}
	windows := []forward.Record{
		window("rehearsal-window-3", "spy-probe", now.Add(-day), now.Add(30*time.Hour), now.Add(180*day), now.Add(225*day), func(d *forward.Declaration) {
			d.Rehearsal, d.HoldToWindowEnd, d.MaxHoldingSeconds, d.ExitLeadSeconds = true, true, 0, 3600
		}),
		window("window-open", "tom-spy", now.Add(-40*day), now.Add(-30*day), now.Add(60*day), now.Add(70*day), nil),
		window("window-closing", "cpi-filter", now.Add(-100*day), now.Add(-90*day), now.Add(-5*day), now.Add(5*day), func(d *forward.Declaration) { d.SleeveID = "sleeve-2" }),
		window("window-opens-soon", "tbill-filter", now.Add(-time.Hour), now.Add(40*time.Minute), now.Add(90*day), now.Add(100*day), func(d *forward.Declaration) { d.SleeveID = "sleeve-3" }),
		window("window-finished", "old-idea", now.Add(-300*day), now.Add(-290*day), now.Add(-200*day), now.Add(-190*day), func(d *forward.Declaration) { d.SleeveID = "sleeve-4" }),
		window("window-replaced", "tom-spy", now.Add(-60*day), now.Add(-50*day), now.Add(40*day), now.Add(50*day), nil),
	}
	plans := []forward.AssessmentPlanRecord{{Plan: forward.AssessmentPlan{ID: "plan-1", DeclarationID: "window-open", Policy: "forward-policy-v1", TrainEnd: now.Add(-60 * day), AlphaBasisPoints: 500}, DeclaredAt: now.Add(-40 * day), SHA256: "cd"}}
	check := func(code, reason string, passed, skipped bool) strategygate.Check {
		return strategygate.Check{Code: code, Reason: reason, Passed: passed, Skipped: skipped}
	}
	gates := []storage.GateListing{
		{ID: "gate-passed", Family: "family-a", StrategyID: "s1", Policy: "backtest-gate-v3", Benchmark: "SPY", Account: "cash", Assets: []string{"SPY", "QQQ"}, Spec: json.RawMessage(`{"name":"tom-spy","version":"v1"}`), DeclaredAt: now.Add(-2 * time.Hour),
			Decision: &strategygate.Decision{ID: "gate-passed", Status: "passed", Policy: "backtest-gate-v3", Checks: []strategygate.Check{check("min_sessions", "enough sessions", true, false), check("alpha_t", "t 1.2 is below 2.0", false, false), check("pbo", "not needed", false, true)}}},
		{ID: "gate-failed", Family: "family-a", StrategyID: "s2", Policy: "backtest-gate-v3", Benchmark: "SPY", Assets: nil, Spec: json.RawMessage(`{"name":"cpi-filter"}`), DeclaredAt: now.Add(-3 * day),
			Decision: &strategygate.Decision{ID: "gate-failed", Status: "not_qualified", Checks: nil}},
		{ID: "gate-rejected", Family: "family-b", StrategyID: "s3", Spec: json.RawMessage(`{"name":"x"}`), DeclaredAt: now.Add(-4 * day), Decision: &strategygate.Decision{ID: "gate-rejected", Status: "rejected"}},
		{ID: "gate-undecided", Family: "family-b", StrategyID: "s4", Spec: nil, DeclaredAt: now.Add(-5 * day), Assets: []string{"IWM"}},
	}
	records := storage.TradingRecords{Windows: windows, Plans: plans, Gates: gates}

	hypothesis := func(name, statement string, change func(*programme.Hypothesis)) programme.Hypothesis {
		h := programme.Hypothesis{Name: name, Registered: "2026-12-01", Statement: statement, Citation: programme.Citation{Text: "A paper, 2020"}, Proposer: programme.Proposer{Kind: programme.ProposerOwner},
			Universe: programme.Universe{Rule: "S&P 500"}, Signal: "ret20 > 0", Cadence: "daily", Benchmark: "SPY", TestWindow: "2015 to 2025"}
		if change != nil {
			change(&h)
		}
		return h
	}
	registries := []programme.Registry{
		{Programme: "alpha-2026-12", Hypotheses: []programme.Hypothesis{
			hypothesis("not-yet", "Nothing has run.", nil),
			hypothesis("ran-failed", "It ran and failed.", nil),
			hypothesis("ran-error", "It ran and broke.", nil),
			hypothesis("running", "It is running.", nil),
			hypothesis("spent-before", "It ran before the registry.", func(h *programme.Hypothesis) {
				h.Spent = &programme.Spent{Result: "failed: no alpha", Ran: "2026-11-20"}
			}),
			hypothesis("spent-and-run", "It ran before and again.", func(h *programme.Hypothesis) {
				h.Spent = &programme.Spent{Result: "failed: no alpha", Ran: "2026-11-20"}
			}),
		}},
		{Programme: "beta-2026-12", Hypotheses: []programme.Hypothesis{
			hypothesis("held", "It waits for data.", func(h *programme.Hypothesis) { h.Hold = "needs the halt feed" }),
			hypothesis("replaced", "A runnable idea took its place.", func(h *programme.Hypothesis) {
				h.Hold, h.ReplacedBy = "needs the halt feed", "alpha-2026-12/not-yet"
			}),
			hypothesis("ran-failed", "Same name, another programme.", nil),
			hypothesis("tabbed", "Text\twith odd   spaces\nand a line.", nil),
		}},
	}
	runs := []storage.ProgrammeRun{
		{Programme: "alpha-2026-12", Hypothesis: "ran-failed", GateID: "gate-failed", ClaimedAt: now.Add(-3 * day), Outcome: &storage.ProgrammeOutcome{Status: "not_qualified", FinishedAt: now.Add(-3 * day)}},
		{Programme: "alpha-2026-12", Hypothesis: "ran-error", GateID: "gate-error", ClaimedAt: now.Add(-2 * day), Outcome: &storage.ProgrammeOutcome{Status: "error", Error: "no bars for XYZ", FinishedAt: now.Add(-2 * day)}},
		{Programme: "alpha-2026-12", Hypothesis: "running", GateID: "gate-running", ClaimedAt: now.Add(-time.Hour)},
		{Programme: "alpha-2026-12", Hypothesis: "spent-and-run", GateID: "gate-late", ClaimedAt: now.Add(-day), Outcome: &storage.ProgrammeOutcome{Status: "passed", FinishedAt: now}},
	}
	ideas := web.NewIdeas(registries, runs)

	answer := func(v any) []byte {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	decisionAnswers := [][]byte{
		answer(map[string]any{"decisions": []any{
			map[string]any{"id": "dec-1", "action": "buy", "at": "2026-12-11T15:00:00Z", "symbol": "SPY"},
			map[string]any{"decision_id": "dec-2", "status": "failed", "finalized_at": "2026-12-12T14:30:00.123456789Z"},
			map[string]any{"command": map[string]any{"id": "cmd-3", "action": "sell"}, "created_at": "2026-12-10T09:00:00Z"},
			"not an object",
			map[string]any{"action": 3, "at": "0001-01-01T00:00:00Z", "legs": []any{1, 2}, "detail": map[string]any{"a": 1}},
		}}),
		answer(map[string]any{"records": []any{
			map[string]any{"outcome_id": "out-1", "outcome": "filled", "recorded_at": "2026-12-12T16:00:00Z"},
			map[string]any{"id": "out-1", "status": "pending", "decided_at": "2026-12-12T17:00:00Z"},
		}}),
		answer(map[string]any{"rows": []any{
			map[string]any{"id": "attr-1", "status": "blocked", "at": "2026-12-09T10:00:00Z", "extra": "{\"nested\":true}"},
		}}),
	}
	decisionCases := map[string][][]byte{
		"all":     decisionAnswers,
		"missing": {decisionAnswers[0], nil, nil},
		"none":    {nil, nil, nil},
		"odd":     {answer([]any{1}), answer("text"), answer(map[string]any{"rows": 3})},
	}

	type cell struct {
		Text string   `json:"text"`
		Tone string   `json:"tone"`
		Num  *float64 `json:"num,omitempty"`
	}
	type row struct {
		Key   string `json:"key"`
		Cells []cell `json:"cells"`
	}
	type column struct {
		Title    string `json:"title"`
		Width    int    `json:"width"`
		Right    bool   `json:"right"`
		Optional bool   `json:"optional"`
	}
	type pane struct {
		Columns []column `json:"columns"`
		Empty   string   `json:"empty"`
		Rows    []row    `json:"rows"`
	}
	toneName := map[tone]string{toneNone: "none", toneDim: "dim", toneGood: "good", toneBad: "bad", toneWarn: "warn"}
	// timeColumns are written by the browser in its own zone, so their text is left out.
	paneOf := func(p tuiPane, timeColumns ...int) pane {
		out := pane{Columns: []column{}, Empty: p.empty, Rows: []row{}}
		for _, c := range p.columns {
			out.Columns = append(out.Columns, column{c.title, c.width, c.right, c.optional})
		}
		for _, r := range p.rows {
			got := row{Key: r.key, Cells: []cell{}}
			for i, c := range r.cells {
				for _, tc := range timeColumns {
					if i == tc && c.numeric {
						c.text = ""
					}
				}
				one := cell{Text: c.text, Tone: toneName[c.tone]}
				if c.numeric {
					one.Num = &c.num
				}
				got.Cells = append(got.Cells, one)
			}
			out.Rows = append(out.Rows, got)
		}
		return out
	}
	decisions := map[string]pane{}
	for name, answers := range decisionCases {
		decisions[name] = paneOf(decisionsPane(answers), 3)
	}
	rawDecisions := map[string][]json.RawMessage{}
	for name, answers := range decisionCases {
		list := []json.RawMessage{}
		for _, a := range answers {
			switch {
			case a == nil:
				list = append(list, json.RawMessage("null"))
			default:
				list = append(list, a)
			}
		}
		rawDecisions[name] = list
	}
	input := map[string]any{"now": now, "records": records, "ideas": ideas, "decisions": rawDecisions}
	expected := map[string]any{
		"windows":     paneOf(windowsPane(records, now, nil), 2, 4),
		"eligibility": eligibilityFixture(func(v forward.Eligibility) any { return windowEligibilityFacts(v) }),
		"gates":       paneOf(gatesPane(records), 3),
		"ideas":       paneOf(ideasPane(registries, runs)),
		"decisions":   decisions,
	}

	for name, value := range map[string]any{"trading-input.json": input, "trading.json": expected} {
		want, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, '\n')
		path := filepath.Join("..", "..", "web", "src", "sections", "testdata", name)
		if os.Getenv("UPDATE_WEB_FIXTURES") != "" {
			if err := os.WriteFile(path, want, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("web/src/sections/testdata/%s is out of date; run UPDATE_WEB_FIXTURES=1 go test -run TestWebTradingFixture ./internal/cli", name)
		}
	}
}

// eligibilityCases are answers from /v1/forward-declarations/{id}/eligibility
// that an opened window or trial reads.
func eligibilityCases() []forward.Eligibility {
	return []forward.Eligibility{
		{DeclarationID: "open", EntryEligible: true, OutcomeOpen: true, QualificationCredit: true},
		{DeclarationID: "holding", OutcomeOpen: true},
		{DeclarationID: "over"},
		{DeclarationID: "exit-due", EntryEligible: true, OutcomeOpen: true, ExitDue: true},
		{DeclarationID: "hold-expired", OutcomeOpen: true, HoldExpired: true},
		{DeclarationID: "entry-only", EntryEligible: true},
	}
}

// eligibilityFixture pairs each case with what of reads from it.
func eligibilityFixture(of func(forward.Eligibility) any) []map[string]any {
	out := []map[string]any{}
	for _, v := range eligibilityCases() {
		out = append(out, map[string]any{"eligibility": v, "facts": of(v)})
	}
	return out
}
