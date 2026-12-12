package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type scanBarCall struct {
	symbols    []string
	start, end string
}

// scanPayment is a distribution and the date Alpaca processes it, its pay
// date, which the provider's ranges filter on.
type scanPayment struct {
	processed string
	alpaca.Distribution
}

// scanSource is a fake provider: each symbol's full history, cut to the
// requested range, at 4000 bars a page like the real one.
type scanSource struct {
	assets     alpaca.AssetSnapshot
	actions    []alpaca.ShareAction
	payments   []scanPayment
	history    map[string][]alpaca.Bar
	received   time.Time
	fail       error
	assetN     int
	pages      int
	bars       []scanBarCall
	ranges     [][2]string
	paidRanges [][2]string
}

func (s *scanSource) Assets(context.Context) (alpaca.AssetSnapshot, error) {
	s.assetN++
	if s.fail != nil {
		return alpaca.AssetSnapshot{}, s.fail
	}
	return s.assets, nil
}

func (s *scanSource) ShareActions(_ context.Context, start, end string) ([]alpaca.ShareAction, int, error) {
	s.ranges = append(s.ranges, [2]string{start, end})
	out := []alpaca.ShareAction{}
	for _, a := range s.actions {
		if a.ExDate >= start && a.ExDate <= end {
			out = append(out, a)
		}
	}
	return out, 1, nil
}

func (s *scanSource) Distributions(_ context.Context, start, end string) ([]alpaca.Distribution, int, error) {
	s.paidRanges = append(s.paidRanges, [2]string{start, end})
	out := []alpaca.Distribution{}
	for _, p := range s.payments {
		if p.processed >= start && p.processed <= end {
			out = append(out, p.Distribution)
		}
	}
	return out, 1, nil
}

func (s *scanSource) Bars(_ context.Context, symbols []string, start, end time.Time) (alpaca.DailyBars, error) {
	s.bars = append(s.bars, scanBarCall{slices.Clone(symbols), start.Format(time.DateOnly), end.Format(time.RFC3339)})
	out := alpaca.DailyBars{Symbols: symbols, Start: start, End: end, Bars: map[string][]alpaca.Bar{}}
	n := 0
	for _, symbol := range symbols {
		for _, b := range s.history[symbol] {
			if !b.Time.Before(start) && !b.Time.After(end) {
				out.Bars[symbol] = append(out.Bars[symbol], b)
				n++
			}
		}
	}
	for range max(1, (n+3999)/4000) {
		out.Pages = append(out.Pages, alpaca.Response{ReceivedAt: s.received})
		s.pages++
	}
	return out, nil
}

// scanSessions are the count sessions through last, oldest first.
func scanSessions(last string, count int) []time.Time {
	day, _ := time.Parse(time.DateOnly, last)
	out := []time.Time{}
	for ; len(out) < count; day = day.AddDate(0, 0, -1) {
		if exchangecalendar.Session(day) {
			out = append(out, day)
		}
	}
	slices.Reverse(out)
	return out
}

// scanHistory builds daily bars, timed at 05:00 UTC like the provider's.
// price gives each session's close; the open is the previous close.
func scanHistory(days []time.Time, price func(int) float64, volume func(int) int64) []alpaca.Bar {
	out := []alpaca.Bar{}
	text := func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }
	for i, d := range days {
		close, open := price(i), price(max(0, i-1))
		out = append(out, alpaca.Bar{Time: d.Add(5 * time.Hour), Open: text(open), High: text(max(open, close) + 0.5), Low: text(min(open, close) - 0.5), Close: text(close), Volume: volume(i), VWAP: text(close)})
	}
	return out
}

type scanFixture struct {
	source *scanSource
	store  *storage.Memory
	worker *MarketScanWorker
	clock  *scanClock
}

// newScanFixture lists a market for the session 2026-12-10:
//
//   - MOVE opened 10% up and rose 14% on five times its volume to a 52-week
//     high;
//   - SPLT split two for one on the session, so it halved;
//   - OLDS split three for one 100 sessions ago and fell 10% on the session,
//     below every raw low since the split; it has no 52-week figure;
//   - CHEP trades at $2, below the screen;
//   - HALT has no bar for the session;
//   - NEWB listed 30 sessions ago;
//   - FTGC went ex a $6.7148 distribution on the session, paid 11 days later:
//     the raw bars read as a 25% fall to a new 52-week low;
//   - MARW trades 2,783 shares a day at $36, about $100,000, and 762,023 on
//     the session, flat: only the session's volume would make it liquid;
//   - SPKE trades $2.5 million a day and twenty times that on the session,
//     flat;
//   - OTCX trades over the counter, and BAD-W has a symbol the store refuses;
//   - F000–F149 are flat fillers, to make more than one bar request.
func newScanFixture(t *testing.T) *scanFixture {
	t.Helper()
	days := scanSessions("2026-12-11", 270)
	session := len(days) - 2 // 2026-12-10
	flat := func(v float64) func(int) float64 { return func(int) float64 { return v } }
	volume := func(v int64) func(int) int64 { return func(int) int64 { return v } }
	through := func(bars []alpaca.Bar, last int) []alpaca.Bar { return bars[:last+1] }
	history := map[string][]alpaca.Bar{
		"MOVE": through(scanHistory(days, func(i int) float64 {
			if i >= session {
				return 57
			}
			return 50
		}, func(i int) int64 {
			if i == session {
				return 500000
			}
			return 100000
		}), session),
		"SPLT": through(scanHistory(days, func(i int) float64 {
			if i >= session {
				return 40
			}
			return 80
		}, volume(100000)), session),
		"OLDS": through(scanHistory(days, func(i int) float64 {
			switch {
			case i >= session:
				return 27
			case i >= session-100:
				return 30
			}
			return 90
		}, volume(100000)), session),
		"CHEP": through(scanHistory(days, flat(2), volume(10000000)), session),
		"HALT": through(scanHistory(days, flat(60), volume(100000)), session-2),
		"NEWB": scanHistory(days[session-29:session+1], func(i int) float64 { return 20 + float64(i) }, volume(200000)),
		"OTCX": through(scanHistory(days, flat(70), volume(100000)), session),
		"FTGC": through(scanHistory(days, func(i int) float64 {
			if i == 100 {
				return 26.5
			}
			return 28
		}, volume(200000)), session),
		"MARW": through(scanHistory(days, flat(36), func(i int) int64 {
			if i == session {
				return 762023
			}
			return 2783
		}), session),
		"SPKE": through(scanHistory(days, flat(25), func(i int) int64 {
			if i == session {
				return 2000000
			}
			return 100000
		}), session),
	}
	move := &history["MOVE"][session]
	move.Open, move.Low = "55.00", "54.50"
	ftgc := history["FTGC"]
	ftgc[session-1].Close = "27.885"
	ftgc[session].Open, ftgc[session].High, ftgc[session].Low, ftgc[session].Close = "21", "21.2", "20.85", "20.9242"
	assets := []alpaca.StockAsset{}
	add := func(symbol, exchange string) {
		assets = append(assets, alpaca.StockAsset{ID: "id-" + strings.ToLower(symbol), Symbol: symbol, Class: "us_equity", Exchange: exchange, Status: "active", Tradable: true})
	}
	for _, s := range []string{"MOVE", "SPLT", "OLDS", "CHEP", "HALT", "NEWB", "FTGC", "MARW", "SPKE"} {
		add(s, "NASDAQ")
	}
	add("OTCX", "OTC")
	add("BAD-W", "NYSE")
	for i := range 150 {
		symbol := fmt.Sprintf("F%03d", i)
		history[symbol] = through(scanHistory(days, flat(25), volume(100000)), session)
		add(symbol, "NYSE")
	}
	received := time.Date(2026, 12, 10, 21, 31, 0, 0, time.UTC)
	source := &scanSource{
		assets:   alpaca.AssetSnapshot{ObservedAt: received, Assets: assets},
		history:  history,
		received: received,
		actions: []alpaca.ShareAction{
			{Kind: "forward_splits", SourceID: "split-1", ExDate: days[session].Format(time.DateOnly), Symbols: []string{"SPLT"}},
			{Kind: "reverse_splits", SourceID: "split-2", ExDate: days[session-100].Format(time.DateOnly), Symbols: []string{"OLDS"}},
		},
		payments: []scanPayment{
			{"2026-12-21", alpaca.Distribution{Kind: "cash_dividends", SourceID: "ftgc-1", Symbol: "FTGC", ExDate: "2026-12-10", Amount: "6.7148"}},
			// Announced for after the session: not yet on the prices.
			{"2026-12-30", alpaca.Distribution{Kind: "cash_dividends", SourceID: "ftgc-2", Symbol: "FTGC", ExDate: "2026-12-17", Amount: "0.1"}},
		},
	}
	worker, err := NewMarketScanWorker(source, 16*time.Hour+30*time.Minute, marketscan.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	return &scanFixture{source: source, store: storage.NewMemory(), worker: worker, clock: &scanClock{at: received.Add(2 * time.Minute)}}
}

// scanClock moves a minute on each wait and stops the loop after stop waits.
type scanClock struct {
	at    time.Time
	waits int
	stop  int
}

func (c *scanClock) Now() time.Time { return c.at }
func (c *scanClock) Wait(ctx context.Context, d time.Duration) error {
	c.waits++
	if c.waits >= c.stop {
		return context.Canceled
	}
	c.at = c.at.Add(d)
	return ctx.Err()
}

func scanSymbols(rows []marketscan.Row) string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r.Symbol)
	}
	return strings.Join(out, ",")
}

func TestMarketScanRanksTheListedMarket(t *testing.T) {
	f := newScanFixture(t)
	ctx := context.Background()
	scan, err := f.worker.Scan(ctx, f.store, "2026-12-10", f.clock)
	if err != nil {
		t.Fatal(err)
	}
	c := scan.Counts
	// Listed leaves out OTCX and BAD-W; HALT has no session bar; CHEP and
	// MARW fail the screen; SPLT split on the session.
	if c.Listed != 159 || c.Priced != 158 || c.Liquid != 157 || c.Ranked != 155 || c.ShareActions != 2 || c.Distributions != 1 || c.NewHighs != 1 || c.NewLows != 0 {
		t.Fatalf("%+v", c)
	}
	// One asset list, 13 action ranges, 16 distribution ranges and the bar
	// pages.
	if len(f.source.ranges) != 13 || len(f.source.paidRanges) != 16 || c.Requests != 1+13+16+f.source.pages || f.source.pages != 11 || c.BarsInserted == 0 || c.BarsCorrected != 0 {
		t.Fatalf("%+v, %d pages", c, f.source.pages)
	}
	// Distribution ranges run 93 days past the session, because Alpaca dates
	// a distribution by its pay date.
	if r := f.source.paidRanges; r[0][0] != "2025-11-25" || r[len(r)-1][1] != "2027-03-13" {
		t.Fatal(r)
	}
	if got := scanSymbols(scan.Movers[:3]); got != "MOVE,OLDS,NEWB" {
		t.Fatal(got)
	}
	if scan.Movers[0].MovePercent != 14 || scan.Movers[0].GapPercent != 10 || *scan.Movers[0].VolumeRatio != 5 || !scan.Movers[0].NewHigh {
		t.Fatalf("%+v", scan.Movers[0])
	}
	if scan.Movers[0].Reason != "It rose 14.0% on 5.0 times its usual volume. It opened 10.0% above the previous close. It reached a new 52-week high." {
		t.Fatal(scan.Movers[0].Reason)
	}
	rows := map[string]marketscan.Row{}
	for _, list := range append(scan.Lists(), scan.Picks) {
		for _, r := range list {
			if r.Symbol == "SPLT" || r.Symbol == "CHEP" || r.Symbol == "HALT" || r.Symbol == "OTCX" || r.Symbol == "MARW" {
				t.Fatalf("%s ranked", r.Symbol)
			}
			rows[r.Symbol] = r
		}
	}
	// FTGC's raw bars read as a 25.0% fall, a 24.7% gap down and a new
	// 52-week low. With the distribution added back it fell 0.9%, and on the
	// adjusted prices its low of 26.00 in the year is 19.7391.
	ftgc := rows["FTGC"]
	if ftgc.MovePercent != -0.8822 || ftgc.GapPercent != -0.6104 || ftgc.NewLow || ftgc.YearLow != "19.7391" ||
		!slices.Equal(ftgc.Distributions, []marketscan.Distribution{{ExDate: "2026-12-10", Amount: "6.7148", Symbol: "FTGC"}}) {
		t.Fatalf("%+v", ftgc)
	}
	if ftgc.Reason != "It fell 0.9%. A cash distribution of $6.7148 a share went ex on the session; the move and gap add it back." {
		t.Fatal(ftgc.Reason)
	}
	// A flat price on twenty times the usual volume of a liquid stock leads
	// the volume list and is the second pick, after the largest move.
	if spke := scan.Volume[0]; spke.Symbol != "SPKE" || *spke.VolumeRatio != 20 || spke.Reason != "It closed almost unchanged on 20.0 times its usual volume." {
		t.Fatalf("%+v", spke)
	}
	if got := scanSymbols(scan.Picks[:2]); got != "MOVE,SPKE" {
		t.Fatal(got)
	}
	// Without the split rule, OLDS's raw low would read as a 52-week low.
	if olds := scan.Movers[1]; olds.MovePercent != -10 || olds.YearLow != "" || olds.NewLow || !slices.Equal(olds.ShareActions, []string{f.source.actions[1].ExDate}) {
		t.Fatalf("%+v", olds)
	}
	if len(scan.Picks) > marketscan.DefaultListLength {
		t.Fatal(scanSymbols(scan.Picks))
	}
	for _, call := range f.source.bars {
		if len(call.symbols) > alpaca.MaxBarSymbols || call.start != "2025-11-25" || call.end != "2026-12-10T23:59:59Z" {
			t.Fatalf("%+v", call)
		}
	}
	if len(f.source.bars) != 2 || f.source.ranges[0][0] != "2025-11-25" || f.source.ranges[len(f.source.ranges)-1][1] != "2026-12-10" {
		t.Fatalf("%d bar calls, ranges %v", len(f.source.bars), f.source.ranges)
	}
	stored, err := f.store.LatestMarketScan(ctx)
	if err != nil || stored.SessionDate != "2026-12-10" || len(stored.Picks) != len(scan.Picks) {
		t.Fatal(stored.SessionDate, err)
	}
	// A second scan of the session reads again but keeps the first record.
	again, err := f.worker.Scan(ctx, f.store, "2026-12-10", &scanClock{at: f.clock.at.Add(time.Hour)})
	if err != nil || !again.ObservedAt.Equal(stored.ObservedAt) {
		t.Fatal(again.ObservedAt, err)
	}
	if scans, _ := f.store.MarketScans(ctx, 10); len(scans) != 1 {
		t.Fatal(scans)
	}
}

// MARW traded about $100,000 a day and $27 million on the session. A screen
// that counts the session averages $1.47 million over 20 sessions and passes
// it; the scan screens the sessions before and leaves it out. Its volume
// ratio compares the session with the 20 sessions before it.
func TestMarketScanScreensTheSessionsBefore(t *testing.T) {
	f := newScanFixture(t)
	ctx := context.Background()
	scan, err := f.worker.Scan(ctx, f.store, "2026-12-10", f.clock)
	if err != nil {
		t.Fatal(err)
	}
	reference := f.source.assets
	reference.Assets = marketScanListed(reference.Assets)
	members := func(report marketdata.UniverseReport) []string {
		out := []string{}
		for _, m := range report.Members {
			out = append(out, m.Symbol)
		}
		return out
	}
	withSession, err := marketdata.StockUniverse(ctx, f.store, reference, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), marketdata.UniverseConfig{MinPrice: "5", MinAverageDollarVolume: "1000000", Sessions: 20, MaxAgeDays: 7})
	if err != nil || !slices.Contains(members(withSession), "MARW") || len(withSession.Members) != scan.Counts.Liquid+1 {
		t.Fatal(len(withSession.Members), scan.Counts.Liquid, err)
	}
	bars, _ := f.store.DailyBarsAsOf(ctx, "id-marw", time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC))
	in := []marketscan.Bar{}
	for _, b := range bars {
		in = append(in, marketscan.Bar{Date: b.Date, Symbol: b.Symbol, Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume})
	}
	marw, _, err := marketscan.Analyze("id-marw", in, nil, nil, "2026-12-10")
	if err != nil || *marw.AverageVolume != 2783 || *marw.VolumeRatio != 273.8135 || marw.MovePercent != 0 {
		t.Fatalf("%+v %v", marw, err)
	}
}

// A distribution in another currency has no size in dollars, so figures
// across it are left out like a split's; one outside the window is not read.
func TestMarketScanDistributionsByCurrencyAndDate(t *testing.T) {
	source := &scanSource{payments: []scanPayment{
		{"2026-12-12", alpaca.Distribution{SourceID: "a", Symbol: "USDX", ExDate: "2026-12-10", Amount: "0.5", Currency: "USD"}},
		{"2026-12-12", alpaca.Distribution{SourceID: "b", Symbol: "EURX", ExDate: "2026-12-10", Amount: "0.5", Currency: "EUR"}},
		{"2026-11-01", alpaca.Distribution{SourceID: "c", Symbol: "OLDX", ExDate: "2025-11-01", Amount: "0.5"}},
		{"2027-01-05", alpaca.Distribution{SourceID: "d", Symbol: "USDX", ExDate: "2026-12-18", Amount: "0.5"}},
	}}
	w, err := NewMarketScanWorker(source, 16*time.Hour+30*time.Minute, marketscan.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	basis := map[string][]string{"EURX": {"2026-06-01"}}
	from, session := time.Date(2025, 11, 25, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	got, pages, err := w.distributions(context.Background(), from, session, basis)
	if err != nil || pages != 16 || len(got) != 1 || !slices.Equal(got["USDX"], []marketscan.Distribution{{ExDate: "2026-12-10", Amount: "0.5", Symbol: "USDX"}}) ||
		!slices.Equal(basis["EURX"], []string{"2026-06-01", "2026-12-10"}) {
		t.Fatal(got, basis, pages, err)
	}
}

func TestMarketScanFetchesOnlyWhatIsMissing(t *testing.T) {
	f := newScanFixture(t)
	ctx := context.Background()
	if _, err := f.worker.Scan(ctx, f.store, "2026-12-10", f.clock); err != nil {
		t.Fatal(err)
	}
	// The next session: each stock starts from its last stored session.
	last, _ := time.Parse(time.DateOnly, "2026-12-11")
	for symbol, bars := range f.source.history {
		if symbol != "HALT" && symbol != "OTCX" {
			b := bars[len(bars)-1]
			b.Time = last.Add(5 * time.Hour)
			f.source.history[symbol] = append(bars, b)
		}
	}
	f.source.received = f.source.received.Add(24 * time.Hour)
	f.source.bars = nil
	if _, err := f.worker.Scan(ctx, f.store, "2026-12-11", &scanClock{at: f.source.received.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	starts := map[string]string{}
	for _, call := range f.source.bars {
		for _, s := range call.symbols {
			starts[s] = call.start
		}
	}
	if starts["MOVE"] != "2026-12-10" || starts["F000"] != "2026-12-10" || starts["HALT"] != "2026-12-08" || starts["NEWB"] != "2026-12-10" || len(starts) != 159 {
		t.Fatalf("%d starts: %v", len(starts), starts)
	}
	// A new process fetches the whole window once for a stock whose stored
	// history starts inside it.
	fresh, _ := NewMarketScanWorker(f.source, 16*time.Hour+30*time.Minute, marketscan.DefaultConfig())
	f.source.bars = nil
	if _, _, err := fresh.fetch(ctx, f.store, marketScanListed(f.source.assets.Assets), "2025-11-26", "2026-12-11"); err != nil {
		t.Fatal(err)
	}
	// HALT still lacks its last two sessions.
	if len(f.source.bars) != 2 || !slices.Equal(f.source.bars[0].symbols, []string{"NEWB"}) || f.source.bars[0].start != "2025-11-26" ||
		!slices.Equal(f.source.bars[1].symbols, []string{"HALT"}) || f.source.bars[1].start != "2026-12-08" {
		t.Fatalf("%+v", f.source.bars)
	}
}

func TestMarketScanSession(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	at := 16*time.Hour + 30*time.Minute
	for _, c := range []struct {
		now  time.Time
		want string
	}{
		{time.Date(2026, 12, 10, 16, 29, 0, 0, ny), "2026-12-09"},
		{time.Date(2026, 12, 10, 16, 30, 0, 0, ny), "2026-12-10"},
		{time.Date(2026, 12, 12, 12, 0, 0, 0, ny), "2026-12-11"},
		{time.Date(2026, 12, 14, 9, 0, 0, 0, ny), "2026-12-11"},
		{time.Date(2026, 12, 25, 20, 0, 0, 0, ny), "2026-12-24"},
	} {
		if got, ok := MarketScanSession(c.now, at); !ok || got != c.want {
			t.Errorf("%s: %s", c.now, got)
		}
	}
	for _, bad := range []time.Duration{16 * time.Hour, 24 * time.Hour, 16*time.Hour + 30*time.Minute + time.Second} {
		if _, err := NewMarketScanWorker(&scanSource{}, bad, marketscan.DefaultConfig()); err == nil {
			t.Error(bad)
		}
	}
}

func TestMarketScanRunsOncePerSessionAndBacksOff(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	f := newScanFixture(t)
	start := time.Date(2026, 12, 10, 16, 31, 0, 0, ny)
	if cap := f.worker.Readiness(start); cap.Ready || cap.Code != "market_scan_missing" {
		t.Fatalf("%+v", cap)
	}
	clock := &scanClock{at: start, stop: 5}
	f.worker.Run(context.Background(), f.store, clock)
	if f.source.assetN != 1 {
		t.Fatal(f.source.assetN)
	}
	if cap := f.worker.Readiness(clock.at); !cap.Ready || cap.Code != "market_scan_current" || !slices.Equal(cap.EvidenceRefs, []string{"market_scan:2026-12-10"}) {
		t.Fatalf("%+v", cap)
	}
	// The next session's scan is not missing until an hour after its time.
	if cap := f.worker.Readiness(time.Date(2026, 12, 11, 17, 29, 0, 0, ny)); !cap.Ready {
		t.Fatalf("%+v", cap)
	}
	if cap := f.worker.Readiness(time.Date(2026, 12, 11, 17, 30, 0, 0, ny)); cap.Ready || cap.Code != "market_scan_missing" {
		t.Fatalf("%+v", cap)
	}
	// Failures retry after 5, then 10 minutes.
	f.source.fail = errors.New("provider down")
	clock = &scanClock{at: time.Date(2026, 12, 11, 16, 30, 0, 0, ny), stop: 15}
	f.source.assetN = 0
	f.worker.Run(context.Background(), f.store, clock)
	if f.source.assetN != 2 {
		t.Fatal(f.source.assetN)
	}
	if cap := f.worker.Readiness(clock.at.Add(time.Hour)); cap.Ready || cap.Code != "market_scan_failed" {
		t.Fatalf("%+v", cap)
	}
	var nilWorker *MarketScanWorker
	if cap := nilWorker.Readiness(start); cap.Status != "not_configured" || cap.Code != "market_scan_not_configured" {
		t.Fatalf("%+v", cap)
	}
}

func TestMarketScanRoutesAndReadiness(t *testing.T) {
	f := newScanFixture(t)
	get := func(h http.Handler, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	off := handlerWithOptions(f.store, "token", f.clock, ServiceOptions{})
	if w := get(off, "/v1/market/scan"); w.Code != 404 || !strings.Contains(w.Body.String(), "market_scan_not_found") {
		t.Fatal(w.Code, w.Body.String())
	}
	var report domain.ReadinessReport
	w := get(off, "/v1/readiness/market_scan")
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil || report.Ready || report.Capabilities["market_scan"].Status != "not_configured" {
		t.Fatal(w.Body.String())
	}
	if _, err := f.worker.Scan(context.Background(), f.store, "2026-12-10", f.clock); err != nil {
		t.Fatal(err)
	}
	on := handlerWithOptions(f.store, "token", f.clock, ServiceOptions{MarketScan: f.worker})
	for path, want := range map[string]int{
		"/v1/market/scan":             200,
		"/v1/market/scans":            200,
		"/v1/market/scans/2026-12-10": 200,
		"/v1/market/scans/2026-12-09": 404,
		"/v1/market/scans/12-10-2026": 400,
		"/v1/market/scan?date=x":      400,
	} {
		if w := get(on, path); w.Code != want {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	var scan marketscan.Scan
	if err := json.Unmarshal(get(on, "/v1/market/scans/2026-12-10").Body.Bytes(), &scan); err != nil || scan.Picks[0].Symbol != "MOVE" {
		t.Fatal(err, scan.Picks)
	}
	// The worker has not read the store yet, so the scan reads as missing.
	report = domain.ReadinessReport{}
	if err := json.Unmarshal(get(on, "/v1/readiness/market_scan").Body.Bytes(), &report); err != nil || report.Ready || report.Capabilities["market_scan"].Code != "market_scan_missing" {
		t.Fatalf("%+v", report)
	}
}
