package service

import (
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func TestReservedKalshiHandoff(t *testing.T) {
	ctx := t.Context()
	m, b, at := portfolioFixture(t)
	read := func() PortfolioReadback {
		r, err := ReadReservedPortfolio(ctx, m, b, at)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	start := read()
	c := portfolio.ReservationCommand{ID: "hold", OpportunityID: "forecast", Kind: "reserve",
		Terms: portfolio.Terms{OrderID: "buy", Venue: portfolio.Kalshi, ApprovalSHA256: strings.Repeat("a", 64), AmountMicros: 550_000,
			SnapshotAt: at, SnapshotSHA256: start.SHA256, ExpiresAt: at.Add(time.Minute)}}
	apply := func(c portfolio.ReservationCommand, want bool) {
		t.Helper()
		_, err := ApplyPortfolioReservation(ctx, m, b, c, func() time.Time { return at })
		if (err == nil) != want {
			t.Fatal(c, err)
		}
	}
	wrong := c
	wrong.Terms.SnapshotSHA256 = strings.Repeat("f", 64)
	apply(wrong, false)
	wrong = c
	wrong.Terms.AmountMicros = 70_000_000 // fits this sleeve, exceeds shared headroom
	apply(wrong, false)
	at = at.Add(b.Budget.MaxAge + 1)
	apply(c, false)
	at = start.At
	apply(c, true)
	held := read()
	if held.ReservationVersion != 1 || held.Capital.Kalshi.PendingMicros != 550_000 || held.Capital.UncommittedMicros != 69_300_000 {
		t.Fatal(held)
	}
	apply(portfolio.ReservationCommand{Kind: "dispatch", ExpectedVersion: 1, ID: "send", OpportunityID: c.OpportunityID}, true)
	// The synthetic native order was recorded at the dispatch instant.
	// Buy two contracts with a lower actual cost than the reservation.
	log := kalshiCapitalLog(t, at.Add(3*time.Minute), false)
	cmds := log.Commands[1:3]
	for i := range cmds {
		cmds[i].Sleeve = b.KalshiSleeveID
		cmds[i].Seq = 0
	}
	if _, err := m.AppendKalshiBookCommands(ctx, b.KalshiBookID, 1, cmds); err != nil {
		t.Fatal(err)
	}
	at = at.Add(time.Minute)
	// Supply a fresh retained stock mark after advancing the read clock.
	if _, err := m.ApplyCappedBook(ctx, b.StockBookID, 1, account.BookCommand{ID: "mark", Kind: "risk_observe", At: at, Marks: map[string]string{"TEST": "40"}}); err != nil {
		t.Fatal(err)
	}
	native := read()
	if native.Capital.Kalshi.PendingMicros != 0 || native.Capital.Kalshi.DeployedMicros != 400_100 || native.Capital.UncommittedMicros != 69_449_900 {
		t.Fatal(native.Capital)
	}
	hash := strings.Repeat("e", 64)
	settle := storage.KalshiBookCommand{Kind: storage.KalshiBookSettlement, Sleeve: b.KalshiSleeveID, At: at, Evidence: []string{hash},
		Payload: kalshiCapitalJSON(t, map[string]any{"market_ticker": "KXTEST", "yes": true, "settled_at": at, "observed_at": at, "at": at, "sha256": hash})}
	if _, err := m.AppendKalshiBookCommands(ctx, b.KalshiBookID, 3, []storage.KalshiBookCommand{settle}); err != nil {
		t.Fatal(err)
	}
	done := read()
	if done.Capital.Kalshi.DeployedMicros != 0 || done.Capital.UncommittedMicros != start.Capital.UncommittedMicros {
		t.Fatal(done.Capital)
	}
}
