package service

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
)

// TrialCycleData is one session's observations for a trial book's cycle.
// Bars and actions are keyed by symbol; quotes, limits and fees cover every
// symbol of every trial in the cycle.
type TrialCycleData struct {
	Bars                     map[string][]storage.DailyBar
	Actions                  map[string][]marketdata.CorporateAction
	Quotes                   map[string]account.IncubationQuote
	Calendar                 *IncubationCalendar
	Limits, SellLimits, Fees map[string]string
	// Balance is the account's equity reading for this cycle. Sizing uses
	// the lower of it and the book's own equity.
	Balance *allocation.AccountBalance
	// Benchmark is the hold-SPY index observed with the quotes. Each trial's
	// forward-only assessment compares its sleeve with it.
	Benchmark *forward.BenchmarkObservation
	// Risk is a promoted sleeve's sizing risk (TrialRisk). A trial sleeve
	// without one sizes with "1", as every trial shares its pool equally.
	Risk map[string]string
}

// TrialsInCycle returns the book's trials that take part in a cycle at at:
// their window has started, and their outcome is still open or their sleeve
// still holds shares or an open order. A trial past its window is kept until
// its sleeve is flat, so the runner can close it; the runner holds no
// position past the declared exit. A promoted trial is passed as active, so
// it keeps trading as a qualified sleeve.
func TrialsInCycle(trials []forwardtrial.Trial, book string, active map[string]bool, at time.Time) []forwardtrial.Trial {
	var out []forwardtrial.Trial
	for _, t := range trials {
		if t.BookID == book && !at.Before(t.WindowStart) && t.Running(at, active) {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b forwardtrial.Trial) int { return cmp.Compare(a.SleeveID, b.SleeveID) })
	return out
}

// TrialSymbols is the sorted union of the trials' symbols.
func TrialSymbols(trials []forwardtrial.Trial) []string {
	var out []string
	for _, t := range trials {
		for _, s := range t.Symbols {
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	slices.Sort(out)
	return out
}

// AssembleTrialCycle builds one incubation cycle for a trial book: one sleeve
// per trial, each bound to its gate and forward declaration and reading only
// its own stocks' bars and actions. It refuses a cycle without a balance
// reading, a quote for every symbol, or an open session.
func AssembleTrialCycle(book string, trials []forwardtrial.Trial, data TrialCycleData, decidedAt, executeAt time.Time) (IncubationInput, error) {
	if book == "" || len(trials) == 0 {
		return IncubationInput{}, errors.New("a trial cycle needs a book and at least one trial")
	}
	if data.Calendar == nil || !QualSessionOpen(data.Calendar, decidedAt) {
		return IncubationInput{}, errors.New("decision time outside session (missed cycle, never back-filled)")
	}
	if data.Balance == nil {
		return IncubationInput{}, account.ErrBalanceRequired
	}
	if data.Benchmark == nil || data.Benchmark.Validate(executeAt) != nil {
		return IncubationInput{}, errors.New("a trial cycle needs the benchmark index observed with its quotes")
	}
	for symbol, q := range data.Quotes {
		if err := account.ValidateIncubationQuote(q, decidedAt, executeAt); err != nil {
			return IncubationInput{}, fmt.Errorf("quote %s: %w", symbol, err)
		}
	}
	in := IncubationInput{
		Calendar: data.Calendar, DecidedAt: decidedAt, ExecuteAt: executeAt, At: decidedAt,
		Quotes: data.Quotes, Limits: data.Limits, SellLimits: data.SellLimits, Fees: data.Fees, Balance: data.Balance, Benchmark: data.Benchmark,
	}
	seen := map[string]bool{}
	for _, t := range trials {
		if t.BookID != book || seen[t.SleeveID] {
			return IncubationInput{}, fmt.Errorf("trial %s is not a distinct trial of book %s", t.ID, book)
		}
		seen[t.SleeveID] = true
		def, err := trialDefinition(t)
		if err != nil {
			return IncubationInput{}, err
		}
		risk := "1"
		if r, ok := data.Risk[t.SleeveID]; ok {
			risk = r
		}
		entry := IncubationStrategyInput{
			SleeveID: t.SleeveID, GateID: t.GateID, Risk: risk, ForwardDeclarationID: t.DeclarationID,
			Expression: &def, Assets: slices.Clone(t.Symbols),
			Bars: map[string][]storage.DailyBar{}, Actions: map[string][]marketdata.CorporateAction{},
		}
		for _, s := range t.Symbols {
			if len(data.Bars[s]) == 0 {
				return IncubationInput{}, fmt.Errorf("trial %s: no daily bars for %s", t.ID, s)
			}
			if _, ok := data.Quotes[s]; !ok {
				return IncubationInput{}, fmt.Errorf("trial %s: no quote for %s", t.ID, s)
			}
			entry.Bars[s] = data.Bars[s]
			entry.Actions[s] = data.Actions[s]
		}
		if _, err = TrialSpec(t); err != nil {
			return IncubationInput{}, err
		}
		in.Strategies = append(in.Strategies, entry)
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d", book, decidedAt.Unix())))
	in.ID = fmt.Sprintf("trial-%s-%s", hex.EncodeToString(sum[:])[:12], decidedAt.UTC().Format("20060102T150405Z"))
	return in, nil
}

func trialDefinition(t forwardtrial.Trial) (strategyspec.Definition, error) {
	var def strategyspec.Definition
	decoder := json.NewDecoder(bytes.NewReader(t.Definition))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&def); err != nil {
		return def, fmt.Errorf("trial %s definition: %w", t.ID, err)
	}
	return def, nil
}

// TrialSpec compiles a trial's rule for its stocks and checks that it is
// still the strategy the trial was admitted with and reads only daily bars.
func TrialSpec(t forwardtrial.Trial) (strategy.Spec, error) {
	def, err := trialDefinition(t)
	if err != nil {
		return strategy.Spec{}, err
	}
	compiled, _, err := CompileIncubationStrategy(IncubationStrategyInput{Expression: &def, Assets: t.Symbols})
	if err != nil {
		return strategy.Spec{}, fmt.Errorf("trial %s: %w", t.ID, err)
	}
	meta := compiled.Spec()
	if id, err := meta.ID(); err != nil || id != t.StrategyID {
		return strategy.Spec{}, fmt.Errorf("trial %s no longer compiles to its strategy", t.ID)
	}
	for _, kind := range meta.Data {
		if kind != strategy.KindDailyBars {
			return strategy.Spec{}, fmt.Errorf("trial %s needs %s; the trial collector reads daily bars only", t.ID, kind)
		}
	}
	return meta, nil
}

// TrialCycleRecord is one trial collector attempt. A missed cycle is never
// back-filled.
type TrialCycleRecord struct {
	At      time.Time `json:"at"`
	Status  string    `json:"status"` // collected | idle | missed | failed
	Reason  string    `json:"reason,omitempty"`
	BookID  string    `json:"book_id"`
	CycleID string    `json:"cycle_id,omitempty"`
	Trials  []string  `json:"trials,omitempty"`
	// Unavailable records trials that remain in their forward window but could
	// not join this cycle. Every symbol in a trial and the shared benchmark
	// must have a fresh quote. An omission never creates a target or a sell.
	Unavailable map[string]string `json:"unavailable,omitempty"`
	// Assessed is each trial assessed before the cycle: its status and
	// reason, or the error.
	Assessed map[string]string `json:"assessed,omitempty"`
	// Reviewed is each promoted sleeve's daily review: its action and
	// reasons, or the error.
	Reviewed map[string]string `json:"reviewed,omitempty"`
}

// AppendTrialCycleRecord appends one attempt to <dir>/trial-cycles.jsonl
// (0700 directory, 0600 file).
func AppendTrialCycleRecord(dir string, rec TrialCycleRecord) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "trial-cycles.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return json.NewEncoder(f).Encode(rec)
}
