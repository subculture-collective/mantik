package overview

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/words"
)

// IsStatus reports whether err carries an HTTP status, and it is this one.
func IsStatus(err error, status int) bool {
	var s interface{ HTTPStatus() int }
	return errors.As(err, &s) && s.HTTPStatus() == status
}

// readMarkets reads the indexes, the holdings and watchlist, and the largest
// moves among every collected stock.
func readMarkets(ctx context.Context, src Source, readAccount func() (Account, error), extra []string) (quotes, movers []Quote, err error) {
	a, err := readAccount()
	if err != nil {
		return nil, nil, err
	}
	held := map[string]bool{}
	for _, p := range a.Status.Positions {
		held[p.Symbol] = true
	}
	watched, err := src.Watchlist()
	if err != nil {
		return nil, nil, err
	}
	symbols := append(slices.Sorted(maps.Keys(held)), watched...)
	// The reviewed universe the service collects daily prices for. The market
	// scan stores prices for the whole market, and has its own section.
	var universe service.DailyUniverse
	if src.Get(ctx, "/v1/market/daily-universe", &universe, Slower) == nil { // the list is only shorter without it
		symbols = append(symbols, universe.Symbols...)
	}
	symbols = uniqueSymbols(append(slices.Clone(extra), append(symbols, "SPY", "QQQ")...))

	got := map[string]alpaca.StockQuote{}
	for part := range slices.Chunk(symbols, alpaca.MaxViewSymbols) {
		var v service.MarketQuotes
		if err := src.Get(ctx, "/v1/market/quotes?symbols="+strings.Join(part, ","), &v, Fresh); err != nil {
			return nil, nil, err
		}
		for _, q := range v.Quotes {
			got[q.Symbol] = q
		}
	}
	line := func(s string) (Quote, bool) {
		v, ok := got[s]
		q := Quote{Symbol: s, Price: v.Price}
		if move := percentMove(v.PreviousClose, v.Price); !math.IsNaN(move) {
			q.Move = &move
		}
		return q, ok
	}
	for _, s := range uniqueSymbols(append(append([]string{"SPY", "QQQ"}, slices.Sorted(maps.Keys(held))...), watched...)) {
		if l, ok := line(s); ok {
			quotes = append(quotes, l)
		}
	}
	for _, s := range symbols {
		if l, ok := line(s); ok && l.Move != nil {
			movers = append(movers, l)
		}
	}
	slices.SortFunc(movers, func(a, b Quote) int { return cmp.Compare(*b.Move, *a.Move) })
	return quotes, movers, nil
}

func percentMove(from, to float64) float64 {
	if from <= 0 || to <= 0 {
		return math.NaN()
	}
	return (to/from - 1) * 100
}

// uniqueSymbols drops repeated and unreadable names and keeps the order.
func uniqueSymbols(list []string) []string {
	var out []string
	for _, s := range list {
		if hostinfo.StockSymbol.MatchString(s) && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// BookState says whether a paper book can trade.
func BookState(v account.OwnerBookView) (string, Tone) {
	switch {
	case v.Halted:
		return "halted", Bad
	case v.Risk.Kill:
		return "stopped by its kill switch", Bad
	case v.Risk.Paused:
		return "paused (" + strings.ReplaceAll(words.Plain(v.Risk.PauseReason), "_", " ") + ")", Warn
	case v.Risk.ReduceOnly:
		return "only allowed to reduce its holdings", Warn
	}
	return "ready", Good
}

// WindowState says where a forward window is in its life. A later window for
// the same book, strategy and share of the book replaces it.
func WindowState(w forward.Record, all []forward.Record, now time.Time) (string, Tone) {
	d := w.Declaration
	switch {
	case slices.ContainsFunc(all, func(o forward.Record) bool {
		n := o.Declaration
		return n.BookID == d.BookID && n.SleeveID == d.SleeveID && n.StrategyID == d.StrategyID && o.DeclaredAt.After(w.DeclaredAt)
	}):
		return "replaced", Dim
	case now.Before(d.WindowStart):
		return "opens " + words.Until(d.WindowStart.Sub(now)), Warn
	case now.Before(d.EntryEnd()):
		return "open", Good
	case now.Before(d.OutcomeDeadline):
		return "closing its holdings", Warn
	}
	return "finished", Dim
}

func windows(all []forward.Record, now time.Time) []Window {
	out := []Window{}
	for _, w := range all {
		d := w.Declaration
		state, t := WindowState(w, all, now)
		if t == Dim {
			continue
		}
		out = append(out, Window{ID: words.Plain(d.ID), Rehearsal: d.Rehearsal, Strategy: words.Plain(d.Spec.Name), State: state, Tone: t, Start: d.WindowStart, EntryEnd: d.EntryEnd()})
	}
	return out
}

// CycleState says what came of one collector run and why. A run before its
// window opened missed nothing, though older collectors recorded a miss.
func CycleState(c service.QualCycleRecord, windows []forward.Record) (state, why string, t Tone) {
	if c.Status == "missed" && slices.ContainsFunc(windows, func(w forward.Record) bool {
		return w.Declaration.ID == c.DeclarationID && c.At.Before(w.Declaration.WindowStart)
	}) {
		c.Status = "early"
	}
	switch c.Status {
	case "early":
		return "too early", "The window was not open yet, so there was nothing to collect.", Dim
	case "collected":
		return c.Status, c.CycleID, Good
	case "missed":
		return c.Status, c.Reason, Warn
	}
	return c.Status, c.Reason, Bad
}

func posts(c socialwatch.Catalog) *Posts {
	p := &Posts{Latest: []Post{}}
	names := map[string]string{}
	for _, w := range c.Watches {
		names[w.Policy.Command.Policy.AccountID] = WatchName(w)
		if w.Policy.Command.Policy.Enabled {
			p.Following++
		}
	}
	for _, entry := range slices.Backward(c.History) {
		if entry.Capture == nil {
			continue
		}
		if len(p.Latest) == LatestPosts {
			break
		}
		o := entry.Capture.Source
		p.Latest = append(p.Latest, Post{At: o.OccurredAt, Account: names[o.Source.AccountID], Text: PostText(o)})
	}
	return p
}

// PostText is a post's text, with its kind when it is not a plain post.
func PostText(o socialwatch.Original) string {
	text := words.Plain(o.Text)
	if o.Kind != "post" {
		text = strings.TrimSpace("(" + words.Plain(o.Kind) + ") " + text)
	}
	return text
}

// WatchName is how a followed account is called.
func WatchName(w socialwatch.WatchView) string {
	if w.ConnectorHandle != "" {
		return words.Plain(w.ConnectorHandle)
	}
	return words.Plain(strings.TrimPrefix(w.Policy.Command.Policy.ID, "watch-"))
}

// FeedNames are the live data feeds and what they are called, in the order
// they are listed.
var FeedNames = [][2]string{{"daily_bars", "Daily stock prices"}, {"social_bluesky_intake", "Bluesky posts"}, {"sec_copy_intake", "SEC insider filings"}, {"sec_market_intake", "Market insider buys"}, {"market_scan", "Market scan"}, {"feed_coverage", "Live quote feed"}}

// CapabilityName turns a readiness capability into words.
func CapabilityName(name string) string {
	if name == "book_protective_monitoring" {
		return "Paper book protection"
	}
	for _, f := range FeedNames {
		if f[0] == name {
			return f[1]
		}
	}
	text := strings.ReplaceAll(words.Plain(name), "_", " ")
	return strings.ToUpper(text[:min(1, len(text))]) + text[min(1, len(text)):]
}

func data(ops domain.OperationsSnapshot, records storage.TradingRecords) *Data {
	d := &Data{Feeds: []Feed{}, CashRates: []CashRate{}}
	for _, f := range FeedNames {
		c := ops.Readiness.Capabilities[f[0]]
		state, t := "off", Dim
		switch {
		case c.Ready:
			state, t = "up to date", Good
		case c.Status != "not_configured" && c.Status != "":
			state, t = strings.ReplaceAll(c.Status, "_", " "), Bad
		}
		d.Feeds = append(d.Feeds, Feed{ID: f[0], Label: f[1], State: state, Tone: t})
	}
	last := records.DailyBarLast
	for _, b := range records.DailyBars {
		last = max(last, b.Last)
	}
	if last != "" {
		d.Prices = &Prices{Stocks: max(int(records.DailyBarStocks), len(records.DailyBars)), Last: last}
	}
	for _, r := range records.CashRates {
		d.CashRates = append(d.CashRates, CashRate{Percent: words.Plain(r.Percent), Last: words.Plain(r.Last)})
	}
	return d
}
