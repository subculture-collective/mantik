package alpaca

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MaxPortfolioQuoteSymbols bounds a single IEX batch. Callers must make a
// deliberate second review for any further symbols, rather than silently
// fragmenting one portfolio decision across several quotes.
const MaxPortfolioQuoteSymbols = 150

// PortfolioAsset is one currently active, tradable US equity returned by the
// paper broker. It is only a current universe observation, not historical
// listing evidence or authority to trade the asset.
type PortfolioAsset struct {
	ID           string `json:"id"`
	Symbol       string `json:"symbol"`
	Fractionable bool   `json:"fractionable"`
}

// PortfolioQuote is a point-in-time executable IEX quote. Prices are rounded
// conservatively to cents: bids down and asks up. Missing, one-sided, stale,
// or otherwise non-executable quotes are omitted rather than guessed.
type PortfolioQuote struct {
	Symbol     string    `json:"symbol"`
	BidCents   int64     `json:"bid_cents"`
	AskCents   int64     `json:"ask_cents"`
	BidSize    int64     `json:"bid_size"`
	AskSize    int64     `json:"ask_size"`
	ObservedAt time.Time `json:"observed_at"`
	ReceivedAt time.Time `json:"received_at"`
	SHA256     string    `json:"sha256"`
}

const portfolioQuoteMaxAge = time.Minute
const portfolioUniverseMaxBytes = 16 << 20

var portfolioExchanges = map[string]bool{
	"AMEX": true, "ARCA": true, "BATS": true, "CBOE": true, "IEX": true,
	"MEMX": true, "NASDAQ": true, "NYSE": true, "NYSEARCA": true,
}

// PortfolioUniverse reads the broker's current active US-equity reference
// list. It deliberately excludes OTC, non-tradable, malformed, and ambiguous
// assets. Fractional eligibility remains explicit for portfolio policy.
func (p *PaperTrader) PortfolioUniverse(ctx context.Context) ([]PortfolioAsset, error) {
	if err := p.validPortfolioReader(); err != nil {
		return nil, err
	}
	raw, status, err := p.portfolioBrokerGet(ctx, "/v2/assets?"+url.Values{"asset_class": {"us_equity"}, "status": {"active"}}.Encode(), portfolioUniverseMaxBytes)
	if err != nil || status != http.StatusOK {
		return nil, errors.New("portfolio universe is unavailable")
	}
	var assets []struct {
		ID           string `json:"id"`
		Symbol       string `json:"symbol"`
		Class        string `json:"class"`
		Exchange     string `json:"exchange"`
		Status       string `json:"status"`
		Tradable     bool   `json:"tradable"`
		Fractionable bool   `json:"fractionable"`
	}
	if json.Unmarshal(raw, &assets) != nil || assets == nil {
		return nil, errors.New("portfolio universe is unavailable")
	}
	out := make([]PortfolioAsset, 0, len(assets))
	seenID, seenSymbol := map[string]bool{}, map[string]bool{}
	for _, asset := range assets {
		if asset.Class != "us_equity" || asset.Status != "active" || !asset.Tradable || !portfolioExchanges[asset.Exchange] {
			continue
		}
		// A malformed or unsupported listing is not a reason to discard an
		// otherwise valid whole-market response. It is simply ineligible.
		if asset.ID == "" || !symbolPattern.MatchString(asset.Symbol) {
			continue
		}
		if seenID[asset.ID] || seenSymbol[asset.Symbol] {
			return nil, errors.New("portfolio universe has ambiguous active assets")
		}
		seenID[asset.ID], seenSymbol[asset.Symbol] = true, true
		out = append(out, PortfolioAsset{ID: asset.ID, Symbol: asset.Symbol, Fractionable: asset.Fractionable})
	}
	slices.SortFunc(out, func(a, b PortfolioAsset) int { return strings.Compare(a.Symbol, b.Symbol) })
	return out, nil
}

// PortfolioQuotes reads one IEX batch for a current portfolio review. It never
// falls back to a delayed or consolidated feed, and it returns an empty or
// partial result when the market is closed or IEX is sparse.
func (p *PaperTrader) PortfolioQuotes(ctx context.Context, symbols []string) ([]PortfolioQuote, error) {
	if err := p.validPortfolioReader(); err != nil {
		return nil, err
	}
	joined, requested, err := portfolioSymbols(symbols)
	if err != nil {
		return nil, err
	}
	query := url.Values{"symbols": {joined}, "feed": {"iex"}, "currency": {"USD"}}
	raw, receivedAt, err := p.marketGet(ctx, "/v2/stocks/quotes/latest?"+query.Encode())
	if err != nil {
		return nil, err
	}
	var reply struct {
		Quotes map[string]struct {
			Timestamp json.RawMessage `json:"t"`
			BidPrice  json.RawMessage `json:"bp"`
			AskPrice  json.RawMessage `json:"ap"`
			BidSize   json.RawMessage `json:"bs"`
			AskSize   json.RawMessage `json:"as"`
		} `json:"quotes"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Quotes == nil {
		return nil, errors.New("portfolio quotes are unavailable")
	}
	now := p.portfolioNow()
	digest := Digest(string(raw))
	out := make([]PortfolioQuote, 0, len(reply.Quotes))
	for symbol, quote := range reply.Quotes {
		if !requested[symbol] {
			return nil, errors.New("portfolio quotes contain an unrequested symbol")
		}
		observedAt, bidCents, askCents, bidSize, askSize, ok := parsePortfolioQuote(quote.Timestamp, quote.BidPrice, quote.AskPrice, quote.BidSize, quote.AskSize)
		if !ok || observedAt.After(receivedAt) || receivedAt.Sub(observedAt) > portfolioQuoteMaxAge || now.Sub(observedAt) > portfolioQuoteMaxAge || observedAt.After(now) {
			continue
		}
		out = append(out, PortfolioQuote{Symbol: symbol, BidCents: bidCents, AskCents: askCents, BidSize: bidSize, AskSize: askSize, ObservedAt: observedAt, ReceivedAt: receivedAt, SHA256: digest})
	}
	slices.SortFunc(out, func(a, b PortfolioQuote) int { return strings.Compare(a.Symbol, b.Symbol) })
	return out, nil
}

// PortfolioSession returns the broker's retained regular session for at's New
// York calendar date. Its input identity binds the resulting session to the
// exact broker response. A closed day returns an error; callers must not infer
// a regular session from weekdays or from a quote timestamp.
func (p *PaperTrader) PortfolioSession(ctx context.Context, at time.Time) (Session, error) {
	if err := p.validPortfolioReader(); err != nil || at.IsZero() {
		return Session{}, errors.New("portfolio session is unavailable")
	}
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		return Session{}, err
	}
	date := at.In(location).Format(time.DateOnly)
	raw, status, err := p.request(ctx, http.MethodGet, "/v2/calendar?"+url.Values{"start": {date}, "end": {date}, "date_type": {"TRADING"}}.Encode(), nil)
	if err != nil || status != http.StatusOK {
		return Session{}, errors.New("portfolio session is unavailable")
	}
	var days []struct{ Date, Open, Close string }
	if json.Unmarshal(raw, &days) != nil || len(days) != 1 || days[0].Date != date {
		return Session{}, errors.New("portfolio session is unavailable")
	}
	open, openErr := time.ParseInLocation("2006-01-02 15:04", days[0].Date+" "+days[0].Open, location)
	close, closeErr := time.ParseInLocation("2006-01-02 15:04", days[0].Date+" "+days[0].Close, location)
	if openErr != nil || closeErr != nil || !close.After(open) {
		return Session{}, errors.New("portfolio session is unavailable")
	}
	return Session{Date: date, Revision: 1, InputID: "calendar-" + Digest(string(raw)), OpenAt: open.UTC(), CloseAt: close.UTC()}, nil
}

func (p *PaperTrader) validPortfolioReader() error {
	if p == nil || !p.credentials.valid() || p.http == nil || p.origin == "" || p.marketOrigin == "" {
		return errors.New("portfolio market reader is unavailable")
	}
	return nil
}

func (p *PaperTrader) portfolioNow() time.Time {
	if p.now != nil {
		return p.now().UTC()
	}
	return time.Now().UTC()
}

func portfolioSymbols(symbols []string) (string, map[string]bool, error) {
	symbols = slices.Clone(symbols)
	slices.Sort(symbols)
	if len(symbols) < 1 || len(symbols) > MaxPortfolioQuoteSymbols {
		return "", nil, fmt.Errorf("portfolio quote batch requires 1-%d symbols", MaxPortfolioQuoteSymbols)
	}
	requested := make(map[string]bool, len(symbols))
	for n, symbol := range symbols {
		if !symbolPattern.MatchString(symbol) || n > 0 && symbols[n-1] == symbol {
			return "", nil, errors.New("invalid portfolio quote symbols")
		}
		requested[symbol] = true
	}
	return strings.Join(symbols, ","), requested, nil
}

func (p *PaperTrader) marketGet(ctx context.Context, path string) ([]byte, time.Time, error) {
	if !p.quoteBudget.take(p.portfolioNow()) {
		return nil, time.Time{}, errors.New("portfolio market read deferred")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.marketOrigin+path, nil)
	if err != nil {
		return nil, time.Time{}, errors.New("invalid portfolio market request")
	}
	p.credentials.authorize(req.Header)
	res, err := p.http.Do(req)
	if err != nil {
		return nil, time.Time{}, errors.New("portfolio market transport failed")
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusTooManyRequests {
		p.quoteBudget.deferUntil(p.portfolioNow(), res.Header)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, MaxBytes+1))
	if err != nil || len(raw) > MaxBytes || res.StatusCode != http.StatusOK {
		return nil, time.Time{}, errors.New("portfolio quotes are unavailable")
	}
	return raw, p.portfolioNow(), nil
}

// portfolioBrokerGet is deliberately separate from PaperTrader.request:
// Alpaca's full active asset list is larger than the 1 MiB order-response cap.
// The 16 MiB bound matches the existing retained asset-list reader. Unlike the
// calendar, this transient current-universe read is not execution evidence.
func (p *PaperTrader) portfolioBrokerGet(ctx context.Context, path string, limit int64) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.origin+path, nil)
	if err != nil {
		return nil, 0, errors.New("invalid portfolio broker request")
	}
	p.credentials.authorize(req.Header)
	res, err := p.http.Do(req)
	if err != nil {
		return nil, 0, errors.New("portfolio broker transport failed")
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, res.StatusCode, errors.New("portfolio universe is unavailable")
	}
	return raw, res.StatusCode, nil
}

func parsePortfolioQuote(timestamp, bidPrice, askPrice, bidSize, askSize json.RawMessage) (time.Time, int64, int64, int64, int64, bool) {
	var timestampText string
	if json.Unmarshal(timestamp, &timestampText) != nil {
		return time.Time{}, 0, 0, 0, 0, false
	}
	observedAt, err := time.Parse(time.RFC3339Nano, timestampText)
	if err != nil {
		return time.Time{}, 0, 0, 0, 0, false
	}
	// Rounding a sub-cent crossed pair can otherwise turn it into a positive spread.
	b, goodBid := new(big.Rat).SetString(string(bidPrice))
	a, goodAsk := new(big.Rat).SetString(string(askPrice))
	if !goodBid || !goodAsk || b.Cmp(a) >= 0 {
		return time.Time{}, 0, 0, 0, 0, false
	}
	bid, ok1 := portfolioCents(bidPrice, false)
	ask, ok2 := portfolioCents(askPrice, true)
	bs, ok3 := portfolioShares(bidSize)
	as, ok4 := portfolioShares(askSize)
	return observedAt.UTC(), bid, ask, bs, as, ok1 && ok2 && ok3 && ok4 && bid < ask && ask <= 100_000_000
}

func portfolioCents(raw json.RawMessage, up bool) (int64, bool) {
	value, ok := new(big.Rat).SetString(string(raw))
	if !ok || value.Sign() <= 0 {
		return 0, false
	}
	value.Mul(value, big.NewRat(100, 1))
	quotient, remainder := new(big.Int), new(big.Int)
	quotient.QuoRem(value.Num(), value.Denom(), remainder)
	if up && remainder.Sign() != 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	if !quotient.IsInt64() || quotient.Sign() <= 0 {
		return 0, false
	}
	return quotient.Int64(), true
}

func portfolioShares(raw json.RawMessage) (int64, bool) {
	var number json.Number
	if json.Unmarshal(raw, &number) != nil {
		return 0, false
	}
	value, err := strconv.ParseInt(number.String(), 10, 64)
	return value, err == nil && value > 0
}

// The sweep, final checks and protection share one rolling IEX allowance.
// Broker reconciliation, cancellation and protective order writes never
// acquire this lock or wait behind the data reader.
type portfolioQuoteBudget struct {
	mu    sync.Mutex
	reads []time.Time
	until time.Time
}

func (b *portfolioQuoteBudget) take(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for len(b.reads) > 0 && !b.reads[0].After(now.Add(-time.Minute)) {
		b.reads = b.reads[1:]
	}
	if now.Before(b.until) || len(b.reads) >= 160 {
		return false
	}
	b.reads = append(b.reads, now)
	return true
}
func (b *portfolioQuoteBudget) deferUntil(now time.Time, h http.Header) {
	until := now.Add(time.Minute)
	if n, err := strconv.ParseInt(h.Get("Retry-After"), 10, 32); err == nil && n > 0 {
		until = now.Add(time.Duration(n) * time.Second)
	} else if t, err := http.ParseTime(h.Get("Retry-After")); err == nil && t.After(now) {
		until = t
	}
	if n, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && time.Unix(n, 0).After(until) {
		until = time.Unix(n, 0)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if until.After(b.until) {
		b.until = until
	}
}
