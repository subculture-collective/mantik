package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theoryhistory"
	"git.subcult.tv/subculture-collective/mantik/internal/theoryrecord"
)

const (
	// TheoryCheckCapability is the readiness capability of the history check.
	TheoryCheckCapability = "theory_check"
	// theoryCheckIdle is how long the worker waits when no theory is due, and
	// theoryCheckGap how long between two checks.
	theoryCheckIdle = 5 * time.Minute
	theoryCheckGap  = time.Minute
	// theoryCheckTimeout stops a check that takes longer.
	theoryCheckTimeout = 30 * time.Minute
	// theoryCheckRetry is how long a failed check waits before its next
	// attempt.
	theoryCheckRetry = time.Hour
	// theoryCheckAssetAge is how long one read of Alpaca's asset list serves.
	theoryCheckAssetAge = 12 * time.Hour
	// theoryCheckPayDays is how far past the last session the action reads
	// run: Alpaca dates a dividend by its pay date.
	theoryCheckPayDays = marketScanPayDays
	// theoryCheckProviderTries is how many cycles in a row, over at least
	// theoryCheckProviderGrace, a theory's reads may fail at the provider
	// before the failure is recorded as an attempt. A shorter outage costs no
	// attempt.
	theoryCheckProviderTries = 3
	theoryCheckProviderGrace = 2 * time.Hour
	// theoryCheckDegraded is how many cycles in a row may fail before
	// readiness reports the check degraded.
	theoryCheckDegraded = 3
)

var theoryCheckCash = regexp.MustCompile(`^[1-9][0-9]{0,8}(\.[0-9]{1,2})?$`)

// TheoryCheckSource reads the provider for the history check. Every
// implementation keeps each original response before it returns.
type TheoryCheckSource interface {
	// Assets is the active US stock and ETF list, read in one request.
	Assets(context.Context) (alpaca.AssetSnapshot, error)
	// Bars is 1–100 symbols' raw daily bars from start through end.
	Bars(context.Context, []string, time.Time, time.Time) (alpaca.DailyBars, error)
	// CorporateActions is every corporate action Alpaca processed for the
	// symbols from start through end.
	CorporateActions(context.Context, []string, time.Time, time.Time) ([]alpaca.CorporateActionSnapshot, error)
}

// TheoryCheckStore holds the bars, theories, checks and trials the history
// check reads and writes.
type TheoryCheckStore interface {
	DailyBarStore
	DailyBarSpans(context.Context, []string) (map[string]storage.DailyBarSpan, error)
	storage.TheoryStore
	storage.TheoryCheckStore
	theoryrecord.Store
	strategytrial.Store
}

// errProvider marks a read that failed at the provider or the store, which
// is not the theory's fault and is not recorded at once.
type errProvider struct{ err error }

func (e errProvider) Error() string { return e.err.Error() }
func (e errProvider) Unwrap() error { return e.err }

// TheoryCheckWorker runs the history check of each kept theory, one at a
// time, oldest note first. It is a filter for research: it never creates an
// order, a size, an allocation or a forward trial. Call Run from only one
// goroutine.
type TheoryCheckWorker struct {
	source TheoryCheckSource
	cash   string
	assets alpaca.AssetSnapshot
	// stuck counts the cycles in a row a theory's reads failed, since the
	// first.
	stuck map[string]stuckReads

	mu       sync.RWMutex
	checked  bool
	polled   time.Time
	failures int
	last     string
}

type stuckReads struct {
	since  time.Time
	cycles int
}

// NewTheoryCheckWorker checks the opening cash of each run, in whole dollars
// and cents.
func NewTheoryCheckWorker(source TheoryCheckSource, cash string) (*TheoryCheckWorker, error) {
	if source == nil {
		return nil, errors.New("theory check requires a source")
	}
	if !theoryCheckCash.MatchString(cash) {
		return nil, errors.New("theory check cash must be a positive dollar amount, such as 1000")
	}
	return &TheoryCheckWorker{source: source, cash: cash, stuck: map[string]stuckReads{}}, nil
}

// Check reads what one theory's check needs, runs it and records it. A read
// that fails at the provider or the store returns an errProvider and records
// nothing.
func (w *TheoryCheckWorker) Check(ctx context.Context, store TheoryCheckStore, due storage.TheoryCheckDue, clock Clock) (theory.Check, error) {
	started := clock.Now().UTC()
	set, err := store.TheorySet(ctx, due.SetID)
	if err != nil {
		return theory.Check{}, errProvider{fmt.Errorf("theory set: %w", err)}
	}
	if due.Number < 1 || due.Number > len(set.Theories) || set.Theories[due.Number-1].Status != theory.Kept {
		return theory.Check{}, fmt.Errorf("theory %s/%d is not kept", due.SetID, due.Number)
	}
	kept := set.Theories[due.Number-1]
	// A theory that repeats an earlier one with the same rule on the same
	// stocks is dropped without a read (research loop step 6). New sets
	// drop repeats when they are stored; this catches sets stored before
	// that, or before the earlier theory's own record.
	self := theoryrecord.Record{SetID: set.ID, Number: due.Number, NoteAt: set.NoteAt, Theory: kept}
	ref, why, repeated, err := theoryrecord.Repeats(ctx, store, self)
	if err != nil {
		return theory.Check{}, errProvider{fmt.Errorf("earlier theories: %w", err)}
	}
	if repeated {
		check, err := theoryhistory.Check(ctx, store, theoryhistory.Input{Set: set.Summarize(), Number: due.Number, Attempt: due.Attempts + 1, Cash: w.cash, StartedAt: started, Repeats: &ref, Repeat: why}, clock.Now)
		if err != nil {
			return theory.Check{}, err
		}
		recorded, _, err := store.RecordTheoryCheck(ctx, check)
		if err != nil {
			return theory.Check{}, errProvider{fmt.Errorf("record check: %w", err)}
		}
		return recorded, nil
	}
	in := theoryhistory.Input{Set: set.Summarize(), Number: due.Number, Attempt: due.Attempts + 1, Cash: w.cash, Bars: map[string][]storage.DailyBar{}, StartedAt: started}
	session, ok := MarketScanSession(started, MarketScanEarliest)
	if !ok {
		return theory.Check{}, errProvider{errors.New("no complete session")}
	}
	in.Last = session
	if w.assets.ObservedAt.IsZero() || started.Sub(w.assets.ObservedAt) > theoryCheckAssetAge {
		snapshot, err := w.source.Assets(ctx)
		if err != nil {
			return theory.Check{}, errProvider{fmt.Errorf("asset list: %w", err)}
		}
		w.assets = snapshot
		in.Requests++
	}
	listed := map[string]string{}
	for _, a := range marketScanListed(w.assets.Assets) {
		listed[a.Symbol] = a.ID
	}
	for _, symbol := range kept.Symbols {
		in.Assets = append(in.Assets, theoryhistory.Asset{Symbol: symbol, AssetID: listed[symbol]})
	}
	if err := w.read(ctx, store, &in, clock); err != nil {
		return theory.Check{}, err
	}
	tallies, err := store.TheoryCheckTallies(ctx)
	if err != nil {
		return theory.Check{}, errProvider{fmt.Errorf("earlier checks: %w", err)}
	}
	in.Tallies = tallies
	check, err := theoryhistory.Check(ctx, store, in, clock.Now)
	if err != nil {
		return theory.Check{}, err
	}
	recorded, _, err := store.RecordTheoryCheck(ctx, check)
	if err != nil {
		return theory.Check{}, errProvider{fmt.Errorf("record check: %w", err)}
	}
	return recorded, nil
}

// read backfills the theory's stocks from HistoryYears before the session,
// reads their stored bars, then reads their splits and dividends. A stock
// that is not listed keeps an empty asset ID, and the check drops the theory.
func (w *TheoryCheckWorker) read(ctx context.Context, store TheoryCheckStore, in *theoryhistory.Input, clock Clock) error {
	ids := []string{}
	for _, a := range in.Assets {
		if a.AssetID == "" {
			return nil
		}
		ids = append(ids, a.AssetID)
	}
	day, _ := time.Parse(time.DateOnly, in.Last)
	from := day.AddDate(-theoryhistory.HistoryYears, 0, 0)
	spans, err := store.DailyBarSpans(ctx, ids)
	if err != nil {
		return errProvider{fmt.Errorf("stored bars: %w", err)}
	}
	fetch := []string{}
	assets := map[string]string{}
	for _, a := range in.Assets {
		span, ok := spans[a.AssetID]
		if !ok || span.First > from.Format(time.DateOnly) || span.Last < in.Last {
			fetch = append(fetch, a.Symbol)
			assets[a.Symbol] = a.AssetID
		}
	}
	if len(fetch) > 0 {
		result, err := w.source.Bars(ctx, fetch, from, day.Add(24*time.Hour-time.Second))
		in.Requests += len(result.Pages)
		if err != nil {
			return errProvider{fmt.Errorf("bars: %w", err)}
		}
		receipt, err := marketScanWrite(ctx, store, result, assets, in.Last)
		in.BarsInserted, in.BarsCorrected = receipt.Inserted, receipt.Corrected
		if err != nil {
			return errProvider{err}
		}
	}
	asOf := clock.Now()
	tickers := []string{}
	for _, a := range in.Assets {
		bars, err := store.DailyBarsAsOf(ctx, a.AssetID, asOf)
		if err != nil {
			return errProvider{fmt.Errorf("stored bars for %s: %w", a.Symbol, err)}
		}
		in.Bars[a.AssetID] = bars
		if !slices.Contains(tickers, a.Symbol) {
			tickers = append(tickers, a.Symbol)
		}
		for _, b := range bars {
			if b.Date >= from.Format(time.DateOnly) && !slices.Contains(tickers, b.Symbol) {
				tickers = append(tickers, b.Symbol)
			}
		}
	}
	pages, err := w.source.CorporateActions(ctx, tickers, from, day.AddDate(0, 0, theoryCheckPayDays))
	in.Requests += len(pages)
	if err != nil {
		return errProvider{fmt.Errorf("corporate actions: %w", err)}
	}
	in.Pages, in.ReadAt = pages, clock.Now()
	return nil
}

// Readiness is ready while the worker reads its queue and its last few
// cycles did not all fail.
func (w *TheoryCheckWorker) Readiness(now time.Time) domain.CapabilityReadiness {
	cap := domain.CapabilityReadiness{Status: "not_configured", Code: "theory_check_not_configured", EvidenceRefs: []string{}}
	if w == nil {
		return cap
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	cap.Status, cap.Code = "degraded", "theory_check_not_started"
	if w.last != "" {
		cap.EvidenceRefs = []string{"theory_check:" + w.last}
	}
	switch {
	case !w.checked || now.Sub(w.polled) > 3*theoryCheckIdle:
		return cap
	case w.failures >= theoryCheckDegraded:
		cap.Code = "theory_check_failing"
		return cap
	}
	cap.Ready, cap.Status, cap.Code = true, "ready", "theory_check_running"
	return cap
}

// Run checks one due theory at a time: the oldest kept theory with no lead
// or drop, whose last failed attempt, if any, is an hour old. After a
// failure it waits 5 minutes, then twice as long after each further one, up
// to an hour.
func (w *TheoryCheckWorker) Run(ctx context.Context, store TheoryCheckStore, clock Clock) {
	failures := 0
	retry := time.Time{}
	for ctx.Err() == nil {
		wait := theoryCheckIdle
		now := clock.Now()
		if !now.Before(retry) {
			due, err := store.DueTheoryChecks(ctx, now.Add(-theoryCheckRetry), 1)
			w.mu.Lock()
			if err == nil {
				w.checked, w.polled = true, now
			}
			w.mu.Unlock()
			if err != nil {
				slog.Error("theory check queue read failed", "error", err)
			}
			if err == nil && len(due) > 0 {
				d := due[0]
				key := d.SetID + "/" + strconv.Itoa(d.Number)
				cycle, cancel := context.WithTimeout(ctx, theoryCheckTimeout)
				check, err := w.Check(cycle, store, d, clock)
				cancel()
				if ctx.Err() != nil {
					return
				}
				var provider errProvider
				switch {
				case errors.As(err, &provider):
					stuck := w.stuck[key]
					if stuck.cycles == 0 {
						stuck.since = clock.Now()
					}
					stuck.cycles++
					w.stuck[key] = stuck
					if stuck.cycles >= theoryCheckProviderTries && clock.Now().Sub(stuck.since) >= theoryCheckProviderGrace {
						check, err = w.recordFailure(ctx, store, d, clock, err)
					}
				case errors.Is(err, context.DeadlineExceeded):
					// The check itself ran too long; trying again at once
					// would hold up every theory behind it.
					check, err = w.recordFailure(ctx, store, d, clock, fmt.Errorf("the check took longer than %s", theoryCheckTimeout))
				}
				if err == nil {
					delete(w.stuck, key)
				}
				ok := err == nil && check.Status != theory.Failed
				w.mu.Lock()
				w.last = key
				if ok {
					w.failures = 0
				} else {
					w.failures++
				}
				w.mu.Unlock()
				switch {
				case err != nil:
					failures++
					retry = clock.Now().Add(min(5*time.Minute<<min(failures-1, 4), time.Hour))
					slog.Error("theory check failed", "theory", key, "error", err)
				default:
					failures, retry, wait = 0, time.Time{}, theoryCheckGap
					slog.Info("theory check recorded", "theory", key, "attempt", check.Attempt, "status", check.Status, "reason", check.Reason)
				}
			}
		}
		if err := clock.Wait(ctx, wait); err != nil {
			return
		}
	}
}

// recordFailure records a theory's reads that failed at the provider several
// cycles in a row as a failed attempt, so one theory cannot hold up the rest.
func (w *TheoryCheckWorker) recordFailure(ctx context.Context, store TheoryCheckStore, d storage.TheoryCheckDue, clock Clock, cause error) (theory.Check, error) {
	set, err := store.TheorySet(ctx, d.SetID)
	if err != nil {
		return theory.Check{}, err
	}
	at := clock.Now().UTC()
	check, err := theoryhistory.Check(ctx, store, theoryhistory.Input{Set: set.Summarize(), Number: d.Number, Attempt: d.Attempts + 1, Cash: w.cash, StartedAt: at, Unreadable: cause.Error()}, clock.Now)
	if err != nil {
		return theory.Check{}, err
	}
	recorded, _, err := store.RecordTheoryCheck(ctx, check)
	return recorded, err
}
