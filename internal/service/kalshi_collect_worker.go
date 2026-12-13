package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

const (
	// KalshiCollectionCapability is the readiness capability of the Kalshi
	// collection worker.
	KalshiCollectionCapability = "kalshi_collection"
	// DefaultKalshiCollectInterval is how often the worker collects.
	DefaultKalshiCollectInterval = 15 * time.Minute
	// kalshiCollectStale is how many intervals may pass without a
	// successful run before readiness reports the worker stale.
	kalshiCollectStale = 2
	// kalshiResultDays is how long after close the worker keeps asking for a
	// market's official result.
	kalshiResultDays = 30
	// kalshiResultsPerRun bounds the result requests of one run.
	kalshiResultsPerRun = 100
)

// DefaultKalshiCollectSeries is the default collection scope: the two
// weather series the weather model forecasts.
var DefaultKalshiCollectSeries = []string{"KXHIGHCHI", "KXHIGHNY"}

// KalshiCollectSource reads one series' open markets, events and books and
// stores them, and reads and stores one market's official result. Every
// implementation keeps each original response before it reads it, and sends
// each request once.
type KalshiCollectSource interface {
	CollectSeries(context.Context, kalshi.CollectStore, string) (kalshi.SeriesCollection, error)
	RecordResult(context.Context, kalshi.ResultStore, string) (storage.KalshiResult, bool, error)
}

// KalshiCollectStore holds what the collection worker writes.
type KalshiCollectStore interface {
	kalshi.CollectStore
	kalshi.ResultStore
}

// KalshiResultPass counts what one run learned about official results.
// Scored and Unscored count results stored in this run; Waiting counts
// markets Kalshi has not finalized yet; Failed names markets whose request
// or storage failed.
type KalshiResultPass struct {
	Scored   int      `json:"scored"`
	Unscored int      `json:"unscored"`
	Waiting  int      `json:"waiting"`
	Failed   []string `json:"failed"`
}

// KalshiCollectRun counts what one run stored, by series, and its official
// results. Failed names the series that did not finish.
type KalshiCollectRun struct {
	Series  map[string]kalshi.SeriesCollection `json:"series"`
	Failed  []string                           `json:"failed"`
	Results KalshiResultPass                   `json:"results"`
}

// KalshiCollectWorker collects every series in scope on a fixed interval, so
// later workers have current markets, fee terms and books. It reads public
// data only and has no trading authority. Call Run from only one goroutine.
type KalshiCollectWorker struct {
	source   KalshiCollectSource
	series   []string
	interval time.Duration

	mu        sync.RWMutex
	started   time.Time
	succeeded time.Time
}

// NewKalshiCollectWorker needs the source, at least one series and an
// interval of at least a minute.
func NewKalshiCollectWorker(source KalshiCollectSource, series []string, interval time.Duration) (*KalshiCollectWorker, error) {
	if source == nil {
		return nil, errors.New("Kalshi collection worker requires a source")
	}
	if len(series) == 0 {
		return nil, errors.New("Kalshi collection worker requires at least one series")
	}
	if interval < time.Minute {
		return nil, errors.New("Kalshi collection interval must be at least a minute")
	}
	return &KalshiCollectWorker{source: source, series: append([]string(nil), series...), interval: interval}, nil
}

// Cycle collects each series once, then asks Kalshi for the official result
// of every market that closed in the last 30 days, has a position, an intent
// or a forecast, and has no stored result (at most 100 a run, earliest close
// first). A provider error on one series or market is reported and the next
// one is still read; a failed capture, a rate limit or cancellation stops the
// run, because the journal or Kalshi's budget is shared by every request.
// Nothing is retried within a run.
func (w *KalshiCollectWorker) Cycle(ctx context.Context, store KalshiCollectStore, now time.Time) (KalshiCollectRun, error) {
	out := KalshiCollectRun{Series: map[string]kalshi.SeriesCollection{}, Failed: []string{}, Results: KalshiResultPass{Failed: []string{}}}
	stop, err := w.collectSeries(ctx, store, &out)
	if stop {
		return out, err
	}
	return out, errors.Join(err, w.collectResults(ctx, store, now, &out.Results))
}

// stopsRun reports an error after which no further request may be sent.
func stopsRun(ctx context.Context, err error) bool {
	return errors.Is(err, kalshi.ErrCapture) || errors.Is(err, kalshi.ErrRateLimited) || ctx.Err() != nil
}

func (w *KalshiCollectWorker) collectResults(ctx context.Context, store KalshiCollectStore, now time.Time, out *KalshiResultPass) error {
	tickers, err := store.KalshiResultsPending(ctx, now.AddDate(0, 0, -kalshiResultDays), now, kalshiResultsPerRun)
	if err != nil {
		return fmt.Errorf("pending results: %w", err)
	}
	var problems []error
	for _, ticker := range tickers {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(problems, err)...)
		}
		r, stored, err := w.source.RecordResult(ctx, store, ticker)
		switch {
		case err == nil && !stored:
		case err == nil && r.Scored():
			out.Scored++
		case err == nil:
			out.Unscored++
		case errors.Is(err, kalshi.ErrNoResult):
			out.Waiting++
		default:
			out.Failed = append(out.Failed, ticker)
			problems = append(problems, fmt.Errorf("result %s: %w", ticker, err))
			if stopsRun(ctx, err) {
				return errors.Join(problems...)
			}
		}
	}
	return errors.Join(problems...)
}

// collectSeries collects each series once. It returns every series failure
// joined, and reports whether the run must stop before any further request.
func (w *KalshiCollectWorker) collectSeries(ctx context.Context, store KalshiCollectStore, out *KalshiCollectRun) (bool, error) {
	var problems []error
	for i, series := range w.series {
		if err := ctx.Err(); err != nil {
			out.Failed = append(out.Failed, w.series[i:]...)
			return true, errors.Join(append(problems, err)...)
		}
		got, err := w.source.CollectSeries(ctx, store, series)
		out.Series[series] = got
		if err == nil {
			continue
		}
		out.Failed = append(out.Failed, series)
		problems = append(problems, fmt.Errorf("%s: %w", series, err))
		if stopsRun(ctx, err) {
			out.Failed = append(out.Failed, w.series[i+1:]...)
			return true, errors.Join(problems...)
		}
	}
	return false, errors.Join(problems...)
}

// Readiness is ready while a run has succeeded within the last two
// intervals, and stale once none has.
func (w *KalshiCollectWorker) Readiness(now time.Time) domain.CapabilityReadiness {
	cap := domain.CapabilityReadiness{Status: "not_configured", Code: "kalshi_collection_not_configured", EvidenceRefs: []string{}}
	if w == nil {
		return cap
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	cap.Status = "degraded"
	for _, series := range w.series {
		cap.EvidenceRefs = append(cap.EvidenceRefs, "kalshi_series:"+series)
	}
	limit := kalshiCollectStale * w.interval
	switch {
	case w.succeeded.IsZero() && (w.started.IsZero() || now.Sub(w.started) <= limit):
		cap.Code = "kalshi_collection_not_started"
	case w.succeeded.IsZero() || now.Sub(w.succeeded) > limit:
		cap.Code = "kalshi_collection_stale"
	default:
		cap.Ready, cap.Status, cap.Code = true, "ready", "kalshi_collection_running"
	}
	return cap
}

// Run collects every series at once and then every interval. A run is
// stopped after one interval. After Kalshi answers 429 the worker waits two
// intervals before the next run.
func (w *KalshiCollectWorker) Run(ctx context.Context, store KalshiCollectStore, clock Clock) {
	w.mu.Lock()
	w.started = clock.Now()
	w.mu.Unlock()
	for ctx.Err() == nil {
		run, cancel := context.WithTimeout(ctx, w.interval)
		result, err := w.Cycle(run, store, clock.Now())
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			w.mu.Lock()
			w.succeeded = clock.Now()
			w.mu.Unlock()
		}
		if err != nil {
			slog.Error("Kalshi collection run failed", "series", result.Series, "failed", result.Failed, "results", result.Results, "error", err)
		} else {
			slog.Info("Kalshi collection run", "series", result.Series, "results", result.Results)
		}
		wait := w.interval
		if errors.Is(err, kalshi.ErrRateLimited) {
			wait *= 2
		}
		if err := clock.Wait(ctx, wait); err != nil {
			return
		}
	}
}
