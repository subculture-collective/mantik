package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
)

// Qualification-cycle collector (#168): assembles one cycle's reviewed
// incubation input from retained bars, corporate actions, live quotes and a
// benchmark index, for a running supervisor to execute. Assembly is pure; all
// I/O (bars, actions, rates, quotes, calendar, staging) lives in the CLI wiring
// so this stays unit-testable.

// QualCycleRecord is one collector attempt. Missed cycles are recorded with
// their reason and are never back-filled.
type QualCycleRecord struct {
	At            time.Time `json:"at"`
	Status        string    `json:"status"` // collected | missed | failed | early
	Reason        string    `json:"reason,omitempty"`
	DeclarationID string    `json:"declaration_id"`
	PlanID        string    `json:"plan_id"`
	CycleID       string    `json:"cycle_id,omitempty"`
}

// AppendQualCycleRecord appends one attempt to <dir>/qual-cycles.jsonl
// (0700 dir, 0600 file), creating the journal directory if needed.
func AppendQualCycleRecord(dir string, rec QualCycleRecord) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "qual-cycles.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(rec)
}

// QualSessionOpen reports whether at falls inside a calendar session.
func QualSessionOpen(cal *IncubationCalendar, at time.Time) bool {
	if cal == nil {
		return false
	}
	for _, s := range cal.Sessions {
		if !at.Before(s.OpenAt) && at.Before(s.CloseAt) {
			return true
		}
	}
	return false
}

// QualCashIndex is the total-return index of cash since the window's first day:
// 1 at the start, then the retained bill yield compounded per calendar day. Each
// day uses the rate known when it began, so a later cycle extends the same index.
func QualCashIndex(rates marketdata.CashRates, start, at time.Time) (string, error) {
	day, today := start.UTC().Truncate(24*time.Hour), at.UTC().Truncate(24*time.Hour)
	index := big.NewRat(1, 1)
	for ; day.Before(today); day = day.AddDate(0, 0, 1) {
		next := day.AddDate(0, 0, 1)
		earned, err := rates.Accrual(day.Format(time.DateOnly), next.Format(time.DateOnly), day)
		if err != nil {
			return "", err
		}
		index.Mul(index, earned.Add(earned, big.NewRat(1, 1)))
	}
	return index.FloatString(18), nil
}

// QualBenchmark names the stock a declared benchmark holds, or "" for cash. A
// stock benchmark is named "hold" and gives its symbol as the "asset" parameter.
func QualBenchmark(spec strategy.Spec) (string, error) {
	switch asset := spec.Params["asset"]; {
	case spec.Name == "cash" && len(spec.Params) == 0:
		return "", nil
	case spec.Name == "hold" && len(spec.Params) == 1 && asset != "":
		return asset, nil
	}
	return "", fmt.Errorf("collector knows no %q benchmark: use cash, or hold with one asset parameter", spec.Name)
}

// QualActions reads one symbol's splits and cash dividends that went ex after
// its first bar, through at's New York date. A record it cannot apply in that
// range is an error, so prices are never left silently unadjusted.
func QualActions(snapshots []alpaca.CorporateActionSnapshot, symbol, first string, at time.Time) ([]marketdata.CorporateAction, error) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		return nil, err
	}
	reads, err := marketdata.ReadAlpacaActions(snapshots, symbol)
	if err != nil {
		return nil, err
	}
	out, today := []marketdata.CorporateAction{}, at.In(zone).Format(time.DateOnly)
	for _, r := range reads {
		if ex := r.Action.ExDate; ex != "" && (ex <= first || ex > today) {
			continue
		}
		if r.Err != nil {
			return nil, r.Err
		}
		out = append(out, r.Action)
	}
	return out, nil
}

// QualBaseBars returns a benchmark stock's bars from the last session before the
// window. That base session never changes during the window.
func QualBaseBars(bars []storage.DailyBar, start time.Time) ([]storage.DailyBar, error) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		return nil, err
	}
	first := start.In(zone).Format(time.DateOnly)
	base := -1
	for i, b := range bars {
		if b.Date < first {
			base = i
		}
	}
	if base < 0 {
		return nil, errors.New("benchmark has no bar before the window")
	}
	return bars[base:], nil
}

// QualStockIndex is a stock's total-return index: the quote's midpoint over the
// adjusted close of the base session, which bars must start at. The ratio of
// two cycles' indices is the return between them, with each dividend reinvested
// when the stock goes ex.
func QualStockIndex(symbol string, bars []storage.DailyBar, actions []marketdata.CorporateAction, q account.IncubationQuote, at time.Time) (string, error) {
	index, err := qualIndexAt(symbol, bars, actions, incubationMarks(map[string]account.IncubationQuote{symbol: q})[symbol], at)
	if err != nil {
		return "", err
	}
	return index.FloatString(18), nil
}

// qualIndexAt is QualStockIndex for a price mark, with the actions known at at.
func qualIndexAt(symbol string, bars []storage.DailyBar, actions []marketdata.CorporateAction, mark string, at time.Time) (*big.Rat, error) {
	series, err := marketdata.Adjust(symbol, bars, actions, at)
	if err != nil {
		return nil, err
	}
	if len(series.Bars) == 0 {
		return nil, errors.New("benchmark has no base bar")
	}
	mid, mok := new(big.Rat).SetString(mark)
	base, bok := new(big.Rat).SetString(series.Bars[0].Close)
	if !mok || !bok || mid.Sign() <= 0 || base.Sign() <= 0 {
		return nil, fmt.Errorf("benchmark %s has no usable price", symbol)
	}
	return mid.Quo(mid, base), nil
}

// QualOrderLimits prices each side to execute now: buys up to the ask plus the
// gate's slippage, sells down to the bid less it.
func QualOrderLimits(quotes map[string]account.IncubationQuote, slippage *big.Rat) (buys, sells map[string]string, err error) {
	buys, sells = map[string]string{}, map[string]string{}
	one := big.NewRat(1, 1)
	for asset, q := range quotes {
		bid, bok := new(big.Rat).SetString(q.Bid)
		ask, aok := new(big.Rat).SetString(q.Ask)
		if !bok || !aok {
			return nil, nil, fmt.Errorf("quote %s has no usable price", asset)
		}
		buys[asset] = alpaca.StockLimit(ask.Mul(ask, new(big.Rat).Add(one, slippage)), true).FloatString(4)
		sells[asset] = alpaca.StockLimit(bid.Mul(bid, new(big.Rat).Sub(one, slippage)), false).FloatString(4)
	}
	return buys, sells, nil
}

// QualCycleData carries the assembled external evidence for one cycle.
// BenchmarkAt is when BenchmarkIndex was read; BenchmarkSource says from what.
type QualCycleData struct {
	Bars               map[string][]storage.DailyBar
	Actions            map[string][]marketdata.CorporateAction
	Quotes             map[string]account.IncubationQuote
	Calendar           *IncubationCalendar
	BenchmarkIndex     string
	BenchmarkSource    string
	BenchmarkAt        time.Time
	Limits, SellLimits map[string]string
	Fees               map[string]string
}

// NewBenchmarkObservation records a benchmark index observed at observedAt
// with its source statement, valid for a cycle that executes at executeAt.
func NewBenchmarkObservation(strategyID, index, source string, observedAt, executeAt time.Time) (forward.BenchmarkObservation, error) {
	obs := forward.BenchmarkObservation{
		StrategyID:    strategyID,
		Index:         index,
		EvidenceClass: "prospective_market_unqualified",
		ObservedAt:    observedAt,
		ReceivedAt:    observedAt,
	}
	raw, err := json.Marshal(struct {
		StrategyID, Index, EvidenceClass, Source string
		ObservedAt, ReceivedAt                   time.Time
	}{obs.StrategyID, obs.Index, obs.EvidenceClass, source, obs.ObservedAt, obs.ReceivedAt})
	if err != nil {
		return obs, err
	}
	obs.Raw, obs.SourceSHA256 = raw, forward.SourceDigest(raw)
	if err := obs.Validate(executeAt); err != nil {
		return obs, fmt.Errorf("benchmark observation: %w", err)
	}
	return obs, nil
}

// AssembleQualificationCycle builds the reviewed incubation input for one
// qualification cycle. The strategy template (compile config, sleeve, gate,
// risk) is operator-reviewed static config; everything time-varying comes
// from retained bars and the live observations supplied in data.
func AssembleQualificationCycle(planID, benchStrategyID string, tmpl IncubationStrategyInput, data QualCycleData, decidedAt, executeAt time.Time) (IncubationInput, error) {
	if tmpl.SleeveID == "" || tmpl.GateID == "" || len(tmpl.Assets) == 0 {
		return IncubationInput{}, fmt.Errorf("strategy template requires sleeve, gate and assets")
	}
	if len(data.Quotes) == 0 || data.Calendar == nil {
		return IncubationInput{}, fmt.Errorf("collector requires quotes and calendar")
	}
	if !QualSessionOpen(data.Calendar, decidedAt) {
		return IncubationInput{}, fmt.Errorf("decision time outside session (missed cycle, never back-filled)")
	}
	for symbol, q := range data.Quotes {
		if err := account.ValidateIncubationQuote(q, decidedAt, executeAt); err != nil {
			return IncubationInput{}, fmt.Errorf("quote %s: %w", symbol, err)
		}
	}
	obs, err := NewBenchmarkObservation(benchStrategyID, data.BenchmarkIndex, data.BenchmarkSource, data.BenchmarkAt, executeAt)
	if err != nil {
		return IncubationInput{}, err
	}
	entry := tmpl
	entry.Bars = data.Bars
	entry.Actions = data.Actions
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d", planID, tmpl.SleeveID, decidedAt.Unix())))
	cycleID := fmt.Sprintf("qual-%s-%s", hex.EncodeToString(sum[:])[:12], decidedAt.UTC().Format("20060102T150405Z"))
	return IncubationInput{
		Qualification: &forward.Collection{PlanID: planID, Benchmark: obs},
		Calendar:      data.Calendar,
		ID:            cycleID,
		DecidedAt:     decidedAt,
		ExecuteAt:     executeAt,
		At:            decidedAt,
		Quotes:        data.Quotes,
		Limits:        data.Limits,
		SellLimits:    data.SellLimits,
		Fees:          data.Fees,
		Strategies:    []IncubationStrategyInput{entry},
	}, nil
}
