package storage

import (
	"math"
	"math/big"
	"slices"
	"strconv"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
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
	d := w.Declaration
	a := forward.Assessment{PlanID: p.Plan.ID, DeclarationID: d.ID, StrategyID: d.StrategyID, SleeveID: d.SleeveID, Policy: forward.AssessmentPolicyV2, At: at.UTC(), Status: "unavailable", PlanSHA256: p.SHA256, WindowSHA256: w.SHA256, SourceSHA256: w.SourceSHA256, JournalVersion: b.Version, JournalSHA256: workerplan.Hash(b), SearchStarts: starts, SearchTotal: int64(len(starts)), FamilySHA256: workerplan.Hash(starts), FillSHA256: []string{}}
	finish := func(reason string) forward.Assessment {
		a.Reason = reason
		if w.Declaration.Rehearsal && a.Status == "passed" {
			a.Status = "rehearsal_complete"
		}
		a.QualificationCredit = a.Status == "passed"
		a.SHA256 = workerplan.Hash(a)
		return a
	}
	if pending {
		return finish("family_accounting_pending")
	}
	// A lifecycle probe registers no trials, so only a rehearsal may have none.
	if a.SearchTotal < 1 && !d.Rehearsal || a.SearchTotal < w.SearchTotal || a.SearchTotal > d.MaxSearchTrials {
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
		if e.Kind == "qualification_plan" && e.Incubation != nil && e.Incubation.Qualification != nil && e.Incubation.Qualification.PlanID == p.Plan.ID {
			plans[e.Incubation.Rebalance.ID] = *e.Incubation
			observations = append(observations, *e.Incubation)
			index = e.Incubation.Qualification.Benchmark.Index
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
			late := e.Fill.At.Sub(plan.Qualification.Benchmark.ObservedAt) > time.Minute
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
		if f.At.Sub(opened) > time.Duration(d.MaxHoldingSeconds)*time.Second {
			reducing := false
			if pos := positions[f.Symbol]; pos != nil {
				reducing = f.Side == "buy" && pos.Sign() < 0 || f.Side != "buy" && pos.Sign() > 0
			}
			if !(v.protective && reducing) {
				return finish("maximum_holding_exceeded")
			}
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
	var series []float64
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
		net.Add(net, new(big.Rat).Quo(retUSD, peakInvested))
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
	if a.Sessions < d.MinSessions || a.IndependentDecisions < d.MinIndependentDecisions {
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

// evaluateAssessmentForGate dispatches on the plan policy: v1 assessments
// replay through evaluateForward unchanged; v2 uses the daily-alpha path.
func evaluateAssessmentForGate(p forward.AssessmentPlanRecord, w forward.Record, b account.CappedState, starts []strategytrial.Start, pending bool, at time.Time, g strategygate.Record) forward.Assessment {
	if p.Plan.Policy == forward.AssessmentPolicyV2 {
		gateT, gateK := gateAlpha(g)
		return evaluateForwardV2(p, w, b, starts, pending, at, gateT, gateK)
	}
	if p.Plan.Policy == forward.AssessmentPolicyForwardOnly {
		return forwardOnlyUnavailable(p, w, b, starts, at)
	}
	return evaluateForward(p, w, b, starts, pending, at)
}

// forwardOnlyUnavailable answers an assessment under the forward-only policy,
// whose scoring is research loop step 5. It reports unavailable, which a later
// assessment can replace, and never passes or fails a trial.
func forwardOnlyUnavailable(p forward.AssessmentPlanRecord, w forward.Record, b account.CappedState, starts []strategytrial.Start, at time.Time) forward.Assessment {
	d := w.Declaration
	a := forward.Assessment{PlanID: p.Plan.ID, DeclarationID: d.ID, StrategyID: d.StrategyID, SleeveID: d.SleeveID, Policy: forward.AssessmentPolicyForwardOnly, At: at.UTC(), Status: "unavailable", Reason: "forward_only_policy_not_built", PlanSHA256: p.SHA256, WindowSHA256: w.SHA256, SourceSHA256: w.SourceSHA256, JournalVersion: b.Version, JournalSHA256: workerplan.Hash(b), SearchStarts: starts, SearchTotal: int64(len(starts)), FamilySHA256: workerplan.Hash(starts), FillSHA256: []string{}}
	a.SHA256 = workerplan.Hash(a)
	return a
}

func (m *Memory) evaluateAssessment(p forward.AssessmentPlanRecord, w forward.Record, b account.CappedState, starts []strategytrial.Start, pending bool, at time.Time) forward.Assessment {
	return evaluateAssessmentForGate(p, w, b, starts, pending, at, m.strategyGates[w.Declaration.GateID])
}
