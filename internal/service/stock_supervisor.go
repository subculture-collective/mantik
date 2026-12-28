package service

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/cappedbook"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// StockEntryStore keeps the native order, shared claim and position journals.
type StockEntryStore interface {
	PortfolioReader
	storage.CappedBookStore
	storage.ReservationStore
	storage.PositionReviews
}

// StockSupervisor has no runtime registration. The owner must independently
// authenticate the exact approval and check current permission on each call.
type StockSupervisor struct {
	// Only dispatchPortfolio can attach limits from a verified standing screen.
	managed   *account.ManagedOrderTerms
	Enabled   bool
	Store     StockEntryStore
	Binding   PortfolioBinding
	Trader    *alpaca.PaperTrader
	Now       func() time.Time
	Current   func(context.Context) (StockReview, error)
	Authorize func(context.Context, string) error
	// pass lets one protection pass sync the shared book with the venue once.
	pass *bookPass
}

// bookPass records the one venue sync of a protection pass. Each screen's
// sync covers the whole shared book, so repeating it per screen only bursts
// requests past the venue's limit.
type bookPass struct {
	done bool
	err  error
}

func (s StockSupervisor) bound() bool {
	return s.Store != nil && s.Now != nil && s.Trader.PaperJournalID() != "" && s.Trader.PaperAccountID() == s.Binding.BrokerAccountID
}

func (s StockSupervisor) owned(ctx context.Context, b pr.Binding) error {
	if b.Book != s.Binding.StockBookID || b.Plan.Market.Venue != "stock" || !strings.HasPrefix(b.Allocation, s.Trader.PaperJournalID()+"-") {
		return errStockEntry
	}
	trials, err := s.Store.ForwardTrials(ctx)
	if err != nil {
		return err
	}
	for _, t := range trials {
		if t.BookID == b.Book || t.StrategyID == b.Decision.Proposal.Opportunity.StrategyID || t.SleeveID == b.Sleeve {
			return errStockEntry
		}
		book, err := s.Store.CappedBook(ctx, t.BookID)
		if err != nil || book.Config.BrokerAccountID == s.Binding.BrokerAccountID {
			return errStockEntry
		}
	}
	return nil
}

// SyncState reads every working order. Never let a fresh journal turn
// another supervisor's missing intent into proof of non-submission.
func (s StockSupervisor) sameBook(state account.CappedState) bool {
	if state.Config.Type != account.Cash || state.Config.BrokerAccountID != s.Binding.BrokerAccountID || state.Config.SharedParent != s.Binding.SharedParent {
		return false
	}
	for _, c := range state.Events {
		if c.Kind == "reserve" && (strings.HasPrefix(c.Order.ID, "entry-") || strings.HasPrefix(c.Order.ID, "exit-")) && !strings.HasPrefix(c.Order.AllocationID, s.Trader.PaperJournalID()+"-") {
			return false
		}
	}
	return true
}

// Prepare calculates the exact reference to approve, without writes or broker calls.
func (s StockSupervisor) Prepare(ctx context.Context) (StockEntry, error) {
	e, _, err := s.prepare(ctx)
	return e, err
}

func (s StockSupervisor) prepare(ctx context.Context) (StockEntry, PortfolioReadback, error) {
	var read PortfolioReadback
	if !s.bound() || s.Current == nil {
		return StockEntry{}, read, errStockEntry
	}
	r, err := s.Current(ctx)
	if err != nil {
		return StockEntry{}, read, err
	}
	read, err = ReadReservedPortfolio(ctx, s.Store, s.Binding, r.At)
	if err != nil {
		return StockEntry{}, read, err
	}
	e, err := r.entry(read, s.Trader.PaperJournalID(), s.Now().UTC())
	if err != nil {
		return StockEntry{}, read, err
	}
	if err = s.owned(ctx, e.Position); err != nil {
		return StockEntry{}, read, err
	}
	return e, read, nil
}

// Route stages one new entry. A duplicate is never a submission permit.
// After a crash or an ambiguous result use Sync with the retained binding.
func (s StockSupervisor) Route(ctx context.Context) (alpaca.PaperOrder, error) {
	var none alpaca.PaperOrder
	if !s.Enabled || s.Authorize == nil {
		return none, errStockEntry
	}
	e, read, err := s.prepare(ctx)
	if err != nil {
		return none, err
	}
	if err = s.Authorize(ctx, e.SHA256); err != nil {
		return none, err
	}
	b := e.Position
	at := s.Now().UTC()
	if err = e.current(at, s.Binding.Budget.MaxAge); err != nil {
		return none, err
	}
	o, err := e.order(at)
	if err != nil {
		return none, err
	}
	state, err := s.Store.CappedBook(ctx, b.Book)
	if err != nil {
		return none, err
	}
	if state.Version != read.Stocks.Version || !s.sameBook(state) {
		return none, errStockEntry
	}
	if err = s.checkSharedEntry(ctx, state, o, e.Funding.CostMicros, false); err != nil {
		return none, err
	}
	marks, err := account.PortfolioMarksWithin(state, at, s.Binding.Budget.MaxAge)
	if err != nil {
		return none, err
	}
	marks[o.Symbol] = o.Limit
	if err = s.checkOrder(state, o, marks); err != nil {
		return none, err
	}
	// Bind once before touching the broker. A competing entry must not run
	// reconciliation against the winner's in-flight submission.
	if _, err = ReviewPaperPosition(ctx, s.Store, b, 0, pr.Tick{At: read.At}, nil); err != nil {
		return none, err
	}
	client := cappedbook.Client{Store: s.Store, BookID: b.Book, Broker: s.Trader}
	// Reconcile before claiming. Any newly discovered effect requires new sizing.
	state, err = client.SyncState(ctx, at, marks)
	if err != nil {
		return none, err
	}
	if state.Version != read.Stocks.Version {
		return none, errStockEntry
	}
	claim := portfolio.ReservationCommand{ID: "reserve-" + o.ID, OpportunityID: b.ID(), Kind: "reserve", ExpectedVersion: read.ReservationVersion,
		Terms: portfolio.Terms{Venue: portfolio.Stocks, OrderID: o.ID, AmountMicros: e.Funding.CostMicros,
			ApprovalSHA256: e.SHA256, SnapshotSHA256: read.SHA256, SnapshotAt: read.At, ExpiresAt: b.Decision.Proposal.ExpiresAt}}
	if _, err = ApplyPortfolioReservation(ctx, s.Store, s.Binding, claim, s.Now); err != nil {
		return none, err
	}
	// A unique attempt ID makes a competing dispatch fail the version fence
	// instead of receiving an idempotent copy of the winner's receipt.
	dispatch := portfolio.ReservationCommand{ID: "dispatch-" + rand.Text(), OpportunityID: b.ID(), Kind: "dispatch", ExpectedVersion: read.ReservationVersion + 1}
	rec, err := ApplyPortfolioReservation(ctx, s.Store, s.Binding, dispatch, s.Now)
	if err != nil {
		return none, err
	}
	o.At = rec.At
	client.Broker = checkedStockBroker{s.Trader, func() error { return s.preflight(ctx, e, read, o, marks) }}
	if s.managed != nil {
		return client.SubmitManaged(ctx, o, marks, *s.managed)
	}
	return client.SubmitReserved(ctx, o, marks)
}

func (s StockSupervisor) checkOrder(state account.CappedState, o account.BookOrder, marks map[string]string) error {
	if s.managed != nil {
		return account.CheckManagedOrder(state, o, marks, *s.managed)
	}
	return account.CheckReservedOrder(state, o, marks)
}

type checkedStockBroker struct {
	*alpaca.PaperTrader
	check func() error
}

func (b checkedStockBroker) Submit(ctx context.Context, o alpaca.StockOrder) (alpaca.PaperOrder, error) {
	return b.SubmitChecked(ctx, o, b.check)
}

// Called after account and asset checks and durable intent, just before POST.
func (s StockSupervisor) preflight(ctx context.Context, e StockEntry, read PortfolioReadback, o account.BookOrder, marks map[string]string) error {
	if err := s.Authorize(ctx, e.SHA256); err != nil {
		return err
	}
	r, err := s.Current(ctx)
	if err != nil {
		return err
	}
	fresh, err := r.entry(read, s.Trader.PaperJournalID(), s.Now().UTC())
	if err != nil || fresh.SHA256 != e.SHA256 {
		return errStockEntry
	}
	if err = s.owned(ctx, e.Position); err != nil {
		return err
	}
	state, err := s.Store.CappedBook(ctx, e.Position.Book)
	if err != nil {
		return err
	}
	if state.Config.SharedParent != "" {
		if err = s.checkSharedEntry(ctx, state, o, e.Funding.CostMicros, true); err != nil {
			return err
		}
		// Broker reads can outlive a grant or the underlying quote.
		if err = s.Authorize(ctx, e.SHA256); err != nil {
			return err
		}
	}
	// SubmitReserved adds exactly a risk observation and this reservation.
	// Any intervening fill, release or control invalidates the comparison.
	if state.Version != read.Stocks.Version+2 || len(state.Events) == 0 {
		return errStockEntry
	}
	last := state.Events[len(state.Events)-1]
	if last.Kind != "reserve" || last.Order == nil || *last.Order != o || (s.managed != nil && (last.Managed == nil || *last.Managed != *s.managed)) {
		return errStockEntry
	}
	if err = s.checkOrder(state, o, marks); err != nil {
		return err
	}
	live, err := ReadReservedPortfolio(ctx, s.Store, s.Binding, s.Now())
	if err != nil {
		return err
	}
	if live.ReservationVersion != read.ReservationVersion+2 || live.Stocks.Version != state.Version ||
		live.Kalshi.StateSHA256 != read.Kalshi.StateSHA256 || live.Capital.DeficitMicros != 0 || live.Capital.Stocks.DeficitMicros != 0 {
		return errStockEntry
	}
	// A stop or invalidation may have arrived after the entry was bound.
	h, err := s.Store.ReviewPosition(ctx, e.Position, 0, nil)
	if err != nil {
		return err
	}
	if h.Binding != e.Position || len(h.Records) != 1 {
		return errStockEntry
	}
	now := s.Now().UTC()
	if now.Before(o.At) {
		return errStockEntry
	}
	return errors.Join(ctx.Err(), e.current(now, s.Binding.Budget.MaxAge))
}

// Sync never submits or requires entry authority. Use a retained position
// binding and current marks even when the original entry window has closed.
func (s StockSupervisor) Sync(ctx context.Context, b pr.Binding, marks map[string]string) (pr.History, error) {
	h, _, err := s.stockOwner(ctx, b)
	if err != nil {
		return pr.History{}, err
	}
	next, _, err := s.syncStock(ctx, h, marks)
	return next, err
}

// unclaimed reports a bound entry that never claimed funds. Route binds
// before it claims, so a claim that fails leaves a binding that never
// reached the broker and holds nothing to protect. A claim or a book
// reservation for the entry means it did go further, and is not unclaimed.
func (s StockSupervisor) unclaimed(ctx context.Context, b pr.Binding) (bool, error) {
	if !s.bound() {
		return false, errStockEntry
	}
	cfg := s.Binding
	hash, err := strategygate.Hash(cfg)
	if err != nil {
		return false, err
	}
	rows, err := s.Store.PortfolioReservations(ctx, cfg.Budget.ID, b.Book, cfg.KalshiBookID, nil)
	if err != nil {
		return false, err
	}
	j, err := portfolio.ReplayReservations(cfg.Budget.ID, cfg.PolicyVersion, hash, rows)
	if err != nil {
		return false, err
	}
	if _, ok := j.ByOpportunity[b.ID()]; ok {
		return false, nil
	}
	state, err := s.Store.CappedBook(ctx, b.Book)
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(state.Events, func(c account.BookCommand) bool { return c.Order != nil && c.Order.ID == b.EntryID() }), nil
}

func (s StockSupervisor) stockOwner(ctx context.Context, b pr.Binding) (pr.History, account.CappedState, error) {
	var empty pr.History
	if !s.bound() {
		return empty, account.CappedState{}, errStockEntry
	}
	if err := s.owned(ctx, b); err != nil {
		return empty, account.CappedState{}, err
	}
	h, err := s.Store.ReviewPosition(ctx, b, 0, nil)
	if err != nil {
		return empty, account.CappedState{}, err
	}
	if h.Binding != b || len(h.Records) == 0 {
		return empty, account.CappedState{}, pr.ErrHistory
	}
	cfg := s.Binding
	hash, err := strategygate.Hash(cfg)
	if err != nil {
		return empty, account.CappedState{}, err
	}
	rows, err := s.Store.PortfolioReservations(ctx, cfg.Budget.ID, b.Book, cfg.KalshiBookID, nil)
	if err != nil {
		return empty, account.CappedState{}, err
	}
	j, err := portfolio.ReplayReservations(cfg.Budget.ID, cfg.PolicyVersion, hash, rows)
	if err != nil {
		return empty, account.CappedState{}, err
	}
	claim := j.ByOpportunity[b.ID()]
	if claim.Status != "dispatched" || claim.OrderID != b.EntryID() || claim.Venue != portfolio.Stocks {
		return empty, account.CappedState{}, portfolio.ErrReservation
	}
	state, err := s.Store.CappedBook(ctx, b.Book)
	if err != nil {
		return empty, account.CappedState{}, err
	}
	if !s.sameBook(state) || !slices.ContainsFunc(state.Events, func(c account.BookCommand) bool { return c.Kind == "reserve" && c.Order.ID == claim.OrderID }) {
		return empty, account.CappedState{}, alpaca.ErrSubmissionUnknown
	}
	effects, err := stockEffects(h, state, s.Now().UTC())
	if err != nil || h.Validate(effects) != nil {
		return empty, account.CappedState{}, pr.ErrHistory
	}
	return h, state, nil
}

func (s StockSupervisor) syncStock(ctx context.Context, h pr.History, marks map[string]string) (pr.History, account.CappedState, error) {
	b := h.Binding
	at := s.Now().UTC()
	client := cappedbook.Client{Store: s.Store, BookID: b.Book, Broker: s.Trader}
	var state account.CappedState
	var syncErr error
	switch {
	case s.pass != nil && s.pass.done && s.pass.err != nil:
		syncErr = s.pass.err
	case s.pass != nil && s.pass.done:
		state, syncErr = s.Store.CappedBook(ctx, b.Book)
	default:
		state, syncErr = client.SyncState(ctx, at, marks)
		if s.pass != nil {
			s.pass.done, s.pass.err = true, syncErr
		}
	}
	// Even an incomplete terminal fill page can already have committed fills.
	next, err := ReviewPaperPosition(ctx, s.Store, b, len(h.Records), pr.Tick{At: at}, marks)
	if errors.Is(err, pr.ErrIdle) {
		return h, state, syncErr
	}
	return next, state, errors.Join(syncErr, err)
}
