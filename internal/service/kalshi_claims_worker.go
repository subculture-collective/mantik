package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

const (
	// KalshiClaimsCapability is the readiness capability of the claims
	// worker.
	KalshiClaimsCapability = "kalshi_claims"
	// kalshiClaimsCycle is how often the worker runs; after a failed cycle it
	// tries again in kalshiClaimsRetry, doubling up to kalshiClaimsCycle.
	kalshiClaimsCycle = time.Hour
	kalshiClaimsRetry = 15 * time.Minute
	// kalshiClaimsTimeout stops a cycle that takes longer.
	kalshiClaimsTimeout = 10 * time.Minute
	// kalshiClaimsHistoryAge is how old the last DOL read may be before the
	// worker reads DOL's report again.
	kalshiClaimsHistoryAge = 24 * time.Hour
	// kalshiClaimsResultDays is how long after close a forecast market is
	// polled for its official result.
	kalshiClaimsResultDays = 30
	// kalshiClaimsDegraded is how many cycles in a row may fail before
	// readiness reports the worker degraded.
	kalshiClaimsDegraded = 2
)

// KalshiClaimsSource reads Kalshi and DOL for the claims worker. Every
// implementation keeps each original response before it returns.
type KalshiClaimsSource interface {
	CollectClaimsAdvance(context.Context, kalshi.ClaimsStore, time.Time) (int, error)
	CollectClaimsHistory(context.Context, kalshi.ClaimsStore, time.Time) (int, error)
	OpenClaimsMarkets(context.Context, time.Time) ([]kalshi.ClaimsCandidate, error)
	PredictClaims(context.Context, kalshi.ClaimsStore, string) (storage.KalshiClaimsPrediction, error)
	RecordResult(context.Context, kalshi.ResultStore, string) (storage.KalshiResult, bool, error)
}

// KalshiClaimsStore holds what the claims worker reads and writes. Official
// results go to the general results table.
type KalshiClaimsStore interface {
	kalshi.ClaimsStore
	kalshi.ResultStore
	KalshiClaimsLastFetch(context.Context, string) (time.Time, error)
	KalshiClaimsForecastTickers(context.Context, string, time.Time) ([]string, error)
	KalshiClaimsUnresulted(context.Context, time.Time, time.Time) ([]string, error)
}

// KalshiClaimsCycle counts what one cycle did. Skipped counts open markets by
// the refusal that kept them from being forecast.
type KalshiClaimsCycle struct {
	Advance  int            `json:"advance_weeks"`
	History  int            `json:"history_values"`
	Read     bool           `json:"read_history"`
	Forecast int            `json:"forecast"`
	Already  int            `json:"already_forecast"`
	Skipped  map[string]int `json:"skipped"`
	Waiting  int            `json:"waiting_for_prior"`
	Results  int            `json:"results"`
	Pending  int            `json:"waiting_for_result"`
	Failed   int            `json:"failed"`
}

// KalshiClaimsWorker forecasts each open weekly jobless-claims market once,
// as soon as the prior week's advance figure is recorded, and stores Kalshi's
// official result after the market settles. It is research only: it never
// places an order or sizes a position. Call Run from only one goroutine.
type KalshiClaimsWorker struct {
	source KalshiClaimsSource

	mu       sync.RWMutex
	ran      bool
	at       time.Time
	failures int
	last     string
}

// NewKalshiClaimsWorker needs the source that reads Kalshi and DOL.
func NewKalshiClaimsWorker(source KalshiClaimsSource) (*KalshiClaimsWorker, error) {
	if source == nil {
		return nil, errors.New("Kalshi claims worker requires a source")
	}
	return &KalshiClaimsWorker{source: source}, nil
}

// Cycle records new advance figures, reads DOL's report when the last read is
// a day old, forecasts every open market not yet forecast, then asks Kalshi
// for the result of every forecast market that closed in the last 30 days
// and has none. One step's failure does not stop the others; the cycle
// returns them all joined. A market whose prior advance figure is not
// recorded yet waits and is not a failure.
func (w *KalshiClaimsWorker) Cycle(ctx context.Context, store KalshiClaimsStore, now time.Time) (KalshiClaimsCycle, error) {
	out := KalshiClaimsCycle{Skipped: map[string]int{}}
	var problems []error
	n, err := w.source.CollectClaimsAdvance(ctx, store, now)
	out.Advance = n
	if err != nil {
		problems = append(problems, fmt.Errorf("advance figures: %w", err))
	}
	last, err := store.KalshiClaimsLastFetch(ctx, storage.KalshiClaimsSourceDOL)
	switch {
	case err != nil:
		problems = append(problems, fmt.Errorf("last DOL read: %w", err))
	case now.Sub(last) >= kalshiClaimsHistoryAge:
		out.Read = true
		n, err := w.source.CollectClaimsHistory(ctx, store, now)
		out.History = n
		if err != nil {
			problems = append(problems, fmt.Errorf("DOL history: %w", err))
		}
	}
	problems = append(problems, w.forecast(ctx, store, now, &out)...)
	tickers, err := store.KalshiClaimsUnresulted(ctx, now.AddDate(0, 0, -kalshiClaimsResultDays), now)
	if err != nil {
		return out, errors.Join(append(problems, fmt.Errorf("unresulted markets: %w", err))...)
	}
	for _, ticker := range tickers {
		if ctx.Err() != nil {
			return out, errors.Join(append(problems, ctx.Err())...)
		}
		_, _, err := w.source.RecordResult(ctx, store, ticker)
		switch {
		case err == nil:
			out.Results++
			w.note(ticker)
		case errors.Is(err, kalshi.ErrNoResult):
			out.Pending++
		default:
			out.Failed++
			problems = append(problems, fmt.Errorf("result %s: %w", ticker, err))
		}
	}
	return out, errors.Join(problems...)
}

func (w *KalshiClaimsWorker) forecast(ctx context.Context, store KalshiClaimsStore, now time.Time, out *KalshiClaimsCycle) []error {
	candidates, err := w.source.OpenClaimsMarkets(ctx, now)
	if err != nil {
		return []error{fmt.Errorf("open markets: %w", err)}
	}
	done, err := store.KalshiClaimsForecastTickers(ctx, kalshi.ClaimsModelVersion, now)
	if err != nil {
		return []error{fmt.Errorf("forecast markets: %w", err)}
	}
	have := map[string]bool{}
	for _, ticker := range done {
		have[ticker] = true
	}
	var problems []error
	for _, c := range candidates {
		switch {
		case c.Skip != "":
			out.Skipped[c.Skip]++
			continue
		case have[c.Ticker]:
			out.Already++
			continue
		case ctx.Err() != nil:
			return append(problems, ctx.Err())
		}
		_, err := w.source.PredictClaims(ctx, store, c.Ticker)
		switch {
		case err == nil:
			out.Forecast++
			w.note(c.Ticker)
		case errors.Is(err, kalshi.ErrNoPriorAdvance):
			out.Waiting++
		default:
			out.Failed++
			problems = append(problems, fmt.Errorf("forecast %s: %w", c.Ticker, err))
		}
	}
	return problems
}

func (w *KalshiClaimsWorker) note(ticker string) {
	w.mu.Lock()
	w.last = ticker
	w.mu.Unlock()
}

// Readiness is ready while the worker runs and its last cycles did not all
// fail. A Kalshi, DOL or storage outage makes it degraded; the worker keeps
// running and tries again.
func (w *KalshiClaimsWorker) Readiness(now time.Time) domain.CapabilityReadiness {
	cap := domain.CapabilityReadiness{Status: "not_configured", Code: "kalshi_claims_not_configured", EvidenceRefs: []string{}}
	if w == nil {
		return cap
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	cap.Status, cap.Code = "degraded", "kalshi_claims_not_started"
	if w.last != "" {
		cap.EvidenceRefs = []string{"kalshi_market:" + w.last}
	}
	switch {
	case !w.ran:
		return cap
	case now.Sub(w.at) > 3*kalshiClaimsCycle:
		cap.Code = "kalshi_claims_stalled"
		return cap
	case w.failures >= kalshiClaimsDegraded:
		cap.Code = "kalshi_claims_failing"
		return cap
	}
	cap.Ready, cap.Status, cap.Code = true, "ready", "kalshi_claims_running"
	return cap
}

// Run runs a cycle every hour. After a failed cycle it tries again in 15
// minutes, then twice as long after each further failure, up to an hour.
func (w *KalshiClaimsWorker) Run(ctx context.Context, store KalshiClaimsStore, clock Clock) {
	failures := 0
	for ctx.Err() == nil {
		cycle, cancel := context.WithTimeout(ctx, kalshiClaimsTimeout)
		result, err := w.Cycle(cycle, store, clock.Now())
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			failures++
		} else {
			failures = 0
		}
		w.mu.Lock()
		w.ran, w.at, w.failures = true, clock.Now(), failures
		w.mu.Unlock()
		if err != nil {
			slog.Error("Kalshi claims cycle failed", "forecast", result.Forecast, "results", result.Results, "failed", result.Failed, "error", err)
		} else {
			slog.Info("Kalshi claims cycle", "advance_weeks", result.Advance, "read_history", result.Read, "history_values", result.History, "forecast", result.Forecast, "already_forecast", result.Already, "waiting_for_prior", result.Waiting, "skipped", result.Skipped, "results", result.Results, "waiting_for_result", result.Pending)
		}
		wait := kalshiClaimsCycle
		if failures > 0 {
			wait = min(kalshiClaimsRetry<<min(failures-1, 3), kalshiClaimsCycle)
		}
		if err := clock.Wait(ctx, wait); err != nil {
			return
		}
	}
}

// kalshiClaimsRoutes reports the claims model's two calibrations from stored
// records. It reads no provider and stays readable when the worker is off.
func kalshiClaimsRoutes(mux *http.ServeMux, store storage.Store, clock Clock) {
	history, ok := store.(kalshi.ClaimsHistory)
	if !ok {
		return
	}
	mux.HandleFunc("GET /v1/kalshi/claims/calibration", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "query parameters are not supported"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*10*time.Second)
		defer cancel()
		report, err := kalshi.CalibrateClaims(ctx, history, clock.Now())
		if err != nil {
			failed(w, err)
			return
		}
		write(w, 200, report)
	})
}
