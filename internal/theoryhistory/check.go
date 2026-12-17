// Package theoryhistory runs the quick history check of a kept theory
// (research loop step 3). The check runs the theory through the engine on
// stored daily bars, at base and stress costs and with its windows halved and
// doubled, and keeps it as a lead or drops it.
//
// It is a filter, not evidence. Nothing it records counts toward
// qualification, and it cannot place an order, size a position or start a
// forward trial. Every engine run is recorded as an unqualified historical
// trial in the registry family Family, so later checks are discounted for it.
package theoryhistory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/executioncost"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

const (
	// Family is the registry family of every run the check makes.
	Family = "theory-check"
	// EvidenceClass marks the runs as history that earns no qualification.
	EvidenceClass = "historical_market_unqualified"
	// HistoryYears is how far before the latest session the check reads.
	HistoryYears = 5
	// MinSessions is the fewest decision sessions a base run may have after
	// the spec's warm-up: about six months.
	MinSessions = 126
	// AfterCutoffSessions is how many sessions after the proposer's training
	// cutoff the check needs before a loss there drops the theory.
	AfterCutoffSessions = 60
	// DefaultCash is the opening cash of every run: about 1% of the paper
	// account, the most one forward trial may have.
	DefaultCash = "1000"
	// BarRule says which bars the check reads and when it assumes they were
	// known. Stored bars carry their fetch time, which is years after their
	// session for a backfilled bar; the check does not rewrite them.
	BarRule = "latest stored revision of each bar, assumed known at 20:15 New York on its session (the " + marketdata.AlpacaSIPDaily2015NY + " clock); stored bars are not changed"
	// ActionRule says how splits and dividends are read.
	ActionRule = "Alpaca splits and cash dividends read at check time, known at 09:30 New York on the ex-date (" + backtest.ActionRuleExDateOpen + "); a dividend without a pay date gets one by " + backtest.PayDateRuleMedianLag + ", merger holder roles v2"
)

// StressCost is the harsher cost the stress run pays: 20 basis points of
// slippage a side instead of 5.
var StressCost = executioncost.Model{Version: engine.DefaultCost.Version, FeeBps: "0", SlippageBps: "20"}

// Asset is one stock the theory trades and the Alpaca asset its bars are
// stored under.
type Asset struct {
	Symbol  string
	AssetID string
}

// Input is everything one check reads. Bars hold each asset's latest stored
// revisions; Pages the corporate-action responses read for its tickers by
// ReadAt. Tallies are the earlier checks whose base run started.
type Input struct {
	proofs       map[string]backtest.DistributionProof
	dryRun       bool
	correctionID string
	Set          theory.Summary
	Number       int
	Attempt      int
	Assets       []Asset
	Bars         map[string][]storage.DailyBar
	Pages        []alpacarecord.CorporateActionSnapshot
	ReadAt       time.Time
	// Last is the latest session whose bars are complete.
	Last    string
	Cash    string
	Tallies []theory.CheckTally
	// Requests, BarsInserted and BarsCorrected describe the reads made for
	// this check; they are recorded as they are.
	Requests      int
	BarsInserted  int
	BarsCorrected int
	StartedAt     time.Time
	// Unreadable, when set, says why the check's data could not be read;
	// the check is then recorded as failed without a run.
	Unreadable string
	// Repeats, when set, names an earlier theory with the same rule on the
	// same stocks, and Repeat says why this one repeats it. The check is
	// then recorded as dropped without a read or a run.
	Repeats *theory.Ref
	Repeat  string
}

// Check runs the history check of one kept theory and returns its record:
// a lead, a dropped theory, or a check that failed and says why. It returns
// an error only when ctx ends, so a stopped service records nothing.
func Check(ctx context.Context, store strategytrial.Store, in Input, now func() time.Time) (theory.Check, error) {
	c := theory.Check{Schema: theory.CheckSchema, SetID: in.Set.ID, Number: in.Number, Attempt: in.Attempt, Symbol: in.Set.Symbol, StartedAt: in.StartedAt, Repeats: in.Repeats,
		Inputs: theory.CheckInputs{Assets: []theory.CheckAsset{}, Cash: in.Cash, Account: string(account.Cash), Unlevered: true, BaseCost: engine.DefaultCost, StressCost: StressCost,
			BarRule: BarRule, ActionRule: ActionRule, EngineVersion: engine.Version, Family: Family, Trials: []string{},
			Requests: in.Requests, BarsInserted: in.BarsInserted, BarsCorrected: in.BarsCorrected}}
	if in.Number >= 1 && in.Number <= len(in.Set.Theories) {
		t := in.Set.Theories[in.Number-1]
		c.StrategyID, c.Name, c.Inputs.Warmup = t.StrategyID, t.Name, t.Warmup
	}
	if cutoff, ok := theory.TrainingCutoff(in.Set.Proposer.Model); ok {
		c.Inputs.Cutoff = &cutoff
		c.Inputs.CutoffNote = fmt.Sprintf("%s's training data ends %s (published as %s); sessions after %s are reported apart", cutoff.Model, cutoff.LastDay, cutoff.Published, cutoff.LastDay)
	} else {
		model := in.Set.Proposer.Model
		if model == "" {
			model = "the provider's default model"
		}
		c.Inputs.CutoffNote = "cutoff unknown for " + model + ": every result counts as before the cutoff, so the model may have seen all of it"
	}
	for _, a := range in.Assets {
		row := theory.CheckAsset{Symbol: a.Symbol, AssetID: a.AssetID}
		c.Inputs.Assets = append(c.Inputs.Assets, row)
	}
	status, reason, err := run(ctx, store, in, &c)
	if err != nil && ctx.Err() != nil {
		return theory.Check{}, ctx.Err()
	}
	if err != nil {
		status, reason = theory.Failed, "the check could not run: "+err.Error()
	}
	c.Status, c.Reason = status, clip(reason, 600)
	if c.Status != theory.Dropped {
		c.Repeats, c.DataDrop = nil, false
	}
	if c.Status == theory.Lead {
		c.Score = c.Results.Deflated.Value
	}
	c.CheckedAt = now().UTC()
	if c.CheckedAt.Before(c.StartedAt) {
		c.CheckedAt = c.StartedAt
	}
	return c, nil
}

// run fills the check and returns its outcome. An error means the check
// failed; a drop is an outcome, not an error.
func run(ctx context.Context, store strategytrial.Store, in Input, c *theory.Check) (string, string, error) {
	if store == nil || in.Number < 1 || in.Number > len(in.Set.Theories) || in.Set.Theories[in.Number-1].Status != theory.Kept {
		return "", "", errors.New("the theory is not a kept theory")
	}
	if in.Repeats != nil {
		if in.Repeat == "" {
			return "", "", errors.New("a repeat needs its reason")
		}
		return theory.Dropped, in.Repeat, nil
	}
	if in.Unreadable != "" {
		return "", "", errors.New("its data could not be read: " + in.Unreadable)
	}
	t := in.Set.Theories[in.Number-1]
	def, err := definition(t.Spec)
	if err != nil {
		return "", "", err
	}
	if len(in.Assets) != len(t.Symbols) {
		return "", "", errors.New("every stock the theory trades needs an asset")
	}
	unlisted := []string{}
	for _, a := range in.Assets {
		if a.AssetID == "" {
			unlisted = append(unlisted, a.Symbol)
		}
	}
	if len(unlisted) > 0 {
		c.DataDrop = true
		return theory.Dropped, strings.Join(unlisted, ", ") + " is not an active, tradable US stock on a listed exchange in Alpaca's asset list", nil
	}
	data, err := prepare(in, c)
	if err != nil {
		return "", "", err
	}
	if data.drop != "" {
		c.DataDrop = true
		return theory.Dropped, data.drop, nil
	}
	base, err := spec.CompileFor(def, len(in.Assets))
	if err != nil {
		return "", "", fmt.Errorf("its spec no longer compiles: %w", err)
	}
	if id, err := base.Spec().ID(); err != nil || id != t.StrategyID {
		return "", "", errors.New("its spec compiles to another strategy than the one kept")
	}
	first := len(data.calendar) - data.sessions(base.Spec().Warmup)
	c.Inputs.From, c.Inputs.Sessions = data.calendar[first], len(data.calendar)-first
	if c.Inputs.Sessions < MinSessions {
		c.DataDrop = true
		return theory.Dropped, fmt.Sprintf("its stocks have %d sessions after the spec's %d-session warm-up; the check needs %d", max(0, c.Inputs.Sessions), base.Spec().Warmup, MinSessions), nil
	}
	if in.dryRun {
		return "ready", "", nil
	}
	results := &theory.CheckResults{Neighbours: []theory.Run{}, Years: []theory.Year{}}
	c.Results = results
	stamp := in.StartedAt.UTC().Format("20060102T150405Z")
	if in.correctionID != "" {
		stamp = "corr-" + in.correctionID[:20]
	}
	trialID := func(role string) string { return fmt.Sprintf("tc-%s-%d-%s-%s", in.Set.ID, in.Number, stamp, role) }
	runOne := func(role, change string, s *spec.Compiled, cost executioncost.Model, parents []string) (theory.Run, []float64, []string, error) {
		r := theory.Run{Role: role, Change: change, TrialID: trialID(role), SlippageBps: cost.SlippageBps}
		r.StrategyID, _ = s.Spec().ID()
		from := len(data.calendar) - data.sessions(s.Spec().Warmup)
		experiment, _ := json.Marshal(map[string]any{"check": theory.CheckSchema, "theory_set": in.Set.ID, "theory": in.Number, "attempt": in.Attempt, "role": role})
		// Unlevered, as the research desk runs: buys are clipped to settled
		// cash after costs, so a fully invested target can still pay its
		// slippage. A short target stops the run.
		cfg := engine.Config{Strategy: s, Source: data.source, Assets: data.assets, Start: engine.DecisionClock(data.calendar[from]), End: data.end,
			InitialCash: in.Cash, Cost: cost, Account: account.Cash, Unlevered: true}
		c.Inputs.Trials = append(c.Inputs.Trials, r.TrialID)
		result, err := engine.RunTrial(ctx, cfg, store, engine.Trial{ID: r.TrialID, Family: Family, DataSHA256: c.Inputs.DataSHA256, EvidenceClass: EvidenceClass, Parents: parents, Experiment: experiment})
		if shorted(err) {
			return r, nil, nil, errShort
		}
		if err != nil {
			return r, nil, nil, fmt.Errorf("its %s run failed: %w", role, err)
		}
		returns, dates, err := measure(result, &r)
		return r, returns, dates, err
	}
	baseRun, returns, dates, err := runOne("base", "", base, engine.DefaultCost, nil)
	results.Base = baseRun
	if errors.Is(err, errShort) {
		c.Results = nil
		return theory.Dropped, "its base run asked for a short position, which the check's cash account cannot hold", nil
	}
	if err != nil {
		return "", "", err
	}
	score(results, returns, dates, c.Inputs.Cutoff, in.Set.ID, in.Number, in.Tallies)
	if baseRun.Fills == 0 {
		return theory.Dropped, "its base run never traded", nil
	}
	if baseRun.CashDays >= baseRun.Sessions {
		return theory.Dropped, fmt.Sprintf("it never held a position at a $%s budget", in.Cash), nil
	}
	parents := []string{baseRun.TrialID}
	results.Stress, _, _, err = runOne("stress", fmt.Sprintf("%s basis points of slippage a side instead of %s", StressCost.SlippageBps, engine.DefaultCost.SlippageBps), base, StressCost, parents)
	if errors.Is(err, errShort) {
		return theory.Dropped, "its stress run asked for a short position, which the check's cash account cannot hold", nil
	}
	if err != nil {
		return "", "", err
	}
	seen := []string{t.StrategyID}
	for _, n := range neighbours(def) {
		r := theory.Run{Role: n.role, Change: n.change}
		s, err := spec.CompileFor(n.def, len(in.Assets))
		if err != nil {
			r.Skipped = "it does not compile: " + clip(err.Error(), 200)
			results.Neighbours = append(results.Neighbours, r)
			continue
		}
		id, _ := s.Spec().ID()
		if slices.Contains(seen, id) {
			r.Skipped = "it is the same strategy as the theory or another neighbour"
			results.Neighbours = append(results.Neighbours, r)
			continue
		}
		seen = append(seen, id)
		if data.sessions(s.Spec().Warmup) < MinSessions {
			r.StrategyID, r.Skipped = id, fmt.Sprintf("its %d-session warm-up leaves fewer than %d sessions", s.Spec().Warmup, MinSessions)
			results.Neighbours = append(results.Neighbours, r)
			continue
		}
		r, _, _, err = runOne(n.role, n.change, s, engine.DefaultCost, parents)
		if errors.Is(err, errShort) {
			r.Skipped, err = "it stopped when it asked for a short position, which a cash account cannot hold", nil
		}
		results.Neighbours = append(results.Neighbours, r)
		if err != nil {
			return "", "", err
		}
	}
	return outcome(*results, c.Inputs.Cutoff, in.Cash)
}

// errShort is a run that stopped on a short target.
var errShort = errors.New("a short target")

// shorted reports whether an unlevered run stopped because the strategy asked
// for a short position. Spec gross is at most one, so that is the only target
// an unlevered run refuses.
func shorted(err error) bool {
	return errors.Is(err, engine.ErrInvalidConfig) && strings.Contains(err.Error(), "unlevered short target")
}

// outcome drops a theory that loses after costs, at the stress cost, or after
// the proposer's training cutoff, and keeps the rest as leads.
func outcome(r theory.CheckResults, cutoff *theory.Cutoff, cash string) (string, string, error) {
	switch {
	case !positive(r.Base.NetReturn):
		return theory.Dropped, "it lost " + pct(r.Base.NetReturn) + " after costs over the whole window", nil
	case !positive(r.Stress.NetReturn):
		return theory.Dropped, fmt.Sprintf("at %s basis points of slippage it returned %s", StressCost.SlippageBps, pct(r.Stress.NetReturn)), nil
	case cutoff != nil && r.AfterCutoff.Sessions >= AfterCutoffSessions && !positive(r.AfterCutoff.NetReturn):
		return theory.Dropped, fmt.Sprintf("after the proposer's training cutoff (%s) it returned %s over %d sessions", cutoff.LastDay, pct(r.AfterCutoff.NetReturn), r.AfterCutoff.Sessions), nil
	}
	why := fmt.Sprintf("it returned %s after costs and %s at the stress cost", pct(r.Base.NetReturn), pct(r.Stress.NetReturn))
	switch {
	case cutoff == nil:
		why += "; the proposer's training cutoff is unknown"
	case r.AfterCutoff.Sessions < AfterCutoffSessions:
		why += fmt.Sprintf("; only %d sessions come after the training cutoff", r.AfterCutoff.Sessions)
	default:
		why += fmt.Sprintf("; after the training cutoff it returned %s", pct(r.AfterCutoff.NetReturn))
	}
	return theory.Lead, why + ". A lead passed a filter on history and nothing more", nil
}

// definition reads a kept theory's spec.
func definition(raw json.RawMessage) (spec.Definition, error) {
	var d spec.Definition
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&d); err != nil {
		return d, fmt.Errorf("its spec is not a strategy definition: %w", err)
	}
	return d, nil
}

// prepared is the in-memory data every run of one check reads.
type prepared struct {
	source   backtest.GateSource
	assets   []string
	calendar []string
	end      time.Time
	drop     string
}

// sessions is how many calendar sessions remain after warmup sessions.
func (p prepared) sessions(warmup int) int { return len(p.calendar) - min(len(p.calendar), warmup) }

// prepare reads each asset's bars from HistoryYears before the last session,
// gives them the 20:15 New York clock, adjusts them for the splits and
// dividends in the pages and builds the source every run reads. It sets the
// check's inputs as it goes.
func prepare(in Input, c *theory.Check) (prepared, error) {
	out := prepared{source: backtest.GateSource{Series: map[string][]marketdata.AdjustedBar{}, Applied: map[string][]marketdata.CorporateAction{}, Symbols: map[string]string{}}}
	last, err := time.Parse(time.DateOnly, in.Last)
	if err != nil {
		return out, errors.New("no latest session")
	}
	from := last.AddDate(-HistoryYears, 0, 0).Format(time.DateOnly)
	window := map[string][]storage.DailyBar{}
	tickers := map[string][]string{}
	historyFrom := ""
	for i, a := range in.Assets {
		bars := []storage.DailyBar{}
		for _, b := range in.Bars[a.AssetID] {
			if b.AssetID != a.AssetID || b.Date < from || b.Date > in.Last {
				continue
			}
			clock, err := marketdata.PublicationClock(marketdata.AlpacaSIPDaily2015NY, b.Date)
			if err != nil {
				return out, err
			}
			b.PublishedAt, b.ObservedAt, b.AvailableAt = clock, clock, clock
			bars = append(bars, b)
			if !slices.Contains(tickers[a.AssetID], b.Symbol) {
				tickers[a.AssetID] = append(tickers[a.AssetID], b.Symbol)
			}
		}
		if !slices.Contains(tickers[a.AssetID], a.Symbol) {
			tickers[a.AssetID] = append(tickers[a.AssetID], a.Symbol)
		}
		slices.SortFunc(bars, func(x, y storage.DailyBar) int { return strings.Compare(x.Date, y.Date) })
		row := &c.Inputs.Assets[i]
		row.Bars = len(bars)
		if len(bars) == 0 {
			return out, fmt.Errorf("no stored bars for %s since %s", a.Symbol, from)
		}
		row.First, row.Last = bars[0].Date, bars[len(bars)-1].Date
		historyFrom = max(historyFrom, row.First)
		window[a.AssetID] = bars
		out.assets = append(out.assets, a.AssetID)
	}
	slices.Sort(out.assets)
	if len(slices.Compact(slices.Clone(out.assets))) != len(out.assets) {
		return out, errors.New("two stocks share an asset")
	}
	c.Inputs.HistoryFrom, c.Inputs.To = historyFrom, in.Last
	start, _ := time.Parse(time.DateOnly, historyFrom)
	for day := start; !day.After(last); day = day.AddDate(0, 0, 1) {
		if exchangecalendar.Session(day) {
			out.calendar = append(out.calendar, day.Format(time.DateOnly))
		}
	}
	if len(out.calendar) == 0 {
		return out, errors.New("no exchange session in the window")
	}
	actions, coverage, err := backtest.HistoryActionsWithProof(out.calendar, tickers, in.Pages, in.ReadAt, in.proofs)
	if err != nil {
		return out, fmt.Errorf("corporate actions: %w", err)
	}
	for _, a := range coverage.Assets {
		c.Inputs.Splits += a.Splits
		c.Inputs.Dividends += a.Dividends
		if len(a.Refused) > 0 {
			r := a.Refused[0]
			out.drop = fmt.Sprintf("%s has a %s on %s that the check cannot adjust for (%s)", strings.Join(a.Symbols, "/"), strings.ReplaceAll(r.Kind, "_", " "), r.ExDate, strings.ReplaceAll(r.Reason, "_", " "))
		}
	}
	if out.drop != "" {
		return out, nil
	}
	if !coverage.Complete {
		return out, errors.New("the corporate actions read do not cover every session")
	}
	digest, err := json.Marshal(struct {
		BarRule    string
		ActionRule string
		ReadAt     time.Time
		Calendar   []string
		Assets     []Asset
		Bars       map[string][]storage.DailyBar
		Actions    map[string][]marketdata.CorporateAction
	}{BarRule, ActionRule, in.ReadAt.UTC(), out.calendar, in.Assets, window, actions})
	if err != nil {
		return out, err
	}
	sum := sha256.Sum256(digest)
	c.Inputs.DataSHA256 = hex.EncodeToString(sum[:])
	for _, a := range in.Assets {
		series, err := marketdata.Adjust(a.AssetID, window[a.AssetID], actions[a.AssetID], in.ReadAt)
		if err != nil {
			return out, fmt.Errorf("adjusting %s: %w", a.Symbol, err)
		}
		out.source.Series[a.AssetID], out.source.Applied[a.AssetID], out.source.Symbols[a.AssetID] = series.Bars, series.Applied, a.Symbol
	}
	// The universe is the theory's own stocks, fixed. Its reference clock is
	// before the first session, so every view may read it.
	out.source.Members = slices.Clone(out.assets)
	out.source.Reference = engine.DecisionClock(out.calendar[0]).Add(-24 * time.Hour)
	// The engine reads the last session's bars after their 20:15 clock.
	out.end = time.Date(last.Year(), last.Month(), last.Day(), 23, 59, 0, 0, newYork).UTC()
	return out, nil
}

var newYork = func() *time.Location {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return zone
}()

// measure fills one run's figures from the engine result and returns its
// daily returns with their dates.
func measure(res engine.Result, r *theory.Run) ([]float64, []string, error) {
	d := res.Diagnostics
	r.Sessions, r.Fills, r.Refusals, r.CashDays = len(res.Days), len(res.Fills), len(res.Refusals), d.CashDays
	r.Turnover, r.CostPaid, r.AverageGross = d.Turnover, d.CostPaid, d.AverageGross
	if len(res.Days) == 0 {
		return nil, nil, errors.New("the run has no sessions")
	}
	r.NetReturn = res.Days[len(res.Days)-1].TWR
	returns, dates := make([]float64, 0, len(res.Days)), make([]string, 0, len(res.Days))
	peak, worst := 1.0, 0.0
	for _, day := range res.Days {
		x, err := strconv.ParseFloat(day.Return, 64)
		v, err2 := strconv.ParseFloat(day.TWR, 64)
		if err != nil || err2 != nil || math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, nil, fmt.Errorf("the run's return on %s is not a number", day.Date)
		}
		returns, dates = append(returns, x), append(dates, day.Date)
		peak = max(peak, 1+v)
		worst = max(worst, 1-(1+v)/peak)
	}
	r.MaxDrawdown = strconv.FormatFloat(worst, 'f', 6, 64)
	if m, err := backtest.ReturnMoments(returns); err == nil && finite(m.Sharpe) {
		r.Sharpe = new(m.Sharpe)
	}
	return returns, dates, nil
}

// score sets the base run's walk-forward years, its before- and
// after-cutoff periods and its deflated Sharpe.
func score(r *theory.CheckResults, returns []float64, dates []string, cutoff *theory.Cutoff, set string, number int, tallies []theory.CheckTally) {
	for i := 0; i < len(dates); {
		year := dates[i][:4]
		j := i
		for j < len(dates) && dates[j][:4] == year {
			j++
		}
		y, _ := strconv.Atoi(year)
		r.Years = append(r.Years, theory.Year{Year: y, Sessions: j - i, NetReturn: compound(returns[i:j])})
		i = j
	}
	split := len(dates)
	if cutoff != nil {
		split, _ = slices.BinarySearch(dates, cutoff.LastDay+"\xff")
	}
	r.Whole = period(returns, dates)
	r.BeforeCutoff = period(returns[:split], dates[:split])
	r.AfterCutoff = period(returns[split:], dates[split:])
	r.Deflated = deflate(returns, set, number, tallies, r.Base.Sharpe)
}

// period describes the base run's returns over part of its window.
func period(returns []float64, dates []string) theory.Period {
	p := theory.Period{Sessions: len(returns)}
	if len(returns) == 0 {
		p.Unavailable = "no sessions"
		return p
	}
	p.From, p.To, p.NetReturn = dates[0], dates[len(dates)-1], compound(returns)
	m, err := backtest.ReturnMoments(returns)
	if err != nil {
		p.Unavailable = err.Error()
		return p
	}
	p.Sharpe, p.Skewness, p.Kurtosis = new(m.Sharpe), new(m.Skewness), new(m.Kurtosis)
	return p
}

// deflate discounts the base Sharpe for every distinct theory whose base run
// started, this one included. The spread of Sharpes across tries is taken
// from the completed base runs, the latest per theory, and is never below
// 1/sqrt(T), the spread a Sharpe of T sessions has by chance.
func deflate(returns []float64, set string, number int, tallies []theory.CheckTally, sharpe *float64) theory.Deflated {
	d := theory.Deflated{Observations: len(returns)}
	latest := map[string]*float64{set + "/" + strconv.Itoa(number): sharpe}
	for _, t := range tallies {
		key := t.SetID + "/" + strconv.Itoa(t.Number)
		if key == set+"/"+strconv.Itoa(number) {
			continue
		}
		if _, ok := latest[key]; !ok || t.Sharpe != nil {
			latest[key] = t.Sharpe
		}
	}
	d.Theories = int64(len(latest))
	values := []float64{}
	for _, s := range latest {
		if s != nil && finite(*s) {
			values = append(values, *s)
		}
	}
	spread := 0.0
	if len(values) > 1 {
		mean := 0.0
		for _, v := range values {
			mean += v / float64(len(values))
		}
		for _, v := range values {
			spread += (v - mean) * (v - mean) / float64(len(values)-1)
		}
		spread = math.Sqrt(spread)
	}
	if len(returns) > 0 {
		spread = max(spread, 1/math.Sqrt(float64(len(returns))))
	}
	d.TrialSharpeSD = spread
	m, err := backtest.ReturnMoments(returns)
	if err != nil {
		d.Unavailable = err.Error()
		return d
	}
	s := backtest.DeflatedSharpe(m, d.Theories, spread)
	d.Value, d.Unavailable = s.Value, s.Reason
	return d
}

// variant is a neighbour of the theory: its spec with every window changed.
type variant struct {
	role, change string
	def          spec.Definition
}

// neighbours halves and doubles every window of an expression, or the
// lookbacks and volatility window of a library recipe, within each
// operator's legal range.
func neighbours(d spec.Definition) []variant {
	out := []variant{}
	for _, n := range []struct {
		role, change string
		scale        func(int) int
	}{{"half", "every window halved", func(w int) int { return w / 2 }}, {"double", "every window doubled", func(w int) int { return w * 2 }}} {
		v := d
		if d.Score != nil {
			v.Score = rescale(d.Score, n.scale)
		}
		if d.Library != nil {
			cfg := *d.Library
			cfg.Lookbacks = []int{}
			for _, p := range d.Library.Lookbacks {
				if w := clamp(n.scale(p), 1, 252); !slices.Contains(cfg.Lookbacks, w) {
					cfg.Lookbacks = append(cfg.Lookbacks, w)
				}
			}
			if d.Library.Lookbacks == nil {
				cfg.Lookbacks = nil
			}
			slices.Sort(cfg.Lookbacks)
			cfg.VolWindow = clamp(n.scale(cfg.VolWindow), 2, 252)
			v.Library = &cfg
		}
		out = append(out, variant{role: n.role, change: n.change, def: v})
	}
	return out
}

// rescale copies an expression with every window scaled and clamped: lag and
// return to 1–252, mean and std to 2–252.
func rescale(e *spec.Expr, scale func(int) int) *spec.Expr {
	if e == nil {
		return nil
	}
	out := *e
	switch e.Op {
	case "lag", "return":
		out.Window = clamp(scale(e.Window), 1, 252)
	case "mean", "std":
		out.Window = clamp(scale(e.Window), 2, 252)
	}
	out.Args = make([]*spec.Expr, len(e.Args))
	for i, a := range e.Args {
		out.Args[i] = rescale(a, scale)
	}
	if e.Args == nil {
		out.Args = nil
	}
	return &out
}

func clamp(v, lo, hi int) int { return min(max(v, lo), hi) }

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// compound chains daily returns into one, as decimal text.
func compound(returns []float64) string {
	v := 1.0
	for _, r := range returns {
		v *= 1 + r
	}
	return strconv.FormatFloat(v-1, 'f', 8, 64)
}

func positive(s string) bool {
	v, err := strconv.ParseFloat(s, 64)
	return err == nil && v > 0
}

// pct writes a decimal return as a percentage.
func pct(s string) string {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return s
	}
	return strconv.FormatFloat(v*100, 'f', 2, 64) + "%"
}

func clip(s string, n int) string {
	s = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(s, ""), func(r rune) bool { return r < ' ' || r == 0x7f }), " ")
	if r := []rune(strings.TrimSpace(s)); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return strings.TrimSpace(s)
}

// Correction checks a frozen rule with reviewed roles in a separate trial namespace.
// A dry run stops before creating trials. Its ready status is not a stored check.
func Correction(ctx context.Context, store strategytrial.Store, in Input, proofs map[string]backtest.DistributionProof, id string, dry bool) (theory.Check, error) {
	if b, err := hex.DecodeString(id); err != nil || len(b) != 32 || in.Attempt != 2 {
		return theory.Check{}, errors.New("invalid correction identity")
	}
	in.proofs, in.correctionID, in.dryRun = proofs, id, dry
	return Check(ctx, store, in, time.Now)
}
