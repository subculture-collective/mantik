package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

// TestWebForwardTrialsFixture writes a listing from /v1/forward-trials and the
// rows forwardTrialsPane and trialAdmissionsPane make of it. The web app's
// tests read both files and expect Trading › Forward trials and Trial
// admissions to give the same rows, order and tones. Run with
// UPDATE_WEB_FIXTURES=1 to rewrite them.
func TestWebForwardTrialsFixture(t *testing.T) {
	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	day := func(days int) time.Time { return now.AddDate(0, 0, days) }
	score := func(v float64) *float64 { return &v }
	trial := func(id, name string, symbols []string, book, sleeve string, admitted, start, end, deadline time.Time, s *float64) forwardtrial.Trial {
		return forwardtrial.Trial{Schema: "mantik-forward-trial-v1", ID: id, RunID: "ftr-2026-12-13-aaaaaaaaaaaa", BookID: book, SetID: "set-" + id, Number: 2, Attempt: 1, Symbol: symbols[0],
			StrategyID: "strat-" + id, Name: name, Symbols: symbols, Definition: json.RawMessage(`{"kind":"fixture"}`), Score: s, Family: "fam", SleeveID: sleeve,
			GateID: "gate-" + id, DeclarationID: "decl-" + id, PlanID: "plan-" + id, WindowStart: start, WindowEnd: end, OutcomeDeadline: deadline, AdmittedAt: admitted}
	}
	holding := &allocation.TargetDecision{Targets: []allocation.WeightTarget{{Asset: "AAPL", Weight: "0.50"}, {Asset: "MSFT", Weight: "0.5"}}}
	listing := service.ForwardTrialListing{
		Trials: []forwardtrial.Trial{
			trial("t-wait", "Momentum", []string{"NVDA"}, "trial-book", "s-wait", day(-1), day(1), day(180), day(194), nil),
			trial("t-run", "  Dip\tbuyer ", []string{"AAPL", "MSFT"}, "trial-book", "s-run", day(-7), day(-6), day(170), day(184), score(0.0625)),
			trial("t-close", "Breakout", []string{"TSLA"}, "trial-book", "s-close", day(-200), day(-190), day(-5), day(9), score(1.5)),
			trial("t-open-orders", "Pullback", []string{"AMD"}, "trial-book", "s-orders", day(-120), day(-110), day(-20), day(-6), nil),
			trial("t-fin", "Mean reversion", []string{"KO", "PEP", "PG"}, "trial-book", "s-fin", day(-300), day(-290), day(-110), day(-96), score(-0.25)),
			trial("t-qual", "Golden cross", []string{"SPY"}, "trial-book", "s-qual", day(-60), day(-59), day(120), day(134), score(3.1415926)),
			trial("t-unknown", "Gap fade", []string{"QQQ"}, "gone-book", "s-unknown", day(-30), day(-29), day(150), day(164), score(0.5)),
			trial("t-nobook", "Orphan", []string{"IWM"}, "unlisted-book", "s-nobook", day(-400), day(-390), day(-210), day(-196), nil),
		},
		Books: map[string]service.ForwardTrialBook{
			"trial-book": {ObservedAt: now, Sleeves: map[string]account.SleeveRecord{
				"s-run":    {Cycles: 4, FirstCycle: day(-6), LastCycle: day(-1), Orders: 6, OpenOrders: 1, Fills: 5, Holdings: map[string]string{"MSFT": "1.0", "AAPL": "3.50"}, Target: holding, Allocation: &allocation.SleeveAllocation{Budget: "1000", Status: "funded"}},
				"s-close":  {Cycles: 120, FirstCycle: day(-190), LastCycle: day(-2), Orders: 80, Fills: 1250, Holdings: map[string]string{"TSLA": "0.000"}, Target: &allocation.TargetDecision{HoldExposure: true}},
				"s-orders": {Cycles: 90, Orders: 70, OpenOrders: 2, Fills: 68, Target: &allocation.TargetDecision{}},
				"s-fin":    {Cycles: 70, Orders: 50, Fills: 50},
				"s-qual":   {Cycles: 40, Orders: 20, Fills: 20, Holdings: map[string]string{"SPY": "12"}, Target: &allocation.TargetDecision{KeepPositions: true, Targets: []allocation.WeightTarget{{Asset: "SPY", Weight: "1"}}}},
			}, Standings: map[string]service.TrialStanding{
				"s-fin":  {Status: "failed", Reason: "forward t below the level", At: day(-95), AlphaT: "0.8", CriticalT: "2.9", ProgrammeTotal: 5},
				"s-qual": {Status: "passed", Reason: "forward t above the level", At: day(-1), AlphaT: "3.5", CriticalT: "2.9", ProgrammeTotal: 5, Promotion: "promoted"},
			}},
			"gone-book": {Unavailable: "book_unreadable"},
		},
		KalshiTrials: []forwardtrial.KalshiTrial{
			kalshiFixtureTrial(strings.Repeat("a", 64), "kalshi-weather-maker-v1", []string{"KXHIGHCHI", "KXHIGHNY"}, day(-10)),
			kalshiFixtureTrial(strings.Repeat("b", 64), "kalshi-longshot-v1", []string{"KXHIGHNY"}, day(-220)),
			kalshiFixtureTrial(strings.Repeat("c", 64), "kalshi-bucket-arb-v1", []string{"KXINX"}, day(-200)),
			kalshiFixtureTrial(strings.Repeat("d", 64), "kalshi-two-sided-v1", []string{"KXHIGHNY"}, day(-185)),
		},
		KalshiStandings: map[string]forwardtrial.KalshiStanding{
			"kft-bbbbbbbbbbbbbbbb": kalshiFixtureStanding(strings.Repeat("b", 64), "failed", "too_few_forward_trades", "", day(-5), nil),
			"kft-cccccccccccccccc": kalshiFixtureStanding(strings.Repeat("c", 64), "passed", "passed", "promoted", day(-2), &forwardtrial.KalshiReview{Day: "2026-12-14", Action: "hold", Reasons: []string{"no_threshold_crossed"}}),
		},
		Runs: []forwardtrial.Run{
			{Schema: "mantik-forward-trial-run-v1", ID: "ftr-2026-12-13-aaaaaaaaaaaa", BookID: "trial-book", At: day(-1), WindowStart: day(1), Leads: 3, Running: 2, Symbols: []string{"AAPL", "MSFT", "NVDA"}, Decisions: []forwardtrial.Decision{
				{SetID: "set-t-wait", Number: 2, Attempt: 1, StrategyID: "strat-t-wait", Symbols: []string{"NVDA"}, Score: score(2.5), Status: forwardtrial.Admitted, Reason: forwardtrial.ReasonAdmitted, TrialID: "t-wait"},
				{SetID: "set-other", Number: 1, Attempt: 2, StrategyID: "strat-other", Symbols: []string{"AMZN"}, Status: forwardtrial.Skipped, Reason: "no room for 1 more stock"},
				{SetID: "set-third", Number: 3, Attempt: 1, StrategyID: "strat-third", Symbols: []string{"GOOG", "META"}, Score: score(0.0625), Status: forwardtrial.Skipped, Reason: "book at 8 running trials"},
			}},
			{Schema: "mantik-forward-trial-run-v1", ID: "ftr-2026-12-12-bbbbbbbbbbbb", BookID: "trial-book", At: day(-2), WindowStart: day(0), Leads: 0, Running: 1, Symbols: nil, Decisions: nil},
		},
	}

	toneName := map[tone]string{toneNone: "none", toneDim: "dim", toneGood: "good", toneBad: "bad", toneWarn: "warn"}
	type cell struct {
		Text string   `json:"text"`
		Tone string   `json:"tone"`
		Num  *float64 `json:"num,omitempty"`
	}
	type row struct {
		Key   string `json:"key"`
		Cells []cell `json:"cells"`
	}
	rows := func(p tuiPane, timeColumn int) []row {
		out := []row{}
		for _, r := range p.rows {
			got := row{Key: r.key}
			for i, c := range r.cells {
				if i == timeColumn { // times are written by the browser in its own zone
					c.text = ""
				}
				one := cell{Text: c.text, Tone: toneName[c.tone]}
				if c.numeric {
					one.Num = &c.num
				}
				got.Cells = append(got.Cells, one)
			}
			out = append(out, got)
		}
		return out
	}
	expected := map[string]any{
		"now":        now,
		"trials":     rows(forwardTrialsPane(nil, listing, now), 5),
		"admissions": rows(trialAdmissionsPane(listing), 0),
		"next":       nextCycleFixture(),
	}

	for name, value := range map[string]any{"forward-trials.json": listing, "forward-trials-rows.json": expected} {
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
			t.Errorf("web/src/sections/testdata/%s is out of date; run UPDATE_WEB_FIXTURES=1 go test -run TestWebForwardTrialsFixture ./internal/cli", name)
		}
	}
}

// kalshiFixtureTrial is a Kalshi trial of identity declared at at.
func kalshiFixtureTrial(identity, label string, series []string, at time.Time) forwardtrial.KalshiTrial {
	id, sleeve := forwardtrial.KalshiIDs(identity)
	end, deadline := forwardtrial.KalshiWindow(at, forwardtrial.KalshiWindowSessions)
	return forwardtrial.KalshiTrial{Schema: forwardtrial.KalshiTrialSchema, ID: id, Venue: forwardtrial.VenueKalshi, BookID: "kalshi-book", SleeveID: sleeve, RecipeIdentity: identity,
		RecipeLabel: label, Recipe: json.RawMessage(`{"kind":"fixture"}`), Series: series, BudgetMicros: forwardtrial.KalshiBudgetMicros, Policy: forwardtrial.KalshiEventPolicy,
		MinimumEvents: 60, WindowSessions: 126, MaximumDrawdown: .3, WindowStart: at, WindowEnd: end, OutcomeDeadline: deadline, DeclaredAt: at}
}

// kalshiFixtureStanding is a concluded Kalshi trial's standing.
func kalshiFixtureStanding(identity, status, reason, promotion string, at time.Time, review *forwardtrial.KalshiReview) forwardtrial.KalshiStanding {
	id, sleeve := forwardtrial.KalshiIDs(identity)
	market, forecast := 0.21, 0.18
	o := forwardtrial.KalshiOutcome{Schema: forwardtrial.KalshiOutcomeSchema, TrialID: id, Venue: forwardtrial.VenueKalshi, BookID: "kalshi-book", SleeveID: sleeve, RecipeIdentity: identity,
		RecipeLabel: "fixture", Status: status, Reason: reason, At: at, Assessment: forwardtrial.KalshiAssessment{Policy: forwardtrial.KalshiEventPolicy, Events: 0, MinimumEvents: 60,
			UnsettledEvents: 1, Mean: 0.0425, SD: 0.2, T: 2.5, CriticalT: 2.326, Level: 0.01, ProgrammeRule: forward.ProgrammeRule, Programme: []string{id}, ProgrammeTotal: 5,
			MaximumDrawdown: 0.125, DrawdownCeiling: 0.3, NetMicros: 81_500_000, FeeMicros: 12_340_000, WindowSessions: 126, CycledSessions: 124,
			Brier: forwardtrial.KalshiBrier{Markets: 70, Market: &market, ForecastMarkets: 40, Forecast: &forecast, MarketOnForecast: &market}, Returns: []forwardtrial.KalshiEventReturn{}}}
	s := forwardtrial.KalshiStanding{Outcome: &o, Promotion: promotion, Review: review}
	if status == "passed" {
		s.PromotedSleeve = forwardtrial.KalshiPromotedSleeveID(identity)
	}
	return s
}

// nextCycleFixture is what an opened trial's "Next cycle" says for each
// standing and eligibility.
func nextCycleFixture() []map[string]any {
	out := []map[string]any{}
	for _, promotion := range []string{"", "promoted", "demoted"} {
		for _, c := range eligibilityFixture(func(v forward.Eligibility) any {
			return trialNextCycle(service.TrialStanding{Promotion: promotion}, v)
		}) {
			c["promotion"] = promotion
			out = append(out, c)
		}
	}
	return out
}
