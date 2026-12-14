package kalshi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// HistoryCheckVersion names the Kalshi history check's rules.
const HistoryCheckVersion = "kalshi-history-check-v1"

// HistoryCheckEvidenceClass marks a history check's record: real settled
// markets, replayed after the fact, with no qualification credit.
const HistoryCheckEvidenceClass = "historical_market_unqualified"

// HistoryCheckStatement is written into every record.
const HistoryCheckStatement = "This history check is a filter, not evidence. It ranks and drops recipes before a forward trial and earns no credit toward qualification. A pass means only that the recipe was not dropped on settled history; the prices may be known to whoever wrote the recipe, and a pass can still be luck. Forward trials are the only evidence."

// HistoryCheckCostAssumption states how the check prices fills.
const HistoryCheckCostAssumption = "Every intent fills at once as a taker at the favourite's ask from the hourly candle that ends at the decision time (YES ask = the candle's closing yes_ask; NO ask = $1 less its closing yes_bid), for the intent's whole size: candlesticks carry no depth, so depth is assumed. No maker fill is simulated: a post-only intent is filled at the ask, the dearer price, not at its bid. The taker fee is Kalshi's 0.07 x contracts x price x (1 - price) x the series' fee multiplier, rounded up to the cent per fill, using the series' fee terms read at check time for every year; past fee schedules and event fee overrides are not modelled. A void or unresolved market returns its cost and fee."

// HistoryCheckStore counts runs and keeps their records, append-only.
type HistoryCheckStore interface {
	StartKalshiHistoryCheck(context.Context, storage.KalshiHistoryCheckRun) error
	RecordKalshiHistoryCheck(context.Context, storage.KalshiHistoryCheck) error
	KalshiHistoryCheckSearch(context.Context) (storage.KalshiHistoryCheckSearch, error)
}

// HistoryCheckOptions bound a run. Markets count when they close in
// [Since, Until). The opening cash is the replayed sleeve's.
type HistoryCheckOptions struct {
	Since, Until      time.Time
	OpeningCashMicros int64
	Now               func() time.Time
}

// HistoryCheckRecord is what a run stores and prints. Money is in integer
// microdollars.
type HistoryCheckRecord struct {
	ID                  string                  `json:"id"`
	Version             string                  `json:"version"`
	EvidenceClass       string                  `json:"evidence_class"`
	QualificationCredit bool                    `json:"qualification_credit"`
	Statement           string                  `json:"statement"`
	CostAssumption      string                  `json:"cost_assumption"`
	RecipeIdentity      string                  `json:"recipe_identity"`
	RecipeLabel         string                  `json:"recipe_label"`
	Recipe              RecipeSpec              `json:"recipe"`
	Since               time.Time               `json:"since"`
	Until               time.Time               `json:"until"`
	StartedAt           time.Time               `json:"started_at"`
	FinishedAt          time.Time               `json:"finished_at"`
	OpeningCashMicros   int64                   `json:"opening_cash_micros"`
	ClosingCashMicros   int64                   `json:"closing_cash_micros"`
	Requests            int                     `json:"requests"`
	Series              []HistorySeries         `json:"series"`
	Totals              HistoryGroup            `json:"totals"`
	ByYear              map[string]HistoryGroup `json:"by_year"`
	ByCategory          map[string]HistoryGroup `json:"by_category"`
	Reasons             map[string]int          `json:"reasons"`
	FilledEvents        int                     `json:"filled_events"`
	Score               HistoryScore            `json:"score"`
	Verdict             string                  `json:"verdict"`
	Reason              string                  `json:"reason"`
	Markets             []HistoryMarket         `json:"markets"`
}

// HistorySeries is one series in scope as read at check time.
type HistorySeries struct {
	Ticker         string `json:"ticker"`
	Category       string `json:"category"`
	SeriesSHA256   string `json:"series_sha256"`
	LiveMarkets    int    `json:"live_markets"`
	ArchiveMarkets int    `json:"archive_markets"`
}

// HistoryMarket is one settled market's inputs and simulated result. Ticker
// is the series-scoped ticker the recipe saw; SourceTicker is Kalshi's, which
// lacks the KX prefix on old markets. Route says whether the market came from
// /markets (live) or /historical/markets (archive).
type HistoryMarket struct {
	Ticker        string       `json:"ticker"`
	SourceTicker  string       `json:"source_ticker"`
	EventTicker   string       `json:"event_ticker"`
	Series        string       `json:"series"`
	Category      string       `json:"category"`
	Route         string       `json:"route"`
	CloseTime     time.Time    `json:"close_time"`
	SettledAt     time.Time    `json:"settled_at"`
	Result        string       `json:"result"`
	MarketSHA256  string       `json:"market_sha256"`
	CandlesSHA256 string       `json:"candles_sha256"`
	Candles       int          `json:"candles"`
	Reason        string       `json:"reason"`
	Fill          *HistoryFill `json:"fill,omitempty"`
}

// HistoryFill is a simulated taker fill and its settlement. The YES bid and
// ask are the as-of quote; the recipe's own limit and post-only flag are kept.
type HistoryFill struct {
	DecidedAt    time.Time `json:"decided_at"`
	Reason       string    `json:"reason"`
	Side         string    `json:"side"`
	YesBidMicros int64     `json:"yes_bid_micros"`
	YesAskMicros int64     `json:"yes_ask_micros"`
	RecipeLimit  string    `json:"recipe_limit"`
	PostOnly     bool      `json:"post_only"`
	PriceMicros  int64     `json:"price_micros"`
	Contracts    int64     `json:"contracts"`
	CostMicros   int64     `json:"cost_micros"`
	FeeMicros    int64     `json:"fee_micros"`
	PayoutMicros int64     `json:"payout_micros"`
	NetMicros    int64     `json:"net_micros"`
}

// HistoryGroup sums markets and fills. Cost excludes fees; net is payout less
// cost and fees.
type HistoryGroup struct {
	Markets      int   `json:"markets"`
	Fills        int   `json:"fills"`
	Wins         int   `json:"wins"`
	Contracts    int64 `json:"contracts"`
	CostMicros   int64 `json:"cost_micros"`
	FeeMicros    int64 `json:"fee_micros"`
	PayoutMicros int64 `json:"payout_micros"`
	NetMicros    int64 `json:"net_micros"`
}

// HistoryScore deflates the per-fill Sharpe ratio by every Kalshi history
// check run so far, after Bailey and López de Prado. It ranks; it is not a
// verdict and earns no credit.
type HistoryScore struct {
	Returns        int                `json:"returns"`
	Moments        *backtest.Moments  `json:"moments,omitempty"`
	Runs           int64              `json:"runs"`
	TrialSharpeSD  float64            `json:"trial_sharpe_sd"`
	DeflatedSharpe backtest.Statistic `json:"deflated_sharpe"`
}

// historyBackoff is the first wait after HTTP 429; it doubles each retry.
var historyBackoff = 2 * time.Second

const (
	historyPageLimit = 200 // keeps a page of full market objects under 1 MiB
	historyMaxPages  = 500
	historyRetries   = 5
)

type historyCandle struct {
	End            time.Time
	YesBid, YesAsk int64
}

type historyMarket struct {
	HistoryMarket
	original string
	title    string
	candles  []historyCandle
}

type historySeries struct {
	HistorySeries
	original, sourceName, sourceURL string
}

// historyFetch reads one path and waits out HTTP 429, doubling the wait. It
// sends one request per try, so Requests counts every request sent.
func (c *Client) historyFetch(ctx context.Context, path string, requests *int) ([]byte, error) {
	wait := historyBackoff
	for try := 0; ; try++ {
		*requests++
		raw, _, err := c.fetchOnce(ctx, strings.TrimRight(c.origin, "/")+path, "")
		if !errors.Is(err, ErrRateLimited) || try == historyRetries {
			return raw, err
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
		wait *= 2
	}
}

// scopedTicker maps a Kalshi ticker into the series' scope. Markets listed
// before Kalshi's KX prefix (HIGHCHI-21AUG19-T81 under KXHIGHCHI) get it.
func scopedTicker(series, ticker string) (string, bool) {
	if ticker == series || strings.HasPrefix(ticker, series+"-") {
		return ticker, true
	}
	if old, ok := strings.CutPrefix(series, "KX"); ok && strings.HasPrefix(ticker, old+"-") {
		return "KX" + ticker, true
	}
	return "", false
}

func (c *Client) historySeries(ctx context.Context, ticker string, requests *int) (historySeries, error) {
	raw, err := c.historyFetch(ctx, "/series/"+url.PathEscape(ticker), requests)
	if err != nil {
		return historySeries{}, err
	}
	var wire struct {
		Series struct {
			Ticker   string             `json:"ticker"`
			Category string             `json:"category"`
			Sources  []SettlementSource `json:"settlement_sources"`
		} `json:"series"`
	}
	if json.Unmarshal(raw, &wire) != nil || wire.Series.Ticker != ticker || len(wire.Series.Sources) == 0 {
		return historySeries{}, errors.New("invalid Kalshi series")
	}
	src := wire.Series.Sources[0]
	return historySeries{HistorySeries: HistorySeries{Ticker: ticker, Category: wire.Series.Category, SeriesSHA256: digest(raw)}, original: string(raw), sourceName: src.Name, sourceURL: src.URL}, nil
}

// settledMarkets pages through one route's settled markets of a series that
// close in [since, until). Kalshi lists newest first; paging stops at a page
// that closes wholly before since.
func (c *Client) settledMarkets(ctx context.Context, s historySeries, archive bool, since, until time.Time, requests *int) ([]historyMarket, error) {
	out := []historyMarket{}
	cursor := ""
	for page := 0; page < historyMaxPages; page++ {
		q := url.Values{"series_ticker": {s.Ticker}, "limit": {strconv.Itoa(historyPageLimit)}, "min_close_ts": {strconv.FormatInt(since.Unix(), 10)}, "max_close_ts": {strconv.FormatInt(until.Unix(), 10)}}
		path, route := "/historical/markets?", "archive"
		if !archive {
			q.Set("status", "settled")
			path, route = "/markets?", "live"
		}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		raw, err := c.historyFetch(ctx, path+q.Encode(), requests)
		if err != nil {
			return nil, err
		}
		var wire struct {
			Markets []json.RawMessage `json:"markets"`
			Cursor  string            `json:"cursor"`
		}
		if json.Unmarshal(raw, &wire) != nil {
			return nil, errors.New("invalid Kalshi settled markets response")
		}
		before := 0
		for _, one := range wire.Markets {
			var m struct {
				Ticker      string `json:"ticker"`
				EventTicker string `json:"event_ticker"`
				Title       string `json:"title"`
				Status      string `json:"status"`
				CloseTime   string `json:"close_time"`
				Result      string `json:"result"`
				Settled     string `json:"settlement_ts"`
			}
			if json.Unmarshal(one, &m) != nil || !validTicker(m.Ticker) || !validTicker(m.EventTicker) {
				return nil, errors.New("Kalshi settled market is missing identity")
			}
			closeAt, err := time.Parse(time.RFC3339, m.CloseTime)
			if err != nil {
				return nil, errors.New("invalid settled market close time")
			}
			if closeAt.Before(since) {
				before++
				continue
			}
			ticker, ok := scopedTicker(s.Ticker, m.Ticker)
			event, eventOK := scopedTicker(s.Ticker, m.EventTicker)
			if !closeAt.Before(until) || !ok || !eventOK {
				continue
			}
			settled, _ := time.Parse(time.RFC3339Nano, m.Settled)
			if settled.Before(closeAt) {
				settled = closeAt
			}
			original := string(one)
			out = append(out, historyMarket{HistoryMarket: HistoryMarket{Ticker: ticker, SourceTicker: m.Ticker, EventTicker: event, Series: s.Ticker, Category: s.Category, Route: route, CloseTime: closeAt.UTC(), SettledAt: settled.UTC(), Result: m.Result, MarketSHA256: simHash(original)}, original: original, title: m.Title})
		}
		cursor = wire.Cursor
		if cursor == "" || len(wire.Markets) == 0 || before == len(wire.Markets) {
			return out, nil
		}
	}
	return nil, errors.New("too many settled market pages")
}

// fetchCandles reads a market's hourly candles over the close window. The
// live route nests the market under its series; the archive route does not.
// Both price formats (close and close_dollars) are read.
func (c *Client) fetchCandles(ctx context.Context, m *historyMarket, window time.Duration, requests *int) error {
	q := url.Values{"start_ts": {strconv.FormatInt(m.CloseTime.Add(-window-time.Hour).Unix(), 10)}, "end_ts": {strconv.FormatInt(m.CloseTime.Unix(), 10)}, "period_interval": {"60"}}
	path := "/historical/markets/" + url.PathEscape(m.SourceTicker) + "/candlesticks?" + q.Encode()
	if m.Route == "live" {
		path = "/series/" + url.PathEscape(m.Series) + "/markets/" + url.PathEscape(m.SourceTicker) + "/candlesticks?" + q.Encode()
	}
	raw, err := c.historyFetch(ctx, path, requests)
	if err != nil {
		return err
	}
	type quote struct {
		Close        *string `json:"close"`
		CloseDollars *string `json:"close_dollars"`
	}
	var wire struct {
		Candles []struct {
			End    int64 `json:"end_period_ts"`
			YesBid quote `json:"yes_bid"`
			YesAsk quote `json:"yes_ask"`
		} `json:"candlesticks"`
	}
	if json.Unmarshal(raw, &wire) != nil {
		return errors.New("invalid Kalshi candlesticks response")
	}
	price := func(q quote, missing int64) (int64, error) {
		text := q.CloseDollars
		if text == nil {
			text = q.Close
		}
		if text == nil {
			return missing, nil
		}
		v, err := micros(*text)
		if err != nil || v > dollarMicros {
			return 0, errors.New("invalid candle price")
		}
		return v, nil
	}
	m.CandlesSHA256 = digest(raw)
	m.candles = m.candles[:0]
	for _, w := range wire.Candles {
		bid, err := price(w.YesBid, 0)
		if err != nil {
			return err
		}
		ask, err := price(w.YesAsk, dollarMicros)
		if err != nil {
			return err
		}
		end := time.Unix(w.End, 0).UTC()
		if w.End <= 0 || end.After(m.CloseTime) {
			continue
		}
		m.candles = append(m.candles, historyCandle{End: end, YesBid: bid, YesAsk: ask})
	}
	m.Candles = len(m.candles)
	return nil
}

// newHistoryCheckID names a run after its recipe and start time.
func newHistoryCheckID(identity string, at time.Time) string {
	return "khc-" + identity[:12] + "-" + at.UTC().Format("20060102T150405Z") + "-" + rand.Text()[:8]
}

// CheckLongshotHistory runs kalshi-longshot over the settled markets of its
// scope and stores the record. The run is counted before anything is read.
// A run that cannot read or replay its history is recorded as failed; the
// returned error is then nil unless storing failed.
func (c *Client) CheckLongshotHistory(ctx context.Context, store HistoryCheckStore, recipe *LongshotRecipe, opts HistoryCheckOptions) (HistoryCheckRecord, error) {
	if c.journal == nil {
		return HistoryCheckRecord{}, errors.New("Kalshi history check requires a raw capture journal")
	}
	now := opts.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	if recipe == nil || opts.OpeningCashMicros <= 0 || opts.OpeningCashMicros > maxRecipeCapMicros || !opts.Since.Before(opts.Until) {
		return HistoryCheckRecord{}, errors.New("history check needs a recipe, opening cash within the book and since before until")
	}
	spec := recipe.Spec()
	started := now().UTC().Truncate(time.Microsecond)
	r := HistoryCheckRecord{ID: newHistoryCheckID(recipe.identity, started), Version: HistoryCheckVersion, EvidenceClass: HistoryCheckEvidenceClass, Statement: HistoryCheckStatement, CostAssumption: HistoryCheckCostAssumption, RecipeIdentity: recipe.identity, RecipeLabel: spec.Label(), Recipe: spec, Since: opts.Since.UTC(), Until: opts.Until.UTC(), StartedAt: started, OpeningCashMicros: opts.OpeningCashMicros, Markets: []HistoryMarket{}}
	if err := store.StartKalshiHistoryCheck(ctx, storage.KalshiHistoryCheckRun{ID: r.ID, RecipeIdentity: r.RecipeIdentity, StartedAt: started}); err != nil {
		return r, err
	}
	err := c.runLongshotHistory(ctx, recipe, &r)
	if err == nil {
		err = scoreHistory(ctx, store, &r)
	}
	if err != nil {
		r.Verdict, r.Reason = "failed", "the check could not finish: "+err.Error()
		r.Score = HistoryScore{}
	}
	r.FinishedAt = now().UTC().Truncate(time.Microsecond)
	raw, err := json.Marshal(r)
	if err != nil {
		return r, err
	}
	check := storage.KalshiHistoryCheck{ID: r.ID, RecipeIdentity: r.RecipeIdentity, Verdict: r.Verdict, Record: string(raw), SHA256: digest(raw), FinishedAt: r.FinishedAt}
	if r.Score.Moments != nil {
		s := r.Score.Moments.Sharpe
		check.Sharpe = &s
	}
	// A cancelled run is still recorded, so it stays counted with its reason.
	return r, store.RecordKalshiHistoryCheck(context.WithoutCancel(ctx), check)
}

func (c *Client) runLongshotHistory(ctx context.Context, recipe *LongshotRecipe, r *HistoryCheckRecord) error {
	seriesInfo := map[string]historySeries{}
	markets := []*historyMarket{}
	for _, ticker := range r.Recipe.Scope.Series {
		s, err := c.historySeries(ctx, ticker, &r.Requests)
		if err != nil {
			return fmt.Errorf("series %s: %w", ticker, err)
		}
		seen := map[string]bool{}
		for _, archive := range []bool{false, true} {
			found, err := c.settledMarkets(ctx, s, archive, r.Since, r.Until, &r.Requests)
			if err != nil {
				return fmt.Errorf("series %s settled markets: %w", ticker, err)
			}
			for i := range found {
				if seen[found[i].Ticker] {
					continue
				}
				seen[found[i].Ticker] = true
				if archive {
					s.ArchiveMarkets++
				} else {
					s.LiveMarkets++
				}
				markets = append(markets, &found[i])
			}
		}
		seriesInfo[ticker] = s
		r.Series = append(r.Series, s.HistorySeries)
	}
	slices.SortFunc(markets, func(a, b *historyMarket) int {
		return cmpTime(a.CloseTime, b.CloseTime, strings.Compare(a.Ticker, b.Ticker))
	})
	for _, m := range markets {
		if err := c.fetchCandles(ctx, m, recipe.params.CloseWindow, &r.Requests); err != nil {
			return fmt.Errorf("%s candlesticks: %w", m.SourceTicker, err)
		}
	}
	cash, err := replayLongshot(recipe, seriesInfo, markets, r.OpeningCashMicros)
	if err != nil {
		return err
	}
	r.ClosingCashMicros = cash
	for _, m := range markets {
		r.Markets = append(r.Markets, m.HistoryMarket)
	}
	return nil
}

func cmpTime(a, b time.Time, tie int) int {
	switch {
	case a.Before(b):
		return -1
	case a.After(b):
		return 1
	}
	return tie
}

// historyFee is Kalshi's taker fee for one fill, rounded up to the cent.
func historyFee(price, contracts int64, multiplier *big.Rat) int64 {
	fee := big.NewRat(contracts*price*(dollarMicros-price), dollarMicros)
	fee.Mul(fee, big.NewRat(7, 100))
	fee.Mul(fee, multiplier)
	cents := ceilRat(new(big.Rat).Quo(fee, big.NewRat(10000, 1)))
	return cents * 10000
}

// replayLongshot steps through every hourly candle end, oldest first. At each
// one it rebuilds the as-of snapshot of the markets with a candle ending then,
// asks the recipe through RunRecipe and fills each intent as a taker at the
// ask. Held markets settle at their official settlement time. It returns the
// closing cash.
func replayLongshot(recipe *LongshotRecipe, series map[string]historySeries, markets []*historyMarket, openingCash int64) (int64, error) {
	at := map[time.Time][]*historyMarket{}
	for _, m := range markets {
		m.Reason, m.Fill = "no_candles", nil
		for _, c := range m.candles {
			at[c.End] = append(at[c.End], m)
		}
	}
	cash := openingCash
	positions := map[string]int64{}
	held := []*historyMarket{}
	settledList := []string{}
	settle := func(m *historyMarket) {
		f := m.Fill
		switch {
		case m.Result == f.Side:
			f.PayoutMicros = f.Contracts * dollarMicros
		case m.Result == "yes" || m.Result == "no":
		default:
			f.PayoutMicros = f.CostMicros + f.FeeMicros
		}
		f.NetMicros = f.PayoutMicros - f.CostMicros - f.FeeMicros
		cash += f.PayoutMicros
		delete(positions, m.Ticker+"/"+f.Side)
		settledList = append(settledList, m.Ticker)
	}
	settleDue := func(t time.Time) {
		rest := held[:0]
		for _, m := range held {
			if !m.SettledAt.After(t) {
				settle(m)
			} else {
				rest = append(rest, m)
			}
		}
		held = rest
	}
	ticks := slices.SortedFunc(maps.Keys(at), func(a, b time.Time) int { return a.Compare(b) })
	for _, t := range ticks {
		settleDue(t)
		snap := RecipeSnapshot{AsOf: t, Sleeve: SleeveState{CashMicros: cash, Positions: maps.Clone(positions), Settled: slices.Clone(settledList)}}
		byTicker := map[string]*historyMarket{}
		quotes := map[string]historyCandle{}
		events := map[string]bool{}
		for _, m := range at[t] {
			s := series[m.Series]
			byTicker[m.Ticker] = m
			for _, c := range m.candles {
				if c.End.Equal(t) {
					quotes[m.Ticker] = c
				}
			}
			snap.Markets = append(snap.Markets, storage.KalshiMarket{Ticker: m.Ticker, SeriesTicker: m.Series, SeriesOriginal: s.original, SeriesSHA256: s.SeriesSHA256, EventTicker: m.EventTicker, ResolutionSource: s.sourceName, ResolutionURL: s.sourceURL, Title: m.title, Status: "open", CloseTime: m.CloseTime.Format(time.RFC3339), Original: m.original, SHA256: m.MarketSHA256, ObservedAt: t})
			snap.Books = append(snap.Books, historyBook(m.Ticker, quotes[m.Ticker], recipe.params.MaxContracts, t))
			if !events[m.EventTicker] {
				events[m.EventTicker] = true
				e, err := historyEvent(m.EventTicker, m.Series, t)
				if err != nil {
					return 0, err
				}
				snap.Events = append(snap.Events, e)
			}
		}
		decisions, err := RunRecipe(recipe, snap)
		if err != nil {
			return 0, fmt.Errorf("replay at %s: %w", t.Format(time.RFC3339), err)
		}
		for _, d := range decisions {
			m := byTicker[d.Subject]
			if m == nil || m.Fill != nil {
				continue
			}
			// Keep the last reason seen inside the close window over a later
			// "closed" or an earlier "outside the window".
			if timing := []string{"no_candles", "outside_close_window", "market_closed"}; !slices.Contains(timing, d.Reason) || slices.Contains(timing, m.Reason) {
				m.Reason = d.Reason
			}
			for _, in := range d.Intents {
				q := quotes[m.Ticker]
				price := q.YesAsk
				if in.Order.Side == "no" {
					price = dollarMicros - q.YesBid
				}
				var event SnapshotEvent
				for _, e := range snap.Events {
					if e.Ticker == m.EventTicker {
						event = e
					}
				}
				var market storage.KalshiMarket
				for _, sm := range snap.Markets {
					if sm.Ticker == m.Ticker {
						market = sm
					}
				}
				multiplier, err := simulationFee(market, event.EventObservation, t)
				if err != nil {
					return 0, fmt.Errorf("%s fee terms: %w", m.Ticker, err)
				}
				contracts := in.Order.Contracts
				for contracts > 0 && contracts*price+historyFee(price, contracts, multiplier) > cash {
					contracts--
				}
				if price <= 0 || price >= dollarMicros || contracts < 1 {
					m.Reason = "insufficient_cash_at_ask"
					continue
				}
				fee := historyFee(price, contracts, multiplier)
				m.Fill = &HistoryFill{DecidedAt: t, Reason: d.Reason, Side: in.Order.Side, YesBidMicros: q.YesBid, YesAskMicros: q.YesAsk, RecipeLimit: in.Order.Limit, PostOnly: in.PostOnly, PriceMicros: price, Contracts: contracts, CostMicros: contracts * price, FeeMicros: fee}
				cash -= m.Fill.CostMicros + fee
				positions[m.Ticker+"/"+in.Order.Side] += contracts
				held = append(held, m)
			}
		}
	}
	for _, m := range held {
		settle(m)
	}
	return cash, nil
}

// historyBook rebuilds a book from a candle's closing quote: the YES bid is
// its yes_bid and the NO bid is $1 less its yes_ask. Depth is assumed.
func historyBook(ticker string, q historyCandle, depth int64, at time.Time) storage.KalshiOrderBook {
	level := func(p int64) [][]string {
		if p <= 0 || p >= dollarMicros {
			return [][]string{}
		}
		return [][]string{{big.NewRat(p, dollarMicros).FloatString(4), strconv.FormatInt(depth, 10)}}
	}
	inner, _ := json.Marshal(map[string][][]string{"yes_dollars": level(q.YesBid), "no_dollars": level(dollarMicros - q.YesAsk)})
	original := `{"orderbook_fp":` + string(inner) + `}`
	return storage.KalshiOrderBook{MarketTicker: ticker, Original: original, SHA256: simHash(original), Book: inner, ObservedAt: at}
}

// historyEvent rebuilds an event with no fee override, so the series' fee
// terms apply. Past event overrides are not read.
func historyEvent(ticker, series string, at time.Time) (SnapshotEvent, error) {
	raw, err := json.Marshal(map[string]map[string]string{"event": {"event_ticker": ticker, "series_ticker": series}})
	if err != nil {
		return SnapshotEvent{}, err
	}
	return NewSnapshotEvent(EventObservation{Ticker: ticker, Original: string(raw), SHA256: simHash(string(raw)), ObservedAt: at})
}

// scoreHistory sums the record, deflates its score by every history check run
// so far and sets the verdict. The verdict is a filter only.
func scoreHistory(ctx context.Context, store HistoryCheckStore, r *HistoryCheckRecord) error {
	r.ByYear, r.ByCategory, r.Reasons = map[string]HistoryGroup{}, map[string]HistoryGroup{}, map[string]int{}
	add := func(g *HistoryGroup, m HistoryMarket) {
		g.Markets++
		if f := m.Fill; f != nil {
			g.Fills++
			if f.NetMicros > 0 {
				g.Wins++
			}
			g.Contracts += f.Contracts
			g.CostMicros += f.CostMicros
			g.FeeMicros += f.FeeMicros
			g.PayoutMicros += f.PayoutMicros
			g.NetMicros += f.NetMicros
		}
	}
	returns := []float64{}
	events := map[string]bool{}
	for _, m := range r.Markets {
		add(&r.Totals, m)
		year := strconv.Itoa(m.CloseTime.Year())
		g := r.ByYear[year]
		add(&g, m)
		r.ByYear[year] = g
		g = r.ByCategory[m.Category]
		add(&g, m)
		r.ByCategory[m.Category] = g
		r.Reasons[m.Reason]++
		if f := m.Fill; f != nil {
			events[m.EventTicker] = true
			returns = append(returns, float64(f.NetMicros)/float64(f.CostMicros+f.FeeMicros))
		}
	}
	r.FilledEvents = len(events)
	search, err := store.KalshiHistoryCheckSearch(ctx)
	if err != nil {
		return err
	}
	r.Score = HistoryScore{Returns: len(returns), Runs: search.Runs}
	if m, err := backtest.ReturnMoments(returns); err == nil {
		r.Score.Moments = &m
		sharpes := append(slices.Clone(search.Sharpes), m.Sharpe)
		r.Score.TrialSharpeSD = max(sampleSD(sharpes), 1/math.Sqrt(float64(m.N)))
		r.Score.DeflatedSharpe = backtest.DeflatedSharpe(m, max(search.Runs, 1), r.Score.TrialSharpeSD)
	} else {
		r.Score.DeflatedSharpe = backtest.Statistic{Reason: "too_few_fills"}
	}
	dollars := func(v int64) string { return "$" + big.NewRat(v, dollarMicros).FloatString(2) }
	switch minimum := r.Recipe.Evaluation.MinimumEvents; {
	case r.Totals.Fills == 0:
		r.Verdict, r.Reason = "dropped", fmt.Sprintf("it never filled in %d settled markets", r.Totals.Markets)
	case r.Totals.NetMicros <= 0:
		r.Verdict, r.Reason = "dropped", fmt.Sprintf("it returned %s after taker fees over %d fills", dollars(r.Totals.NetMicros), r.Totals.Fills)
	case r.FilledEvents < minimum:
		r.Verdict, r.Reason = "dropped", fmt.Sprintf("it filled in %d events; its evaluation needs %d", r.FilledEvents, minimum)
	default:
		r.Verdict, r.Reason = "passed_filter", fmt.Sprintf("it returned %s after taker fees over %d fills in %d events. A pass is a filter on history and nothing more; it earns no credit", dollars(r.Totals.NetMicros), r.Totals.Fills, r.FilledEvents)
	}
	return nil
}

func sampleSD(xs []float64) float64 {
	if len(xs) < 2 {
		return 0
	}
	mean := 0.0
	for _, x := range xs {
		mean += x / float64(len(xs))
	}
	ss := 0.0
	for _, x := range xs {
		ss += (x - mean) * (x - mean)
	}
	return math.Sqrt(ss / float64(len(xs)-1))
}

// HistoryCheckRecipe finds a recipe the history check can run, by identity or
// label. Only the longshot recipe can be checked on history: weather and maker
// recipes need past forecasts or fills that cannot be rebuilt.
func HistoryCheckRecipe(key string) (*LongshotRecipe, error) {
	recipe, err := DefaultLongshotRecipe()
	if err != nil {
		return nil, err
	}
	if key == recipe.identity || key == recipe.spec.Label() {
		return recipe, nil
	}
	return nil, fmt.Errorf("no history-checkable recipe %q; the history check runs %s (%s)", key, recipe.spec.Label(), recipe.identity)
}
