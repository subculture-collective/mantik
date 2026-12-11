package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/programme"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// syntheticProgramme is a small K = 8 programme over one synthetic asset
// with one spent entry and one runnable entry. The proposer and its citation
// date are set after validation, which would refuse an agent or model without
// an earlier citation. Nothing in it is real data.
func syntheticProgramme(t *testing.T, scoredFrom string, planned int, proposer programme.Proposer, citationDate string) programme.Registry {
	t.Helper()
	long := func(name string, gross float64) programme.Candidate {
		return programme.Candidate{Name: name, Expression: strategyspec.Definition{Name: name, Score: &strategyspec.Expr{Op: "const", Value: 1}, Gross: gross, LongOnly: true}}
	}
	entry := func(n int, name string) programme.Hypothesis {
		return programme.Hypothesis{Number: n, Name: name, Registered: "2023-01-01", Source: "synthetic", Statement: "Synthetic fixture; not a hypothesis about any market.", Citation: programme.Citation{Text: "synthetic"}, Proposer: programme.Proposer{Kind: programme.ProposerOwner}, Universe: programme.Universe{Rule: "one synthetic asset", Symbols: []string{"SPY"}}, Signal: "always long", Cadence: "daily", Benchmark: "the synthetic asset", Neighbours: []programme.Neighbour{{Name: "base", Change: "gross 0.2"}, {Name: "neighbour1", Change: "gross 0.3"}, {Name: "neighbour2", Change: "gross 0.4"}}, Policy: strategygate.PolicyV3, TestWindow: "synthetic", ForwardPlan: "none"}
	}
	spent := entry(1, "spent-one")
	spent.Spent = &programme.Spent{GateID: "spent-one-gate", Family: "spent-family", Policy: strategygate.PolicyV1, Ran: "2023-01-01", Result: "failed", Record: "synthetic"}
	live := entry(2, "synthetic-long")
	live.Gate = &programme.Gate{Account: "cash", Unlevered: true, BaseCost: engine.CostModel{Version: "base", FeeBps: "0", SlippageBps: "0"}, StressCost: engine.CostModel{Version: "stress", FeeBps: "1", SlippageBps: "5"}, Benchmark: strategygate.BenchmarkDeclaration{Name: "synthetic-asset", Components: []strategygate.Component{{Asset: "SPY", Weight: "1"}}, Rebalance: "none"}, Candidates: []programme.Candidate{long("base", .2), long("neighbour1", .3), long("neighbour2", .4)}, Windows: []programme.Window{{Name: "synthetic", Condition: "always", HistoryFrom: "2023-01-02", ScoredFrom: scoredFrom, To: "2024-12-31", PlannedSessions: planned, Power: backtest.DeclaredPower(planned, 8)}}}
	r := programme.Registry{Programme: "synthetic-programme", Version: 1, Decided: "2023-01-01", K: 8, Family: "synthetic-programme", Policy: strategygate.PolicyV3, Lag: 5, CashSeries: "DTB3", DailyReturnBound: "0.25", Hypotheses: []programme.Hypothesis{spent, live}}
	raw, _ := json.Marshal(r)
	r, err := programme.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	r.Hypotheses[1].Proposer, r.Hypotheses[1].Citation.Date = proposer, citationDate
	return r
}

// programmeFixture retains synthetic bars for one asset over 320 weekdays
// from 2023-01-02, received later in one chunk, with synthetic cash rates.
func programmeFixture(t *testing.T, skip string) (*storage.Memory, []string, time.Time) {
	t.Helper()
	at := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	calendar := []string{}
	bars := []storage.DailyBar{}
	for day := time.Date(2023, 1, 2, 0, 0, 0, 0, time.UTC); len(calendar) < 320; day = day.AddDate(0, 0, 1) {
		if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			continue
		}
		date := day.Format(time.DateOnly)
		calendar = append(calendar, date)
		if date == skip {
			continue
		}
		p := fmt.Sprint(100 + len(calendar)%7 + len(calendar)/10)
		bars = append(bars, storage.DailyBar{AssetID: walkForwardAsset, Symbol: "SPY", Date: date, Open: p, High: p, Low: p, Close: p, VWAP: p, Volume: 1000, TradeCount: 1, PublishedAt: at, ObservedAt: at, AvailableAt: at})
	}
	s := storage.NewMemory()
	if _, e := s.RecordDailyBars(context.Background(), bars); e != nil {
		t.Fatal(e)
	}
	retainSyntheticCash(t, s, "2022-11-01", calendar[len(calendar)-1], at)
	return s, calendar, at
}

func programmeInput(at time.Time, calendar []string) programme.RunInput {
	plan := backtest.TradeabilityPlan{Account: account.Cash, Requirements: []backtest.TradeRequirement{{Asset: walkForwardAsset, Quantity: "1", Price: "100", Fee: "0"}}, FixedReserve: "0", MaximumCents: 1000000, MarksAt: time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)}
	return programme.RunInput{Hypothesis: "synthetic-long", Window: "synthetic", AsOf: at.Add(time.Hour), PublicationRule: marketdata.AlpacaSIPDaily2015NY, Calendar: calendar, Balance: "2000", AssetIDs: map[string]string{"SPY": walkForwardAsset}, Minimum: map[string]backtest.TradeabilityPlan{"base": plan, "neighbour1": plan, "neighbour2": plan}}
}

func TestProgrammeRunsAnEntryOnceAndRecordsTheResult(t *testing.T) {
	ctx := context.Background()
	s, calendar, at := programmeFixture(t, "")
	reg := syntheticProgramme(t, "2023-02-01", 299, programme.Proposer{Kind: programme.ProposerOwner}, "")
	in := programmeInput(at, calendar)
	pages := actionPages(calendar, at, nil)
	report, err := programmeRun(ctx, s, s, pages, reg, in)
	if err != nil {
		t.Fatal(err)
	}
	d := report.WalkForward.Gate.Declaration
	if report.Run.Outcome == nil || report.Decision == nil || report.Run.Outcome.Status != report.Decision.Status || report.Run.GateID != "synthetic-programme-synthetic-long" || report.Run.Window != "synthetic" || report.Run.RegistryVersion != 1 || report.Run.EntrySHA256 != reg.Hypotheses[1].Digest() {
		t.Fatal("run record", report.Run, report.Decision)
	}
	// The registered hypothesis, not the input, fixes the family, policy,
	// K, lag and benchmark; the first scored session is February's first.
	if d.Family != reg.Family || d.Policy != strategygate.PolicyV3 || d.Pooled == nil || d.Pooled.K != 8 || d.Pooled.Lag != 5 || d.Calendar[d.Pooled.Warmup] != "2023-02-01" || d.Pooled.Benchmark.Name != "synthetic-asset" || d.Pooled.Power != backtest.DeclaredPower(len(d.Calendar)-d.Pooled.Warmup, 8) {
		t.Fatal("declaration", d.Family, d.Policy, d.Pooled)
	}
	if report.Decision.Status != "passed" && report.Decision.Status != "failed" {
		t.Fatal("decision", report.Decision.Status)
	}
	// A second run is refused before any bar is read, and nothing changes.
	again, err := programmeRun(ctx, s, s, pages, reg, in)
	if !errors.Is(err, storage.ErrProgrammeRunExists) || !again.Run.ClaimedAt.IsZero() {
		t.Fatal("second run", err)
	}
	// Even a direct claim with another window is refused.
	if _, err = s.ClaimProgrammeRun(ctx, storage.ProgrammeRun{Programme: reg.Programme, Hypothesis: "synthetic-long", RegistryVersion: 2, EntrySHA256: strings.Repeat("c", 64), Window: "other", GateID: "other-gate", ClaimedAt: time.Now()}); !errors.Is(err, storage.ErrProgrammeRunExists) {
		t.Fatal("second claim", err)
	}
	runs, err := s.ProgrammeRuns(ctx, reg.Programme)
	if err != nil || len(runs) != 1 || runs[0].Outcome.Status != report.Decision.Status {
		t.Fatal(runs, err)
	}
	v, err := showProgramme(ctx, s, reg, "")
	if err != nil || v.Budget.Spent != 1 || v.Budget.Ran != 1 || v.Budget.Open != 6 || len(v.Runs) != 1 {
		t.Fatal("budget", v.Budget, err)
	}
}

func TestProgrammeRefusesBeforeClaiming(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		reg    func(*testing.T) programme.Registry
		input  func(*programme.RunInput)
		skip   string
		reason string
	}{
		"spent entry": {func(t *testing.T) programme.Registry {
			return syntheticProgramme(t, "2023-02-01", 299, programme.Proposer{Kind: programme.ProposerOwner}, "")
		}, func(in *programme.RunInput) { in.Hypothesis = "spent-one" }, "", "is spent"},
		"agent without citation date": {func(t *testing.T) programme.Registry {
			return syntheticProgramme(t, "2023-02-01", 299, programme.Proposer{Kind: programme.ProposerAgent}, "")
		}, nil, "", "no citation dated before"},
		"model cited inside the window": {func(t *testing.T) programme.Registry {
			return syntheticProgramme(t, "2023-02-01", 299, programme.Proposer{Kind: programme.ProposerModel, Model: "synthetic-model"}, "2023-03-01")
		}, nil, "", "no citation dated before"},
		"on hold": {func(t *testing.T) programme.Registry {
			r := syntheticProgramme(t, "2023-02-01", 299, programme.Proposer{Kind: programme.ProposerOwner}, "")
			r.Hypotheses[1].Hold = "synthetic reason"
			return r
		}, nil, "", "is on hold: synthetic reason"},
		"unregistered": {func(t *testing.T) programme.Registry {
			return syntheticProgramme(t, "2023-02-01", 299, programme.Proposer{Kind: programme.ProposerOwner}, "")
		}, func(in *programme.RunInput) { in.Hypothesis = "other" }, "", "not registered"},
		// A coverage gap is refused by the computed source review, before
		// the claim, so the hypothesis can still run once the data is fixed.
		"coverage gap": {func(t *testing.T) programme.Registry {
			return syntheticProgramme(t, "2023-02-01", 299, programme.Proposer{Kind: programme.ProposerOwner}, "")
		}, nil, "2023-06-14", "2023-06-14 missing"},
	} {
		t.Run(name, func(t *testing.T) {
			s, calendar, at := programmeFixture(t, c.skip)
			reg := c.reg(t)
			in := programmeInput(at, calendar)
			if c.input != nil {
				c.input(&in)
			}
			_, err := programmeRun(ctx, s, s, actionPages(calendar, at, nil), reg, in)
			if err == nil || !strings.Contains(err.Error(), c.reason) {
				t.Fatal("refusal", err)
			}
			if runs, _ := s.ProgrammeRuns(ctx, reg.Programme); len(runs) != 0 {
				t.Fatal("refused run was claimed", runs)
			}
			if n, _ := s.StrategyTrialSearchTotal(ctx, reg.Family); n != 0 {
				t.Fatal("refused run registered attempts", n)
			}
		})
	}
}

func TestProgrammeShowPrintsTheRegistry(t *testing.T) {
	var out bytes.Buffer
	if err := runProgramme(context.Background(), []string{"--action", "show", "--hypothesis", "trend5-sma210"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	var v struct {
		Budget programme.Budget
		Entry  programme.Hypothesis
	}
	if err := json.Unmarshal(out.Bytes(), &v); err != nil || v.Budget.K != 8 || v.Budget.Spent != 2 || v.Entry.Name != "trend5-sma210" {
		t.Fatal(v, err)
	}
	for _, args := range [][]string{{"--action", "run"}, {"--action", "rerun"}, {"--action", "show", "--input", "x.json"}, {"--action", "run", "--database-env", "MANTIK_UNSET_FOR_TEST", "--input", "x", "--actions-journal", "y"}} {
		if err := runProgramme(context.Background(), args, &out, &out); err == nil {
			t.Error("accepted", args)
		}
	}
}
