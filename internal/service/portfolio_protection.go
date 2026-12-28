package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

var (
	errPortfolioProtection = errors.New("portfolio protection unavailable")
	errDoubtfulBid         = errors.New("held quote is too wide to judge the stop")
)

// maxStopSpreadBPS is the widest spread at which a low bid may start an exit.
// IEX is one venue: its best bid can sit percent below the whole market for
// minutes while its ask stays put.
const maxStopSpreadBPS = 100

// Attempts and delay for rereading a quote that is moving under a decision.
const (
	quoteAttempts = 4
	quoteDelay    = 250 * time.Millisecond
)

// heldBid keeps the ask beside the executable bid so a lone low bid can be
// told apart from a market that really fell.
type heldBid struct {
	pr.Quote
	AskMicros int64
	// MarkMicros values the holding. A doubtful bid is never valued below
	// the stop, whose loss the entry already budgeted; zero means the bid.
	MarkMicros int64
	// Carried marks the last usable quote standing in for a fetch that
	// returned none. It values the book only and never prices a sale.
	Carried bool
	// Judge is the last narrow quote within the plan's age limit, kept
	// beside a quote too wide to judge the stop. It judges the stop only;
	// a sale is still priced from a fresh quote.
	Judge pr.Quote
}

// heldQuotes keeps each book's last usable held quote, so one failed or
// empty fetch does not leave a holding unpriced and fail the whole pass.
var heldQuotes = struct {
	sync.Mutex
	last, narrow map[string]heldBid
}{last: map[string]heldBid{}, narrow: map[string]heldBid{}}

// mark is the price a book valuation may use for the holding.
func (q heldBid) mark() string {
	m := q.MarkMicros
	if m <= 0 {
		m = q.BidMicros
	}
	return big.NewRat(m, 1_000_000).FloatString(6)
}

// doubtful reports a wide quote that would weaken or stop the position while
// its ask is still above the stop.
func (q heldBid) doubtful(p pr.Binding) bool {
	return q.AskMicros > p.Plan.StopMicros && q.BidMicros <= weakenedMicros(p) &&
		(q.AskMicros-q.BidMicros)*10_000 > q.AskMicros*maxStopSpreadBPS
}

// exitDue reports an exit that no longer depends on judging the price.
func exitDue(p pr.Binding, pos pr.Position, at time.Time) bool {
	return pos.Triggered != "" || !p.Plan.ExitBy.IsZero() && !at.Before(p.Plan.ExitBy) ||
		p.Plan.MaxHolding > 0 && !pos.FirstFillAt.IsZero() && !at.Before(pos.FirstFillAt.Add(p.Plan.MaxHolding))
}

func weakenedMicros(p pr.Binding) int64 {
	return p.Plan.StopMicros + (p.Decision.Quote.AskMicros-p.Plan.StopMicros)/2
}

// protectPortfolio reconciles and delivers protections for the exact books
// bound to a portfolio. It deliberately has no entry, allocation, or
// policy-authorization path.
func protectPortfolio(ctx context.Context, store PortfolioRuntimeStore, b PortfolioBinding, trader *alpaca.PaperTrader, now func() time.Time) error {
	return protectPortfolioWithTheses(ctx, store, b, trader, now, false)
}

// protectPortfolioTheses adds a read-only reassessment of retained native
// evidence to the normal protective loop. It has no entry or allocation path.
// An unavailable or inconclusive thesis source is deliberately ignored. The
// normal quote, stop, target, and deadline protections keep running.
func protectPortfolioTheses(ctx context.Context, store PortfolioRuntimeStore, b PortfolioBinding, trader *alpaca.PaperTrader, now func() time.Time) error {
	return protectPortfolioWithTheses(ctx, store, b, trader, now, true)
}

func protectPortfolioWithTheses(ctx context.Context, store PortfolioRuntimeStore, b PortfolioBinding, trader *alpaca.PaperTrader, now func() time.Time, reassess bool) error {
	if store == nil || now == nil {
		return errPortfolioProtection
	}
	bindings, err := store.PositionBindings(ctx)
	if err != nil {
		return err
	}

	bids := screenBids(ctx, store, b, bindings, trader, now)
	// Every screen shares one book, so one venue sync per pass serves all.
	pass := &bookPass{}
	var failures []error
	for _, position := range bindings {
		switch {
		case position.Plan.Market.Venue == "stock" && position.Book == b.StockBookID:
			if trader == nil {
				failures = append(failures, fmt.Errorf("protect %s: %w", position.ID(), errPortfolioProtection))
				continue
			}
			if err := protectBoundStock(ctx, store, b, trader, now, position, reassess, bids, pass); err != nil {
				failures = append(failures, fmt.Errorf("protect %s: %w", position.ID(), err))
			}
		case position.Plan.Market.Venue == "kalshi" && position.Book == b.KalshiBookID && position.Sleeve == b.KalshiSleeveID:
			if err := protectBoundKalshi(ctx, store, now, position, reassess); err != nil {
				failures = append(failures, fmt.Errorf("protect %s: %w", position.ID(), err))
			}
		}
	}
	return errors.Join(failures...)
}

func protectBoundStock(ctx context.Context, store PortfolioRuntimeStore, b PortfolioBinding, trader *alpaca.PaperTrader, now func() time.Time, position pr.Binding, reassess bool, bids map[string]heldBid, pass *bookPass) error {
	supervisor := StockSupervisor{Store: store, Binding: b, Trader: trader, Now: now, pass: pass}
	at := now().UTC()
	history, err := store.ReviewPosition(ctx, position, 0, nil)
	if err != nil {
		return err
	}
	if history.Binding != position || len(history.Records) == 0 {
		return pr.ErrHistory
	}
	screen := strings.HasPrefix(position.ID(), "screen-")
	pos := history.Records[len(history.Records)-1].Position
	if screen && pos.Open() == 0 && pos.Entered == position.StockNanos {
		return nil
	}
	if pos.Open() == 0 && pos.Entered == 0 {
		if none, err := supervisor.unclaimed(ctx, position); err != nil || none {
			return err
		}
	}
	held, hasBid := bids[position.Plan.Market.Instrument]
	bid := held.Quote
	doubtful := screen && hasBid && !held.Carried && held.doubtful(position) && !exitDue(position, pos, at)
	if screen && held.Carried {
		// A carried quote is not current, so it cannot price an exit.
		bid, hasBid = pr.Quote{}, false
	}
	if doubtful && held.Judge.ID != "" {
		// A recent narrow quote still judges the stop. A sale it calls for
		// is priced from a fresh quote, never from this one.
		bid, doubtful = held.Judge, false
	}
	if doubtful {
		// Reconcile as if no bid had arrived. The holding stays reported as
		// unprotected, which also pauses new entries, until a usable quote.
		bid, hasBid = pr.Quote{}, false
	}
	if !screen {
		bid, hasBid = latestStockProtectionBid(ctx, store, b, position, at)
	}
	marks := protectionMarks(position, bid, hasBid)
	if !hasBid {
		// A retained mark is enough to reconcile the native journal and cancel
		// a stale entry; it is never passed as executable sale pricing.
		stale, found := retainedProtectionBid(history)
		marks = protectionMarks(position, stale, found)
	}
	if len(bids) > 0 {
		if marks == nil {
			marks = map[string]string{}
		}
		for _, q := range bids {
			marks[q.Market.Instrument] = q.mark()
		}
	}
	// Every screen shares one book sync, which needs a price for every
	// holding. A holding without a current quote keeps its last retained mark.
	if state, err := store.CappedBook(ctx, b.StockBookID); err == nil {
		marks = bookMarks(state, marks)
	}
	_, syncErr := supervisor.Sync(ctx, position, marks)
	history, err = store.ReviewPosition(ctx, position, 0, nil)
	if err != nil {
		return errors.Join(syncErr, err)
	}
	if history.Binding != position || len(history.Records) == 0 {
		return errors.Join(syncErr, pr.ErrHistory)
	}

	// This is intentionally separate from Sync: Sync catches native fills,
	// while this review supplies the latest retained bid to turn a due stop,
	// target, invalidation, or deadline into a covered request.
	tick := protectionTick(history, bid, now().UTC())
	if reassess && screen && tick.Bid.ID != "" {
		signal := screenThesis(position, tick.Bid)
		if freshThesisSignal(history, signal, tick.At) {
			tick.Signal = signal
		}
	} else if reassess && !screen {
		if signal, ok := latestStockThesisSignal(ctx, store, b, position, tick.At); ok && freshThesisSignal(history, signal, tick.At) {
			tick.Signal = signal
		}
	}
	if _, err = ReviewPaperPosition(ctx, store, position, len(history.Records), tick, marks); err != nil && !errors.Is(err, pr.ErrIdle) {
		return errors.Join(syncErr, err)
	}
	if !hasBid {
		_, err = supervisor.Protect(ctx, position, marks, nil)
		if history.Records[len(history.Records)-1].Position.Open() > 0 {
			if doubtful {
				return errors.Join(syncErr, err, errPortfolioProtection, errDoubtfulBid)
			}
			return errors.Join(syncErr, err, errPortfolioProtection)
		}
		return errors.Join(syncErr, err)
	}
	_, err = supervisor.Protect(ctx, position, marks, func(ctx context.Context) (pr.Quote, error) {
		if screen {
			// Wait briefly for a bid that still covers the requested limit.
			for attempt := 1; ; attempt++ {
				fresh, ok := screenBids(ctx, store, b, []pr.Binding{position}, trader, now)[position.Plan.Market.Instrument]
				ok = ok && !fresh.Carried
				if ok && fresh.ID == bid.ID {
					return bid, nil
				}
				if ok && (fresh.BidMicros >= bid.BidMicros || attempt == quoteAttempts) {
					return fresh.Quote, nil
				}
				if attempt == quoteAttempts || !pause(ctx, quoteDelay) {
					return pr.Quote{}, errStockProtection
				}
			}
		}
		fresh, ok := latestStockProtectionBid(ctx, store, b, position, now().UTC())
		if !ok {
			return pr.Quote{}, errStockProtection
		}
		return fresh, nil
	})
	return errors.Join(syncErr, err)
}

func protectBoundKalshi(ctx context.Context, store PortfolioRuntimeStore, now func() time.Time, position pr.Binding, reassess bool) error {
	history, err := store.ReviewPosition(ctx, position, 0, nil)
	if err != nil {
		return err
	}
	if history.Binding != position || len(history.Records) == 0 {
		return pr.ErrHistory
	}
	at := now().UTC()
	// Reconcile fills before comparing the observation time against them.
	changed, err := ReviewPaperPosition(ctx, store, position, len(history.Records), pr.Tick{At: at}, nil)
	if err == nil {
		history = changed
	} else if !errors.Is(err, pr.ErrIdle) {
		return err
	}
	bid := latestKalshiProtectionBid(ctx, store, position, at)
	tick := protectionTick(history, bid, at)
	if reassess {
		if signal, ok := latestKalshiThesisSignal(ctx, store, position, at); ok && freshThesisSignal(history, signal, at) {
			tick.Signal = signal
		}
	}
	if tick.Bid.ID != "" || tick.Signal.ID != "" {
		if _, err = ReviewPaperPosition(ctx, store, position, len(history.Records), tick, nil); err != nil {
			return err
		}
	}
	updated, err := DeliverKalshiReductions(ctx, store, position, at)
	if err == nil && updated.Records[len(updated.Records)-1].Position.Open() > 0 && (bid.ID == "" || at.Sub(bid.ObservedAt) > position.Plan.MaxQuoteAge) {
		return errPortfolioProtection
	}
	return err
}

// freshThesisSignal prevents an unchanged retained assessment from becoming
// a duplicate review input. A conclusion recorded before the latest fill
// cannot govern exposure that was not yet held.
func freshThesisSignal(history pr.History, signal pr.Signal, at time.Time) bool {
	if len(history.Records) == 0 || signal.ID == "" || signal.ObservedAt.IsZero() || signal.AvailableAt.Before(signal.ObservedAt) ||
		signal.AvailableAt.After(at) || signal.PlanVersion != history.Binding.Plan.Version || signal.ThesisID != history.Binding.Plan.ThesisID ||
		history.Binding.Plan.MaxSignalAge <= 0 || signal.ObservedAt.Before(at.Add(-history.Binding.Plan.MaxSignalAge)) {
		return false
	}
	position := history.Records[len(history.Records)-1].Position
	if position.Entered == 0 {
		if history.Binding.StockNanos <= 0 || signal.State != "invalidated" || !signal.ObservedAt.After(history.Binding.Decision.At) {
			return false
		}
	} else if position.Open() == 0 || !signal.ObservedAt.After(position.LastFillAt) {
		return false
	}
	for _, record := range history.Records {
		previous := record.Tick.Signal
		if previous.ID == signal.ID || previous.ObservedAt.After(signal.ObservedAt) ||
			previous.ObservedAt.Equal(signal.ObservedAt) || previous.AvailableAt.After(signal.AvailableAt) {
			return false
		}
	}
	return true
}

func latestKalshiThesisSignal(ctx context.Context, store PortfolioRuntimeStore, position pr.Binding, at time.Time) (pr.Signal, bool) {
	if position.Decision.Proposal.Opportunity.StrategyID != kalshi.LongshotRecipeName {
		return pr.Signal{}, false
	}
	source, ok := any(store).(kalshi.PortfolioSource)
	if !ok {
		return pr.Signal{}, false
	}
	book, err := kalshi.OpenPaperBook(ctx, store, position.Book)
	if err != nil {
		return pr.Signal{}, false
	}
	recipe := retainedLongshot(position.Decision.Proposal.Opportunity.StrategyVersion)
	if recipe == nil {
		return pr.Signal{}, false
	}
	thesis, ok, err := recipe.PortfolioThesis(ctx, source, book, position.Sleeve, position.Plan.Market.Instrument, position.Plan.Market.Side, at)
	if err != nil || !ok || thesis.RecipeID != position.Decision.Proposal.Opportunity.StrategyVersion {
		return pr.Signal{}, false
	}
	return pr.Signal{Evidence: pr.Evidence{ID: thesis.ID, ObservedAt: thesis.ObservedAt, AvailableAt: thesis.AvailableAt}, PlanVersion: position.Plan.Version, ThesisID: position.Plan.ThesisID, State: thesis.State}, true
}

// Empty ticks still advance timers. The quote consumed by an entry or fill
// cannot serve again as a later observation of the position.
func protectionTick(h pr.History, q pr.Quote, at time.Time) pr.Tick {
	tick := pr.Tick{At: at}
	b := h.Binding
	pos := h.Records[len(h.Records)-1].Position
	if q.ID == "" || q.ID == b.Decision.Quote.ID || q.AvailableAt.After(at) || at.Sub(q.ObservedAt) > b.Plan.MaxQuoteAge ||
		!q.ObservedAt.After(pos.LastFillAt) {
		return tick
	}
	if pos.Open() == 0 && (pos.Entered != 0 || b.StockNanos == 0 || q.BidMicros > b.Plan.StopMicros || !q.ObservedAt.After(b.Decision.At)) {
		return tick
	}
	for _, rec := range h.Records {
		old := rec.Tick.Bid
		if old.ID == q.ID || !q.ObservedAt.After(old.ObservedAt) || q.AvailableAt.Before(old.AvailableAt) {
			return tick
		}
	}
	tick.Bid = q
	return tick
}

func latestKalshiProtectionBid(ctx context.Context, store PortfolioRuntimeStore, position pr.Binding, at time.Time) pr.Quote {
	books, err := store.KalshiBooksAsOf(ctx, position.Plan.Market.Instrument, at)
	if err != nil {
		return pr.Quote{}
	}
	var latest storage.KalshiOrderBook
	for _, book := range books {
		if book.MarketTicker != position.Plan.Market.Instrument || book.ObservedAt.After(at) {
			return pr.Quote{}
		}
		if book.ObservedAt.After(latest.ObservedAt) {
			latest = book
		}
	}
	price, ok, err := kalshi.BestBookBid(latest, position.Plan.Market.Side)
	if err != nil || !ok {
		return pr.Quote{}
	}
	return pr.Quote{Evidence: pr.Evidence{ID: latest.SHA256, ObservedAt: latest.ObservedAt, AvailableAt: latest.ObservedAt}, Market: position.Plan.Market, BidMicros: price}
}

func latestStockProtectionBid(ctx context.Context, store PortfolioRuntimeStore, b PortfolioBinding, position pr.Binding, at time.Time) (pr.Quote, bool) {
	rows, _, err := readReviewEntries(ctx, store, b, "signal/"+position.Decision.Proposal.Opportunity.ID)
	if err != nil || len(rows) != 1 || rows[0].Signal == nil || rows[0].Signal.Stock == nil {
		return pr.Quote{}, false
	}
	feed, err := store.FeedEvidence(ctx)
	if err != nil {
		return pr.Quote{}, false
	}
	input := PortfolioInput{Signal: *rows[0].Signal}
	input.stockQuote(ctx, feed, at)
	if input.Problem != "" || input.Quote.ID == "" || input.Quote.Market.Venue != "alpaca_paper" || input.Quote.Market.Instrument != position.Plan.Market.Instrument || input.Quote.BidMicros <= 0 {
		return pr.Quote{}, false
	}
	return pr.Quote{Evidence: pr.Evidence{ID: input.Quote.ID, ObservedAt: input.Quote.ObservedAt, AvailableAt: input.Quote.AvailableAt}, Market: position.Plan.Market, BidMicros: input.Quote.BidMicros}, true
}

// latestStockThesisSignal considers only a newer, replayable paper decision
// for the exact receiver, strategy version, and symbol that opened the
// position. Silence, an unrelated decision, and an ordinary abstention carry
// no position instruction. A new entry candidate affirms the thesis. The one
// explicit price-at-stop conclusion becomes an invalidation because it records
// the same frozen safety condition, not an inference from a missing entry.
func latestStockThesisSignal(ctx context.Context, store PortfolioRuntimeStore, b PortfolioBinding, position pr.Binding, at time.Time) (pr.Signal, bool) {
	decisions, ok := any(store).(interface {
		PaperDecisions(context.Context, storage.PaperDecisionEvaluator) (storage.PaperDecisionCatalog, error)
	})
	if !ok {
		return pr.Signal{}, false
	}
	rows, _, err := readReviewEntries(ctx, store, b, "signal/"+position.Decision.Proposal.Opportunity.ID)
	if err != nil || len(rows) != 1 || rows[0].Signal == nil || rows[0].Signal.Stock == nil {
		return pr.Signal{}, false
	}
	original, err := store.PaperDecisionSources(ctx, rows[0].Signal.Stock.ID, evaluateOwnedPaperDecision)
	if err != nil {
		return pr.Signal{}, false
	}
	all, err := decisions.PaperDecisions(ctx, evaluateOwnedPaperDecision)
	if err != nil {
		return pr.Signal{}, false
	}
	var latest storage.PaperDecisionRecord
	for _, candidate := range all.Records {
		if !candidate.FinalizedAt.After(original.Decision.FinalizedAt) || candidate.FinalizedAt.After(at) ||
			candidate.Command.ReceiverID != original.Decision.Command.ReceiverID ||
			candidate.Command.RegistrationID != original.Decision.Command.RegistrationID ||
			candidate.Command.StrategyID != original.Decision.Command.StrategyID ||
			candidate.Command.StrategySHA256 != original.Decision.Command.StrategySHA256 {
			continue
		}
		if latest.FinalizedAt.Before(candidate.FinalizedAt) {
			latest = candidate
		}
	}
	if latest.FinalizedAt.IsZero() {
		return pr.Signal{}, false
	}
	source, err := store.PaperDecisionSources(ctx, latest.Command.ID, evaluateOwnedPaperDecision)
	if err != nil || source.Decision.SHA256 != latest.SHA256 || source.Basis.Strategy.Command.Definition.Symbol != position.Plan.Market.Instrument {
		return pr.Signal{}, false
	}
	signal := pr.Signal{Evidence: pr.Evidence{ID: latest.SHA256, ObservedAt: latest.FinalizedAt, AvailableAt: latest.FinalizedAt}, PlanVersion: position.Plan.Version, ThesisID: position.Plan.ThesisID}
	switch {
	case latest.Evaluation.Action == "entry_candidate" && latest.Evaluation.Signal:
		signal.State = "intact"
	case latest.Evaluation.Action == "abstain" && latest.Evaluation.ReasonCode == "price_at_or_below_stop" && latest.Evaluation.PriceCents*10_000 <= position.Plan.StopMicros:
		signal.State = "invalidated"
	default:
		return pr.Signal{}, false
	}
	return signal, true
}

func retainedProtectionBid(h pr.History) (pr.Quote, bool) {
	for index := len(h.Records) - 1; index >= 0; index-- {
		bid := h.Records[index].Tick.Bid
		if bid.ID != "" && bid.Market == h.Binding.Plan.Market && bid.BidMicros > 0 {
			return bid, true
		}
	}
	return pr.Quote{}, false
}

// bookMarks adds the book's last retained mark for each symbol the given
// marks lack. It values the book only; the marks that arrived are kept, and
// no retained mark is ever used to price a sale.
func bookMarks(state account.CappedState, marks map[string]string) map[string]string {
	out := maps.Clone(marks)
	if out == nil {
		out = map[string]string{}
	}
	for symbol, price := range account.RetainedMarks(state) {
		if out[symbol] == "" {
			out[symbol] = price
		}
	}
	return out
}

func protectionMarks(position pr.Binding, bid pr.Quote, available bool) map[string]string {
	if !available {
		return nil
	}
	return map[string]string{position.Plan.Market.Instrument: new(big.Rat).SetFrac(big.NewInt(bid.BidMicros), big.NewInt(1_000_000)).FloatString(6)}
}

// Fetch held-side quotes independently from research, ranking and entry
// authority. A down scanner cannot suppress cancellation or protective exits.
func screenBids(ctx context.Context, store PortfolioRuntimeStore, b PortfolioBinding, positions []pr.Binding, broker screenBroker, now func() time.Time) map[string]heldBid {
	wanted := map[string]pr.Binding{}
	for _, p := range positions {
		if p.Book != b.StockBookID || !strings.HasPrefix(p.ID(), "screen-") || p.Plan.Market.Venue != "stock" {
			continue
		}
		h, err := store.ReviewPosition(ctx, p, 0, nil)
		if err != nil || len(h.Records) == 0 {
			continue
		}
		pos := h.Records[len(h.Records)-1].Position
		if pos.Open() > 0 || pos.Entered < p.StockNanos {
			wanted[p.Plan.Market.Instrument] = p
		}
	}
	bids := map[string]heldBid{}
	if trader, ok := broker.(*alpaca.PaperTrader); broker == nil || ok && trader == nil {
		return bids
	}
	local := exchangecalendar.NewYork(now())
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	if len(wanted) == 0 || exchangecalendar.PhaseAt(now()) != exchangecalendar.Regular || nyseEarlyClose(day) && local.Hour() >= 13 {
		return bids
	}
	for batch := range slices.Chunk(slices.Sorted(maps.Keys(wanted)), alpaca.MaxPortfolioQuoteSymbols) {
		quotes, err := broker.PortfolioQuotes(ctx, batch)
		if err != nil {
			continue
		}
		for _, q := range quotes {
			p, ok := wanted[q.Symbol]
			at := now().UTC()
			if !ok || q.ReceivedAt.After(at) || q.ObservedAt.After(q.ReceivedAt) || at.Sub(q.ObservedAt) > p.Plan.MaxQuoteAge || q.BidCents <= 0 {
				continue
			}
			id := workerplan.Hash([]any{q.Symbol, q.ObservedAt, q.BidCents, q.BidSize})
			held := heldBid{pr.Quote{Market: p.Plan.Market, BidMicros: q.BidCents * 10000, Evidence: pr.Evidence{ID: id, ObservedAt: q.ObservedAt, AvailableAt: q.ReceivedAt}}, q.AskCents * 10000, 0, false, pr.Quote{}}
			if held.doubtful(p) {
				held.MarkMicros = max(held.BidMicros, p.Plan.StopMicros)
			}
			bids[q.Symbol] = held
		}
	}
	at := now().UTC()
	heldQuotes.Lock()
	defer heldQuotes.Unlock()
	for symbol, p := range wanted {
		key := b.StockBookID + "\x00" + symbol
		if q, ok := bids[symbol]; ok {
			heldQuotes.last[key] = q
			if !q.doubtful(p) {
				heldQuotes.narrow[key] = q
			} else if n, ok := heldQuotes.narrow[key]; ok && n.Market == p.Plan.Market && !n.ObservedAt.After(at) && at.Sub(n.ObservedAt) <= p.Plan.MaxQuoteAge {
				q.Judge = n.Quote
				bids[symbol] = q
			}
			continue
		}
		// Only a quote still within the plan's own age limit stands in.
		if q, ok := heldQuotes.last[key]; ok && q.Market == p.Plan.Market && !q.ObservedAt.After(at) && at.Sub(q.ObservedAt) <= p.Plan.MaxQuoteAge {
			q.Carried = true
			bids[symbol] = q
		}
	}
	return bids
}

// observeHoldings records current bids for the held screen stocks. A review
// values the book from retained prices no older than the budget's MaxAge, and
// otherwise only orders record them, so a quiet holding would block every new
// entry. The book folds consecutive observations into one checkpoint.
func observeHoldings(ctx context.Context, store PortfolioRuntimeStore, b PortfolioBinding, broker screenBroker, now func() time.Time) error {
	state, err := store.CappedBook(ctx, b.StockBookID)
	if err != nil {
		return err
	}
	_, err = account.PortfolioMarksWithin(state, now().UTC(), b.Budget.MaxAge/3)
	if !errors.Is(err, account.ErrPortfolioMarkUnavailable) {
		return err
	}
	positions, err := store.PositionBindings(ctx)
	if err != nil {
		return err
	}
	marks := map[string]string{}
	bids := screenBids(ctx, store, b, positions, broker, now)
	for _, p := range positions {
		q, ok := bids[p.Plan.Market.Instrument]
		if !ok || p.Book != b.StockBookID {
			continue
		}
		// A rejected or closed entry keeps its binding. Its quote says nothing
		// about the holdings, so it must not stop their prices being recorded.
		h, err := store.ReviewPosition(ctx, p, 0, nil)
		if err != nil {
			return err
		}
		if len(h.Records) == 0 || h.Records[len(h.Records)-1].Position.Open() == 0 {
			continue
		}
		// A doubtful quote still prices the holding, at the bid but never below
		// the stop. Skipping it left every holding unpriced and stopped reviews.
		marks[p.Plan.Market.Instrument] = q.mark()
	}
	if len(marks) == 0 {
		return nil
	}
	at := now().UTC()
	c := account.BookCommand{ID: fmt.Sprintf("holdings-%d", at.UnixNano()), Kind: "risk_observe", At: at, Marks: marks}
	next, err := account.ApplyCappedCommand(state, c)
	if err != nil {
		return err
	}
	// Record nothing until every holding has a usable price.
	if _, err = account.PortfolioMarksWithin(next, at, b.Budget.MaxAge/3); err != nil {
		return nil
	}
	_, err = store.ApplyCappedBook(ctx, b.StockBookID, state.Version, c)
	return err
}

// pause waits unless the caller is stopping.
func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func screenThesis(p pr.Binding, q pr.Quote) pr.Signal {
	state := "intact"
	if q.BidMicros <= p.Plan.StopMicros {
		state = "invalidated"
	} else if q.BidMicros <= weakenedMicros(p) {
		state = "weakened"
	}
	return pr.Signal{Evidence: pr.Evidence{ID: "thesis-" + q.ID, ObservedAt: q.ObservedAt, AvailableAt: q.AvailableAt}, PlanVersion: p.Plan.Version, ThesisID: p.Plan.ThesisID, State: state}
}

// Protective reviews use the original recipe even after the schedule changes.
func retainedLongshot(id string) *kalshi.LongshotRecipe {
	for n := int64(1); n <= kalshi.DefaultLongshotParameters().MaxContracts; n++ {
		recipe, err := kalshi.SizedPortfolioLongshot(n)
		if err == nil && recipe.Identity() == id {
			return recipe
		}
	}
	return nil
}
