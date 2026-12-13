package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/migrations"
)

type kalshiResultBackend interface {
	RecordKalshiResult(context.Context, KalshiResult) (bool, error)
	KalshiResultAsOf(context.Context, string, time.Time) (KalshiResult, bool, error)
	WatchKalshiResults(context.Context, []KalshiResultWatch) (int, error)
	KalshiResultsPending(context.Context, time.Time, time.Time, int) ([]string, error)
}

func TestMemoryKalshiResults(t *testing.T) { kalshiResultContracts(t, NewMemory()) }

func TestPostgresContractsKalshiResults(t *testing.T) {
	p := timerPostgres(t, "kalshi_results")
	kalshiResultContracts(t, p)
	ctx := context.Background()
	at := time.Now().Add(time.Hour)
	before, ok, err := p.KalshiResultAsOf(ctx, "KXR-YES", at)
	if err != nil || !ok {
		t.Fatal(before, ok, err)
	}
	for range 2 {
		if _, err := p.pool.Exec(ctx, migrations.KalshiResults); err != nil {
			t.Fatal("result migration replay", err)
		}
	}
	if after, _, err := p.KalshiResultAsOf(ctx, "KXR-YES", at); err != nil || !sameKalshiResult(before, after) {
		t.Fatal("migration replay changed results", err)
	}
	for _, sql := range []string{"UPDATE mantik_kalshi_results SET outcome='no'", "DELETE FROM mantik_kalshi_results", "TRUNCATE mantik_kalshi_results", "UPDATE mantik_kalshi_result_watches SET reason='intent'", "DELETE FROM mantik_kalshi_result_watches", "TRUNCATE mantik_kalshi_result_watches"} {
		if _, err := p.pool.Exec(ctx, sql); err == nil {
			t.Fatal("immutable table operation admitted", sql)
		}
	}
	// A market with a weather forecast is pending without a watch.
	closeAt := time.Date(2026, 12, 12, 6, 0, 0, 0, time.UTC)
	payload := `{"MarketTicker":"KXR-WEATHER","ModelVersion":"v","AsOf":"2026-12-11T06:00:00Z","CloseTime":"2026-12-12T06:00:00Z","Probability":0.5,"Evidence":[]}`
	if _, err := p.pool.Exec(ctx, "ALTER TABLE mantik_kalshi_weather_predictions DISABLE TRIGGER mantik_kalshi_weather_admit"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(ctx, "INSERT INTO mantik_kalshi_weather_predictions(id,market_ticker,model_version,as_of,close_time,recorded_at,probability,payload) VALUES('w','KXR-WEATHER','v',$1,$2,$1,0.5,$3)", closeAt.Add(-24*time.Hour), closeAt, []byte(payload)); err != nil {
		t.Fatal(err)
	}
	got, err := p.KalshiResultsPending(ctx, closeAt.Add(-time.Hour), closeAt.Add(time.Hour), 10)
	if err != nil || !slices.Contains(got, "KXR-WEATHER") {
		t.Fatal("forecast market not pending", got, err)
	}
}

func testKalshiResult(t *testing.T, ticker, status, marketType, result, value string, observed time.Time) (KalshiResult, error) {
	t.Helper()
	extra := ""
	if value != "" {
		extra = fmt.Sprintf(`,"settlement_value_dollars":%q`, value)
	}
	raw := fmt.Sprintf(`{"market":{"ticker":%q,"status":%q,"market_type":%q,"result":%q,"close_time":"2026-01-01T06:00:00Z","settlement_ts":"2026-01-01T15:00:00Z"%s}}`, ticker, status, marketType, result, extra)
	sum := sha256.Sum256([]byte(raw))
	return NewKalshiResult(raw, hex.EncodeToString(sum[:]), KalshiResultSourceMarkets, observed)
}

func kalshiResultContracts(t *testing.T, s kalshiResultBackend) {
	t.Helper()
	ctx := context.Background()
	observed := time.Date(2026, 1, 1, 16, 0, 0, 123456000, time.UTC)
	must := func(r KalshiResult, err error) KalshiResult {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	yes := must(testKalshiResult(t, "KXR-YES", "finalized", "binary", "yes", "1.0000", observed))
	void := must(testKalshiResult(t, "KXR-VOID", "finalized", "binary", "", "", observed))
	if !yes.Scored() || void.Scored() || void.Reason != `result ""` {
		t.Fatal(yes, void)
	}
	if _, err := testKalshiResult(t, "KXR-OPEN", "determined", "binary", "yes", "", observed); !errors.Is(err, ErrKalshiResultNotFinal) {
		t.Fatal("a determined market is not final", err)
	}
	if _, err := testKalshiResult(t, "KXR-EARLY", "finalized", "binary", "yes", "", observed.AddDate(0, 0, -1)); !errors.Is(err, ErrKalshiResultNotFinal) {
		t.Fatal("observed before settlement", err)
	}
	for _, r := range []KalshiResult{yes, void} {
		if stored, err := s.RecordKalshiResult(ctx, r); err != nil || !stored {
			t.Fatal(r.MarketTicker, stored, err)
		}
	}
	// A later agreeing observation keeps the first; a disagreeing one is refused.
	later := must(testKalshiResult(t, "KXR-YES", "finalized", "binary", "yes", "", observed.Add(time.Hour)))
	if stored, err := s.RecordKalshiResult(ctx, later); err != nil || stored {
		t.Fatal(stored, err)
	}
	flipped := must(testKalshiResult(t, "KXR-YES", "finalized", "binary", "no", "", observed.Add(time.Hour)))
	if _, err := s.RecordKalshiResult(ctx, flipped); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("conflicting result admitted", err)
	}
	// Stored fields must match the retained response.
	forged := yes
	forged.MarketTicker, forged.Outcome = "KXR-FORGED", KalshiOutcomeNo
	if _, err := s.RecordKalshiResult(ctx, forged); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("forged result admitted", err)
	}
	badHash := yes
	badHash.SHA256 = "00"
	if _, err := s.RecordKalshiResult(ctx, badHash); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("bad hash admitted", err)
	}
	got, ok, err := s.KalshiResultAsOf(ctx, "KXR-YES", observed.Add(-time.Second))
	if err != nil || ok {
		t.Fatal("result visible before it was observed", got, err)
	}
	got, ok, err = s.KalshiResultAsOf(ctx, "KXR-YES", time.Now().Add(time.Hour))
	if err != nil || !ok || !sameKalshiResult(got, yes) {
		t.Fatalf("%+v %v %v", got, ok, err)
	}

	closeAt := time.Date(2026, 1, 1, 6, 0, 0, 0, time.UTC)
	watches := []KalshiResultWatch{
		{MarketTicker: "KXR-B", Reason: "intent", CloseTime: closeAt.Add(time.Minute)},
		{MarketTicker: "KXR-A", Reason: "position", CloseTime: closeAt},
		{MarketTicker: "KXR-A", Reason: "intent", CloseTime: closeAt.Add(2 * time.Minute)},
		{MarketTicker: "KXR-YES", Reason: "position", CloseTime: closeAt},
		{MarketTicker: "KXR-LATER", Reason: "forecast", CloseTime: closeAt.Add(48 * time.Hour)},
	}
	if added, err := s.WatchKalshiResults(ctx, watches); err != nil || added != len(watches) {
		t.Fatal(added, err)
	}
	if added, err := s.WatchKalshiResults(ctx, watches[:2]); err != nil || added != 0 {
		t.Fatal("repeated watches added", added, err)
	}
	if _, err := s.WatchKalshiResults(ctx, []KalshiResultWatch{{MarketTicker: "KXR-C", Reason: "hunch", CloseTime: closeAt}}); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("unknown reason admitted", err)
	}
	pending, err := s.KalshiResultsPending(ctx, closeAt.Add(-time.Hour), closeAt.Add(time.Hour), 10)
	if err != nil || !slices.Equal(pending, []string{"KXR-A", "KXR-B"}) {
		t.Fatal("pending must exclude stored results and later closes, earliest first", pending, err)
	}
	if pending, err := s.KalshiResultsPending(ctx, closeAt.Add(-time.Hour), closeAt.Add(time.Hour), 1); err != nil || !slices.Equal(pending, []string{"KXR-A"}) {
		t.Fatal(pending, err)
	}
	if _, err := s.KalshiResultsPending(ctx, closeAt, closeAt, 1); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("empty window admitted", err)
	}
}
