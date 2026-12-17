package backtest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// ActionRuleExDateOpen gives a retained action that was received after its
// ex-date the knowledge clock 09:30 New York on its ex-date. An earlier receipt
// keeps its own clock. Splits and dividends are announced before they go ex,
// and the engine applies an action at the first session open on or after its
// ex-date, so the rule never lets a strategy see an action before the market
// does. It is an assumption, like the bar publication rule.
const ActionRuleExDateOpen = "alpaca-action-ex-date-open-v1"

// PayDateRuleMedianLag gives a cash dividend that the provider lists without a
// pay date the pay date ex-date plus the asset's median lag, in exchange
// sessions, between ex-date and pay date. The median comes from the asset's
// retained cash dividends that list both dates, read at the gate's read clock;
// with an even count it takes the longer of the two middle lags, so the
// assumed cash never arrives earlier than the middle of the record. An asset
// without such a record gets no assumed date. It is an assumption, like the
// action clock; it changes when the cash arrives, never the amount.
const PayDateRuleMedianLag = "ex-date-median-pay-lag-v1"

// BenchmarkSlack is the tracking allowance beyond costs; see
// strategygate.BenchmarkTracking.
const BenchmarkSlack = "0.005"

const maxUncovered = 10

// GateActions takes every split and cash dividend for each gate asset from
// retained provider pages read at asOf. Symbols lists each asset's tickers.
//
// A calendar session is covered when it lies in the process-date window of a
// complete retained page chain for the asset's ticker: a first page followed,
// through its continuation tokens, by a terminal page. Records from every page
// are read; one provider record repeated across pages becomes one action at its
// earliest receipt. When a source ID has several versions, the latest received
// one is applied and earlier ones are excluded.
//
// A cash dividend without a pay date gets one from PayDateRuleMedianLag when
// the asset has records that list both dates; it is applied and listed as
// assumed. A record that cannot be applied (such a dividend for an asset
// without those records, an in-kind distribution or an invalid record) is
// refused when its ex-date falls inside
// the calendar, or its ex-date is unreadable, and is otherwise excluded. Either
// way its reason is recorded. Coverage is complete only when every asset has
// no uncovered session and no refused record.
func GateActions(calendar []string, symbols map[string][]string, pages []alpacarecord.CorporateActionSnapshot, asOf time.Time) (map[string][]marketdata.CorporateAction, strategygate.ActionCoverage, error) {
	return GateActionsWithDistributionProof(calendar, symbols, pages, asOf, nil)
}

// GateActionsWithDistributionProof accepts independently reviewed evidence for
// existing holders of a new symbol. Frozen replay supplies no such evidence.
func GateActionsWithDistributionProof(calendar []string, symbols map[string][]string, pages []alpacarecord.CorporateActionSnapshot, asOf time.Time, proofs map[string]DistributionProof) (map[string][]marketdata.CorporateAction, strategygate.ActionCoverage, error) {
	out := strategygate.ActionCoverage{Rule: ActionRuleExDateOpen, Complete: true, Assets: []strategygate.AssetAction{}}
	actions := map[string][]marketdata.CorporateAction{}
	if len(calendar) == 0 || asOf.IsZero() {
		return actions, out, errors.New("action coverage requires a calendar and read clock")
	}
	first, last := calendar[0], calendar[len(calendar)-1]
	visible := []alpacarecord.CorporateActionSnapshot{}
	for _, p := range pages {
		if !p.AvailableAt.IsZero() && !p.AvailableAt.After(asOf) {
			visible = append(visible, p)
		}
	}
	for _, asset := range slices.Sorted(func(yield func(string) bool) {
		for a := range symbols {
			if !yield(a) {
				return
			}
		}
	}) {
		tickers := slices.Sorted(slices.Values(symbols[asset]))
		tickers = slices.Compact(tickers)
		review := strategygate.AssetAction{Asset: asset, Symbols: tickers, Uncovered: []string{}, Excluded: []strategygate.ExcludedAction{}, Refused: []strategygate.ExcludedAction{}}
		covered := map[string]bool{}
		mine := []alpacarecord.CorporateActionSnapshot{}
		for _, p := range visible {
			if slices.ContainsFunc(tickers, func(t string) bool { return slices.Contains(p.Symbols, t) }) {
				mine = append(mine, p)
			}
		}
		for _, chain := range completeChains(mine) {
			review.Pages += len(chain)
			for _, d := range calendar {
				if d >= chain[0].Start && d <= chain[0].End {
					covered[d] = true
				}
			}
		}
		for _, d := range calendar {
			if !covered[d] && len(review.Uncovered) < maxUncovered {
				review.Uncovered = append(review.Uncovered, d)
			}
		}
		latest, duplicates, superseded, err := latestAlpacaActions(mine, tickers)
		if err != nil {
			return actions, out, err
		}
		review.Duplicates = duplicates
		review.Excluded = append(review.Excluded, superseded...)
		lag, records := medianPayLag(latest)
		for _, v := range latest {
			inCalendar := v.action.ExDate >= first && v.action.ExDate <= last
			if v.read.Reason == "dividend_without_pay_date" && lag >= 0 {
				if ex, err := time.Parse(time.DateOnly, v.action.ExDate); err == nil {
					a := v.action
					a.PayDate = addSessions(ex, lag).Format(time.DateOnly)
					if marketdata.CheckAction(a) == nil {
						v.action, v.read.Err = a, nil
						review.PayLag = &strategygate.PayLag{Rule: PayDateRuleMedianLag, Sessions: lag, Records: records}
						review.Assumed = append(review.Assumed, strategygate.AssumedPayDate{SourceID: a.SourceID, ExDate: a.ExDate, PayDate: a.PayDate})
					}
				}
			}
			if v.read.Err != nil {
				if _, err := time.Parse(time.DateOnly, v.action.ExDate); err != nil || inCalendar {
					if proof, ok := proofs[v.action.SourceID]; ok && unaffectedDistribution(v.action, tickers, visible, asOf, proof) {
						review.Excluded = append(review.Excluded, excluded(v.action, "existing_new_symbol_unaffected"))
						continue
					}
					review.Refused = append(review.Refused, excluded(v.action, v.read.Reason))
				} else {
					review.Excluded = append(review.Excluded, excluded(v.action, v.read.Reason))
				}
				continue
			}
			a := v.action
			ex, _ := time.Parse(time.DateOnly, a.ExDate)
			if rule := time.Date(ex.Year(), ex.Month(), ex.Day(), 9, 30, 0, 0, gateZone).UTC(); a.KnownAt.After(rule) {
				a.KnownAt = rule
				review.RuleClocks++
			}
			if inCalendar {
				if a.Kind == "split" {
					review.Splits++
				} else {
					review.Dividends++
				}
			}
			actions[asset] = append(actions[asset], a)
		}
		if len(review.Uncovered) > 0 || len(review.Refused) > 0 {
			out.Complete = false
		}
		out.Assets = append(out.Assets, review)
	}
	return actions, out, nil
}

// ActionSourceTiingo names Tiingo end-of-day rows as an action source.
const ActionSourceTiingo = "tiingo-eod-daily"

// TiingoGateActions takes every split and cash dividend for each gate asset
// from its retained Tiingo rows (divCash and splitFactor on the ex-date) under
// marketdata.TiingoEODDaily2015NY. Rows must already be read at asOf.
//
// A calendar session is covered when the asset has a Tiingo row for it, so
// the actions come from the same rows as the bars. Tiingo gives no pay dates:
// every cash dividend is paid by PayDateRuleMedianLag, with the asset's lag
// taken from its retained Alpaca records that list both dates, read at asOf
// (symbols lists each asset's tickers for that lookup). A dividend for an
// asset without such records is refused when its ex-date falls inside the
// calendar and excluded otherwise. A known-at clock later than 09:30 New York
// on the ex-date takes that clock. Coverage is complete only when every asset
// has no uncovered session and no refused record.
func TiingoGateActions(calendar []string, rows map[string][]storage.TiingoDaily, symbols map[string][]string, pages []alpacarecord.CorporateActionSnapshot, asOf time.Time) (map[string][]marketdata.CorporateAction, strategygate.ActionCoverage, error) {
	out := strategygate.ActionCoverage{Rule: marketdata.TiingoEODDaily2015NY, Source: ActionSourceTiingo, Complete: true, Assets: []strategygate.AssetAction{}}
	actions := map[string][]marketdata.CorporateAction{}
	if len(calendar) == 0 || asOf.IsZero() {
		return actions, out, errors.New("action coverage requires a calendar and read clock")
	}
	first, last := calendar[0], calendar[len(calendar)-1]
	visible := []alpacarecord.CorporateActionSnapshot{}
	for _, p := range pages {
		if !p.AvailableAt.IsZero() && !p.AvailableAt.After(asOf) {
			visible = append(visible, p)
		}
	}
	for _, asset := range slices.Sorted(maps.Keys(rows)) {
		tickers := slices.Compact(slices.Sorted(slices.Values(symbols[asset])))
		review := strategygate.AssetAction{Asset: asset, Symbols: tickers, Uncovered: []string{}, Excluded: []strategygate.ExcludedAction{}, Refused: []strategygate.ExcludedAction{}}
		have := map[string]bool{}
		for _, r := range rows[asset] {
			if r.AssetID != asset || r.ReceivedAt.After(asOf) {
				return actions, out, fmt.Errorf("Tiingo rows for %s must be that asset's, read at the gate clock", asset)
			}
			have[r.Date] = true
		}
		for _, d := range calendar {
			if !have[d] && len(review.Uncovered) < maxUncovered {
				review.Uncovered = append(review.Uncovered, d)
			}
		}
		mine := []alpacarecord.CorporateActionSnapshot{}
		for _, p := range visible {
			if slices.ContainsFunc(tickers, func(t string) bool { return slices.Contains(p.Symbols, t) }) {
				mine = append(mine, p)
			}
		}
		latest, _, _, err := latestAlpacaActions(mine, tickers)
		if err != nil {
			return actions, out, err
		}
		lag, records := medianPayLag(latest)
		for _, a := range marketdata.TiingoActions(rows[asset]) {
			inCalendar := a.ExDate >= first && a.ExDate <= last
			ex, _ := time.Parse(time.DateOnly, a.ExDate)
			if a.Kind == "cash_dividend" {
				if lag < 0 {
					if inCalendar {
						review.Refused = append(review.Refused, excluded(a, "dividend_without_pay_lag_records"))
					} else {
						review.Excluded = append(review.Excluded, excluded(a, "dividend_without_pay_lag_records"))
					}
					continue
				}
				a.PayDate = addSessions(ex, lag).Format(time.DateOnly)
				review.PayLag = &strategygate.PayLag{Rule: PayDateRuleMedianLag, Sessions: lag, Records: records}
				review.Assumed = append(review.Assumed, strategygate.AssumedPayDate{SourceID: a.SourceID, ExDate: a.ExDate, PayDate: a.PayDate})
			}
			if err := marketdata.CheckAction(a); err != nil {
				if inCalendar {
					review.Refused = append(review.Refused, excluded(a, "invalid_action"))
				} else {
					review.Excluded = append(review.Excluded, excluded(a, "invalid_action"))
				}
				continue
			}
			if rule := time.Date(ex.Year(), ex.Month(), ex.Day(), 9, 30, 0, 0, gateZone).UTC(); a.KnownAt.After(rule) {
				a.KnownAt = rule
				review.RuleClocks++
			}
			if inCalendar {
				if a.Kind == "split" {
					review.Splits++
				} else {
					review.Dividends++
				}
			}
			actions[asset] = append(actions[asset], a)
		}
		if len(review.Uncovered) > 0 || len(review.Refused) > 0 {
			out.Complete = false
		}
		out.Assets = append(out.Assets, review)
	}
	return actions, out, nil
}

// alpacaVersion is one distinct version of a provider record.
type alpacaVersion struct {
	action marketdata.CorporateAction
	read   marketdata.AlpacaRead
}

// latestAlpacaActions reads every record on the pages for the tickers, then
// keeps one action per source ID: its latest received version, at the
// earliest receipt of that exact version. It returns them in source ID order
// with the count of collapsed repeats and the superseded versions.
func latestAlpacaActions(pages []alpacarecord.CorporateActionSnapshot, tickers []string) ([]alpacaVersion, int, []strategygate.ExcludedAction, error) {
	duplicates := 0
	superseded := []strategygate.ExcludedAction{}
	bySource := map[string][]alpacaVersion{}
	order := []string{}
	for _, ticker := range tickers {
		reads, err := marketdata.ReadAlpacaActions(pages, ticker)
		if err != nil {
			return nil, 0, nil, err
		}
		for _, r := range reads {
			key := r.Action.SourceID
			if _, ok := bySource[key]; !ok {
				order = append(order, key)
			}
			same := slices.IndexFunc(bySource[key], func(v alpacaVersion) bool {
				a, b := v.action, r.Action
				a.KnownAt, b.KnownAt = time.Time{}, time.Time{}
				return a == b && v.read.Reason == r.Reason
			})
			if same >= 0 {
				duplicates++
				if r.Action.KnownAt.Before(bySource[key][same].action.KnownAt) {
					bySource[key][same].action.KnownAt = r.Action.KnownAt
				}
				continue
			}
			bySource[key] = append(bySource[key], alpacaVersion{r.Action, r})
		}
	}
	slices.Sort(order)
	latest := make([]alpacaVersion, 0, len(order))
	for _, id := range order {
		versions := bySource[id]
		slices.SortStableFunc(versions, func(a, b alpacaVersion) int { return a.action.KnownAt.Compare(b.action.KnownAt) })
		for _, v := range versions[:len(versions)-1] {
			superseded = append(superseded, excluded(v.action, "superseded_by_later_receipt"))
		}
		latest = append(latest, versions[len(versions)-1])
	}
	return latest, duplicates, superseded, nil
}

// medianPayLag returns PayDateRuleMedianLag's lag in exchange sessions over
// the valid cash dividends that list both dates, and how many there were; -1
// when there are none. With an even count it takes the longer middle lag.
func medianPayLag(latest []alpacaVersion) (int, int) {
	lags := []int{}
	for _, v := range latest {
		if v.read.Err == nil && v.action.Kind == "cash_dividend" {
			ex, _ := time.Parse(time.DateOnly, v.action.ExDate)
			pay, _ := time.Parse(time.DateOnly, v.action.PayDate)
			lags = append(lags, sessionsAfter(ex, pay))
		}
	}
	if len(lags) == 0 {
		return -1, 0
	}
	slices.Sort(lags)
	return lags[len(lags)/2], len(lags)
}

func excluded(a marketdata.CorporateAction, reason string) strategygate.ExcludedAction {
	return strategygate.ExcludedAction{SourceID: a.SourceID, Kind: a.Kind, ExDate: a.ExDate, Reason: reason}
}

// completeChains returns each first page linked by its continuation tokens to
// a terminal page with the same query scope. A broken or ambiguous link leaves
// that chain out.
func completeChains(pages []alpacarecord.CorporateActionSnapshot) [][]alpacarecord.CorporateActionSnapshot {
	scope := func(p alpacarecord.CorporateActionSnapshot) string {
		return strings.Join(append([]string{p.Contract, p.Start, p.End}, p.Symbols...), "\x00")
	}
	out := [][]alpacarecord.CorporateActionSnapshot{}
	for _, root := range pages {
		if root.PageToken != "" {
			continue
		}
		chain := []alpacarecord.CorporateActionSnapshot{root}
		for current := root; ; {
			if current.PageState == "terminal_page_only" {
				out = append(out, chain)
				break
			}
			if current.NextPageToken == nil || *current.NextPageToken == "" || len(chain) >= 32 {
				break
			}
			next := -1
			for i, p := range pages {
				if p.PageToken == *current.NextPageToken && scope(p) == scope(root) {
					if next >= 0 {
						next = -2
						break
					}
					next = i
				}
			}
			if next < 0 {
				break
			}
			current = pages[next]
			chain = append(chain, current)
		}
	}
	return out
}

type holdBenchmark struct{ asset string }

func (h holdBenchmark) Spec() strategy.Spec {
	return strategy.Spec{Name: "benchmark-hold", Version: "1", Data: []string{strategy.KindDailyBars}}
}
func (h holdBenchmark) Decide(strategy.View) (strategy.Decision, error) {
	return strategy.Decision{Targets: []strategy.Target{{Asset: h.asset, Weight: "1"}}}, nil
}

// TrackBenchmark runs a buy-and-hold of the benchmark asset through the engine
// on the gate source and compares it with the declared benchmark reference. It
// measures from the first close with a position to the last session, using the
// declared balance, account and base cost on an unlevered book. A gap beyond the
// allowance is compared again with a reference that also leaves each dividend
// uninvested until it is paid: over decades, or after a large special dividend,
// that wait alone can exceed the slack. It is never a registered trial.
func TrackBenchmark(ctx context.Context, src strategy.BarSource, asset string, calendar []string, balance string, kind account.Type, cost engine.CostModel, reference strategygate.Reference) (strategygate.BenchmarkTracking, error) {
	out := strategygate.BenchmarkTracking{Asset: asset, Slack: BenchmarkSlack}
	if len(calendar) < 3 {
		return out, errors.New("benchmark self-check requires at least three sessions")
	}
	start, _ := time.Parse(time.DateOnly, calendar[0])
	end, err := time.Parse(time.DateOnly, calendar[len(calendar)-1])
	if err != nil {
		return out, err
	}
	r, err := engine.Run(ctx, engine.Config{Strategy: holdBenchmark{asset}, Source: src, Assets: []string{asset}, Start: start, End: time.Date(end.Year(), end.Month(), end.Day(), 23, 59, 0, 0, gateZone).UTC(), InitialCash: balance, Account: kind, Cost: cost, Unlevered: true})
	if err != nil {
		return out, fmt.Errorf("benchmark self-check run: %w", err)
	}
	from := slices.IndexFunc(r.Days, func(d engine.Day) bool { return len(d.Positions) > 0 })
	if from < 0 || from == len(r.Days)-1 {
		return out, errors.New("benchmark self-check never held the benchmark")
	}
	refs := map[string]string{}
	for _, x := range reference.Returns {
		refs[x.Date] = x.Return
	}
	runGrowth, refGrowth, waitGrowth := 1.0, 1.0, 1.0
	unpaid := func(d engine.Day) float64 {
		var owed, equity float64
		_, _ = fmt.Sscan(d.Receivable, &owed)
		if _, err := fmt.Sscan(d.Equity, &equity); err != nil || equity <= 0 {
			return 0
		}
		return owed / equity
	}
	for i, d := range r.Days[from+1:] {
		var x, y float64
		ref, ok := refs[d.Date]
		if _, err := fmt.Sscan(d.Return, &x); err != nil {
			return out, err
		}
		if _, err := fmt.Sscan(ref, &y); !ok || err != nil {
			return out, fmt.Errorf("benchmark self-check has no reference return on %s", d.Date)
		}
		runGrowth *= 1 + x
		refGrowth *= 1 + y
		// A dividend misses the ex-date session's return and each one after
		// it until it is paid.
		waitGrowth *= 1 + y*(1-max(unpaid(r.Days[from+i]), unpaid(d)))
	}
	var initial, paid, slack float64
	if _, err := fmt.Sscan(balance, &initial); err != nil || initial <= 0 {
		return out, errors.New("benchmark self-check requires a positive balance")
	}
	_, _ = fmt.Sscan(r.Diagnostics.CostPaid, &paid)
	_, _ = fmt.Sscan(BenchmarkSlack, &slack)
	gap := runGrowth/refGrowth - 1
	out.From, out.To = r.Days[from+1].Date, r.Days[len(r.Days)-1].Date
	out.RunGrowth, out.ReferenceGrowth = fmt.Sprintf("%.12f", runGrowth), fmt.Sprintf("%.12f", refGrowth)
	out.Gap, out.CostShare = fmt.Sprintf("%.12f", gap), fmt.Sprintf("%.12f", paid/initial)
	out.Passed = math.Abs(gap) <= paid/initial+slack
	if !out.Passed && waitGrowth != refGrowth {
		out.DividendWait = fmt.Sprintf("%.12f", waitGrowth/refGrowth-1)
		out.Passed = math.Abs(runGrowth/waitGrowth-1) <= paid/initial+slack
	}
	return out, nil
}
