package alpaca

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
)

// The market view is a display reading of one or more stocks. Its values are
// plain numbers for a screen: they are never evidence for a decision, a fill
// or qualification, which use the retained collectors instead.

// StockQuote is the latest IEX trading summary of one stock.
type StockQuote struct {
	Symbol        string    `json:"symbol"`
	Price         float64   `json:"price"`
	At            time.Time `json:"at"`
	Bid           float64   `json:"bid,omitempty"`
	Ask           float64   `json:"ask,omitempty"`
	Open          float64   `json:"open,omitempty"`
	High          float64   `json:"high,omitempty"`
	Low           float64   `json:"low,omitempty"`
	Volume        int64     `json:"volume,omitempty"`
	PreviousClose float64   `json:"previous_close,omitempty"`
	// Delayed marks a price from the 15-minute-late feed.
	Delayed bool `json:"delayed,omitempty"`
}

// StockDay is one daily bar, adjusted for splits and dividends.
type StockDay struct {
	Date   string  `json:"date"`
	Open   float64 `json:"open"`
	High   float64 `json:"high"`
	Low    float64 `json:"low"`
	Close  float64 `json:"close"`
	Volume int64   `json:"volume"`
}

// StockNews is one headline. Its text is from an outside publisher.
type StockNews struct {
	ID       int64     `json:"id"`
	At       time.Time `json:"at"`
	Headline string    `json:"headline"`
	Summary  string    `json:"summary,omitempty"`
	Source   string    `json:"source"`
	URL      string    `json:"url,omitempty"`
	Symbols  []string  `json:"symbols"`
}

// StockEvent is one announced corporate action.
type StockEvent struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Date   string `json:"date"` // ex-date, or the process date when there is none
	Detail string `json:"detail,omitempty"`
}

// StockDescription is the venue's description of one stock.
type StockDescription struct {
	Symbol       string `json:"symbol"`
	Name         string `json:"name"`
	Class        string `json:"class"`
	Exchange     string `json:"exchange"`
	Status       string `json:"status"`
	Tradable     bool   `json:"tradable"`
	Shortable    bool   `json:"shortable"`
	Fractionable bool   `json:"fractionable"`
}

const (
	// MaxViewSymbols bounds one request's symbol list.
	MaxViewSymbols = 100
	// viewRequestsPerMinute leaves most of the account's 200 requests a minute
	// to the collectors and to order work.
	viewRequestsPerMinute = 60
	maxViewBytes          = 8 << 20
	viewPageLimit         = 10000
	maxViewPages          = 12
)

// ErrMarketViewBusy reports that the view used its share of the allowance.
var ErrMarketViewBusy = errors.New("market view is at its request limit; try again in a minute")

// ErrUnknownStock reports a symbol the venue does not know.
var ErrUnknownStock = errors.New("no stock has that symbol")

// MarketView reads market data for display. It sends only GET requests.
type MarketView struct {
	credentials PaperCredentials
	data, paper string
	http        *http.Client
	now         func() time.Time

	mu   sync.Mutex
	sent []time.Time
}

// NewMarketView requires one credential mode.
func NewMarketView(c PaperCredentials) (*MarketView, error) {
	if !c.valid() {
		return nil, errors.New("market view requires one credential mode")
	}
	return &MarketView{credentials: c, data: "https://data.alpaca.markets", paper: paperOrigin, http: newPaperHTTP(), now: time.Now}, nil
}

// ValidStockSymbol reports whether text has the form of a stock symbol.
func ValidStockSymbol(s string) bool { return symbolPattern.MatchString(s) }

func viewSymbols(symbols []string) (string, error) {
	symbols = slices.Clone(symbols)
	slices.Sort(symbols)
	symbols = slices.Compact(symbols)
	if len(symbols) < 1 || len(symbols) > MaxViewSymbols {
		return "", fmt.Errorf("the market view reads 1–%d symbols at a time", MaxViewSymbols)
	}
	for _, s := range symbols {
		if !ValidStockSymbol(s) {
			return "", errors.New("invalid stock symbol")
		}
	}
	return strings.Join(symbols, ","), nil
}

// Quotes returns the latest summary of each symbol that has traded. The free
// plan's live feed is one exchange, which trades by day only. Outside regular
// hours it reads every exchange, night sessions included, 15 minutes late.
func (v *MarketView) Quotes(ctx context.Context, symbols []string) ([]StockQuote, error) {
	joined, err := viewSymbols(symbols)
	if err != nil {
		return nil, err
	}
	type bar struct {
		O, H, L, C float64
		V          int64
		T          time.Time
	}
	var reply map[string]struct {
		LatestTrade struct {
			P float64
			T time.Time
		} `json:"latestTrade"`
		LatestQuote struct {
			BP float64 `json:"bp"`
			AP float64 `json:"ap"`
		} `json:"latestQuote"`
		DailyBar     bar `json:"dailyBar"`
		PrevDailyBar bar `json:"prevDailyBar"`
	}
	feed, delayed := "iex", false
	if exchangecalendar.PhaseAt(v.now()) != exchangecalendar.Regular {
		feed, delayed = "delayed_sip", true
	}
	if err := v.get(ctx, v.data+"/v2/stocks/snapshots?"+url.Values{"symbols": {joined}, "feed": {feed}}.Encode(), &reply); err != nil {
		return nil, err
	}
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		return nil, err
	}
	// Trades after 20:00 New York time belong to the next day's session.
	today := v.now().Add(4 * time.Hour).In(newYork).Format(time.DateOnly)
	out := []StockQuote{}
	for _, symbol := range slices.Sorted(maps.Keys(reply)) {
		s := reply[symbol]
		if !ValidStockSymbol(symbol) || s.LatestTrade.P <= 0 {
			continue
		}
		// Until a stock trades today, its daily bar is the last session's.
		if s.DailyBar.C > 0 && s.DailyBar.T.In(newYork).Format(time.DateOnly) < today {
			s.PrevDailyBar, s.DailyBar = s.DailyBar, bar{}
		}
		out = append(out, StockQuote{
			Symbol: symbol, Price: s.LatestTrade.P, At: s.LatestTrade.T, Bid: s.LatestQuote.BP, Ask: s.LatestQuote.AP,
			Open: s.DailyBar.O, High: s.DailyBar.H, Low: s.DailyBar.L, Volume: s.DailyBar.V, PreviousClose: s.PrevDailyBar.C, Delayed: delayed,
		})
	}
	return out, nil
}

// Days returns daily bars from start, oldest first. The free plan serves this
// history once it is older than RecentSIPDelay.
func (v *MarketView) Days(ctx context.Context, symbols []string, start time.Time) (map[string][]StockDay, error) {
	joined, err := viewSymbols(symbols)
	if err != nil {
		return nil, err
	}
	q := url.Values{
		"symbols": {joined}, "timeframe": {"1Day"}, "adjustment": {"all"}, "feed": {BarsFeed}, "limit": {strconv.Itoa(viewPageLimit)},
		"start": {start.UTC().Format("2006-01-02")}, "end": {v.now().UTC().Add(-RecentSIPDelay - time.Minute).Format(time.RFC3339)},
	}
	out := map[string][]StockDay{}
	for range maxViewPages {
		var page struct {
			Bars map[string][]struct {
				T          time.Time
				O, H, L, C float64
				V          int64
			} `json:"bars"`
			Next string `json:"next_page_token"`
		}
		if err := v.get(ctx, v.data+"/v2/stocks/bars?"+q.Encode(), &page); err != nil {
			return nil, err
		}
		for symbol, bars := range page.Bars {
			for _, b := range bars {
				if b.C > 0 {
					out[symbol] = append(out[symbol], StockDay{Date: b.T.UTC().Format("2006-01-02"), Open: b.O, High: b.H, Low: b.L, Close: b.C, Volume: b.V})
				}
			}
		}
		if page.Next == "" {
			return out, nil
		}
		q.Set("page_token", page.Next)
	}
	return nil, errors.New("market view returned too much history")
}

// News returns the newest headlines about one stock.
func (v *MarketView) News(ctx context.Context, symbol string, limit int) ([]StockNews, error) {
	if !ValidStockSymbol(symbol) || limit < 1 || limit > 50 {
		return nil, errors.New("invalid news request")
	}
	var reply struct {
		News []struct {
			ID        int64     `json:"id"`
			CreatedAt time.Time `json:"created_at"`
			Headline  string    `json:"headline"`
			Summary   string    `json:"summary"`
			Source    string    `json:"source"`
			URL       string    `json:"url"`
			Symbols   []string  `json:"symbols"`
		} `json:"news"`
	}
	if err := v.get(ctx, v.data+"/v1beta1/news?"+url.Values{"symbols": {symbol}, "limit": {strconv.Itoa(limit)}, "sort": {"desc"}}.Encode(), &reply); err != nil {
		return nil, err
	}
	out := []StockNews{}
	for _, n := range reply.News {
		item := StockNews{ID: n.ID, At: n.CreatedAt, Headline: displayText(n.Headline, 300), Summary: displayText(n.Summary, 1500), Source: displayText(n.Source, 60), URL: displayText(n.URL, 500), Symbols: []string{}}
		for _, s := range n.Symbols {
			if ValidStockSymbol(s) && len(item.Symbols) < 20 {
				item.Symbols = append(item.Symbols, s)
			}
		}
		if item.Headline != "" {
			out = append(out, item)
		}
	}
	return out, nil
}

// Events returns the corporate actions announced for one stock, newest first.
func (v *MarketView) Events(ctx context.Context, symbol string, start, end time.Time) ([]StockEvent, error) {
	if !ValidStockSymbol(symbol) || !start.Before(end) {
		return nil, errors.New("invalid corporate action request")
	}
	var reply struct {
		Actions map[string][]map[string]any `json:"corporate_actions"`
	}
	q := url.Values{"symbols": {symbol}, "start": {start.UTC().Format("2006-01-02")}, "end": {end.UTC().Format("2006-01-02")}, "limit": {"100"}}
	if err := v.get(ctx, v.data+"/v1/corporate-actions?"+q.Encode(), &reply); err != nil {
		return nil, err
	}
	text := func(a map[string]any, key string) string {
		switch value := a[key].(type) {
		case string:
			return displayText(value, 80)
		case float64:
			return strconv.FormatFloat(value, 'f', -1, 64)
		}
		return ""
	}
	out := []StockEvent{}
	for kind, actions := range reply.Actions {
		for _, a := range actions {
			e := StockEvent{ID: text(a, "id"), Kind: displayText(strings.ReplaceAll(strings.TrimSuffix(kind, "s"), "_", " "), 40), Date: text(a, "ex_date")}
			if e.Date == "" {
				e.Date = text(a, "process_date")
			}
			detail := []string{}
			for _, f := range []struct{ key, label string }{
				{"rate", "$"}, {"old_rate", "from "}, {"new_rate", "to "}, {"payable_date", "paid "}, {"acquirer_symbol", "by "}, {"new_symbol", "becomes "}, {"cash_rate", "cash $"},
			} {
				if value := text(a, f.key); value != "" {
					detail = append(detail, f.label+value)
				}
			}
			e.Detail = strings.Join(detail, ", ")
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b StockEvent) int {
		if c := strings.Compare(b.Date, a.Date); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

// Describe returns the venue's description of one stock.
func (v *MarketView) Describe(ctx context.Context, symbol string) (StockDescription, error) {
	if !ValidStockSymbol(symbol) {
		return StockDescription{}, errors.New("invalid stock symbol")
	}
	var a StockDescription
	if err := v.get(ctx, v.paper+"/v2/assets/"+url.PathEscape(symbol), &a); err != nil {
		return a, err
	}
	if a.Symbol != symbol {
		return StockDescription{}, errors.New("market view returned another stock")
	}
	a.Name, a.Class, a.Exchange, a.Status = displayText(a.Name, 120), displayText(a.Class, 20), displayText(a.Exchange, 20), displayText(a.Status, 20)
	return a, nil
}

// take spends one request from the per-minute share.
func (v *MarketView) take() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	v.sent = slices.DeleteFunc(v.sent, func(t time.Time) bool { return now.Sub(t) >= time.Minute || t.After(now) })
	if len(v.sent) >= viewRequestsPerMinute {
		return ErrMarketViewBusy
	}
	v.sent = append(v.sent, now)
	return nil
}

// get returns fixed error text, so no response body or credential can leak.
func (v *MarketView) get(ctx context.Context, address string, target any) error {
	if err := v.take(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return errors.New("invalid market view request")
	}
	v.credentials.authorize(req.Header)
	res, err := v.http.Do(req)
	if err != nil {
		return errors.New("market data could not be reached")
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return errors.New("market data refused the credentials")
	case http.StatusNotFound, http.StatusUnprocessableEntity:
		return ErrUnknownStock
	case http.StatusTooManyRequests:
		return ErrMarketViewBusy
	default:
		return fmt.Errorf("market data read failed (HTTP %d)", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxViewBytes+1))
	if err != nil || len(raw) > maxViewBytes || json.Unmarshal(raw, target) != nil {
		return errors.New("market data returned an unusable response")
	}
	return nil
}

// displayText makes outside text safe for a terminal: control and invisible
// direction characters are dropped, spaces are joined and the length is bounded.
func displayText(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == unicode.ReplacementChar:
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if runes := []rune(s); len(runes) > limit {
		s = string(runes[:limit-1]) + "…"
	}
	return s
}
