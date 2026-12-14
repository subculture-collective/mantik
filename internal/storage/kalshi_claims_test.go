package storage

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/migrations"
)

func claimsHash(text string) string { return testWeatherHash([]byte(text)) }

func claimsPredictionFixture(t *testing.T, ticker string, closeTime time.Time) KalshiClaimsPrediction {
	t.Helper()
	asOf := time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	payload, err := json.Marshal(map[string]any{"MarketTicker": ticker, "ModelVersion": "claims-test-v1", "AsOf": asOf, "CloseTime": closeTime, "Probability": 0.25, "Evidence": []map[string]any{{"URL": "https://example.test/markets", "SHA256": strings.Repeat("b", 64), "ObservedAt": asOf}}})
	if err != nil {
		t.Fatal(err)
	}
	return KalshiClaimsPrediction{ID: claimsHash(string(payload)), MarketTicker: ticker, ModelVersion: "claims-test-v1", AsOf: asOf, CloseTime: closeTime, Probability: 0.25, Payload: payload}
}

func TestPostgresContractsKalshiClaims(t *testing.T) {
	p := timerPostgres(t, "kalshi_claims")
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	week := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	advance := func(sha string, value int64, observed time.Time) (KalshiClaimsFetch, []KalshiClaimsValue) {
		return KalshiClaimsFetch{Source: KalshiClaimsSourceKalshi, URL: "https://example.test/settled", SHA256: sha, ObservedAt: observed},
			[]KalshiClaimsValue{{Kind: KalshiClaimsAdvance, WeekEnding: week, Value: value, ReleasedAt: observed.Add(-time.Hour), ObservedAt: observed, SourceSHA256: sha}}
	}
	f, v := advance(strings.Repeat("1", 64), 193000, at)
	if n, err := p.RecordKalshiClaimsFetch(ctx, f, v); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	// A later read of the same figure adds nothing; a different figure for a
	// stored week is refused.
	f, v = advance(strings.Repeat("2", 64), 193000, at.Add(time.Second))
	if n, err := p.RecordKalshiClaimsFetch(ctx, f, v); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	f, v = advance(strings.Repeat("3", 64), 194000, at.Add(2*time.Second))
	if _, err := p.RecordKalshiClaimsFetch(ctx, f, v); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("conflicting advance figure", err)
	}
	if last, err := p.KalshiClaimsLastFetch(ctx, KalshiClaimsSourceKalshi); err != nil || !last.Equal(at.Add(time.Second)) {
		t.Fatal(last, err)
	}
	if last, err := p.KalshiClaimsLastFetch(ctx, KalshiClaimsSourceDOL); err != nil || !last.IsZero() {
		t.Fatal(last, err)
	}
	// Values that do not fit their fetch are refused before storage.
	bad := []func(*KalshiClaimsValue){
		func(v *KalshiClaimsValue) { v.Kind = KalshiClaimsDOLRevised },
		func(v *KalshiClaimsValue) { v.WeekEnding = week.AddDate(0, 0, 1) },
		func(v *KalshiClaimsValue) { v.ReleasedAt = v.ObservedAt.Add(time.Second) },
		func(v *KalshiClaimsValue) { v.SourceSHA256 = strings.Repeat("9", 64) },
	}
	for i, change := range bad {
		f, v := advance(strings.Repeat("4", 64), 193000, at)
		change(&v[0])
		if _, err := p.RecordKalshiClaimsFetch(ctx, f, v); !errors.Is(err, ErrInvalidKalshiRecord) {
			t.Fatal("bad value admitted", i, err)
		}
	}
	future, fv := advance(strings.Repeat("5", 64), 193000, time.Now().Add(time.Hour).UTC())
	if _, err := p.RecordKalshiClaimsFetch(ctx, future, fv); err == nil {
		t.Fatal("future fetch admitted")
	}
	// DOL revisions add rows; the latest as of a cutoff wins, and a value read
	// again unchanged adds nothing.
	dol := func(sha string, value int64, observed time.Time) (KalshiClaimsFetch, []KalshiClaimsValue) {
		return KalshiClaimsFetch{Source: KalshiClaimsSourceDOL, URL: "https://example.test/dol", SHA256: sha, ObservedAt: observed},
			[]KalshiClaimsValue{{Kind: KalshiClaimsDOLRevised, WeekEnding: week, Value: value, ReleasedAt: observed, ObservedAt: observed, SourceSHA256: sha}}
	}
	for i, value := range []int64{195000, 195000, 197000, 195000} {
		f, v := dol(strings.Repeat(string(rune('a'+i)), 64), value, time.Now().UTC().Truncate(time.Microsecond))
		want := 1
		if i == 1 {
			want = 0
		}
		if n, err := p.RecordKalshiClaimsFetch(ctx, f, v); err != nil || n != want {
			t.Fatal(i, n, err)
		}
		got, err := p.KalshiClaimsValues(ctx, KalshiClaimsDOLRevised, time.Now())
		if err != nil || len(got) != 1 || got[0].Value != value || !got[0].WeekEnding.Equal(week) {
			t.Fatal(i, got, err)
		}
	}
	if got, err := p.KalshiClaimsValues(ctx, KalshiClaimsAdvance, at.Add(-time.Second)); err != nil || len(got) != 0 {
		t.Fatal("value visible before it was read", got, err)
	}
	if got, err := p.KalshiClaimsValues(ctx, KalshiClaimsAdvance, time.Now()); err != nil || len(got) != 1 || got[0].Value != 193000 || !got[0].ReleasedAt.Equal(at.Add(-time.Hour)) {
		t.Fatal(got, err)
	}

	// Predictions are admitted only before close; exact retries return the
	// original receipt.
	deadline := time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
	prediction := claimsPredictionFixture(t, "KXJOBLESSCLAIMS-26DEC17-200000", deadline)
	prediction.Benchmark = &KalshiBenchmark{Status: "missing"}
	stored, err := p.RecordKalshiClaimsPrediction(ctx, prediction)
	if err != nil || stored.RecordedAt.IsZero() || !stored.RecordedAt.Before(deadline) {
		t.Fatal(stored, err)
	}
	if retry, err := p.RecordKalshiClaimsPrediction(ctx, prediction); err != nil || retry.Benchmark == nil || retry.Benchmark.Status != "missing" || !retry.RecordedAt.Equal(stored.RecordedAt) {
		t.Fatal(retry, err)
	}
	changed := prediction
	changed.Probability = 0.5
	if _, err := p.RecordKalshiClaimsPrediction(ctx, changed); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("payload mismatch admitted", err)
	}
	if open, err := p.KalshiClaimsForecastTickers(ctx, "claims-test-v1", time.Now().UTC()); err != nil || len(open) != 1 {
		t.Fatal(open, err)
	}
	if got, err := p.KalshiClaimsPredictions(ctx, stored.RecordedAt.Add(-time.Microsecond)); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	timer := time.NewTimer(time.Until(deadline) + time.Millisecond)
	defer timer.Stop()
	<-timer.C
	if _, err := p.RecordKalshiClaimsPrediction(ctx, claimsPredictionFixture(t, "KXJOBLESSCLAIMS-26DEC17-205000", deadline)); err == nil {
		t.Fatal("late prediction admitted")
	}
	now := time.Now().UTC()
	if waiting, err := p.KalshiClaimsUnresulted(ctx, deadline.Add(-time.Hour), now); err != nil || len(waiting) != 1 || waiting[0] != prediction.MarketTicker {
		t.Fatal(waiting, err)
	}
	// Results go to the general table and end the wait.
	settledAt := now.Truncate(time.Microsecond)
	original, err := json.Marshal(map[string]any{"market": map[string]any{"ticker": prediction.MarketTicker, "status": "finalized", "result": "yes", "market_type": "binary", "close_time": deadline, "settlement_ts": settledAt, "settlement_value_dollars": "1.0000"}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := NewKalshiResult(string(original), claimsHash(string(original)), KalshiResultSourceMarkets, settledAt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.RecordKalshiResult(ctx, result); err != nil {
		t.Fatal(err)
	}
	if waiting, err := p.KalshiClaimsUnresulted(ctx, deadline.Add(-time.Hour), time.Now().UTC()); err != nil || len(waiting) != 0 {
		t.Fatal(waiting, err)
	}
	if got, err := p.KalshiClaimsResults(ctx, time.Now().UTC()); err != nil || len(got) != 1 || got[0].Outcome != KalshiOutcomeYes {
		t.Fatal(got, err)
	}
	if got, err := p.KalshiClaimsResults(ctx, settledAt.Add(-time.Microsecond)); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}

	for range 2 {
		if _, err := p.pool.Exec(ctx, migrations.KalshiClaims); err != nil {
			t.Fatal("migration replay", err)
		}
	}
	for _, table := range []string{"mantik_kalshi_claims_fetches", "mantik_kalshi_claims_values", "mantik_kalshi_claims_predictions"} {
		for _, sql := range []string{"UPDATE " + table + " SET recorded_at=recorded_at", "DELETE FROM " + table, "TRUNCATE " + table + " CASCADE"} {
			if _, err := p.pool.Exec(ctx, sql); err == nil {
				t.Fatal("immutable table admitted", sql)
			}
		}
	}
}
