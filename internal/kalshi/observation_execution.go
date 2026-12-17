package kalshi

import (
	"cmp"
	"encoding/json"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type probe struct {
	Role, Side, Reason, QueueAhead, BookHash, MarkHash, SeriesHash, EventHash, FeeType, Multiplier string
	BookAt, FillAt, MarkAt, FeeAt                                                                  time.Time
	Spread, Entry, Contracts, Fee                                                                  int64
	Prints                                                                                         []storage.KalshiTrade
	Mark, AdversePerContract, MidpointPnL, SettlementPnL                                           *float64
}

func (in ObservationInput) market(ticker string, at time.Time) storage.KalshiMarket {
	var best storage.KalshiMarket
	for _, m := range in.Markets {
		if m.Ticker == ticker && inWindow(m.ObservedAt) && !m.ObservedAt.After(at) && m.ObservedAt.After(best.ObservedAt) {
			best = m
		}
	}
	if simHash(best.Original) != best.SHA256 {
		return storage.KalshiMarket{}
	}
	return best
}

func (in ObservationInput) simulate(s selection, side, role string) probe {
	p := s.Prediction
	x := probe{Role: role, Side: side, Reason: "missing-depth"}
	if !inWindow(p.AsOf) {
		x.Reason = "post-clock"
		return x
	}
	var books []storage.KalshiOrderBook
	for _, b := range in.Books {
		if b.MarketTicker == p.MarketTicker && inWindow(b.ObservedAt) && b.ObservedAt.Before(p.CloseTime) {
			books = append(books, b)
		}
	}
	slices.SortFunc(books, func(a, b storage.KalshiOrderBook) int {
		return cmp.Or(a.ObservedAt.Compare(b.ObservedAt), cmp.Compare(a.SHA256, b.SHA256))
	})
	i := 0
	for i < len(books) && !books[i].ObservedAt.After(p.AsOf) {
		i++
	}
	if role == "maker" {
		i--
	}
	if i < 0 || i >= len(books) {
		if len(books) > 0 {
			x.Reason = "post-clock"
		}
		return x
	}
	b := books[i]
	x.BookAt, x.BookHash = b.ObservedAt, b.SHA256
	if b.ObservedAt.Sub(p.AsOf).Abs() > storage.ForecastBookMaxAge {
		x.Reason = "stale-book"
		return x
	}
	bid, opposite, err := bookBids(b)
	if side == "no" {
		bid, opposite = opposite, bid
	}
	if err != nil || simHash(b.Original) != b.SHA256 || bid.price == 0 || opposite.price == 0 || bid.price+opposite.price >= dollarMicros {
		return x
	}
	x.Spread = dollarMicros - bid.price - opposite.price
	x.Entry = dollarMicros - opposite.price
	x.FillAt = b.ObservedAt
	x.Contracts = min(2, opposite.qty)
	if role == "maker" {
		x.Entry = bid.price
		x.Contracts = 0
		x.FillAt = time.Time{}
		var raw struct {
			Book json.RawMessage `json:"orderbook_fp"`
		}
		if json.Unmarshal([]byte(b.Original), &raw) != nil {
			return x
		}
		b.Book = raw.Book
		ahead, err := queueAhead(b, side, x.Entry)
		if err != nil {
			return x
		}
		x.QueueAhead = ahead.RatString()
		q := MakerIntent{Order: SimOrder{MarketTicker: p.MarketTicker, Side: side, Contracts: 2, At: p.AsOf}, ExpiresAt: p.CloseTime}
		seen := map[string]bool{}
		for _, t := range in.Trades {
			if t.MarketTicker != p.MarketTicker || !inWindow(t.ObservedAt) || !t.CreatedAt.After(p.AsOf) || !t.CreatedAt.Before(p.CloseTime) {
				continue
			}
			v, e := storage.NewKalshiTrade(t.Original, t.SeriesTicker, t.PageSHA256, t.ObservedAt)
			if e != nil || v.TradeID != t.TradeID || v.MarketTicker != p.MarketTicker || !v.CreatedAt.Equal(t.CreatedAt) || v.CreatedAt.After(t.ObservedAt) || seen[v.TradeID] {
				x.Reason = "invalid-print"
				return x
			}
			seen[v.TradeID] = true
			x.Prints = append(x.Prints, v)
		}
		slices.SortFunc(x.Prints, func(a, b storage.KalshiTrade) int {
			return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.TradeID, b.TradeID))
		})
		_, used, e := walkMakerPrints(q, x.Entry, ahead, x.Prints, 0)
		if e != nil {
			x.Reason = "invalid-print"
			return x
		}
		if len(used) == 0 {
			x.Reason = "no-fill"
			return x
		}
		// Cancel the remainder on the first fill. Each probe has one fee clock.
		for j, t := range x.Prints {
			if t.TradeID == used[0].TradeID {
				x.Prints = x.Prints[:j+1]
				x.Contracts, _, _ = walkMakerPrints(q, x.Entry, ahead, x.Prints, 0)
				x.FillAt = t.CreatedAt
				break
			}
		}
	}
	m := in.market(p.MarketTicker, x.FillAt)
	var ev EventObservation
	for _, e := range in.Events {
		if e.EventTicker == s.Event && inWindow(e.ObservedAt) && !e.ObservedAt.After(x.FillAt) && e.ObservedAt.After(ev.ObservedAt) {
			ev = EventObservation{Ticker: e.EventTicker, Original: e.Original, SHA256: e.SHA256, ObservedAt: e.ObservedAt}
		}
	}
	x.FeeAt, x.EventHash, x.SeriesHash = ev.ObservedAt, ev.SHA256, m.SeriesSHA256
	x.Reason = "unavailable-fee"
	kind, mult, e := simulationFeeTerms(m, ev, x.FillAt)
	if e != nil || m.EventTicker != s.Event || simHash(m.SeriesOriginal) != m.SeriesSHA256 {
		return x
	}
	x.FeeType, x.Multiplier = kind, mult.RatString()
	if role == "maker" {
		x.Fee, e = makerFee(x.Entry, x.Contracts, kind, mult)
	} else {
		x.Fee, e = takerFee(x.Entry, x.Contracts, mult)
		// Align the debit to $0.0001 as in NotionalBook.execute.
		x.Fee += (100 - (x.Entry*x.Contracts+x.Fee)%100) % 100
	}
	if e != nil {
		return x
	}
	x.Reason = "filled"
	if x.Contracts < 2 {
		x.Reason = "partial-fill"
	}
	cost := float64(x.Entry*x.Contracts + x.Fee)
	for _, next := range books {
		if !next.ObservedAt.After(x.FillAt) || next.ObservedAt.Sub(x.FillAt) > storage.ForecastBookMaxAge {
			continue
		}
		mark := selectBenchmark(p.MarketTicker, next.ObservedAt, []storage.KalshiOrderBook{next})
		if mark.Status != "fresh" {
			continue
		}
		mid := mark.MidpointMicros
		if side == "no" {
			mid = float64(dollarMicros) - mid
		}
		x.MarkAt, x.MarkHash = next.ObservedAt, next.SHA256
		x.Mark = new(mid)
		x.AdversePerContract = new(float64(x.Entry) - mid)
		x.MidpointPnL = new(mid*float64(x.Contracts) - cost)
		break
	}
	if s.ResultReason == "" {
		payout := int64(0)
		if side == s.Results[0].Outcome {
			payout = dollarMicros * x.Contracts
		}
		x.SettlementPnL = new(float64(payout) - cost)
	}
	return x
}
