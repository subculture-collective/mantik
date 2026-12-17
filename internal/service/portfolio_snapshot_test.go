package service

import (
	"context"
	"reflect"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

var _ PortfolioReader = (*storage.Postgres)(nil)

func portfolioFixture(t *testing.T) (*storage.Memory, PortfolioBinding, time.Time) {
	t.Helper()
	ctx := t.Context()
	m := storage.NewMemory()
	b := PortfolioBinding{
		PolicyVersion: "main-v1", StockBookID: "main-stocks", BrokerAccountID: "paper", KalshiBookID: "contracts", KalshiSleeveID: "main",
		Budget: portfolio.Budget{ID: "main", Currency: "USD", MaxAge: 30 * time.Second, AuthorizedMicros: 100_000_000, ReserveMicros: 10_000_000, StockLimitMicros: 100_000_000, KalshiLimitMicros: 100_000_000},
	}
	book, err := m.CreateKalshiBook(ctx, storage.KalshiBook{ID: b.KalshiBookID, InitialMicros: 100_000_000})
	if err != nil {
		t.Fatal(err)
	}
	at := book.CreatedAt.Add(time.Minute)
	k, err := kalshi.OpenPaperBook(ctx, m, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = k.OpenSleeve(b.KalshiSleeveID, storage.KalshiSleevePromoted, 75_000_000, at); err != nil {
		t.Fatal(err)
	}
	if err = k.Save(ctx, m); err != nil {
		t.Fatal(err)
	}
	cfg := account.CappedConfig{ID: b.StockBookID, BrokerAccountID: b.BrokerAccountID, Type: account.Cash, FundingMode: account.BalanceFunded, OpeningCash: "100", DepositAmount: "0", OpenedAt: book.CreatedAt}
	s, err := m.CreateCappedBook(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	o := account.BookOrder{ID: "entry", Symbol: "TEST", Quantity: "0.5", Limit: "40", Side: "buy", Fee: "0.15", At: at}
	_, err = m.ApplyCappedBook(ctx, cfg.ID, s.Version, account.BookCommand{ID: "reserve", Kind: "reserve", At: at, Order: &o, Marks: map[string]string{"TEST": "40"}})
	if err != nil {
		t.Fatal(err)
	}
	return m, b, at
}

func TestReadPortfolioSnapshot(t *testing.T) {
	m, b, at := portfolioFixture(t)
	read := func() PortfolioReadback {
		r, err := ReadPortfolioSnapshot(t.Context(), m, b, at)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := read()
	if !reflect.DeepEqual(read(), r) || len(r.SHA256) != 64 || len(r.Stocks.StateSHA256) != 64 || len(r.Kalshi.StateSHA256) != 64 || r.Stocks.Version != 1 || r.Kalshi.Version != 1 {
		t.Fatal("snapshot not replayable", r)
	}
	if r.Capital.Stocks.PendingMicros != 20_150_000 || r.Capital.Kalshi.Balance.LockedMicros != 25_000_000 ||
		!r.Capital.Fits(0, 69_850_000) || r.Capital.Fits(1, 69_850_000) {
		t.Fatal(r.Capital)
	}
	b.PolicyVersion = "main-v2"
	if next := read(); next.SHA256 == r.SHA256 || next.Stocks.StateSHA256 != r.Stocks.StateSHA256 {
		t.Fatal("missing policy binding")
	}
	b.PolicyVersion = "main-v1"
	k, err := kalshi.OpenPaperBook(t.Context(), m, b.KalshiBookID)
	if err != nil {
		t.Fatal(err)
	}
	if err = k.Pause(at); err != nil {
		t.Fatal(err)
	}
	if err = k.Save(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	next := read()
	if next.SHA256 == r.SHA256 || next.Kalshi.StateSHA256 == r.Kalshi.StateSHA256 || next.Capital.Fits(0, 1) || !next.Capital.Fits(1, 0) {
		t.Fatal("pause not reflected", next)
	}
}

type portfolioConflict struct {
	*storage.Memory
	stockTrial, kalshiTrial string
	reads                   int
	change, rewrite         bool
}

func (s *portfolioConflict) ForwardTrials(context.Context) ([]forwardtrial.Trial, error) {
	return []forwardtrial.Trial{{BookID: s.stockTrial}}, nil
}
func (s *portfolioConflict) KalshiForwardTrials(context.Context) ([]forwardtrial.KalshiTrial, error) {
	return []forwardtrial.KalshiTrial{{BookID: s.kalshiTrial}}, nil
}
func (s *portfolioConflict) CappedBook(ctx context.Context, id string) (account.CappedState, error) {
	s.reads++
	b, err := s.Memory.CappedBook(ctx, id)
	if s.change && s.reads > 1 {
		b.Version++
	}
	if s.rewrite && s.reads > 1 {
		b.Events[0].Marks["TEST"] = "39"
	}
	return b, err
}

func TestReadPortfolioSnapshotRefusesAmbiguousEvidence(t *testing.T) {
	m, original, at := portfolioFixture(t)
	for _, tc := range []struct {
		name string
		edit func(*PortfolioBinding, *portfolioConflict)
	}{
		{"missing policy", func(b *PortfolioBinding, _ *portfolioConflict) { b.PolicyVersion = "" }},
		{"currency", func(b *PortfolioBinding, _ *portfolioConflict) { b.Budget.Currency = "EUR" }},
		{"broker mismatch", func(b *PortfolioBinding, _ *portfolioConflict) { b.BrokerAccountID = "other" }},
		{"duplicate account", func(b *PortfolioBinding, _ *portfolioConflict) { b.KalshiBookID = b.BrokerAccountID }},
		{"wrong sleeve", func(b *PortfolioBinding, _ *portfolioConflict) { b.KalshiSleeveID = "other" }},
		{"missing book", func(b *PortfolioBinding, _ *portfolioConflict) { b.KalshiBookID = "missing" }},
		{"stock experiment", func(b *PortfolioBinding, s *portfolioConflict) { s.stockTrial = b.StockBookID }},
		{"Kalshi experiment", func(b *PortfolioBinding, s *portfolioConflict) { s.kalshiTrial = b.KalshiBookID }},
		{"moving book", func(_ *PortfolioBinding, s *portfolioConflict) { s.change = true }},
		{"same version, different mark", func(_ *PortfolioBinding, s *portfolioConflict) { s.rewrite = true }},
		{"invalid budget", func(b *PortfolioBinding, _ *portfolioConflict) { b.Budget.AuthorizedMicros = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := original
			s := &portfolioConflict{Memory: m}
			tc.edit(&b, s)
			if r, err := ReadPortfolioSnapshot(t.Context(), s, b, at); err == nil || r.Capital != nil || r.SHA256 != "" {
				t.Fatal("unexpected capital", r, err)
			}
		})
	}
	for _, delta := range []time.Duration{-1, original.Budget.MaxAge + 1} {
		if r, err := ReadPortfolioSnapshot(t.Context(), m, original, at.Add(delta)); err == nil || r.Capital != nil || r.SHA256 != "" {
			t.Fatal("unexpected capital", r, err)
		}
	}
}
