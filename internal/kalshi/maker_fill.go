package kalshi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"sort"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// MakerFillModel names the rule that fills resting post-only buys from
// public trade prints.
const MakerFillModel = "kalshi-notional-maker-prints-v4"

// MakerFillLimitation is reported with every maker fill.
const MakerFillLimitation = "Simulated from public trade prints. A simulated order cannot change what other traders did, and Kalshi publishes no queue position: the order is assumed to wait behind the quantity displayed at its price when it was placed, and cancellations ahead of it are ignored."

// makerFeeRate is the maker rate in Kalshi's fee schedule for series whose
// fee type charges makers: 0.0175 × M × contracts × price × (1 − price).
var makerFeeRate = big.NewRat(175, 10000)

// TradeReader reads stored public trade prints of one market, made at or
// after from and before to, ordered by time and trade ID.
type TradeReader interface {
	KalshiTrades(ctx context.Context, ticker string, from, to time.Time) ([]storage.KalshiTrade, error)
}

// MakerPrint is one public trade print that supplied contracts to a maker
// fill. PriceMicros is the print's price on the order's side. Through marks
// a print at a worse price than the order, which cleared its level.
type MakerPrint struct {
	TradeID     string    `json:"trade_id"`
	CreatedAt   time.Time `json:"created_at"`
	PriceMicros int64     `json:"price_micros"`
	Count       string    `json:"count"`
	TakerSide   string    `json:"taker_side"`
	Through     bool      `json:"through"`
	PageSHA256  string    `json:"page_sha256"`
}

// MakerFill is one maker fill of a resting buy at its limit price. It names
// the prints that caused it, the book whose displayed quantity it waited
// behind, the fee terms, and the model's stated limit.
type MakerFill struct {
	Model           string       `json:"model"`
	OrderID         string       `json:"order_id"`
	MarketTicker    string       `json:"market_ticker"`
	Side            string       `json:"side"`
	Contracts       int64        `json:"contracts"`
	PriceMicros     int64        `json:"price_micros"`
	FeeMicros       int64        `json:"fee_micros"`
	FeeType         string       `json:"fee_type"`
	FeeMultiplier   string       `json:"fee_multiplier"`
	NettedContracts int64        `json:"netted_contracts"`
	QueueAhead      string       `json:"queue_ahead"`
	At              time.Time    `json:"at"`
	BookSHA256      string       `json:"book_sha256"`
	SeriesSHA256    string       `json:"series_sha256"`
	EventSHA256     string       `json:"event_sha256"`
	Prints          []MakerPrint `json:"prints"`
	Limitation      string       `json:"limitation"`
}

// evidence names the fill's book, fee sources and the response pages that
// held its prints, at most 16 hashes as the log allows.
func (f MakerFill) evidence() []string {
	out := []string{f.BookSHA256, f.SeriesSHA256, f.EventSHA256}
	pages := map[string]bool{}
	for _, p := range f.Prints {
		pages[p.PageSHA256] = true
	}
	for _, h := range slices.Sorted(maps.Keys(pages)) {
		if len(out) == 16 {
			break
		}
		out = append(out, h)
	}
	return out
}

// makerFee is the maker fee for contracts at price under the fee type: none
// for a quadratic series, whatever its multiplier, and the schedule's maker
// rate times the multiplier for a series that charges makers. Like the taker
// fee it rounds up to a microdollar, and the balance change then aligns
// downward to $0.0001.
func makerFee(price, contracts int64, feeType string, multiplier *big.Rat) (int64, error) {
	fee := int64(0)
	switch feeType {
	case "quadratic":
	case "quadratic_with_maker_fees", "quadratic_with_combo_maker_fees":
		var err error
		if fee, err = quadraticFee(price, contracts, multiplier, makerFeeRate); err != nil {
			return 0, err
		}
	default:
		return 0, errors.New("unsupported fee schedule")
	}
	change := -contracts*price - fee
	aligned := change / 100 * 100
	if change%100 != 0 {
		aligned -= 100
	}
	return fee + change - aligned, nil
}

// makerTakerSide is the taker side of a print that trades against a resting
// buy of side. Kalshi's book holds only bids: a taker who buys NO (or sells
// YES) at n is matched with a resting YES bid at 1 − n, and the print reads
// taker_side no with yes_price the YES bid's price. So a resting YES buy is
// hit only by prints whose taker side is no, and a resting NO buy only by
// prints whose taker side is yes.
func makerTakerSide(side string) string {
	if side == "yes" {
		return "no"
	}
	return "yes"
}

// walkMakerPrints applies the v4 queue rule to one intent's prints, oldest
// first, and returns the contracts filled in total by them and the prints
// that supplied contracts beyond already. A print on the order's side at its
// limit first uses up the quantity displayed ahead of the order; what trades
// after that fills the order. A print at a worse price (a lower bid) means
// the level cleared, so the order fills completely. A print at a better
// price did not reach it.
func walkMakerPrints(q MakerIntent, limit int64, ahead *big.Rat, prints []storage.KalshiTrade, already int64) (int64, []MakerPrint, error) {
	want := makerTakerSide(q.Order.Side)
	traded := new(big.Rat)
	total := int64(0)
	var used []MakerPrint
	for _, t := range prints {
		if total == q.Order.Contracts {
			break
		}
		if t.MarketTicker != q.Order.MarketTicker || !t.CreatedAt.After(q.Order.At) || !t.CreatedAt.Before(q.ExpiresAt) {
			return 0, nil, errors.New("print outside the order's market or window")
		}
		if t.TakerSide != want {
			continue
		}
		text := t.YesPrice
		if q.Order.Side == "no" {
			text = t.NoPrice
		}
		price, err := micros(text)
		if err != nil {
			return 0, nil, fmt.Errorf("print %s price: %w", t.TradeID, err)
		}
		count, err := numberRat(t.Count)
		if err != nil {
			return 0, nil, fmt.Errorf("print %s count: %w", t.TradeID, err)
		}
		next := total
		switch {
		case price > limit:
			continue
		case price < limit:
			next = q.Order.Contracts
		default:
			traded.Add(traded, count)
			past := new(big.Rat).Sub(traded, ahead)
			if past.Sign() > 0 {
				next = min(q.Order.Contracts, new(big.Int).Quo(past.Num(), past.Denom()).Int64())
			}
		}
		if next > max(total, already) {
			used = append(used, MakerPrint{TradeID: t.TradeID, CreatedAt: t.CreatedAt, PriceMicros: price, Count: t.Count, TakerSide: t.TakerSide, Through: price < limit, PageSHA256: t.PageSHA256})
		}
		total = max(total, next)
	}
	return total, used, nil
}

// queueAhead is the quantity displayed at the order's price on its own side
// of a recorded book: the bids the order waits behind.
func queueAhead(book storage.KalshiOrderBook, side string, limit int64) (*big.Rat, error) {
	var levels struct {
		Yes [][]string `json:"yes_dollars"`
		No  [][]string `json:"no_dollars"`
	}
	if simHash(book.Original) != book.SHA256 || json.Unmarshal(book.Book, &levels) != nil {
		return nil, errors.New("invalid placement book")
	}
	rows := levels.Yes
	if side == "no" {
		rows = levels.No
	}
	for _, r := range rows {
		if len(r) != 2 {
			return nil, errors.New("invalid book level")
		}
		p, err := micros(r[0])
		if err != nil {
			return nil, err
		}
		if p == limit {
			return numberRat(r[1])
		}
	}
	return new(big.Rat), nil
}

// MakerFillOutcome is what a maker fill pass did in one sleeve: the intents
// it filled, fully or in part, and those it cancelled because the evidence a
// fill needs is missing.
type MakerFillOutcome struct {
	Filled    []string
	Cancelled []CycleCancel
}

// FillMakersFromPrints is the cycle's maker fill pass (MakerFillModel). For
// each resting post-only buy in the sleeve it reads the prints made after the
// order was placed and before the earlier of its expiry and now, applies the
// queue rule from the start, and records whatever it fills beyond what
// earlier cycles filled, at now. Recomputing from the start each cycle means
// a print is never counted twice and a print stored late still counts while
// the order rests. A post-only sell never fills.
func FillMakersFromPrints(ctx context.Context, store CycleStore, book *PaperBook, sleeve string, now time.Time) (MakerFillOutcome, error) {
	out := MakerFillOutcome{Filled: []string{}, Cancelled: []CycleCancel{}}
	s, err := book.sleeve(sleeve)
	if err != nil {
		return out, err
	}

	var problems []error
	for _, id := range slices.Sorted(maps.Keys(s.book.makers)) {
		if err := ctx.Err(); err != nil {
			return out, errors.Join(append(problems, err)...)
		}
		q := s.book.makers[id]
		if !q.Active || !q.PostOnly || q.Order.Action != "buy" {
			continue
		}
		f, reason, err := makerFillFor(ctx, store, q, now)
		switch {
		case err != nil:
			problems = append(problems, fmt.Errorf("maker fill %s: %w", id, err))
			continue
		case reason != "":
			if err := book.CancelIntent(sleeve, id, reason, now); err != nil {
				problems = append(problems, fmt.Errorf("cancel %s: %w", id, err))
				continue
			}
			out.Cancelled = append(out.Cancelled, CycleCancel{id, reason})
			continue
		case f == nil:
			continue
		}
		if err := book.ApplyMakerFill(sleeve, *f); err != nil {
			problems = append(problems, fmt.Errorf("maker fill %s: %w", id, err))
			if errors.Is(err, ErrPaperBookStale) {
				break
			}
			continue
		}
		out.Filled = append(out.Filled, id)
	}
	return out, errors.Join(problems...)
}

// makerFillFor works out one intent's next maker fill at now. It returns no
// fill when nothing new traded through it, or a cancel reason when the
// placement book or fee evidence is missing.
func makerFillFor(ctx context.Context, store CycleStore, q MakerIntent, now time.Time) (*MakerFill, string, error) {
	limit, err := micros(q.Order.Limit)
	if err != nil {
		return nil, "", err
	}
	from := q.Order.At.Add(time.Microsecond)
	to := q.ExpiresAt
	if now.Before(to) {
		to = now
	}
	if !to.After(from) {
		return nil, "", nil
	}
	prints, err := store.KalshiTrades(ctx, q.Order.MarketTicker, from, to)
	if err != nil {
		return nil, "", err
	}
	sort.SliceStable(prints, func(i, j int) bool {
		if !prints[i].CreatedAt.Equal(prints[j].CreatedAt) {
			return prints[i].CreatedAt.Before(prints[j].CreatedAt)
		}
		return prints[i].TradeID < prints[j].TradeID
	})
	// Without a print that could reach the order there is nothing to read.
	if total, _, err := walkMakerPrints(q, limit, big.NewRat(0, 1), prints, q.FilledContracts); err != nil || total <= q.FilledContracts {
		return nil, "", err
	}
	books, err := store.KalshiBooksAsOf(ctx, q.Order.MarketTicker, q.Order.At)
	if err != nil {
		return nil, "", err
	}
	var placed *storage.KalshiOrderBook
	for i := range books {
		if books[i].SHA256 == q.BookSHA256 && books[i].MarketTicker == q.Order.MarketTicker {
			placed = &books[i]
		}
	}
	if placed == nil {
		return nil, "fill_evidence_unavailable", nil
	}
	ahead, err := queueAhead(*placed, q.Order.Side, limit)
	if err != nil {
		return nil, "", err
	}
	total, used, err := walkMakerPrints(q, limit, ahead, prints, q.FilledContracts)
	if err != nil || total <= q.FilledContracts {
		return nil, "", err
	}
	// Read both parts of the fee schedule at the final matching print.
	feeAt := used[len(used)-1].CreatedAt
	rows, err := store.KalshiMarketsAsOf(ctx, feeAt)
	if err != nil {
		return nil, "", err
	}
	var market storage.KalshiMarket
	for _, m := range rows {
		if m.Ticker == q.Order.MarketTicker && !m.ObservedAt.After(feeAt) {
			market = m
			break
		}
	}
	if q.PortfolioApproval != "" && (market.EventTicker != q.EventTicker || market.CloseTime != q.CloseTime ||
		simHash(market.Original) != market.SHA256 || simHash(market.SeriesOriginal) != market.SeriesSHA256 || checkMarketPage(market) != nil) {
		return nil, "funded_market_changed", nil
	}
	if market.Ticker == "" {
		return nil, "fill_evidence_unavailable", nil
	}
	e, ok, err := store.KalshiEventAsOf(ctx, market.EventTicker, feeAt)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "fill_evidence_unavailable", nil
	}
	feeType, multiplier, err := simulationFeeTerms(market, EventObservation{Ticker: e.EventTicker, Original: e.Original, SHA256: e.SHA256, ObservedAt: e.ObservedAt}, feeAt)
	if err != nil {
		return nil, "fill_evidence_unavailable", nil
	}
	contracts := total - q.FilledContracts
	fee, err := makerFee(limit, contracts, feeType, multiplier)
	if err != nil {
		return nil, "fill_evidence_unavailable", nil
	}
	return &MakerFill{Model: MakerFillModel, OrderID: q.Order.ID, MarketTicker: q.Order.MarketTicker, Side: q.Order.Side, Contracts: contracts, PriceMicros: limit, FeeMicros: fee, FeeType: feeType, FeeMultiplier: multiplier.RatString(), QueueAhead: ahead.FloatString(6), At: now, BookSHA256: placed.SHA256, SeriesSHA256: market.SeriesSHA256, EventSHA256: e.SHA256, Prints: used, Limitation: MakerFillLimitation}, "", nil
}

// applyMakerFill books one maker fill of a resting buy at its limit price:
// cash and fee, the position, netting against a held opposite position at $1
// a pair, and the intent's remaining reserve. Replay applies the recorded
// fill with the same checks and arithmetic.
func (b *NotionalBook) applyMakerFill(f MakerFill) (MakerFill, error) {
	q, ok := b.makers[f.OrderID]
	if !ok || !q.Active || !q.PostOnly || q.Order.Action != "buy" {
		return f, errors.New("no resting maker buy")
	}
	limit, err := micros(q.Order.Limit)
	remaining := q.Order.Contracts - q.FilledContracts
	if err != nil || f.Model != MakerFillModel || f.Limitation != MakerFillLimitation || f.MarketTicker != q.Order.MarketTicker || f.Side != q.Order.Side || f.PriceMicros != limit || f.Contracts < 1 || f.Contracts > remaining || len(f.Prints) == 0 || len(f.BookSHA256) != 64 || len(f.SeriesSHA256) != 64 || len(f.EventSHA256) != 64 {
		return f, errors.New("maker fill does not match its resting order")
	}
	if f.At.IsZero() || f.At.Before(b.last) || f.At.Before(b.eventAt) || !f.At.After(q.Order.At) {
		return f, errors.New("maker fill clock moved backward")
	}
	if _, done := b.settlements[q.Order.MarketTicker]; done {
		return f, errors.New("market is already settled")
	}
	for _, p := range f.Prints {
		if !p.CreatedAt.After(q.Order.At) || !p.CreatedAt.Before(q.ExpiresAt) || p.CreatedAt.After(f.At) || p.TakerSide != makerTakerSide(q.Order.Side) || p.PriceMicros > limit || p.Through != (p.PriceMicros < limit) || len(p.PageSHA256) != 64 || p.TradeID == "" {
			return f, errors.New("maker fill print cannot have traded with the order")
		}
	}
	multiplier, err := numberRat(f.FeeMultiplier)
	if err != nil {
		return f, errors.New("invalid maker fee multiplier")
	}
	fee, err := makerFee(limit, f.Contracts, f.FeeType, multiplier)
	if err != nil || fee != f.FeeMicros {
		return f, errors.New("maker fee differs from its fee terms")
	}
	side, opposite := q.Order.MarketTicker+"/"+q.Order.Side, q.Order.MarketTicker+"/"+makerTakerSide(q.Order.Side)
	held := b.positions[side] + f.Contracts
	netted := min(held, b.positions[opposite])
	delta := -f.Contracts*limit - fee + netted*dollarMicros
	reserve := int64(0)
	if after := remaining - f.Contracts; after > 0 {
		reserve = ceilRat(big.NewRat(q.ReservedMicros*after, remaining))
	}
	if q.PortfolioApproval != "" && f.Contracts*limit+fee > q.ReservedMicros-reserve {
		return f, errors.New("maker fill exceeds funded Kalshi reserve")
	}
	if b.cash+delta < b.pendingMakerMicros()-q.ReservedMicros+reserve || b.cash+delta > 1000000000000000 {
		return f, errors.New("insufficient notional cash or balance bound")
	}
	f.NettedContracts = netted
	b.cash += delta
	b.fees += fee
	b.positions[side] = held - netted
	b.positions[opposite] -= netted
	if b.positions[opposite] == 0 {
		delete(b.positions, opposite)
	}
	if b.positions[side] == 0 {
		delete(b.positions, side)
	}
	if netted > 0 {
		if b.netted == nil {
			b.netted = map[string]int64{}
		}
		b.netted[q.Order.MarketTicker] += netted * dollarMicros
	}
	q.FilledContracts += f.Contracts
	q.ReservedMicros = reserve
	q.Active = q.FilledContracts < q.Order.Contracts
	b.makers[q.Order.ID] = q
	b.fills = append(b.fills, SimFill{q.Order.ID, q.Order.MarketTicker, q.Order.Side, "buy", f.Contracts, limit, fee, f.At, f.BookSHA256, f.SeriesSHA256 + "/" + f.EventSHA256, true})
	b.makerFills = append(b.makerFills, f)
	b.eventAt = f.At
	b.last = f.At
	return f, nil
}

type paperMakerFill struct {
	MakerFill *MakerFill `json:"maker_fill"`
}

// ApplyMakerFill books a maker fill in one sleeve and records it as a fill
// command whose evidence names its book, fee sources and print pages.
// Maker fills apply while the book is paused: the order was already resting.
func (p *PaperBook) ApplyMakerFill(sleeve string, f MakerFill) error {
	s, err := p.sleeve(sleeve)
	if err != nil {
		return err
	}
	applied, err := s.book.applyMakerFill(f)
	if err != nil {
		return err
	}
	c, err := command(storage.KalshiBookFill, sleeve, applied.At, applied.evidence(), paperMakerFill{&applied})
	if err != nil {
		p.stale = true
		return err
	}
	p.pending = append(p.pending, c)
	return nil
}

// replayMakerFill applies a recorded maker fill. The netted count must be
// what the arithmetic gives again.
func (b *NotionalBook) replayMakerFill(f MakerFill, evidence []string) error {
	if !slices.Equal(evidence, f.evidence()) {
		return errors.New("maker fill evidence differs from its prints")
	}
	applied, err := b.applyMakerFill(f)
	if err != nil {
		return err
	}
	if applied.NettedContracts != f.NettedContracts {
		return errors.New("maker fill netting differs from the book")
	}
	return nil
}
