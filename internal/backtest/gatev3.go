package backtest

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
)

// PooledVersion names the backtest-gate-v3 run layout: per candidate, one run
// at base cost ("pooled") and one at stress cost ("stress"), each over every
// calendar session after the warm-up.
const PooledVersion = "pooled-v1"

// MinPooledSessions is the fewest scored sessions a v3 declaration accepts.
const MinPooledSessions = SessionsPerYear

// MaxPooledK bounds the declared hypothesis budget.
const MaxPooledK = 1000

var pooledRoles = []string{"pooled", "stress"}

// PooledManifest binds the scored sessions of a v3 run.
type PooledManifest struct {
	Start, End, SessionsSHA256, CalendarSHA256 string
	Sessions, Warmup                           int
}

func pooledManifest(calendar []string, warmup int) PooledManifest {
	hash := func(ds []string) string { raw, _ := json.Marshal(ds); return fmt.Sprintf("%x", sha256.Sum256(raw)) }
	scored := calendar[warmup:]
	return PooledManifest{scored[0], scored[len(scored)-1], hash(scored), hash(calendar), len(scored), warmup}
}

func pooledRunID(experiment, candidate, role string) string {
	return fmt.Sprintf("%s-%s-%s", experiment, candidate, role)
}

// validatePooledDeclaration checks the backtest-gate-v3 fields after the
// shared engine, cost, asset and candidate checks.
func validatePooledDeclaration(d strategygate.Declaration) error {
	p := d.Pooled
	if p == nil || d.Train != 0 || d.Test != 0 || d.Purge != 0 || d.Embargo != 0 {
		return errors.New("backtest-gate-v3 scores one pooled record and takes no fold design")
	}
	for i, s := range d.Calendar {
		if _, e := time.Parse(time.DateOnly, s); e != nil || i > 0 && s <= d.Calendar[i-1] {
			return errors.New("calendar must contain ordered unique sessions")
		}
	}
	scored := len(d.Calendar) - p.Warmup
	if p.Warmup < 0 || scored < MinPooledSessions {
		return fmt.Errorf("backtest-gate-v3 needs at least %d sessions after the warm-up", MinPooledSessions)
	}
	if p.Lag < 0 || p.Lag > SessionsPerYear || 2*p.Lag >= scored {
		return errors.New("backtest-gate-v3 needs a Newey-West lag from 0 to 252 sessions")
	}
	if p.K < 1 || p.K > MaxPooledK {
		return errors.New("backtest-gate-v3 needs the programme's hypothesis budget K")
	}
	if err := ValidBenchmark(p.Benchmark); err != nil {
		return err
	}
	if p.Power != DeclaredPower(scored, p.K) {
		return errors.New("backtest-gate-v3 declaration must record its power for the scored sessions and K")
	}
	if !strings.HasPrefix(d.Cash.Name, "dated-") || d.SPY.Name != p.Benchmark.Name || d.DailyReturnBound == "" {
		return errors.New("backtest-gate-v3 needs dated cash, the declared benchmark's returns and a daily return bound")
	}
	m := d.Measurement
	if m == nil || len(m.Components) != len(p.Benchmark.Components) {
		return errors.New("backtest-gate-v3 needs a self-check of every benchmark component")
	}
	for i, c := range p.Benchmark.Components {
		if m.Components[i].Asset != c.Asset {
			return errors.New("benchmark self-checks must follow the declared components")
		}
	}
	return nil
}

// RunPooled registers every backtest-gate-v3 attempt: each candidate at base
// cost and at stress cost, from Calendar[warmup] to the last session. The
// warm-up sessions are history the strategy may read; they are not scored.
func RunPooled(ctx context.Context, store strategytrial.Store, cfg engine.Config, calendar []string, warmup int, stress engine.CostModel, candidates []Candidate, trial engine.Trial) (Experiment, error) {
	out := Experiment{Version: PooledVersion, Runs: []Run{}}
	if warmup < 0 || len(calendar)-warmup < 2 || cfg.Source == nil || store == nil || !HarsherCost(cfg.Cost, stress) || len(candidates) < 1 || len(candidates) > 32 || !strategytrial.ValidID(trial.ID) {
		return out, errors.New("invalid experiment")
	}
	specs, plans, err := checkCandidates(candidates, func(name string) []string {
		return []string{pooledRunID(trial.ID, name, "pooled"), pooledRunID(trial.ID, name, "stress")}
	})
	if err != nil {
		return out, err
	}
	m := pooledManifest(calendar, warmup)
	start, _ := time.Parse(time.DateOnly, m.Start)
	end, _ := time.Parse(time.DateOnly, m.End)
	type attempt struct {
		candidate, role string
		config          engine.Config
		index           int
		trial           engine.Trial
	}
	attempts := []attempt{}
	for ci, c := range candidates {
		for _, role := range pooledRoles {
			id := pooledRunID(trial.ID, c.Name, role)
			rc := cfg
			rc.Start = start
			rc.End = time.Date(end.Year(), end.Month(), end.Day(), 23, 59, 0, 0, newYork).UTC()
			if role == "stress" {
				rc.Cost = stress
			}
			t := trial
			t.ID = id
			t.Experiment, err = json.Marshal(struct {
				Version, Candidate, Role string
				Warmup                   int
				Boundaries               PooledManifest
				Minimum                  *TradeabilityPlan
			}{out.Version, c.Name, role, warmup, m, plans[ci]})
			if err != nil {
				return out, err
			}
			attempts = append(attempts, attempt{c.Name, role, rc, ci, t})
		}
	}
	// Attempts share only the read-only source and the trial store, so they
	// run side by side. Results keep their declared order.
	runs, failures := make([]Run, len(attempts)), make([]error, len(attempts))
	slots := make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2))
	var wait sync.WaitGroup
	for i, a := range attempts {
		wait.Add(1)
		go func() {
			defer wait.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			result, err := runAttempt(ctx, store, a.config, candidates[a.index], specs[a.index], a.trial)
			runs[i] = Run{TrialID: a.trial.ID, Candidate: a.candidate, Role: a.role, Result: result}
			if err != nil {
				runs[i].Error = "run_failed"
				failures[i] = fmt.Errorf("experiment %s: %w", a.trial.ID, err)
			}
		}()
	}
	wait.Wait()
	out.Runs = runs
	return out, errors.Join(failures...)
}

// PooledVersion's three performance rules, given each candidate's alpha
// estimate by role ("pooled" at base cost, "stress" at stress cost); a
// missing estimate fails its rule.
//
//   - alpha: the base candidate's base-cost alpha t is at least the one-sided
//     normal critical value at 0.05/K. This is the only significance test.
//   - stress: the base candidate's stress-cost alpha is above zero.
//   - neighbours: every other candidate's base-cost alpha is above zero, the
//     sign a passing base alpha has.
func PooledVerdict(results map[string]map[string]*AlphaEstimate, base string, names []string, k int) (alpha, stress, neighbours bool) {
	b := results[base]["pooled"]
	alpha = b != nil && b.T >= CriticalT(k)
	s := results[base]["stress"]
	stress = s != nil && s.Alpha > 0
	neighbours = true
	for _, n := range names {
		if n != base {
			r := results[n]["pooled"]
			neighbours = neighbours && r != nil && r.Alpha > 0
		}
	}
	return alpha, stress, neighbours
}

// pooledConfig is the retained engine config a v3 run must match.
type pooledConfig struct {
	EngineVersion      string `json:"engine_version"`
	Account            string `json:"account"`
	InitialCash        string `json:"initial_cash"`
	SettlementCalendar string `json:"settlement_calendar"`
	Unlevered          bool
	BorrowRates        map[string]string `json:"borrow_rates,omitempty"`
	FinancingRate      string            `json:"financing_rate,omitempty"`
	MaxGrossLeverage   string            `json:"max_gross_leverage,omitempty"`
	Deposits           json.RawMessage
	Assets             []string
	Cost               engine.CostModel `json:"cost"`
	Experiment         struct {
		Version, Candidate, Role string
		Warmup                   int
		Boundaries               PooledManifest
		Minimum                  *TradeabilityPlan
	} `json:"experiment"`
}

// excessSeries returns the run's and the benchmark's returns over the dated
// cash return, aligned by session.
func excessSeries(returns []strategytrial.DailyReturn, cash, bench strategygate.Reference) (y, x []float64, dates []string, err error) {
	c := gateBenchmark(cash, returns)
	b := gateBenchmark(bench, returns)
	if len(c.Returns) != len(returns) || len(b.Returns) != len(returns) {
		return nil, nil, nil, errors.New("cash or benchmark return missing for a scored session")
	}
	for i, r := range returns {
		s, e1 := strconv.ParseFloat(r.Return, 64)
		cv, e2 := strconv.ParseFloat(c.Returns[i].Return, 64)
		bv, e3 := strconv.ParseFloat(b.Returns[i].Return, 64)
		if e1 != nil || e2 != nil || e3 != nil || !finite(s) || !finite(cv) || !finite(bv) {
			return nil, nil, nil, errors.New("unreadable return")
		}
		y, x, dates = append(y, s-cv), append(x, bv-cv), append(dates, r.Date)
	}
	return y, x, dates, nil
}

func alphaDiagnostic(period string, y, x []float64, lag int) (*strategygate.Alpha, *AlphaEstimate) {
	out := &strategygate.Alpha{Period: period, Sessions: len(y)}
	est, err := NeweyWestAlpha(y, x, lag)
	if err != nil {
		out.Reason = err.Error()
		return out, nil
	}
	f := func(v float64) *float64 {
		if !finite(v) {
			return nil
		}
		return &v
	}
	out.AlphaPerSession, out.AnnualAlpha, out.Beta, out.T = f(est.Alpha), f(est.Alpha*SessionsPerYear), f(est.Beta), f(est.T)
	return out, &est
}

// incubationFits reports whether a minimum trade plan fits the incubation
// budget (#166): a v3 pass must be incubatable. The incubation pool is a fixed
// 5% of book equity (shared equally by incubation sleeves in the distributor),
// so the plan must fit that, not the whole balance. v1 and v2 compare the
// whole balance.
func incubationFits(balance, minimum string) bool {
	b, bok := decimal(balance)
	need, ok := decimal(minimum)
	return ok && bok && new(big.Rat).Mul(b, big.NewRat(5, 100)).Cmp(need) >= 0
}

// evaluatePooled adds the backtest-gate-v3 run integrity checks and the one
// alpha test to out. Its hard checks, besides each run's integrity:
//
//   - pooled_alpha: the base candidate's base-cost alpha t is at least the
//     one-sided critical value at 0.05/K (the one significance test);
//   - cost_stress: the base candidate's alpha at stress cost is above zero;
//   - neighbour_sensitivity: every neighbour's alpha at base cost is above
//     zero, the sign a passing base alpha has;
//   - minimum: the incubation budget (5% of the declared balance) fits the
//     base candidate's frozen minimum trade plan (#166).
//
// Calendar years of the base run are reported as diagnostics, never checked.
func evaluatePooled(d strategygate.Declaration, declaredAt time.Time, family []strategytrial.Record, out *strategygate.Decision, check func(string, bool, string)) error {
	p := d.Pooled
	scored := d.Calendar[p.Warmup:]
	wantManifest := pooledManifest(d.Calendar, p.Warmup)
	byID := map[string]strategytrial.Record{}
	for _, v := range family {
		byID[v.Start.ID] = v
	}
	declaredAssets := slices.Sorted(slices.Values(d.Assets))
	declaredCapital, dok := decimal(d.Balance)
	unused := strategygate.Metric{Reason: "not_used_by_" + strategygate.PolicyV3}
	results := map[string]map[string]*AlphaEstimate{}
	var baseY, baseX []float64
	var baseDates []string
	baseRun := ""
	for _, variant := range d.Candidates {
		results[variant.Name] = map[string]*AlphaEstimate{}
		var variantSpec strategy.Spec
		if err := json.Unmarshal(variant.Spec, &variantSpec); err != nil {
			return err
		}
		wantedID, _ := variantSpec.ID()
		var declaredPlan TradeabilityPlan
		if err := json.Unmarshal(variant.Minimum, &declaredPlan); err != nil {
			return err
		}
		declaredPlanHash, _ := strategygate.Hash(declaredPlan)
		var baseCost *engine.CostModel
		for _, role := range pooledRoles {
			runID := pooledRunID(d.ExperimentID, variant.Name, role)
			code := variant.Name + "/" + role
			v, found := byID[runID]
			complete := found && v.Outcome != nil && v.Outcome.Status == "completed" && len(v.Returns) > 0 && !v.Outcome.FinishedAt.After(out.At) && !v.Outcome.FinishedAt.Before(v.Start.StartedAt)
			check(code+"/completed", complete, "expected_registered_attempt_must_complete")
			if !found {
				continue
			}
			var cfg pooledConfig
			if err := json.Unmarshal(v.Start.Config, &cfg); err != nil {
				check(code+"/config_integrity", false, "retained_engine_config_cannot_be_decoded")
				continue
			}
			identity := v.Start.StrategyID == wantedID && v.Start.DataSHA256 == d.DataSHA256 && !v.Start.StartedAt.Before(declaredAt) && !v.Start.StartedAt.After(out.At) && cfg.Experiment.Version == PooledVersion && cfg.Experiment.Candidate == variant.Name && cfg.Experiment.Role == role && cfg.Experiment.Warmup == p.Warmup && cfg.Experiment.Boundaries == wantManifest
			check(code+"/declaration", identity, "run_must_match_predeclared_version_inputs_and_scored_sessions")
			wantCost := d.BaseCost
			if role == "stress" {
				wantCost = d.StressCost
			}
			var declaredCost engine.CostModel
			if err := json.Unmarshal(wantCost, &declaredCost); err != nil {
				return err
			}
			costHash, _ := strategygate.Hash(cfg.Cost)
			declaredCostHash, _ := strategygate.Hash(declaredCost)
			capital, cok := decimal(cfg.InitialCash)
			settings := cfg.EngineVersion == d.EngineVersion && cfg.Account == d.Account && cok && dok && capital.Cmp(declaredCapital) == 0 && cfg.Unlevered == d.Unlevered && (len(cfg.Deposits) == 0 || string(cfg.Deposits) == "null") && costHash == declaredCostHash && slices.Equal(cfg.Assets, declaredAssets) && cfg.SettlementCalendar == d.SettlementCalendar && maps.Equal(cfg.BorrowRates, d.BorrowRates) && cfg.FinancingRate == d.FinancingRate && cfg.MaxGrossLeverage == d.MaxGrossLeverage
			check(code+"/engine_settings", settings, "engine_account_capital_and_costs_must_match_declaration_without_extra_deposits")
			runPlanHash, _ := strategygate.Hash(cfg.Experiment.Minimum)
			planMatches := declaredPlanHash == runPlanHash
			check(code+"/minimum_plan", planMatches, "run_minimum_trade_plan_must_match_the_frozen_gate_declaration")
			if role == "pooled" {
				baseCost = &cfg.Cost
			} else {
				check(code+"/harsher_cost", baseCost != nil && HarsherCost(*baseCost, cfg.Cost), "each_cost_component_must_not_improve")
			}
			if !complete || !identity || !settings || !planMatches {
				continue
			}
			dates := []string{}
			for _, day := range v.Returns {
				dates = append(dates, day.Date)
			}
			if !slices.Equal(dates, scored) {
				check(code+"/dates", false, "every_post_warm_up_session_must_be_retained")
				continue
			}
			check(code+"/dates", true, "every_post_warm_up_session_must_be_retained")
			date, within := WithinDailyBound(v.Returns, d.DailyReturnBound)
			reason := "every_one_day_return_within_declared_bound"
			if !within {
				reason = "one_day_return_beyond_declared_bound_on_" + date
			}
			check(code+"/daily_return_bound", within, reason)
			if !within {
				continue
			}
			y, x, ds, err := excessSeries(v.Returns, d.Cash, d.SPY)
			if err != nil {
				check(code+"/statistics_integrity", false, "cash_and_benchmark_returns_must_cover_every_scored_session")
				continue
			}
			diag, est := alphaDiagnostic("", y, x, p.Lag)
			cash := gateBenchmark(d.Cash, v.Returns)
			bench := gateBenchmark(d.SPY, v.Returns)
			metric := func(s Statistic) strategygate.Metric { return strategygate.Metric{Value: s.Value, Reason: s.Reason} }
			out.Diagnostics = append(out.Diagnostics, strategygate.Diagnostic{TrialID: runID, DSR: unused, PBO: unused, CashExcess: metric(benchmarkExcess(v.Returns, cash)), SPYExcess: metric(benchmarkExcess(v.Returns, bench)), Alpha: diag})
			results[variant.Name][role] = est
			if variant.Name == d.BaseCandidate && role == "pooled" {
				baseY, baseX, baseDates, baseRun = y, x, ds, runID
			}
		}
	}
	names := []string{}
	for _, v := range d.Candidates {
		names = append(names, v.Name)
	}
	alpha, stress, neighbours := PooledVerdict(results, d.BaseCandidate, names, p.K)
	check("pooled_alpha", alpha, fmt.Sprintf("one_sided_newey_west_alpha_t_at_least_%.4f_at_level_%s_lag_%d", CriticalT(p.K), p.Power.Level, p.Lag))
	check("cost_stress", stress, "base_candidate_alpha_must_stay_positive_at_stress_cost")
	check("neighbour_sensitivity", neighbours, "every_predeclared_neighbour_alpha_must_be_positive_at_base_cost")
	check("minimum", incubationFits(d.Balance, out.Minimum), "incubation_budget_must_fit_predeclared_trade_plan")
	// Calendar years of the base run: sub-periods, reported and never checked.
	for from := 0; from < len(baseDates); {
		to := from
		for to < len(baseDates) && baseDates[to][:4] == baseDates[from][:4] {
			to++
		}
		diag, _ := alphaDiagnostic(baseDates[from][:4], baseY[from:to], baseX[from:to], min(p.Lag, max(0, (to-from)/2-1)))
		out.Diagnostics = append(out.Diagnostics, strategygate.Diagnostic{TrialID: baseRun, DSR: unused, PBO: unused, CashExcess: unused, SPYExcess: unused, Alpha: diag})
		from = to
	}
	return nil
}
