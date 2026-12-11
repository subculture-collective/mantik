package programme

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// RunInput holds the data facts a run needs that are not part of the
// hypothesis: which retained assets carry the registered symbols, the read
// clock and publication rule of the retained bars, the exchange calendar,
// the gate capital and each candidate's minimum trade plan.
type RunInput struct {
	Hypothesis      string    `json:"hypothesis"`
	Window          string    `json:"window"`
	AsOf            time.Time `json:"as_of"`
	PublicationRule string    `json:"publication_rule"`
	// Calendar is the exchange's session dates covering the window and its
	// warm-up, such as the provider's market calendar.
	Calendar []string                             `json:"calendar"`
	Balance  string                               `json:"balance"`
	AssetIDs map[string]string                    `json:"asset_ids"`
	Minimum  map[string]backtest.TradeabilityPlan `json:"minimum"`
}

// Symbols lists every symbol a hypothesis reads: its universe and its
// benchmark components, sorted and distinct.
func (h Hypothesis) Symbols() []string {
	out := slices.Clone(h.Universe.Symbols)
	if h.Gate != nil {
		for _, c := range h.Gate.Benchmark.Components {
			out = append(out, c.Asset)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Calendar picks the window's sessions from the exchange calendar: the
// warm-up, then every session from the first scored session to To. The gate's
// coverage check then refuses any session without a retained bar.
//
// Without HistoryFrom, the first scored session is the first month start on
// or after ScoredFrom, in ScoredFrom's month, and the warm-up must lie before
// it; the warm-up never moves the start. With HistoryFrom, the calendar
// starts there and the first scored session is the first month start on or
// after ScoredFrom that has the warm-up before it.
func Calendar(w Window, warmup int, sessions []string) ([]string, error) {
	all := []string{}
	for i, d := range sessions {
		if !date(d) || i > 0 && d <= sessions[i-1] {
			return nil, errors.New("exchange calendar must hold ordered unique dates")
		}
		if d <= w.To && (w.HistoryFrom == "" || d >= w.HistoryFrom) {
			all = append(all, d)
		}
	}
	for i := 1; i < len(all); i++ {
		if all[i] < w.ScoredFrom || all[i][:7] == all[i-1][:7] {
			continue
		}
		if w.HistoryFrom == "" && all[i][:7] != w.ScoredFrom[:7] {
			break
		}
		if i >= warmup {
			return all[i-warmup:], nil
		}
		if w.HistoryFrom == "" {
			break
		}
	}
	return nil, fmt.Errorf("window %s has no month start from %s with %d warm-up sessions before it", w.Name, w.ScoredFrom, warmup)
}

// RunBinding resolves a registered hypothesis for a non-gate consumer (the
// research desk, the model analyst): the entry must exist, be runnable (not
// spent) and satisfy the historical-test citation rule against its first
// declared window. It returns the entry and the programme budget given the
// names that already ran. It grants nothing and spends nothing.
func (r Registry) RunBinding(hypothesis string, ran []string) (Hypothesis, Budget, error) {
	h, err := r.Hypothesis(hypothesis)
	if err != nil {
		return Hypothesis{}, Budget{}, err
	}
	if h.Gate == nil {
		return Hypothesis{}, Budget{}, HistoricalTest(h, Window{})
	}
	if err := HistoricalTest(h, h.Gate.Windows[0]); err != nil {
		return Hypothesis{}, Budget{}, err
	}
	return h, r.Budget(ran), nil
}

// DeskRun validates one research-desk run of a registered hypothesis under
// the programme's one-shot rule: the entry must bind (RunBinding), must not
// have run already, and the programme budget must still have an open slot.
// The caller claims the run (ClaimProgrammeRun) before launching the desk so
// a crash spends the slot exactly once, as in a gate run.
func (r Registry) DeskRun(hypothesis string, ran []string) (Hypothesis, Budget, error) {
	h, budget, err := r.RunBinding(hypothesis, ran)
	if err != nil {
		return Hypothesis{}, Budget{}, err
	}
	if slices.Contains(ran, hypothesis) {
		return Hypothesis{}, Budget{}, fmt.Errorf("hypothesis %s already ran in programme %s", hypothesis, r.Programme)
	}
	if budget.Open <= 0 {
		return Hypothesis{}, Budget{}, fmt.Errorf("programme %s budget is exhausted (%d spent, %d ran)", r.Programme, budget.Spent, budget.Ran)
	}
	return h, budget, nil
}

// WalkForward turns a registered hypothesis into its one backtest-gate-v3
// walk-forward input. Everything about the hypothesis comes from the
// registry; the run input supplies only data facts. It refuses a spent
// entry, an agent or model entry without a citation dated before the window,
// and retained assets whose symbol differs from the registered one.
func WalkForward(r Registry, h Hypothesis, in RunInput, retained map[string][]storage.DailyBar) (backtest.WalkForwardGate, error) {
	var g backtest.WalkForwardGate
	if in.Hypothesis != h.Name || h.Gate == nil {
		return g, fmt.Errorf("run input names %s, not a runnable entry %s", in.Hypothesis, h.Name)
	}
	w, err := h.Gate.Window(in.Window)
	if err != nil {
		return g, err
	}
	if err := HistoricalTest(h, w); err != nil {
		return g, err
	}
	symbols := h.Symbols()
	if len(in.AssetIDs) != len(symbols) {
		return g, errors.New("run input must map exactly the registered symbols to retained asset IDs")
	}
	for _, s := range symbols {
		id := in.AssetIDs[s]
		bars := retained[id]
		if id == "" || len(bars) == 0 {
			return g, fmt.Errorf("no retained bars for %s", s)
		}
		// Tickers are reused, so the retained asset must carry the symbol on
		// its latest bar in the window.
		last := ""
		for _, b := range bars {
			if b.Date <= w.To {
				last = b.Symbol
			}
		}
		if last != s {
			return g, fmt.Errorf("retained asset for %s carries symbol %q", s, last)
		}
	}
	warmup, err := h.Gate.warmup(len(h.Universe.Symbols))
	if err != nil {
		return g, err
	}
	calendar, err := Calendar(w, warmup, in.Calendar)
	if err != nil {
		return g, err
	}
	id := r.GateID(h)
	bench := h.Gate.Benchmark
	bench.Components = slices.Clone(bench.Components)
	for i := range bench.Components {
		bench.Components[i].Asset = in.AssetIDs[bench.Components[i].Asset]
	}
	assets := []string{}
	for _, s := range h.Universe.Symbols {
		assets = append(assets, in.AssetIDs[s])
	}
	g = backtest.WalkForwardGate{ID: id, Family: r.Family, ExperimentID: id, BaseCandidate: h.Neighbours[0].Name, Account: h.Gate.Account, Balance: in.Balance, Benchmark: "declared", Unlevered: h.Gate.Unlevered, Assets: assets, AsOf: in.AsOf, PublicationRule: in.PublicationRule, Calendar: calendar, DailyReturnBound: r.DailyReturnBound, BaseCost: h.Gate.BaseCost, StressCost: h.Gate.StressCost, Policy: strategygate.PolicyV3, Pooled: &backtest.PooledInput{Warmup: warmup, Lag: r.Lag, K: r.K, Benchmark: bench}, CashSeries: r.CashSeries}
	if rate := h.Gate.BorrowRate; rate != "" {
		g.BorrowRates = map[string]string{}
		for _, a := range assets {
			g.BorrowRates[a] = rate
		}
	}
	g.FinancingRate = h.Gate.FinancingRate
	if len(in.Minimum) != len(h.Gate.Candidates) {
		return backtest.WalkForwardGate{}, errors.New("run input needs one minimum plan per candidate")
	}
	for _, c := range h.Gate.Candidates {
		plan, ok := in.Minimum[c.Name]
		if !ok {
			return backtest.WalkForwardGate{}, fmt.Errorf("no minimum plan for %s", c.Name)
		}
		def := c.Expression
		g.Candidates = append(g.Candidates, backtest.WalkForwardCandidate{Name: c.Name, Expression: &def, Minimum: plan})
	}
	return g, nil
}
