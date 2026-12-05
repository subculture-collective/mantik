package marketdata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// All values here are synthetic. Tiingo's terms forbid sharing its data.

const syntheticToken = "abcdefabcdefabcdefabcdef0123456789abcdef"

func syntheticTiingo(rows ...string) []byte {
	return []byte("[" + strings.Join(rows, ",") + "]")
}

func syntheticRow(date, close, div, split string) string {
	return `{"date":"` + date + `T00:00:00.000Z","open":10.5,"high":11.25,"low":10,"close":` + close + `,"volume":1200,"adjClose":1,"adjHigh":1,"adjLow":1,"adjOpen":1,"adjVolume":1,"divCash":` + div + `,"splitFactor":` + split + `}`
}

func TestParseTiingoDailyKeepsRawFieldsExactly(t *testing.T) {
	asset := BackfillAsset{Symbol: "AAA", AssetID: "asset-a"}
	body := syntheticTiingo(syntheticRow("2010-12-31", "10.10", "0.0", "1.0"), syntheticRow("2011-01-03", "1.2e1", "0.125", "3.000003"))
	rows, err := ParseTiingoDaily(asset, "2010-12-01", "2011-01-31", body)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	if r := rows[0]; r.Date != "2010-12-31" || r.Open != "10.5" || r.High != "11.25" || r.Close != "10.1" || r.Volume != 1200 || r.DivCash != "0" || r.SplitFactor != "1" || r.AssetID != "asset-a" {
		t.Fatalf("%+v", r)
	}
	if r := rows[1]; r.Close != "12" || r.DivCash != "0.125" || r.SplitFactor != "3.000003" {
		t.Fatalf("%+v", r)
	}
	for name, bad := range map[string][]byte{
		"order":    syntheticTiingo(syntheticRow("2011-01-03", "1", "0", "1"), syntheticRow("2010-12-31", "1", "0", "1")),
		"range":    syntheticTiingo(syntheticRow("2012-01-03", "1", "0", "1")),
		"time":     []byte(`[{"date":"2011-01-03T05:00:00.000Z","open":1,"high":1,"low":1,"close":1,"volume":1,"divCash":0,"splitFactor":1}]`),
		"negative": syntheticTiingo(syntheticRow("2011-01-03", "-1", "0", "1")),
		"precise":  syntheticTiingo(syntheticRow("2011-01-03", "1.0000000000001", "0", "1")),
		"volume":   []byte(`[{"date":"2011-01-03T00:00:00.000Z","open":1,"high":1,"low":1,"close":1,"volume":1.5,"divCash":0,"splitFactor":1}]`),
		"detail":   []byte(`{"detail":"Error"}`),
	} {
		if _, err := ParseTiingoDaily(asset, "2010-12-01", "2011-01-31", bad); !errors.Is(err, ErrTiingo) {
			t.Fatal(name, err)
		}
	}
}

func TestReadTiingoTokenRequiresAPrivateFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "token")
	if err := os.WriteFile(path, []byte(syntheticToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if token, err := ReadTiingoToken(path); err != nil || token != syntheticToken {
		t.Fatal("private token refused", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTiingoToken(path); err == nil {
		t.Fatal("world-readable token accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "bad"), []byte("not a token!"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTiingoToken(filepath.Join(dir, "bad")); err == nil || strings.Contains(err.Error(), "not a token") {
		t.Fatal("bad token accepted or echoed", err)
	}
}

func TestTiingoSendsTheTokenOnlyInAHeader(t *testing.T) {
	body := syntheticTiingo(syntheticRow("2016-01-04", "10", "0", "1"))
	requests := 0
	srv := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodGet || r.URL.Path != "/tiingo/daily/aaa/prices" || r.Header.Get("Authorization") != "Token "+syntheticToken || strings.Contains(r.URL.RawQuery, syntheticToken) ||
			r.URL.Query().Get("startDate") != "2016-01-01" || r.URL.Query().Get("endDate") != "2016-01-31" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write(body)
	})))
	defer srv.Close()
	at := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	client := Tiingo{Token: syntheticToken, Base: srv.URL, Client: srv.Client(), Now: func() time.Time { return at }}
	resp, err := client.Daily(context.Background(), "AAA", "2016-01-01", "2016-01-31")
	if err != nil || !bytes.Equal(resp.Body, body) || resp.Ticker != "AAA" || !resp.ReceivedAt.Equal(at) || strings.Contains(resp.RequestURL, syntheticToken) || requests != 1 {
		t.Fatal(resp, err)
	}
	if _, err := client.Daily(context.Background(), "AAA", "2016-01-01", "2016-02-01"); err == nil || strings.Contains(err.Error(), syntheticToken) {
		t.Fatal("bad status accepted or token echoed", err)
	}
	if _, err := (Tiingo{Base: srv.URL}).Daily(context.Background(), "AAA", "2016-01-01", "2016-01-31"); err == nil || requests != 2 {
		t.Fatal("request sent without a token", err)
	}
}

func TestBackfillTiingoFromTheFloorReportsCountsOnly(t *testing.T) {
	assets := []BackfillAsset{{Symbol: "BBB", AssetID: "asset-b"}, {Symbol: "AAA", AssetID: "asset-a"}}
	start, end := time.Date(2006, 12, 29, 0, 0, 0, 0, time.UTC), time.Date(2011, 1, 4, 0, 0, 0, 0, time.UTC)
	calls := []string{}
	at := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	fetch := func(_ context.Context, ticker, from, to string) (storage.TiingoResponse, error) {
		calls = append(calls, ticker+" "+from+" "+to)
		first := map[string]string{"AAA": "10.37", "BBB": "20.37"}[ticker]
		body := syntheticTiingo(syntheticRow("2006-12-29", first, "0.25", "1"), syntheticRow("2011-01-03", "10.41", "0", "2"))
		return storage.TiingoResponse{Ticker: ticker, RequestURL: "https://example.test/" + ticker, ReceivedAt: at, Body: body, SHA256: workerplan.Digest(body)}, nil
	}
	store := storage.NewMemory()
	var progress bytes.Buffer
	if err := BackfillTiingo(context.Background(), store, fetch, assets, start, end, &progress); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls, ";") != "AAA 2006-12-29 2011-01-03;BBB 2006-12-29 2011-01-03" {
		t.Fatal(calls)
	}
	text := progress.String()
	if !strings.Contains(text, "symbol=AAA rows=2 first=2006-12-29 last=2011-01-03 single_source=1 dividends=1 splits=1 inserted=2") || strings.Contains(text, "10.37") || strings.Contains(text, "0.25") {
		t.Fatal(text)
	}
	rows, err := store.TiingoDailyAsOf(context.Background(), "asset-b", at)
	if err != nil || len(rows) != 2 || !rows[0].SingleSource || rows[1].SingleSource {
		t.Fatal(rows, err)
	}
	// The Alpaca floor is unchanged; the Tiingo floor admits SPY's first row, 1993-01-29 (#192).
	if ValidateBackfill(assets, start, end) == nil || ValidateTiingoBackfill(assets, time.Date(1993, 1, 29, 0, 0, 0, 0, time.UTC), end) != nil || ValidateTiingoBackfill(assets, time.Date(1992, 12, 31, 0, 0, 0, 0, time.UTC), end) == nil {
		t.Fatal("floors changed")
	}
	if ValidateTiingoBackfill(assets, start, time.Now().AddDate(0, 0, 2)) == nil {
		t.Fatal("future end accepted")
	}
}

func TestTiingoBarsAndActionsUseTheRuleClock(t *testing.T) {
	at := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	rows := []storage.TiingoDaily{
		{AssetID: "a", Symbol: "AAA", Date: "2009-03-24", Open: "1", High: "1", Low: "1", Close: "1", DivCash: "0.5", SplitFactor: "1", Revision: 1, ReceivedAt: at},
		{AssetID: "a", Symbol: "AAA", Date: "2009-03-25", Open: "1", High: "1", Low: "1", Close: "1", DivCash: "0", SplitFactor: "2", Revision: 1, ReceivedAt: at},
	}
	bars := TiingoBars(rows)
	derived, rewritten, err := ApplyPublicationRule(TiingoEODDaily2015NY, bars)
	if err != nil || rewritten != 2 || !derived[0].AvailableAt.Equal(time.Date(2009, 3, 25, 0, 15, 0, 0, time.UTC)) || derived[0].VWAP != "0" {
		t.Fatal(derived, rewritten, err)
	}
	actions := TiingoActions(rows)
	if len(actions) != 2 || actions[0].SourceID != "tiingo:a:2009-03-24:dividend" || actions[0].PayDate != "" || actions[1].From != "1" || actions[1].To != "2" {
		t.Fatalf("%+v", actions)
	}
	raw, _ := json.Marshal(actions)
	if !json.Valid(raw) {
		t.Fatal("actions do not marshal")
	}
}
