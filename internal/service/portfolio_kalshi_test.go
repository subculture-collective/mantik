package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type kalshiCapitalOrder struct {
	Order kalshi.SimOrder
	At    time.Time
	Fills int
	Maker *kalshi.MakerIntent
}

type kalshiCapitalFill struct{ Fill kalshi.SimFill }

func kalshiCapitalJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func kalshiCapitalLog(t *testing.T, at time.Time, paused bool) storage.KalshiBookLog {
	t.Helper()
	h := strings.Repeat("a", 64)
	series, event, source := strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64)
	opened, filled, quoted := at.Add(-3*time.Minute), at.Add(-2*time.Minute), at.Add(-time.Minute)
	order := kalshi.SimOrder{ID: "buy", MarketTicker: "KXTEST", Side: "yes", Action: "buy", Limit: "0.25", Contracts: 2, At: opened}
	fill := kalshi.SimFill{OrderID: order.ID, MarketTicker: order.MarketTicker, Side: order.Side, Action: order.Action, Contracts: 2, PriceMicros: 200000, FeeMicros: 100, At: filled, SourceSHA256: source, FeeSourceSHA256: series + "/" + event}
	quote := kalshi.MakerIntent{Order: kalshi.SimOrder{ID: "quote", MarketTicker: "KXOTHER", Side: "no", Action: "buy", Limit: "0.30", Contracts: 1, At: quoted}, Active: true, ExpiresAt: at.Add(-time.Second), ReservedMicros: 300000, MarketSHA256: h, EventSHA256: event, BookSHA256: source}
	commands := []storage.KalshiBookCommand{
		{Seq: 1, Kind: storage.KalshiBookOpen, Sleeve: "promoted", At: opened, Payload: kalshiCapitalJSON(t, storage.KalshiSleeveOpen{Label: storage.KalshiSleevePromoted, CapitalMicros: 9_000_000})},
		{Seq: 2, Kind: storage.KalshiBookOrder, Sleeve: "promoted", At: filled, Evidence: []string{h, series, event, source}, Payload: kalshiCapitalJSON(t, kalshiCapitalOrder{Order: order, At: filled, Fills: 1})},
		{Seq: 3, Kind: storage.KalshiBookFill, Sleeve: "promoted", At: filled, Evidence: []string{source, series, event}, Payload: kalshiCapitalJSON(t, kalshiCapitalFill{Fill: fill})},
		{Seq: 4, Kind: storage.KalshiBookOrder, Sleeve: "promoted", At: quoted, Evidence: []string{h, event, source}, Payload: kalshiCapitalJSON(t, kalshiCapitalOrder{Order: quote.Order, At: quoted, Maker: &quote})},
	}
	if paused {
		commands = append(commands, storage.KalshiBookCommand{Seq: 5, Kind: storage.KalshiBookPause, At: at.Add(-time.Nanosecond), Payload: kalshiCapitalJSON(t, struct{ At time.Time }{at.Add(-time.Nanosecond)})})
	}
	return storage.KalshiBookLog{Book: storage.KalshiBook{ID: "kalshi-book", InitialMicros: 10_000_000, CreatedAt: opened}, Sleeves: []storage.KalshiBookSleeve{{ID: "promoted", Label: storage.KalshiSleevePromoted, CapitalMicros: 9_000_000, OpenedSeq: 1}}, Commands: commands, Version: int64(len(commands))}
}

func TestKalshiCapitalReplaysNativeBook(t *testing.T) {
	at := time.Date(2026, 12, 17, 21, 0, 0, 0, time.UTC)
	statement, fees, err := kalshiCapital(kalshiCapitalLog(t, at, false), "promoted", at)
	if err != nil {
		t.Fatal(err)
	}
	if statement.Venue != portfolio.Kalshi || statement.AccountID != "kalshi-book" || statement.Currency != "USD" || !statement.AsOf.Equal(at) || fees != 100 {
		t.Fatalf("identity: %+v fees=%d", statement, fees)
	}
	if got := statement.Balance; got.NetCapitalMicros != 10_000_000 || got.SettledMicros != 9_599_900 || got.AvailableMicros != 8_299_900 || got.LockedMicros != 1_000_000 {
		t.Fatalf("balance: %+v", got)
	}
	if len(statement.Commitments) != 2 || statement.Commitments[0].PendingMicros != 300000 || statement.Commitments[1].DeployedMicros != 400100 {
		t.Fatalf("commitments: %+v", statement.Commitments)
	}
	stock := portfolio.Statement{Venue: portfolio.Stocks, AccountID: "stocks", Currency: "USD", AsOf: at, Balance: &portfolio.Balance{NetCapitalMicros: 1, SettledMicros: 1, AvailableMicros: 1}, Commitments: []portfolio.Commitment{}}
	if _, err := portfolio.Reconcile(portfolio.Budget{ID: "portfolio", Currency: "USD", AuthorizedMicros: 20_000_000, StockLimitMicros: 20_000_000, KalshiLimitMicros: 20_000_000, MaxAge: time.Minute}, []portfolio.Statement{stock, statement}, at); err != nil {
		t.Fatalf("conversion does not reconcile: %v", err)
	}
}

func TestKalshiCapitalLocksPausedCashAndFailsClosed(t *testing.T) {
	at := time.Date(2026, 12, 17, 21, 0, 0, 0, time.UTC)
	statement, _, err := kalshiCapital(kalshiCapitalLog(t, at, true), "promoted", at)
	if err != nil || statement.Balance.AvailableMicros != 0 || statement.Balance.LockedMicros != 9_299_900 {
		t.Fatalf("paused book: %+v %v", statement.Balance, err)
	}
	for name, mutate := range map[string]func(*storage.KalshiBookLog){
		"future command": func(log *storage.KalshiBookLog) { log.Commands[0].At = at.Add(time.Nanosecond) },
		"trial sleeve":   func(log *storage.KalshiBookLog) { log.Sleeves[0].Label = storage.KalshiSleeveTrial },
		"other sleeve": func(log *storage.KalshiBookLog) {
			log.Sleeves = append(log.Sleeves, storage.KalshiBookSleeve{ID: "other", Label: storage.KalshiSleevePromoted, CapitalMicros: 1})
		},
	} {
		t.Run(name, func(t *testing.T) {
			log := kalshiCapitalLog(t, at, false)
			mutate(&log)
			if _, _, err := kalshiCapital(log, "promoted", at); err == nil {
				t.Fatal("accepted invalid paper book")
			}
		})
	}
}

func TestKalshiCapitalIgnoresZeroPositionAfterSale(t *testing.T) {
	at := time.Date(2026, 12, 17, 21, 0, 0, 0, time.UTC)
	log := kalshiCapitalLog(t, at, false)
	h, series, event, source := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64)
	executed := at.Add(-time.Second)
	order := kalshi.SimOrder{ID: "sell", MarketTicker: "KXTEST", Side: "yes", Action: "sell", Limit: "0.20", Contracts: 2, At: executed.Add(-time.Nanosecond)}
	fill := kalshi.SimFill{OrderID: order.ID, MarketTicker: order.MarketTicker, Side: order.Side, Action: order.Action, Contracts: 2, PriceMicros: 200000, At: executed, SourceSHA256: source, FeeSourceSHA256: series + "/" + event}
	log.Commands = append(log.Commands,
		storage.KalshiBookCommand{Seq: 5, Kind: storage.KalshiBookOrder, Sleeve: "promoted", At: executed, Evidence: []string{h, series, event, source}, Payload: kalshiCapitalJSON(t, kalshiCapitalOrder{Order: order, At: executed, Fills: 1})},
		storage.KalshiBookCommand{Seq: 6, Kind: storage.KalshiBookFill, Sleeve: "promoted", At: executed, Evidence: []string{source, series, event}, Payload: kalshiCapitalJSON(t, kalshiCapitalFill{Fill: fill})},
	)
	log.Version = int64(len(log.Commands))
	statement, fees, err := kalshiCapital(log, "promoted", at)
	if err != nil || fees != 100 || len(statement.Commitments) != 1 || statement.Commitments[0].DeployedMicros != 0 || statement.Balance.NetCapitalMicros != 9_999_900 {
		t.Fatalf("closed position: %+v fees=%d err=%v", statement, fees, err)
	}
}

func TestKalshiCapitalSettlementAndExpiry(t *testing.T) {
	at := time.Date(2026, 12, 17, 21, 0, 0, 0, time.UTC)
	log := kalshiCapitalLog(t, at, false)
	h := strings.Repeat("a", 64)
	log.Commands = append(log.Commands,
		storage.KalshiBookCommand{Seq: 5, Kind: storage.KalshiBookExpiry, Sleeve: "promoted", At: at, Payload: kalshiCapitalJSON(t, map[string]any{"at": at})},
		storage.KalshiBookCommand{Seq: 6, Kind: storage.KalshiBookSettlement, Sleeve: "promoted", At: at, Evidence: []string{h},
			Payload: kalshiCapitalJSON(t, map[string]any{"market_ticker": "KXTEST", "yes": true, "observed_at": at, "settled_at": at, "sha256": h, "at": at})})
	log.Version = 6
	rows, err := managedResults(storage.PositionBook{Kalshi: log}, "promoted", at)
	if err != nil || len(rows) != 1 || rows[0].NetMicros != 1_599_900 {
		t.Fatal("managed payout", rows, err)
	}
	st, fees, err := kalshiCapital(log, "promoted", at)
	if err != nil || len(st.Commitments) != 0 || fees != 100 || st.Balance.AvailableMicros != 10_599_900 || st.Balance.NetCapitalMicros != 11_599_900 {
		t.Fatal("expected payout net of entry cost and fee, no open commitments", st, fees, err)
	}
}

func TestKalshiCapitalDeterministicBasis(t *testing.T) {
	at := time.Date(2026, 12, 17, 21, 0, 0, 0, time.UTC)
	report := kalshi.NotionalReport{Positions: map[string]int64{"A/yes": 1, "A/no": 0, "B/yes": 1}, Fills: []kalshi.SimFill{
		{MarketTicker: "A", Side: "yes", Action: "buy", Contracts: 2, PriceMicros: 400_000, At: at},
		{MarketTicker: "B", Side: "yes", Action: "buy", Contracts: 1, PriceMicros: 300_000, At: at},
		{MarketTicker: "A", Side: "no", Action: "buy", Contracts: 1, PriceMicros: 500_000, Maker: true, OrderID: "fill", At: at},
	}, MakerFills: []kalshi.MakerFill{{OrderID: "fill", NettedContracts: 1}}}
	for range 10 {
		cost, rows, _, err := kalshiOwnedCost("book", report, nil, at)
		if err != nil || cost != 700_000 || len(rows) != 2 || rows[0].DeployedMicros != 400_000 || rows[1].DeployedMicros != 300_000 {
			t.Fatal(cost, rows, err)
		}
	}
}
