package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

const (
	// MarketScanWindowDays is the calendar days of bars a stock new to the
	// store gets: enough for 252 sessions and the 20 before a volume figure.
	MarketScanWindowDays = 380
	// MarketScanEarliest is the earliest scan time: a session's bars are
	// complete 15 minutes after the 16:00 close.
	MarketScanEarliest = 16*time.Hour + 15*time.Minute
	// marketScanGrace is how long after the scan time readiness waits for
	// the session's scan before it reports the scan missing.
	marketScanGrace      = time.Hour
	marketScanTimeout    = 45 * time.Minute
	marketScanActionDays = 31
)

// marketScanSymbol is the bar store's symbol rule. The provider accepts every
// symbol it matches; a symbol outside it is never fetched or ranked.
var marketScanSymbol = regexp.MustCompile(`^[A-Z][A-Z0-9.]{0,15}$`)

var marketScanZone = func() *time.Location {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return zone
}()

// MarketScanSource reads the provider for the scan. Every implementation keeps
// each original response before it returns.
type MarketScanSource interface {
	// Assets is the active US stock and ETF list, read in one request.
	Assets(context.Context) (alpaca.AssetSnapshot, error)
	// ShareActions is the whole market's share-basis actions processed from
	// start through end (at most 31 dates), and the responses read.
	ShareActions(context.Context, string, string) ([]alpaca.ShareAction, int, error)
	// Bars is 1–100 symbols' raw daily bars from start through end.
	Bars(context.Context, []string, time.Time, time.Time) (alpaca.DailyBars, error)
}

// MarketScanStore holds the scan's bars and its records.
type MarketScanStore interface {
	DailyBarStore
	DailyBarSpans(context.Context, []string) (map[string]storage.DailyBarSpan, error)
	storage.MarketScanStore
}

// MarketScanWorker scans the listed US market once per session after the
// close. It only feeds research: it never creates a strategy, order, size or
// allocation. Call Run from only one goroutine.
type MarketScanWorker struct {
	source MarketScanSource
	at     time.Duration
	config marketscan.Config
	// filled is set once a scan of this process has fetched the whole window
	// for every stock whose stored history starts inside it.
	filled bool

	mu      sync.RWMutex
	checked bool
	latest  string
	failure bool
}

// NewMarketScanWorker checks the scan time (16:15–23:59 New York time) and
// the screen.
func NewMarketScanWorker(source MarketScanSource, at time.Duration, config marketscan.Config) (*MarketScanWorker, error) {
	if source == nil {
		return nil, errors.New("market scan requires a source")
	}
	if at < MarketScanEarliest || at >= 24*time.Hour || at%time.Minute != 0 {
		return nil, errors.New("market scan time must be a whole minute from 16:15 to 23:59 New York time")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return &MarketScanWorker{source: source, at: at, config: config}, nil
}

// MarketScanSession is the latest session whose scan time in New York has
// passed at now, as the exchange calendar stood at now.
func MarketScanSession(now time.Time, at time.Duration) (string, bool) {
	local := now.In(marketScanZone)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	calendar := exchangecalendar.At(now)
	for range 31 {
		if day.Before(exchangecalendar.From) {
			return "", false
		}
		due := time.Date(day.Year(), day.Month(), day.Day(), int(at/time.Hour), int(at%time.Hour/time.Minute), 0, 0, marketScanZone)
		if calendar.Session(day) && !now.Before(due) {
			return day.Format(time.DateOnly), true
		}
		day = day.AddDate(0, 0, -1)
	}
	return "", false
}

// Scan fetches what the session's scan needs, ranks the liquid stocks and
// records the scan. A session already recorded is returned unchanged.
func (w *MarketScanWorker) Scan(ctx context.Context, store MarketScanStore, session string, clock Clock) (marketscan.Scan, error) {
	day, err := time.Parse(time.DateOnly, session)
	if err != nil {
		return marketscan.Scan{}, fmt.Errorf("market scan session: %w", err)
	}
	counts := marketscan.Counts{}
	reference, err := w.source.Assets(ctx)
	if err != nil {
		return marketscan.Scan{}, fmt.Errorf("market scan assets: %w", err)
	}
	counts.Requests++
	listed := marketScanListed(reference.Assets)
	counts.Listed = len(listed)
	reference.Assets = listed

	window := day.AddDate(0, 0, -MarketScanWindowDays)
	actions, pages, err := w.shareActions(ctx, window, day, clock.Now())
	counts.Requests += pages
	if err != nil {
		return marketscan.Scan{}, err
	}
	pages, receipt, err := w.fetch(ctx, store, listed, window.Format(time.DateOnly), session)
	counts.Requests += pages
	counts.BarsInserted, counts.BarsCorrected, counts.BarsUnchanged = receipt.Inserted, receipt.Corrected, receipt.Unchanged
	if err != nil {
		return marketscan.Scan{}, err
	}
	w.filled = true

	reader := &marketScanBars{reader: store, session: session, actions: actions, symbols: map[string]string{}, rows: map[string]marketScanResult{}}
	for _, a := range listed {
		reader.symbols[a.ID] = a.Symbol
	}
	// A screen at the next UTC midnight sees the session's bar and nothing
	// later; a late scan screens at its own time.
	asOf := day.AddDate(0, 0, 1)
	if now := clock.Now(); now.After(asOf) {
		asOf = now
	}
	report, err := marketdata.StockUniverse(ctx, reader, reference, asOf, marketdata.UniverseConfig{
		MinPrice: w.config.MinPrice, MinAverageDollarVolume: w.config.MinAverageDollarVolume, Sessions: w.config.Sessions, MaxAgeDays: w.config.MaxAgeDays,
	})
	if err != nil {
		return marketscan.Scan{}, fmt.Errorf("market scan screen: %w", err)
	}
	counts.Priced = reader.priced
	counts.Liquid = len(report.Members)
	rows := []marketscan.Row{}
	for _, m := range report.Members {
		r := reader.rows[m.AssetID]
		if r.outcome == marketscan.ShareActionOnSession || len(r.row.ShareActions) > 0 {
			counts.ShareActions++
		}
		if r.outcome != marketscan.Ranked {
			continue
		}
		rows = append(rows, r.row)
		if r.row.NewHigh {
			counts.NewHighs++
		}
		if r.row.NewLow {
			counts.NewLows++
		}
	}
	counts.Ranked = len(rows)
	scan := marketscan.Scan{Version: marketscan.Version, SessionDate: session, ObservedAt: clock.Now(), ReferenceObservedAt: reference.ObservedAt, Config: w.config, Counts: counts}
	scan.Movers, scan.Volume, scan.Gaps, scan.NewHighs, scan.NewLows, scan.Picks = marketscan.Rank(rows, w.config.ListLength)
	recorded, _, err := store.RecordMarketScan(ctx, scan)
	return recorded, err
}

// marketScanListed keeps the active, tradable US stocks and ETFs on a listed
// exchange whose symbol the bar store accepts. A symbol two assets share is
// left out: its bars could not be told apart.
func marketScanListed(assets []alpaca.StockAsset) []alpaca.StockAsset {
	symbols, ids := map[string]int{}, map[string]bool{}
	keep := []alpaca.StockAsset{}
	for _, a := range assets {
		if a.Class != "us_equity" || a.Exchange == "" || a.Exchange == "OTC" || a.Status != "active" || !a.Tradable || !marketScanSymbol.MatchString(a.Symbol) || ids[a.ID] {
			continue
		}
		ids[a.ID] = true
		symbols[a.Symbol]++
		keep = append(keep, a)
	}
	keep = slices.DeleteFunc(keep, func(a alpaca.StockAsset) bool { return symbols[a.Symbol] > 1 })
	slices.SortFunc(keep, func(a, b alpaca.StockAsset) int { return cmp.Compare(a.Symbol, b.Symbol) })
	return keep
}

// shareActions reads the window's share-basis actions in 31-date ranges and
// returns each symbol's ex-dates. Ranges run through today, so an action
// processed after its ex-date is still found.
func (w *MarketScanWorker) shareActions(ctx context.Context, from, session, now time.Time) (map[string][]string, int, error) {
	local := now.In(marketScanZone)
	end := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	if end.Before(session) {
		end = session
	}
	out := map[string][]string{}
	pages := 0
	for start := from; !start.After(end); start = start.AddDate(0, 0, marketScanActionDays) {
		to := start.AddDate(0, 0, marketScanActionDays-1)
		if to.After(end) {
			to = end
		}
		actions, n, err := w.source.ShareActions(ctx, start.Format(time.DateOnly), to.Format(time.DateOnly))
		pages += n
		if err != nil {
			return nil, pages, fmt.Errorf("market scan share actions: %w", err)
		}
		for _, a := range actions {
			for _, s := range a.Symbols {
				if !slices.Contains(out[s], a.ExDate) {
					out[s] = append(out[s], a.ExDate)
				}
			}
		}
	}
	return out, pages, nil
}

// fetch adds each listed stock's missing bars through the session. A stock
// starts from its last stored session, so a correction to it is read again.
// One with no bars, or none in the window, gets the whole window.
func (w *MarketScanWorker) fetch(ctx context.Context, store MarketScanStore, listed []alpaca.StockAsset, window, session string) (int, storage.DailyBarReceipt, error) {
	total := storage.DailyBarReceipt{}
	ids := make([]string, 0, len(listed))
	for _, a := range listed {
		ids = append(ids, a.ID)
	}
	spans := map[string]storage.DailyBarSpan{}
	for chunk := range slices.Chunk(ids, storage.MaxDailyBarSpans) {
		read, err := store.DailyBarSpans(ctx, chunk)
		if err != nil {
			return 0, total, fmt.Errorf("market scan stored bars: %w", err)
		}
		for id, s := range read {
			spans[id] = s
		}
	}
	starts := map[string][]alpaca.StockAsset{}
	for _, a := range listed {
		span, ok := spans[a.ID]
		start := ""
		switch {
		case !ok || span.Last < window:
			start = window
		case !w.filled && span.First > window:
			start = window
		case span.Last < session:
			start = span.Last
		}
		if start != "" {
			starts[start] = append(starts[start], a)
		}
	}
	day, _ := time.Parse(time.DateOnly, session)
	end := day.Add(24*time.Hour - time.Second)
	pages := 0
	for _, start := range slices.Sorted(maps.Keys(starts)) {
		from, _ := time.Parse(time.DateOnly, start)
		for batch := range slices.Chunk(starts[start], alpaca.MaxBarSymbols) {
			symbols := make([]string, 0, len(batch))
			assets := map[string]string{}
			for _, a := range batch {
				symbols = append(symbols, a.Symbol)
				assets[a.Symbol] = a.ID
			}
			result, err := w.source.Bars(ctx, symbols, from, end)
			pages += len(result.Pages)
			if err != nil {
				return pages, total, fmt.Errorf("market scan bars from %s: %w", start, err)
			}
			receipt, err := marketScanWrite(ctx, store, result, assets, session)
			total.Inserted += receipt.Inserted
			total.Corrected += receipt.Corrected
			total.Unchanged += receipt.Unchanged
			if err != nil {
				return pages, total, err
			}
		}
	}
	return pages, total, nil
}

// marketScanWrite stores one response's bars, timed at its last page. When a
// stock's stored bar is newer than this read, as when the daily-bar worker
// wrote it first, that stock is written alone and its stale read dropped.
func marketScanWrite(ctx context.Context, store MarketScanStore, result alpaca.DailyBars, assets map[string]string, session string) (storage.DailyBarReceipt, error) {
	at := time.Time{}
	for _, p := range result.Pages {
		if p.ReceivedAt.After(at) {
			at = p.ReceivedAt
		}
	}
	groups := [][]storage.DailyBar{}
	for _, symbol := range slices.Sorted(maps.Keys(result.Bars)) {
		id, ok := assets[symbol]
		if !ok {
			return storage.DailyBarReceipt{}, fmt.Errorf("market scan bars: unrequested symbol %q", symbol)
		}
		bars := []storage.DailyBar{}
		for _, b := range result.Bars[symbol] {
			date := b.Time.UTC().Format(time.DateOnly)
			if date > session {
				continue
			}
			bars = append(bars, storage.DailyBar{AssetID: id, Symbol: symbol, Date: date, Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, VWAP: b.VWAP, Volume: b.Volume, TradeCount: b.TradeCount, PublishedAt: at, ObservedAt: at, AvailableAt: at})
		}
		if len(bars) > 0 {
			groups = append(groups, bars)
		}
	}
	total := storage.DailyBarReceipt{}
	add := func(r storage.DailyBarReceipt) {
		total.Inserted += r.Inserted
		total.Corrected += r.Corrected
		total.Unchanged += r.Unchanged
	}
	write := func(groups [][]storage.DailyBar) error {
		batch := []storage.DailyBar{}
		for _, g := range groups {
			batch = append(batch, g...)
		}
		r, err := store.RecordDailyBars(ctx, batch)
		if err == nil {
			add(r)
			return nil
		}
		if !errors.Is(err, storage.ErrDailyBarOrder) {
			return fmt.Errorf("market scan bars: %w", err)
		}
		for _, g := range groups {
			r, err := store.RecordDailyBars(ctx, g)
			switch {
			case err == nil:
				add(r)
			case !errors.Is(err, storage.ErrDailyBarOrder):
				return fmt.Errorf("market scan bars: %w", err)
			}
		}
		return nil
	}
	pending, size := [][]storage.DailyBar{}, 0
	for _, g := range groups {
		if size+len(g) > storage.MaxDailyBarWrite && len(pending) > 0 {
			if err := write(pending); err != nil {
				return total, err
			}
			pending, size = nil, 0
		}
		pending, size = append(pending, g), size+len(g)
	}
	if len(pending) > 0 {
		if err := write(pending); err != nil {
			return total, err
		}
	}
	return total, nil
}

type marketScanResult struct {
	row     marketscan.Row
	outcome marketscan.Outcome
}

// marketScanBars passes each stock's bars to the liquidity screen and computes
// its scan figures from the same read, so each stock is read once.
type marketScanBars struct {
	reader  marketdata.UniverseBarReader
	session string
	actions map[string][]string
	symbols map[string]string
	rows    map[string]marketScanResult
	priced  int
}

func (r *marketScanBars) DailyBarsAsOf(ctx context.Context, id string, asOf time.Time) ([]storage.DailyBar, error) {
	bars, err := r.reader.DailyBarsAsOf(ctx, id, asOf)
	if err != nil {
		return nil, err
	}
	in := []marketscan.Bar{}
	for _, b := range bars {
		if b.Date <= r.session {
			in = append(in, marketscan.Bar{Date: b.Date, Symbol: b.Symbol, Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume})
		}
	}
	in = in[max(0, len(in)-marketscan.YearSessions):]
	// An action is matched by every ticker the stock used in the window.
	exDates := []string{}
	symbols := []string{r.symbols[id]}
	for _, b := range in {
		if !slices.Contains(symbols, b.Symbol) {
			symbols = append(symbols, b.Symbol)
		}
	}
	for _, s := range symbols {
		exDates = append(exDates, r.actions[s]...)
	}
	row, outcome, err := marketscan.Analyze(id, in, exDates, r.session)
	if err != nil {
		return nil, err
	}
	if outcome != marketscan.NoSessionBar {
		r.priced++
	}
	r.rows[id] = marketScanResult{row: row, outcome: outcome}
	return bars, nil
}

// Readiness is ready when the latest session whose scan time passed more
// than an hour ago has a recorded scan.
func (w *MarketScanWorker) Readiness(now time.Time) domain.CapabilityReadiness {
	cap := domain.CapabilityReadiness{Status: "not_configured", Code: "market_scan_not_configured", EvidenceRefs: []string{}}
	if w == nil {
		return cap
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	cap.Status, cap.Code = "degraded", "market_scan_missing"
	if w.failure {
		cap.Code = "market_scan_failed"
	}
	if !w.checked {
		return cap
	}
	if w.latest != "" {
		cap.EvidenceRefs = []string{"market_scan:" + w.latest}
	}
	due, ok := MarketScanSession(now.Add(-marketScanGrace), w.at)
	if ok && w.latest < due {
		return cap
	}
	cap.Ready, cap.Status, cap.Code = true, "ready", "market_scan_current"
	return cap
}

// Run checks every minute for a session with no scan and scans it. After a
// failure it waits 5 minutes, then twice as long after each further failure,
// up to an hour.
func (w *MarketScanWorker) Run(ctx context.Context, store MarketScanStore, clock Clock) {
	failures := 0
	retry := time.Time{}
	for ctx.Err() == nil {
		now := clock.Now()
		latest, err := store.LatestMarketScan(ctx)
		switch {
		case errors.Is(err, storage.ErrMarketScanNotFound):
			err = nil
		case err != nil:
			slog.Error("market scan read failed", "error", err)
		}
		w.mu.Lock()
		if err == nil {
			w.checked, w.latest = true, latest.SessionDate
		}
		w.mu.Unlock()
		session, ok := MarketScanSession(now, w.at)
		if err == nil && ok && latest.SessionDate < session && !now.Before(retry) {
			cycle, cancel := context.WithTimeout(ctx, marketScanTimeout)
			scan, err := w.Scan(cycle, store, session, clock)
			cancel()
			if ctx.Err() != nil {
				return
			}
			w.mu.Lock()
			w.failure = err != nil
			if err == nil {
				w.latest = scan.SessionDate
			}
			w.mu.Unlock()
			if err != nil {
				failures++
				retry = clock.Now().Add(min(5*time.Minute<<min(failures-1, 4), time.Hour))
				slog.Error("market scan failed", "session", session, "error", err)
			} else {
				failures, retry = 0, time.Time{}
				slog.Info("market scan recorded", "session", scan.SessionDate, "listed", scan.Counts.Listed, "liquid", scan.Counts.Liquid, "ranked", scan.Counts.Ranked, "requests", scan.Counts.Requests)
			}
		}
		if err := clock.Wait(ctx, time.Minute); err != nil {
			return
		}
	}
}
