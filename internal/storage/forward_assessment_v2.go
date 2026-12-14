package storage

import (
	"math"
	"math/big"
	"slices"
	"strconv"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// gateAlpha extracts the base candidate's full-period backtest alpha t and the
// programme K from a gate decision for the v2 combined test. The decision also
// lists neighbours, stress runs and calendar years, which are not the gated
// result. Missing either value makes the v2 assessment unavailable rather than
// guessing.
func gateAlpha(g strategygate.Record) (*float64, int) {
	k := 0
	if g.Declaration.Pooled != nil {
		k = g.Declaration.Pooled.K
	}
	if g.Decision == nil {
		return nil, k
	}
	base := g.Declaration.ExperimentID + "-" + g.Declaration.BaseCandidate + "-pooled"
	for _, dg := range g.Decision.Diagnostics {
		if dg.TrialID == base && dg.Alpha != nil && dg.Alpha.Period == "" && dg.Alpha.T != nil {
			return dg.Alpha.T, k
		}
	}
	return nil, k
}

type v2DayMark struct {
	value      *big.Rat
	invested   *big.Rat
	benchIndex *big.Rat
}

// evaluateForwardV2 implements prospective-daily-alpha-v2 (#167): daily
// marked sleeve returns against an exposure-matched benchmark over the
// window, combined with the gate's backtest alpha t. Late fills (past the
// one-minute benchmark custody) exclude their day instead of voiding the
// window. A window with no collectable fills at its deadline concludes
// aborted_operational so a new window may be declared. Once the evidence is
// complete, a window that misses a declared bar concludes failed.
func evaluateForwardV2(p forward.AssessmentPlanRecord, w forward.Record, b account.CappedState, starts []strategytrial.Start, pending bool, at time.Time, gateT *float64, gateK int) forward.Assessment {
	return evaluateDailyAlpha(p, w, b, starts, pending, at, dailyAlphaMode{gateT: gateT, gateK: gateK})
}

// dailyAlphaMode selects what a daily-alpha assessment reads and tests. The
// zero value with a gate t is policy v2. forwardOnly is the forward-trial
// policy: it reads the trial book's ordinary cycles, which carry their own
// benchmark observation, and tests the forward t alone at the plan's level
// divided by the programme's trial count.
type dailyAlphaMode struct {
	gateT       *float64
	gateK       int
	forwardOnly bool
	trialID     string
	programme   []string
	// unavailable reports the assessment unavailable for this reason before
	// reading the book.
	unavailable string
}

func evaluateDailyAlpha(p forward.AssessmentPlanRecord, w forward.Record, b account.CappedState, starts []strategytrial.Start, pending bool, at time.Time, mode dailyAlphaMode) forward.Assessment {
	d := w.Declaration
	policy := forward.AssessmentPolicyV2
	if mode.forwardOnly {
		policy = forward.AssessmentPolicyForwardOnly
	}
	a := forward.Assessment{PlanID: p.Plan.ID, DeclarationID: d.ID, StrategyID: d.StrategyID, SleeveID: d.SleeveID, Policy: policy, At: at.UTC(), Status: "unavailable", PlanSHA256: p.SHA256, WindowSHA256: w.SHA256, SourceSHA256: w.SourceSHA256, JournalVersion: b.Version, JournalSHA256: workerplan.Hash(b), SearchStarts: starts, SearchTotal: int64(len(starts)), FamilySHA256: workerplan.Hash(starts), FillSHA256: []string{}}
	a.ExecutionClock = "nyse-day-close-v1"
	if mode.forwardOnly {
		a.TrialID, a.ProgrammeRule, a.Programme, a.ProgrammeTotal = mode.trialID, forward.ProgrammeRule, slices.Clone(mode.programme), len(mode.programme)
	}
	finish := func(reason string) forward.Assessment {
		a.Reason = reason
		if w.Declaration.Rehearsal && a.Status == "passed" {
			a.Status = "rehearsal_complete"
		}
		a.QualificationCredit = a.Status == "passed"
		a.SHA256 = workerplan.Hash(a)
		return a
	}
	if mode.unavailable != "" {
		return finish(mode.unavailable)
	}
	if pending {
		return finish("family_accounting_pending")
	}
	// A lifecycle probe registers no trials, so only a rehearsal may have
	// none. A forward trial's own family is empty by design: its multiple
	// testing is charged to the programme instead.
	if a.SearchTotal < 1 && !d.Rehearsal && !mode.forwardOnly || a.SearchTotal < w.SearchTotal || a.SearchTotal > d.MaxSearchTrials {
		return finish("actual_search_total_outside_declaration")
	}
	if at.Before(d.OutcomeDeadline) {
		return finish("outcome_window_not_closed")
	}
	if len(b.Events) > 0 && b.Events[len(b.Events)-1].At.After(at) {
		return finish("assessment_precedes_journal")
	}

	plans := map[string]account.IncubationPlan{}
	protectiveEvents := map[string]account.IncubationPlan{}
	observations := []account.IncubationPlan{}
	orders := map[string]account.BookOrder{}
	type observedFill struct {
		event      account.BookCommand
		plan       account.IncubationPlan
		protective bool
		late       bool
	}
	var fills []observedFill
	// The benchmark index at the window's latest qualification observation.
	index := ""
	for _, e := range eventsAfterAbort(b, d.SleeveID) {
		if !mode.forwardOnly && e.Kind == "qualification_plan" && e.Incubation != nil && e.Incubation.Qualification != nil && e.Incubation.Qualification.PlanID == p.Plan.ID {
			plans[e.Incubation.Rebalance.ID] = *e.Incubation
			observations = append(observations, *e.Incubation)
			index = e.Incubation.Qualification.Benchmark.Index
		}
		// A forward trial's window is the trial book's ordinary cycles that
		// bind the sleeve to this declaration, up to the outcome deadline.
		// Each carries the cycle's benchmark observation; it is read as the
		// collection a qualification plan would carry.
		if mode.forwardOnly && e.Kind == "incubation_plan" && e.Incubation != nil && !e.Incubation.Protective() && e.Incubation.ForwardDeclarations[d.SleeveID] == d.ID && !e.Incubation.DecidedAt.Before(d.WindowStart) && e.At.Before(d.OutcomeDeadline) && ownsSleeve(*e.Incubation, d.SleeveID) {
			if e.Incubation.Benchmark == nil || e.Incubation.Benchmark.StrategyID != d.Benchmark.StrategyID {
				return finish("benchmark_custody_unavailable")
			}
			plan := *e.Incubation
			plan.Qualification = &forward.Collection{PlanID: p.Plan.ID, Benchmark: *e.Incubation.Benchmark}
			plans[plan.Rebalance.ID] = plan
			observations = append(observations, plan)
			index = plan.Qualification.Benchmark.Index
		}
		if e.Kind == "incubation_plan" && e.Incubation != nil && e.Incubation.Protective() && e.Incubation.ForwardDeclarations[d.SleeveID] == d.ID {
			for _, owner := range e.Incubation.Rebalance.Sleeves {
				if owner.ID == d.SleeveID {
					pseudo := protectivePlan(*e.Incubation, p.Plan.ID, d.Benchmark.StrategyID, index)
					protectiveEvents[e.Incubation.Rebalance.ID] = pseudo
					// Before the first qualification cycle the sleeve holds
					// nothing from this window, so there is nothing to mark.
					if index != "" {
						observations = append(observations, pseudo)
					}
				}
			}
		}
		if e.Kind == "portfolio_reserve" && e.Order != nil && e.Order.SleeveID == d.SleeveID {
			orders[e.Order.ID] = *e.Order
		}
		if e.Fill != nil {
			o, ok := orders[e.Fill.OrderID]
			if !ok {
				continue
			}
			plan, ok := plans[o.AllocationID]
			protective := false
			if !ok {
				pe, isProtective := protectiveEvents[o.AllocationID]
				if !isProtective {
					return finish("incubation_or_unclassified_fill_in_window_owner")
				}
				plan, protective = pe, true
			}
			if e.ModelFill == nil || e.Fill.At.Before(d.WindowStart) || !e.Fill.At.Before(d.OutcomeDeadline) || e.At.After(d.OutcomeDeadline) {
				return finish("fill_cost_or_original_clock_unavailable")
			}
			// Late fills (past the one-minute benchmark custody) exclude
			// their whole day in the grouping pre-pass below, instead of
			// voiding the window (#167).
			late := e.Fill.At.Sub(plan.Qualification.Benchmark.ObservedAt) > time.Minute ||
				afterDayClose(o.At, e.Fill.At)
			if !late && (plan.Qualification.Benchmark.Validate(plan.Rebalance.At) != nil || plan.Qualification.Benchmark.StrategyID != d.Benchmark.StrategyID) {
				return finish("benchmark_custody_unavailable")
			}
			for _, q := range plan.Quotes {
				if q.EvidenceClass != "prospective_market_unqualified" {
					return finish("synthetic_or_unclassified_quote")
				}
			}
			fills = append(fills, observedFill{event: e, plan: plan, protective: protective, late: late})
		}
	}
	// Operational incompleteness is not strategy failure: the window aborted
	// and a new one may be declared. An order that can still fill keeps it open.
	abort := func() forward.Assessment {
		if pending, e := account.PendingQualificationOrders(b, d.SleeveID); e != nil {
			return finish("journal_replay_unavailable")
		} else if pending {
			return finish("pending_window_orders")
		}
		// A trial that took part in the whole window and never traded gave
		// its rule every chance: that is a result, not an outage.
		if mode.forwardOnly {
			if a.Sessions = observedDays(observations); a.Sessions >= d.MinSessions {
				a.Status = "failed"
				return finish("no_forward_trades")
			}
		}
		a.Status = "aborted_operational"
		return finish("operational_collection_incomplete")
	}
	if len(fills) == 0 {
		return abort()
	}
	slices.SortStableFunc(fills, func(x, y observedFill) int { return x.event.Fill.At.Compare(y.event.Fill.At) })

	// Group fills into flat-to-flat episodes; an episode containing a late
	// fill is excluded whole (its entry day is reported, not voided).
	{
		pos := map[string]*big.Rat{}
		kept := fills[:0]
		var episode []observedFill
		flush := func() {
			if len(episode) == 0 {
				return
			}
			lateEpisode := false
			for _, v := range episode {
				lateEpisode = lateEpisode || v.late
			}
			if lateEpisode {
				a.ExcludedDays++
			} else {
				kept = append(kept, episode...)
			}
			episode = episode[:0]
		}
		for _, v := range fills {
			episode = append(episode, v)
			if pos[v.event.Fill.Symbol] == nil {
				pos[v.event.Fill.Symbol] = new(big.Rat)
			}
			qty, _ := new(big.Rat).SetString(v.event.Fill.Quantity)
			if v.event.Fill.Side == "buy" {
				pos[v.event.Fill.Symbol].Add(pos[v.event.Fill.Symbol], qty)
			} else {
				pos[v.event.Fill.Symbol].Sub(pos[v.event.Fill.Symbol], qty)
			}
			flat := true
			for _, q := range pos {
				if q.Sign() != 0 {
					flat = false
				}
			}
			if flat {
				flush()
			}
		}
		// A trailing episode that is still open could otherwise be excluded as
		// late, which would release a sleeve that holds a position.
		if len(episode) > 0 {
			return finish("unclosed_or_overlapping_exposure")
		}
		fills = kept
		if len(fills) == 0 {
			return abort()
		}
	}

	positions := map[string]*big.Rat{}
	cash, fees, allCash, modelFees := new(big.Rat), new(big.Rat), new(big.Rat), new(big.Rat)
	replayDiff := new(big.Rat)
	// bought sums every buy notional, the denominator of the per-trade replay
	// comparison. peakInvested is the most the sleeve had in the market at any
	// mark, the denominator of every return: trading more often must not shrink
	// the drawdown measured against the declared ceiling.
	bought, peakInvested := new(big.Rat), new(big.Rat)
	var opened time.Time
	episodes := 0
	// entries are the New York days on which the sleeve bought a stock it did
	// not hold: a forward trial's decisions.
	entries := map[string]bool{}
	dayMarks := map[string]*v2DayMark{}
	markValue := func(plan account.IncubationPlan) (*big.Rat, *big.Rat, *big.Rat, bool) {
		value := new(big.Rat).Set(cash)
		invested := new(big.Rat)
		for symbol, quantity := range positions {
			if quantity.Sign() == 0 {
				continue
			}
			q, ok := plan.Quotes[symbol]
			if !ok || account.ValidateIncubationQuote(q, plan.DecidedAt, plan.Rebalance.At) != nil {
				return nil, nil, nil, false
			}
			price := q.Bid
			if quantity.Sign() < 0 {
				price = q.Ask
			}
			n, ok := new(big.Rat).SetString(price)
			if !ok {
				return nil, nil, nil, false
			}
			notional := new(big.Rat).Mul(new(big.Rat).Abs(quantity), n)
			invested.Add(invested, notional)
			value.Add(value, new(big.Rat).Mul(quantity, n))
		}
		idx, ok := new(big.Rat).SetString(plan.Qualification.Benchmark.Index)
		if !ok || idx.Sign() <= 0 {
			return nil, nil, nil, false
		}
		return value, invested, idx, true
	}
	recordMark := func(plan account.IncubationPlan) bool {
		value, invested, idx, ok := markValue(plan)
		if !ok {
			return false
		}
		if invested.Cmp(peakInvested) > 0 {
			peakInvested.Set(invested)
		}
		day := plan.Rebalance.At.In(newYork).Format(time.DateOnly)
		dayMarks[day] = &v2DayMark{value: value, invested: invested, benchIndex: idx}
		return true
	}
	observationIndex := 0
	for _, v := range fills {
		e, plan := v.event, v.plan
		f := e.Fill
		for observationIndex < len(observations) && !observations[observationIndex].Rebalance.At.After(f.At) {
			if !recordMark(observations[observationIndex]) {
				return finish("holding_mark_unavailable")
			}
			observationIndex++
		}
		if opened.IsZero() {
			opened = f.At
		}
		if f.At.After(d.HoldLimit(opened)) {
			reducing := false
			if pos := positions[f.Symbol]; pos != nil {
				reducing = f.Side == "buy" && pos.Sign() < 0 || f.Side != "buy" && pos.Sign() > 0
			}
			if !(v.protective && reducing) {
				return finish("maximum_holding_exceeded")
			}
		}
		if pos := positions[f.Symbol]; !v.protective && (pos == nil || pos.Sign() == 0) {
			entries[f.At.In(newYork).Format(time.DateOnly)] = true
		}
		qty, qe := new(big.Rat).SetString(f.Quantity)
		price, pe := new(big.Rat).SetString(f.Price)
		fee, fe := new(big.Rat).SetString(f.Fee)
		effect, ce := new(big.Rat).SetString(e.ModelFill.CashEffect)
		mf, mfe := new(big.Rat).SetString(e.ModelFill.ModelFee)
		if !qe || !pe || !fe || !ce || !mfe {
			return finish("malformed_fill_amount")
		}
		cash.Add(cash, effect)
		allCash.Add(allCash, effect)
		modelFees.Add(modelFees, mf)
		fees.Add(fees, fee)
		// Replay consistency: modeled cash effect vs the fill's own
		// price/fee reconstruction.
		reconstructed := new(big.Rat).Mul(qty, price)
		if f.Side == "buy" {
			reconstructed.Neg(reconstructed)
		}
		reconstructed.Sub(reconstructed, fee)
		diff := new(big.Rat).Sub(effect, reconstructed)
		replayDiff.Add(replayDiff, new(big.Rat).Abs(diff))
		if f.Side == "buy" {
			bought.Add(bought, new(big.Rat).Mul(qty, price))
			if positions[f.Symbol] == nil {
				positions[f.Symbol] = new(big.Rat)
			}
			positions[f.Symbol].Add(positions[f.Symbol], qty)
		} else {
			if positions[f.Symbol] == nil {
				positions[f.Symbol] = new(big.Rat)
			}
			positions[f.Symbol].Sub(positions[f.Symbol], qty)
		}
		a.FillSHA256 = append(a.FillSHA256, workerplan.Hash(e))
		if !recordMark(plan) {
			return finish("holding_mark_unavailable")
		}
		flat := true
		for _, q := range positions {
			if q.Sign() != 0 {
				flat = false
			}
		}
		if flat {
			episodes++
			opened = time.Time{}
		}
	}
	for ; observationIndex < len(observations); observationIndex++ {
		if !recordMark(observations[observationIndex]) {
			return finish("holding_mark_unavailable")
		}
	}
	if !opened.IsZero() {
		return finish("unclosed_or_overlapping_exposure")
	}
	if pendingOrders, e := account.PendingQualificationOrders(b, d.SleeveID); e != nil {
		return finish("journal_replay_unavailable")
	} else if pendingOrders {
		return finish("pending_window_orders")
	}
	if bought.Sign() <= 0 || peakInvested.Sign() <= 0 {
		return finish("episode_capital_unavailable")
	}

	// Daily exposure-matched excess series.
	days := make([]string, 0, len(dayMarks))
	for day := range dayMarks {
		days = append(days, day)
	}
	slices.Sort(days)
	var series, netSeries []float64
	sumRate, net, matched := new(big.Rat), new(big.Rat), new(big.Rat)
	peak, dd := new(big.Rat), new(big.Rat)
	// Seed with a zero mark at the first benchmark index so the first
	// observed day's return is sampled (flat start: value 0, invested 0).
	var prev *v2DayMark
	if len(days) > 0 {
		prev = &v2DayMark{value: new(big.Rat), invested: new(big.Rat), benchIndex: dayMarks[days[0]].benchIndex}
	}
	for _, day := range days {
		cur := dayMarks[day]
		benchRet := new(big.Rat).Sub(new(big.Rat).Quo(cur.benchIndex, prev.benchIndex), big.NewRat(1, 1))
		retUSD := new(big.Rat).Sub(cur.value, prev.value)
		matchedUSD := new(big.Rat).Mul(benchRet, prev.invested)
		excessUSD := new(big.Rat).Sub(retUSD, matchedUSD)
		rate := new(big.Rat).Quo(excessUSD, peakInvested)
		f, _ := rate.Float64()
		series = append(series, f)
		sumRate.Add(sumRate, rate)
		netRate := new(big.Rat).Quo(retUSD, peakInvested)
		net.Add(net, netRate)
		if mode.forwardOnly {
			n, _ := netRate.Float64()
			netSeries = append(netSeries, n)
			a.Daily = append(a.Daily, forward.DailyReturn{Date: day, Net: netRate.FloatString(12), Excess: rate.FloatString(12)})
		}
		matched.Add(matched, new(big.Rat).Quo(matchedUSD, peakInvested))
		// The declared ceiling bounds what the sleeve itself lost, as in v1,
		// not what it lost against the benchmark.
		if net.Cmp(peak) > 0 {
			peak.Set(net)
		}
		if loss := new(big.Rat).Sub(peak, net); loss.Cmp(dd) > 0 {
			dd.Set(loss)
		}
		prev = cur
	}
	a.Sessions = len(series)
	a.IndependentDecisions = episodes
	if mode.forwardOnly {
		// A trial counts the days its rule bought a stock it did not hold. A
		// trial holds to its window's end, so a rule that swaps stocks while
		// it keeps one may never be flat: counted flat to flat, its swaps
		// would be one decision. A stock bought once and held is one.
		a.IndependentDecisions = len(entries)
	}
	for _, x := range series {
		if x > 0 {
			a.PositiveDays++
		}
	}
	a.NetExcess = sumRate.FloatString(18)
	a.MaximumDrawdown = dd.FloatString(18)
	a.Fees = fees.FloatString(12)
	a.CashEffect = allCash.FloatString(12)
	a.ModelFees = modelFees.FloatString(12)
	a.NetReturn = net.FloatString(18)
	a.BenchmarkReturn = matched.FloatString(18)
	if mode.forwardOnly {
		a.Volatility = strconv.FormatFloat(sampleDeviation(netSeries), 'f', 12, 64)
	}
	if a.Sessions < d.MinSessions || a.IndependentDecisions < d.MinIndependentDecisions {
		// The outcome deadline has passed and the sleeve is flat, so a
		// trial's evidence is complete. Too few marked days means cycles
		// were missed; too few trades is the rule's own result.
		if mode.forwardOnly && a.Sessions < d.MinSessions {
			a.Status = "aborted_operational"
			return finish("too_few_forward_sessions")
		}
		if mode.forwardOnly {
			a.Status = "failed"
			return finish("too_few_forward_trades")
		}
		return finish("insufficient_independent_holdout_samples")
	}
	// Replay tolerance (declared on the v2 plan).
	tol, ok := new(big.Rat).SetString(p.Plan.ReplayTolerance)
	if !ok || tol.Sign() < 0 {
		return finish("replay_tolerance_unavailable")
	}
	if replayRate := new(big.Rat).Quo(replayDiff, bought); replayRate.Cmp(tol) > 0 {
		a.Status = "failed"
		return finish("paper_replay_divergence")
	}
	// Forward alpha t on daily excess (plain t; labelled consistency check).
	if len(series) < 2 {
		return finish("insufficient_independent_holdout_samples")
	}
	mean := 0.0
	for _, x := range series {
		mean += x
	}
	mean /= float64(len(series))
	variance := 0.0
	for _, x := range series {
		variance += (x - mean) * (x - mean)
	}
	variance /= float64(len(series) - 1)
	var fwdT float64
	if variance == 0 {
		if mean > 0 {
			fwdT = math.Inf(1)
		}
	} else {
		fwdT = mean / (math.Sqrt(variance) / math.Sqrt(float64(len(series))))
	}
	a.AlphaT = strconv.FormatFloat(fwdT, 'f', 6, 64)
	if mode.forwardOnly {
		return forwardOnlyTest(p, w, b, &a, sumRate, dd, fwdT, finish)
	}
	gateT, gateK := mode.gateT, mode.gateK
	if gateT == nil || gateK < 1 {
		// A lifecycle probe's gate measures no alpha, so its rehearsal ends
		// here: the whole collection path ran, and there is nothing to test.
		if d.Rehearsal {
			a.Status = "rehearsal_complete"
			return finish("rehearsal_without_gate_alpha")
		}
		return finish("gate_alpha_unavailable")
	}
	combined := (*gateT + fwdT) / math.Sqrt(2)
	critical := forward.CriticalT(gateK)
	a.CombinedT = strconv.FormatFloat(combined, 'f', 6, 64)
	a.CriticalT = strconv.FormatFloat(critical, 'f', 6, 64)
	// The evidence is complete from here on, so a missed bar is a result.
	a.Status = "failed"
	minExcess, _ := new(big.Rat).SetString(d.MinimumNetExcess)
	if sumRate.Sign() <= 0 || sumRate.Cmp(minExcess) <= 0 {
		return finish("net_forward_alpha_not_above_zero")
	}
	if !(combined >= critical) {
		return finish("combined_alpha_below_critical")
	}
	maxDD, _ := new(big.Rat).SetString(d.MaximumDrawdown)
	if dd.Cmp(maxDD) > 0 {
		return finish("declared_drawdown_exceeded")
	}
	if err := account.CheckQualificationControls(b, d.StrategyID); err != nil {
		return finish("owner_or_hard_risk_control")
	}
	a.Status = "passed"
	return finish("forward_v2_consistency_passed")
}

// forwardOnlyTest is the forward-only policy's test, once the window's
// evidence is complete: the forward t alone against the one-sided critical
// value at the plan's level divided by the programme's trial count, the
// gate's family-wise rule charged where the evidence is.
func forwardOnlyTest(p forward.AssessmentPlanRecord, w forward.Record, b account.CappedState, a *forward.Assessment, excess, drawdown *big.Rat, forwardT float64, finish func(string) forward.Assessment) forward.Assessment {
	d := w.Declaration
	k := int64(a.ProgrammeTotal)
	critical := forward.CriticalTAt(float64(p.Plan.AlphaBasisPoints)/10000, int(k))
	a.Level = big.NewRat(p.Plan.AlphaBasisPoints, 10000*k).FloatString(18)
	a.CriticalT = strconv.FormatFloat(critical, 'f', 6, 64)
	a.Status = "failed"
	minExcess, _ := new(big.Rat).SetString(d.MinimumNetExcess)
	if excess.Sign() <= 0 || excess.Cmp(minExcess) <= 0 {
		return finish("net_forward_alpha_not_above_zero")
	}
	if !(forwardT >= critical) {
		return finish("forward_alpha_below_critical")
	}
	maxDD, _ := new(big.Rat).SetString(d.MaximumDrawdown)
	if drawdown.Cmp(maxDD) > 0 {
		return finish("declared_drawdown_exceeded")
	}
	// An owner control is a decision about the book now, not evidence about
	// the theory: the trial waits, and a later assessment can pass it.
	if err := account.CheckQualificationControls(b, d.StrategyID); err != nil {
		a.Status = "unavailable"
		return finish("owner_or_hard_risk_control")
	}
	a.Status = "passed"
	return finish("forward_only_alpha_passed")
}

func ownsSleeve(p account.IncubationPlan, sleeve string) bool {
	for _, s := range p.Rebalance.Sleeves {
		if s.ID == sleeve {
			return true
		}
	}
	return false
}

// observedDays counts the New York days with at least one observation.
func observedDays(plans []account.IncubationPlan) int {
	days := map[string]bool{}
	for _, p := range plans {
		days[p.Rebalance.At.In(newYork).Format(time.DateOnly)] = true
	}
	return len(days)
}

func sampleDeviation(xs []float64) float64 {
	if len(xs) < 2 {
		return 0
	}
	mean := 0.0
	for _, x := range xs {
		mean += x
	}
	mean /= float64(len(xs))
	v := 0.0
	for _, x := range xs {
		v += (x - mean) * (x - mean)
	}
	return math.Sqrt(v / float64(len(xs)-1))
}

// forwardOnlyInputs is what a forward-only assessment reads besides the book:
// the recorded trial whose plan it assesses, and the programme's trial IDs,
// sorted. Neither is part of the journal, so the assessment records both.
type forwardOnlyInputs struct {
	trial     *forwardtrial.Trial
	programme []string
}

// newForwardOnlyInputs takes the programme from every recorded trial, stock
// and Kalshi, and finds the stock trial that owns plan.
func newForwardOnlyInputs(p programmeTrials, plan string) forwardOnlyInputs {
	var in forwardOnlyInputs
	trials := p.stock
	for i := range trials {
		in.programme = append(in.programme, trials[i].ID)
		if trials[i].PlanID == plan {
			in.trial = &trials[i]
		}
	}
	in.programme = append(in.programme, p.kalshi...)
	slices.Sort(in.programme)
	return in
}

// evaluateForwardOnly assesses a forward trial's plan. Only a plan admission
// recorded for a trial, under a forward-trial gate, can conclude; any other
// forward-only plan stays unavailable and can never promote its sleeve.
func evaluateForwardOnly(p forward.AssessmentPlanRecord, w forward.Record, b account.CappedState, starts []strategytrial.Start, pending bool, at time.Time, g strategygate.Record, in forwardOnlyInputs) forward.Assessment {
	d := w.Declaration
	mode := dailyAlphaMode{forwardOnly: true, programme: in.programme}
	t := in.trial
	if t != nil {
		mode.trialID = t.ID
	}
	if t == nil || t.PlanID != p.Plan.ID || t.DeclarationID != d.ID || t.SleeveID != d.SleeveID || t.BookID != d.BookID || t.StrategyID != d.StrategyID || t.GateID != d.GateID || g.Declaration.Policy != strategygate.PolicyForwardTrial || g.Declaration.ID != d.GateID || !slices.Contains(in.programme, t.ID) {
		mode.unavailable = "forward_trial_record_unavailable"
	}
	return evaluateDailyAlpha(p, w, b, starts, pending, at, mode)
}

// evaluateAssessmentForGate dispatches on the plan policy: v1 assessments
// replay through evaluateForward unchanged; v2 and forward-only use the
// daily-alpha path.
func evaluateAssessmentForGate(p forward.AssessmentPlanRecord, w forward.Record, b account.CappedState, starts []strategytrial.Start, pending bool, at time.Time, g strategygate.Record, in forwardOnlyInputs) forward.Assessment {
	if p.Plan.Policy == forward.AssessmentPolicyV2 {
		gateT, gateK := gateAlpha(g)
		return evaluateForwardV2(p, w, b, starts, pending, at, gateT, gateK)
	}
	if p.Plan.Policy == forward.AssessmentPolicyForwardOnly {
		return evaluateForwardOnly(p, w, b, starts, pending, at, g, in)
	}
	return evaluateForward(p, w, b, starts, pending, at)
}

// afterDayClose uses the order session, never the time a report arrived.
// A closing auction execution exactly at the bell is still in session.
// Scheduled US equity half days: https://www.nyse.com/trade/hours-calendars
func afterDayClose(order, fill time.Time) bool {
	local := exchangecalendar.NewYork(order)
	y, m, d := local.Date()
	hour := 16
	if m == time.July && d == 3 || m == time.December && d == 24 ||
		m == time.November && local.Weekday() == time.Friday && d >= 23 && d <= 29 {
		hour = 13
	}
	return fill.After(time.Date(y, m, d, hour, 0, 0, 0, local.Location()))
}
