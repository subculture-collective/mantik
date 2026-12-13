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
	// KalshiWeatherCapability is the readiness capability of the weather
	// worker.
	KalshiWeatherCapability = "kalshi_weather"
	// kalshiWeatherForecastAt is the New York time from which each day's
	// next-day markets are forecast.
	kalshiWeatherForecastAt = 10 * time.Hour
	// kalshiWeatherCycle is how often the worker runs; after a failed cycle
	// it tries again in kalshiWeatherRetry, doubling up to kalshiWeatherCycle.
	kalshiWeatherCycle = time.Hour
	kalshiWeatherRetry = 15 * time.Minute
	// kalshiWeatherTimeout stops a cycle that takes longer.
	kalshiWeatherTimeout = 10 * time.Minute
	// kalshiWeatherSettleDays is how long after close a forecast market is
	// polled for Kalshi's result. A canceled or voided market never gets one.
	kalshiWeatherSettleDays = 30
	// kalshiWeatherDegraded is how many cycles in a row may fail before
	// readiness reports the worker degraded.
	kalshiWeatherDegraded = 2
)

// KalshiWeatherSource reads Kalshi, NOAA and Open-Meteo for the weather
// worker. Every implementation keeps each original response before it
// returns.
type KalshiWeatherSource interface {
	OpenWeatherMarkets(context.Context, time.Time) ([]kalshi.WeatherCandidate, error)
	PredictWeather(context.Context, kalshi.WeatherStore, string) (storage.KalshiWeatherPrediction, error)
	SettleWeather(context.Context, kalshi.WeatherStore, string) error
}

// KalshiWeatherStore holds the forecasts and results the worker writes.
type KalshiWeatherStore interface {
	kalshi.WeatherStore
	KalshiWeatherForecastTickers(context.Context, string, time.Time) ([]string, error)
	KalshiWeatherUnsettled(context.Context, time.Time, time.Time) ([]string, error)
}

// KalshiWeatherCycle counts what one cycle did. Skipped counts open markets
// by the refusal that kept them from being forecast.
type KalshiWeatherCycle struct {
	Forecast  int            `json:"forecast"`
	Already   int            `json:"already_forecast"`
	Skipped   map[string]int `json:"skipped"`
	Settled   int            `json:"settled"`
	Waiting   int            `json:"waiting_for_result"`
	Failed    int            `json:"failed"`
	Forecasts bool           `json:"forecast_pass"`
	// Gaps lists the markets a forecast pass could not forecast while it
	// forecast others, such as a station whose latest NOAA observation has no
	// temperature. They are tried again next cycle and do not fail this one.
	Gaps []string `json:"forecast_gaps,omitempty"`
}

// KalshiWeatherWorker forecasts each supported next-day Kalshi weather market
// once, from 10:00 New York time the day before, and records Kalshi's result
// after the market is finalized. It is research only: it never places an
// order or sizes a position. Call Run from only one goroutine.
type KalshiWeatherWorker struct {
	source KalshiWeatherSource
	zone   *time.Location

	mu       sync.RWMutex
	ran      bool
	at       time.Time
	failures int
	last     string
}

// NewKalshiWeatherWorker needs the source that reads the providers.
func NewKalshiWeatherWorker(source KalshiWeatherSource) (*KalshiWeatherWorker, error) {
	if source == nil {
		return nil, errors.New("Kalshi weather worker requires a source")
	}
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		return nil, err
	}
	return &KalshiWeatherWorker{source: source, zone: zone}, nil
}

// forecastDue reports whether now is at or after 10:00 New York time.
func (w *KalshiWeatherWorker) forecastDue(now time.Time) bool {
	local := now.In(w.zone)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, w.zone)
	return !local.Before(day.Add(kalshiWeatherForecastAt))
}

// nextForecast is the next 10:00 New York time after now.
func (w *KalshiWeatherWorker) nextForecast(now time.Time) time.Time {
	local := now.In(w.zone)
	at := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, w.zone).Add(kalshiWeatherForecastAt)
	if !at.After(now) {
		local = local.AddDate(0, 0, 1)
		at = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, w.zone).Add(kalshiWeatherForecastAt)
	}
	return at
}

// Cycle forecasts every open next-day market not yet forecast, once it is
// 10:00 New York time, then asks Kalshi for the result of every forecast
// market that closed in the last 30 days and has none. A provider or store
// failure on one market does not stop the others; the cycle returns them
// all joined. A forecast pass that forecast some markets lists the ones it
// could not in Gaps instead: one station's missing data is not an outage.
func (w *KalshiWeatherWorker) Cycle(ctx context.Context, store KalshiWeatherStore, now time.Time) (KalshiWeatherCycle, error) {
	out := KalshiWeatherCycle{Skipped: map[string]int{}}
	var problems []error
	if w.forecastDue(now) {
		out.Forecasts = true
		gaps := w.forecast(ctx, store, now, &out)
		if out.Forecast > 0 && ctx.Err() == nil {
			for _, gap := range gaps {
				out.Gaps = append(out.Gaps, gap.Error())
			}
		} else {
			problems = append(problems, gaps...)
		}
	}
	tickers, err := store.KalshiWeatherUnsettled(ctx, now.AddDate(0, 0, -kalshiWeatherSettleDays), now)
	if err != nil {
		return out, errors.Join(append(problems, fmt.Errorf("unsettled markets: %w", err))...)
	}
	for _, ticker := range tickers {
		if ctx.Err() != nil {
			return out, errors.Join(append(problems, ctx.Err())...)
		}
		err := w.source.SettleWeather(ctx, store, ticker)
		switch {
		case err == nil:
			out.Settled++
			w.note(ticker)
		case errors.Is(err, kalshi.ErrNoSettlement):
			out.Waiting++
		default:
			out.Failed++
			problems = append(problems, fmt.Errorf("settle %s: %w", ticker, err))
		}
	}
	return out, errors.Join(problems...)
}

func (w *KalshiWeatherWorker) forecast(ctx context.Context, store KalshiWeatherStore, now time.Time, out *KalshiWeatherCycle) []error {
	candidates, err := w.source.OpenWeatherMarkets(ctx, now)
	if err != nil {
		return []error{fmt.Errorf("open markets: %w", err)}
	}
	have := map[string]bool{}
	for _, version := range kalshi.WeatherModelVersions {
		done, err := store.KalshiWeatherForecastTickers(ctx, version, now)
		if err != nil {
			return []error{fmt.Errorf("forecast markets: %w", err)}
		}
		for _, ticker := range done {
			have[ticker] = true
		}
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
		if _, err := w.source.PredictWeather(ctx, store, c.Ticker); err != nil {
			out.Failed++
			problems = append(problems, fmt.Errorf("forecast %s: %w", c.Ticker, err))
			continue
		}
		out.Forecast++
		w.note(c.Ticker)
	}
	return problems
}

func (w *KalshiWeatherWorker) note(ticker string) {
	w.mu.Lock()
	w.last = ticker
	w.mu.Unlock()
}

// Readiness is ready while the worker runs and its last cycles did not all
// fail. A NOAA, Open-Meteo or Kalshi outage makes it degraded; the worker
// keeps running and tries again.
func (w *KalshiWeatherWorker) Readiness(now time.Time) domain.CapabilityReadiness {
	cap := domain.CapabilityReadiness{Status: "not_configured", Code: "kalshi_weather_not_configured", EvidenceRefs: []string{}}
	if w == nil {
		return cap
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	cap.Status, cap.Code = "degraded", "kalshi_weather_not_started"
	if w.last != "" {
		cap.EvidenceRefs = []string{"kalshi_market:" + w.last}
	}
	switch {
	case !w.ran:
		return cap
	case now.Sub(w.at) > 3*kalshiWeatherCycle:
		cap.Code = "kalshi_weather_stalled"
		return cap
	case w.failures >= kalshiWeatherDegraded:
		cap.Code = "kalshi_weather_failing"
		return cap
	}
	cap.Ready, cap.Status, cap.Code = true, "ready", "kalshi_weather_running"
	return cap
}

// Run runs a cycle every hour and at 10:00 New York time. After a failed
// cycle it tries again in 15 minutes, then twice as long after each further
// failure, up to an hour.
func (w *KalshiWeatherWorker) Run(ctx context.Context, store KalshiWeatherStore, clock Clock) {
	failures := 0
	for ctx.Err() == nil {
		now := clock.Now()
		cycle, cancel := context.WithTimeout(ctx, kalshiWeatherTimeout)
		result, err := w.Cycle(cycle, store, now)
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
			slog.Error("Kalshi weather cycle failed", "forecast", result.Forecast, "settled", result.Settled, "failed", result.Failed, "error", err)
		} else {
			if len(result.Gaps) > 0 {
				slog.Warn("Kalshi weather markets not forecast this cycle", "forecast", result.Forecast, "gaps", result.Gaps)
			}
			slog.Info("Kalshi weather cycle", "forecast_pass", result.Forecasts, "forecast", result.Forecast, "already_forecast", result.Already, "skipped", result.Skipped, "settled", result.Settled, "waiting_for_result", result.Waiting)
		}
		wait := kalshiWeatherCycle
		if failures > 0 {
			wait = min(kalshiWeatherRetry<<min(failures-1, 3), kalshiWeatherCycle)
		}
		at := clock.Now()
		if next := w.nextForecast(at); next.Sub(at) < wait {
			wait = next.Sub(at)
		}
		if err := clock.Wait(ctx, wait); err != nil {
			return
		}
	}
}
