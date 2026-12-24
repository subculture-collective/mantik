package service

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
)

const (
	// KalshiCycleCapability is the readiness capability of the Kalshi cycle.
	KalshiCycleCapability = "kalshi_cycle"
	// DefaultKalshiCycleInterval is how often the cycle runs every sleeve.
	DefaultKalshiCycleInterval = 15 * time.Minute
	// kalshiCycleStale is how many intervals may pass without a successful
	// cycle before readiness reports the worker stale.
	kalshiCycleStale = 2
)

// KalshiCycleStore holds the stored Kalshi records the cycle reads and the
// paper book it writes.
type KalshiCycleStore interface {
	kalshi.CycleStore
	kalshi.PairedHistory
	kalshi.PaperBookStore
	KalshiOversightStore
}

// KalshiCycleWorker runs every sleeve of one Kalshi paper book on a fixed
// interval: taker fills, maker fills from trade prints, expiry, settlement,
// then each sleeve's recipe under the safety checks (kalshi.RunCycle). It
// reads stored records only, calls no model and places no real order, so it
// keeps running when every model is unavailable. Call Run from only one goroutine.
type KalshiCycleWorker struct {
	book     string
	interval time.Duration
	options  kalshi.CycleOptions

	mu        sync.RWMutex
	started   time.Time
	succeeded time.Time
}

// NewKalshiCycleWorker needs the paper book, an interval of at least a minute
// and the recipes sleeves may run.
func NewKalshiCycleWorker(book string, interval time.Duration, recipes *kalshi.RecipeRegistry) (*KalshiCycleWorker, error) {
	if !kalshi.ValidTicker(book) {
		return nil, errors.New("Kalshi cycle requires a paper book ID")
	}
	if interval < time.Minute {
		return nil, errors.New("Kalshi cycle interval must be at least a minute")
	}
	if recipes == nil {
		return nil, errors.New("Kalshi cycle requires a recipe registry")
	}
	return &KalshiCycleWorker{book: book, interval: interval, options: kalshi.CycleOptions{Recipes: recipes, MakerFills: kalshi.FillMakersFromPrints}}, nil
}

// Cycle loads the paper book, oversees its trials and promoted sleeves
// (OverseeKalshiBook), stops sleeves whose forecast has not beaten the market
// (gateKalshiForecasts), runs one cycle at now under the resulting controls
// and saves it at the version it read. When another writer saved first, it
// reloads and runs once more. A cycle that failed in one sleeve still saves
// what the others did. Once the book is saved, the New York date is marked
// as cycled, which a trial's assessment counts.
func (w *KalshiCycleWorker) Cycle(ctx context.Context, store KalshiCycleStore, now time.Time) (kalshi.CycleReport, error) {
	for attempt := 0; ; attempt++ {
		book, err := kalshi.OpenPaperBook(ctx, store, w.book)
		if err != nil {
			return kalshi.CycleReport{}, err
		}
		oversight, overseeErr := OverseeKalshiBook(ctx, store, book, now)
		for _, o := range oversight.Concluded {
			slog.Info("Kalshi trial assessed", "book", w.book, "outcome", o.String())
		}
		for _, id := range oversight.Promoted {
			slog.Info("Kalshi trial promoted", "book", w.book, "sleeve", id)
		}
		gateErr := gateKalshiForecasts(ctx, store, w.options.Recipes, book, oversight.Controls, now)
		options := w.options
		options.Controls = oversight.Controls
		report, runErr := kalshi.RunCycle(ctx, store, book, options, now)
		err = book.Save(ctx, store)
		if errors.Is(err, kalshi.ErrPaperBookStale) && attempt == 0 {
			continue
		}
		if err == nil {
			err = store.MarkKalshiCycleDay(ctx, w.book, NewYorkDay(now), now)
		}
		return report, errors.Join(overseeErr, gateErr, runErr, err)
	}
}

// Readiness is ready while a cycle has succeeded within the last two
// intervals, and stale once none has.
func (w *KalshiCycleWorker) Readiness(now time.Time) domain.CapabilityReadiness {
	cap := domain.CapabilityReadiness{Status: "not_configured", Code: "kalshi_cycle_not_configured", EvidenceRefs: []string{}}
	if w == nil {
		return cap
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	cap.Status = "degraded"
	cap.EvidenceRefs = []string{"kalshi_paper_book:" + w.book}
	limit := kalshiCycleStale * w.interval
	switch {
	case w.succeeded.IsZero() && (w.started.IsZero() || now.Sub(w.started) <= limit):
		cap.Code = "kalshi_cycle_not_started"
	case w.succeeded.IsZero() || now.Sub(w.succeeded) > limit:
		cap.Code = "kalshi_cycle_stale"
	default:
		cap.Ready, cap.Status, cap.Code = true, "ready", "kalshi_cycle_running"
	}
	return cap
}

// Run runs a cycle at once and then every interval. A cycle is stopped after
// one interval.
func (w *KalshiCycleWorker) Run(ctx context.Context, store KalshiCycleStore, clock Clock) {
	w.mu.Lock()
	w.started = clock.Now()
	w.mu.Unlock()
	for ctx.Err() == nil {
		run, cancel := context.WithTimeout(ctx, w.interval)
		report, err := w.Cycle(run, store, clock.Now())
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			w.mu.Lock()
			w.succeeded = clock.Now()
			w.mu.Unlock()
			slog.Info("Kalshi cycle", "book", w.book, "sleeves", report.Sleeves, "watched", report.Watched)
		} else {
			slog.Error("Kalshi cycle failed", "book", w.book, "sleeves", report.Sleeves, "error", err)
		}
		if err := clock.Wait(ctx, w.interval); err != nil {
			return
		}
	}
}

// Book is the paper book the worker cycles; "" on a nil worker.
func (w *KalshiCycleWorker) Book() string {
	if w == nil {
		return ""
	}
	return w.book
}
