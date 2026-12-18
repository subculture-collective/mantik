package service

import (
	"context"
	"errors"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

var (
	errPortfolioStocks = errors.New("stock book unavailable or account binding differs")
	errPortfolioKalshi = errors.New("selected Kalshi book unavailable or binding differs")
)

// PortfolioReader deliberately has no broker, command or reservation methods.
type PortfolioReader interface {
	CappedBook(context.Context, string) (account.CappedState, error)
	KalshiBookLog(context.Context, string) (storage.KalshiBookLog, error)
	ForwardTrials(context.Context) ([]forwardtrial.Trial, error)
	KalshiForwardTrials(context.Context) ([]forwardtrial.KalshiTrial, error)
}

// PortfolioBinding explicitly selects the main paper books. The simulated
// Kalshi book is its own settlement account. No default or discovery by name.
type PortfolioBinding struct {
	Budget                       portfolio.Budget
	PolicyVersion                string
	StockBookID, BrokerAccountID string
	KalshiBookID, KalshiSleeveID string
	SharedParent                 string `json:",omitempty"`
}

// PortfolioSource identifies the complete native replay, including marks,
// execution evidence and outstanding orders. Fees are already paid in cash.
type PortfolioSource struct {
	BookID      string
	Version     int64
	StateSHA256 string
	FeesMicros  int64
	Statement   portfolio.Statement
}

// PortfolioReadback is private operator evidence. Only a complete read has
// Capital and a SHA256. Neither grants a reservation or order authority.
type PortfolioReadback struct {
	ReservationVersion int64 `json:",omitempty"`
	Binding            PortfolioBinding
	At                 time.Time
	Stocks, Kalshi     PortfolioSource
	Capital            *portfolio.Snapshot
	SHA256             string
}

func checkPortfolioRoles(ctx context.Context, store PortfolioReader, b PortfolioBinding) error {
	stocks, err := store.ForwardTrials(ctx)
	if err != nil {
		return errors.New("stock trial ownership unavailable")
	}
	for _, t := range stocks {
		if t.BookID == b.StockBookID || b.SharedParent != "" && t.BookID == b.SharedParent {
			return errors.New("stock book belongs to a forward trial")
		}
	}
	contracts, err := store.KalshiForwardTrials(ctx)
	if err != nil {
		return errors.New("cannot read Kalshi trial ownership")
	}
	for _, t := range contracts {
		if t.BookID == b.KalshiBookID {
			return errors.New("selected Kalshi book belongs to a forward trial")
		}
	}
	return nil
}

// ReadPortfolioSnapshot observes the current retained journals at the
// supplied read clock. It never truncates history to simulate an earlier read.
func ReadPortfolioSnapshot(ctx context.Context, store PortfolioReader, b PortfolioBinding, at time.Time) (PortfolioReadback, error) {
	at = at.UTC()
	r := PortfolioReadback{Binding: b, At: at}
	books, err := r.readBooks(ctx, store)
	if err != nil {
		return r, err
	}
	return r.reconcileBooks(books)
}

func (b PortfolioBinding) valid() bool {
	return (b.SharedParent == "" || paperaccount.ID.MatchString(b.SharedParent) && b.SharedParent != b.StockBookID) &&
		b.Budget.Currency == "USD" && b.Budget.MaxAge > 0 &&
		paperaccount.ID.MatchString(b.PolicyVersion) && paperaccount.ID.MatchString(b.StockBookID) &&
		paperaccount.ID.MatchString(b.BrokerAccountID) && paperaccount.ID.MatchString(b.KalshiBookID) &&
		paperaccount.ID.MatchString(b.KalshiSleeveID) && b.StockBookID != b.KalshiBookID && b.BrokerAccountID != b.KalshiBookID
}

// History shares the account and trial fences even when marks are too old
// for a current capital snapshot.
func (r *PortfolioReadback) readBooks(ctx context.Context, store PortfolioReader) (storage.PositionBook, error) {
	b, at := r.Binding, r.At
	if store == nil || at.IsZero() || !b.valid() {
		return storage.PositionBook{}, errors.New("invalid main paper portfolio binding")
	}
	s, err := store.CappedBook(ctx, b.StockBookID)
	if err != nil || s.Config.ID != b.StockBookID || s.Config.BrokerAccountID != b.BrokerAccountID || s.Config.SharedParent != b.SharedParent {
		return storage.PositionBook{}, errPortfolioStocks
	}
	r.Stocks.BookID, r.Stocks.Version = s.Config.ID, s.Version
	if r.Stocks.StateSHA256, err = strategygate.Hash(s); err != nil {
		return storage.PositionBook{}, err
	}
	k, err := store.KalshiBookLog(ctx, b.KalshiBookID)
	if err != nil || k.Book.ID != b.KalshiBookID {
		return storage.PositionBook{}, errPortfolioKalshi
	}
	if err := checkPortfolioRoles(ctx, store, b); err != nil {
		return storage.PositionBook{}, err
	}
	// The stock read brackets the atomic Kalshi log read. A concurrent
	// append would otherwise let us combine two states that never coexisted.
	latest, err := store.CappedBook(ctx, b.StockBookID)
	if err != nil {
		return storage.PositionBook{}, errors.New("stock book unavailable on second read")
	}
	digest, err := strategygate.Hash(latest)
	if err != nil || digest != r.Stocks.StateSHA256 {
		return storage.PositionBook{}, errors.New("stock book changed during portfolio read")
	}
	r.Kalshi.BookID, r.Kalshi.Version = k.Book.ID, k.Version
	if r.Kalshi.StateSHA256, err = strategygate.Hash(k); err != nil {
		return storage.PositionBook{}, err
	}
	return storage.PositionBook{Stock: s, Kalshi: k}, nil
}

func (r PortfolioReadback) reconcileBooks(books storage.PositionBook) (PortfolioReadback, error) {
	s, k, at, b := books.Stock, books.Kalshi, r.At, r.Binding
	var err error
	r.Stocks.Statement, r.Stocks.FeesMicros, err = stockCapital(s, at, b.Budget.MaxAge)
	if err != nil {
		return r, err
	}
	r.Kalshi.Statement, r.Kalshi.FeesMicros, err = kalshiCapital(k, b.KalshiSleeveID, at)
	if err != nil {
		return r, err
	}
	capital, err := portfolio.Reconcile(b.Budget, []portfolio.Statement{r.Stocks.Statement, r.Kalshi.Statement}, at)
	if err != nil {
		return r, err
	}
	r.Capital = &capital
	r.SHA256, err = strategygate.Hash(r)
	if err != nil {
		r.Capital = nil
	}
	return r, err
}
