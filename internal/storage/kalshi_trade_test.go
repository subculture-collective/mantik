package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/migrations"
)

type kalshiTradeBackend interface {
	RecordKalshiTrades(context.Context, []KalshiTrade) (KalshiTradeReceipt, error)
	KalshiTrades(context.Context, string, time.Time, time.Time) ([]KalshiTrade, error)
	LatestKalshiTrade(context.Context, string) (KalshiTrade, bool, error)
	KalshiTradeMarkets(context.Context, string, time.Time) ([]string, error)
}

func TestMemoryKalshiTrades(t *testing.T) { kalshiTradeContracts(t, NewMemory()) }
func TestPostgresContractsKalshiTrades(t *testing.T) {
	p := timerPostgres(t, "kalshi_trades")
	kalshiTradeContracts(t, p)
	ctx := context.Background()
	from, to := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	before, err := p.KalshiTrades(ctx, "KXT-26JAN02-B40.5", from, to)
	if err != nil || len(before) == 0 {
		t.Fatal(before, err)
	}
	for range 2 {
		if _, err := p.pool.Exec(ctx, migrations.KalshiTrades); err != nil {
			t.Fatal("trade migration replay", err)
		}
	}
	after, err := p.KalshiTrades(ctx, "KXT-26JAN02-B40.5", from, to)
	if err != nil || fmt.Sprint(before) != fmt.Sprint(after) {
		t.Fatal("migration replay changed prints", err)
	}
	for _, sql := range []string{"UPDATE mantik_kalshi_trades SET count='9'", "DELETE FROM mantik_kalshi_trades", "TRUNCATE mantik_kalshi_trades"} {
		if _, err := p.pool.Exec(ctx, sql); err == nil {
			t.Fatal("immutable table operation admitted", sql)
		}
	}
	// A day of prints for the two weather series is one batch-sized write.
	day := make([]KalshiTrade, 0, 1000)
	at := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	for i := range 1000 {
		day = append(day, testKalshiTrade(t, fmt.Sprintf("bulk-%04d", i), "KXT-26FEB01-B40.5", "0.4500", "12.00", "no", at.Add(time.Duration(i)*time.Second)))
	}
	if got, err := p.RecordKalshiTrades(ctx, day); err != nil || got != (KalshiTradeReceipt{Trades: 1000}) {
		t.Fatal(got, err)
	}
	if got, err := p.RecordKalshiTrades(ctx, day); err != nil || got != (KalshiTradeReceipt{Unchanged: 1000}) {
		t.Fatal(got, err)
	}
}

func testKalshiTrade(t *testing.T, id, ticker, yes, count, side string, created time.Time) KalshiTrade {
	t.Helper()
	raw := fmt.Sprintf(`{"trade_id":%q,"ticker":%q,"created_time":%q,"yes_price_dollars":%q,"no_price_dollars":"0.5500","count_fp":%q,"taker_side":%q,"taker_book_side":"bid","is_block_trade":false}`, id, ticker, created.Format(time.RFC3339Nano), yes, count, side)
	v, err := NewKalshiTrade(raw, "KXT", strings.Repeat("a", 64), created.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func kalshiTradeContracts(t *testing.T, s kalshiTradeBackend) {
	t.Helper()
	ctx := context.Background()
	market := "KXT-26JAN02-B40.5"
	at := time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)
	a := testKalshiTrade(t, "t-a", market, "0.4500", "10.00", "yes", at)
	b := testKalshiTrade(t, "t-b", market, "0.4600", "3.00", "no", at)
	c := testKalshiTrade(t, "t-c", market, "0.4700", "1.00", "yes", at.Add(time.Second))
	other := testKalshiTrade(t, "t-o", "KXT-26JAN02-B42.5", "0.1000", "1.00", "yes", at)
	if a.YesPrice != "0.4500" || a.NoPrice != "0.5500" || a.Count != "10.00" || a.TakerSide != "yes" || !a.CreatedAt.Equal(at) || a.SeriesTicker != "KXT" {
		t.Fatal(a)
	}
	if _, ok, err := s.LatestKalshiTrade(ctx, market); err != nil || ok {
		t.Fatal(ok, err)
	}
	// A repeat inside one batch is stored once.
	if got, err := s.RecordKalshiTrades(ctx, []KalshiTrade{c, a, other, a}); err != nil || got != (KalshiTradeReceipt{Trades: 3}) {
		t.Fatal(got, err)
	}
	// A rerun over the same window adds nothing, even read later from
	// another page.
	again := a
	again.ObservedAt, again.PageSHA256 = a.ObservedAt.Add(time.Hour), strings.Repeat("b", 64)
	if got, err := s.RecordKalshiTrades(ctx, []KalshiTrade{again, b}); err != nil || got != (KalshiTradeReceipt{Trades: 1, Unchanged: 1}) {
		t.Fatal(got, err)
	}
	// A changed print at a stored trade ID is refused, with nothing from its batch.
	changed := testKalshiTrade(t, "t-a", market, "0.4500", "11.00", "yes", at)
	fresh := testKalshiTrade(t, "t-d", market, "0.5000", "1.00", "yes", at.Add(2*time.Second))
	if _, err := s.RecordKalshiTrades(ctx, []KalshiTrade{fresh, changed}); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal(err)
	}
	if _, err := s.RecordKalshiTrades(ctx, []KalshiTrade{a, changed}); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("conflict inside a batch", err)
	}
	// Records must match their original.
	forged := a
	forged.TradeID = "t-x"
	if _, err := s.RecordKalshiTrades(ctx, []KalshiTrade{forged}); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"trade_id":"t-y","ticker":"KXT-1","created_time":"2026-01-02T03:04:05Z","yes_price_dollars":"0.45","no_price_dollars":"0.55","count_fp":"1","taker_side":"maybe"}`,
		`{"trade_id":"t-y","ticker":"KXT-1","created_time":"yesterday","yes_price_dollars":"0.45","no_price_dollars":"0.55","count_fp":"1","taker_side":"yes"}`,
		`{"trade_id":"","ticker":"KXT-1","created_time":"2026-01-02T03:04:05Z","yes_price_dollars":"0.45","no_price_dollars":"0.55","count_fp":"1","taker_side":"yes"}`,
		`{"trade_id":"t-y","ticker":"KXT-1","created_time":"2026-01-02T03:04:05Z","yes_price_dollars":"-1","no_price_dollars":"0.55","count_fp":"1","taker_side":"yes"}`,
	} {
		if _, err := NewKalshiTrade(raw, "KXT", strings.Repeat("a", 64), at); !errors.Is(err, ErrInvalidKalshiRecord) {
			t.Fatal(raw, err)
		}
	}
	// Window reads are ordered by time, then trade ID, and end before to.
	got, err := s.KalshiTrades(ctx, market, at, at.Add(time.Second))
	if err != nil || len(got) != 2 || got[0].TradeID != "t-a" || got[1].TradeID != "t-b" {
		t.Fatal(got, err)
	}
	if got[0].Original != a.Original || got[0].PageSHA256 != a.PageSHA256 || !got[0].ObservedAt.Equal(a.ObservedAt) {
		t.Fatal("rerun replaced the first read", got[0])
	}
	got, err = s.KalshiTrades(ctx, market, at.Add(-time.Hour), at.Add(time.Hour))
	if err != nil || len(got) != 3 || got[2].TradeID != "t-c" {
		t.Fatal(got, err)
	}
	if _, err := s.KalshiTrades(ctx, market, at, at); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("empty window", err)
	}
	latest, ok, err := s.LatestKalshiTrade(ctx, market)
	if err != nil || !ok || latest.TradeID != "t-c" {
		t.Fatal(latest, ok, err)
	}
	markets, err := s.KalshiTradeMarkets(ctx, "KXT", at)
	if err != nil || fmt.Sprint(markets) != "[KXT-26JAN02-B40.5 KXT-26JAN02-B42.5]" {
		t.Fatal(markets, err)
	}
	if markets, err = s.KalshiTradeMarkets(ctx, "KXT", at.Add(time.Millisecond)); err != nil || fmt.Sprint(markets) != "[KXT-26JAN02-B40.5]" {
		t.Fatal(markets, err)
	}
	if markets, err = s.KalshiTradeMarkets(ctx, "KXOTHER", at); err != nil || len(markets) != 0 {
		t.Fatal(markets, err)
	}
}
