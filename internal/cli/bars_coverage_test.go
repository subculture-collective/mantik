package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// All values here are synthetic. Tiingo's terms forbid sharing its data.

func TestBarsCoverageCountsEachSource(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	calendar := []string{"2010-12-30", "2010-12-31", "2011-01-03", "2016-01-04", "2016-01-05"}
	s := storage.NewMemory()
	rows := []storage.TiingoDaily{}
	for i, d := range calendar[:4] {
		rows = append(rows, storage.TiingoDaily{AssetID: "asset-a", Symbol: "AAA", Date: d, Open: "10", High: "10", Low: "10", Close: fmt.Sprint(10 + i), Volume: 1, DivCash: "0", SplitFactor: "1"})
	}
	rows[3].DivCash = "0.5"
	body := []byte("synthetic")
	if _, err := s.RetainTiingoDaily(ctx, storage.TiingoResponse{Ticker: "AAA", RequestURL: "https://example.test/aaa", ReceivedAt: at, Body: body, SHA256: workerplan.Digest(body)}, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordDailyBars(ctx, []storage.DailyBar{
		{AssetID: "asset-a", Symbol: "AAA", Date: "2016-01-04", Open: "1", High: "1", Low: "1", Close: "13.5", VWAP: "1", PublishedAt: at, ObservedAt: at, AvailableAt: at},
		{AssetID: "asset-a", Symbol: "AAA", Date: "2016-01-05", Open: "1", High: "1", Low: "1", Close: "14", VWAP: "1", PublishedAt: at, ObservedAt: at, AvailableAt: at},
	}); err != nil {
		t.Fatal(err)
	}
	none := ""
	pages := []alpacarecord.CorporateActionSnapshot{{CaptureID: "p", Contract: alpacarecord.CorporateActionContract, Symbols: []string{"AAA"}, Start: "2016-01-01", End: "2016-12-31", NextPageToken: &none, PageState: "terminal_page_only", AvailableAt: at,
		Records: []alpacarecord.CorporateActionRecord{{Kind: "cash_dividends", SourceID: "d1", OriginalJSON: `{"id":"d1","symbol":"AAA","rate":0.5,"ex_date":"2016-01-04","payable_date":"2016-01-08"}`}}}}
	queries := []string{}
	dolt := func(_ context.Context, name, sql string) ([]byte, error) {
		queries = append(queries, name)
		if strings.HasPrefix(name, "dividend-") {
			return []byte(`{"query_execution_status":"Success","rows":[{"ex_date":"2016-01-04","amount":"0.50000"}]}`), nil
		}
		if name == "close-2011-01-03-2011-01-28" {
			return []byte(`{"query_execution_status":"Success","rows":[{"date":"2011-01-03","act_symbol":"AAA","close":"12.00"}]}`), nil
		}
		if strings.HasPrefix(name, "close-") && strings.HasSuffix(name, "-2016-01-05") {
			return []byte(`{"query_execution_status":"Success","rows":[{"date":"2016-01-04","act_symbol":"AAA","close":"13.02"},{"date":"2016-01-05","act_symbol":"AAA","close":"14"}]}`), nil
		}
		return []byte(`{"query_execution_status":"Success","rows":[]}`), nil
	}
	r, err := barsCoverage(ctx, s, dolt, []marketdata.BackfillAsset{{Symbol: "AAA", AssetID: "asset-a"}}, calendar, pages, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// One close query per 20 weekdays from 2011-01-03 to 2016-01-05, then one dividend query.
	if len(queries) != 67 || queries[0] != "close-2011-01-03-2011-01-28" || queries[65] != "close-2015-12-28-2016-01-05" || queries[66] != "dividend-AAA-2011-01-03-2016-01-05" {
		t.Fatal(queries)
	}
	a := r.Assets[0]
	if a.Tiingo != (tiingoCoverage{Rows: 4, First: "2010-12-30", Last: "2016-01-04", Missing: 1, SingleSource: 2, Dividends: 1}) {
		t.Fatalf("tiingo %+v", a.Tiingo)
	}
	// One session lacks a Tiingo row, so coverage is incomplete; the
	// dividend is paid at the Alpaca lag of four sessions.
	if r.ActionsComplete || a.Actions.PayLag == nil || a.Actions.PayLag.Sessions != 4 || len(a.Actions.Uncovered) != 1 {
		t.Fatalf("actions %+v", a.Actions)
	}
	d := a.DoltHub
	if d.From != "2011-01-03" || d.Sessions != 3 || d.Equal != 1 || d.OverTolerance != 1 || d.MissingTiingo != 1 || d.DividendsMatched != 1 || d.DisagreementCount() != 2 {
		t.Fatalf("dolthub %+v", d)
	}
	p := a.Alpaca
	if p.From != "2016-01-04" || p.Sessions != 2 || p.OverTolerance != 1 || p.MissingTiingo != 1 || p.DividendsMatched != 1 || p.DisagreementCount() != 2 {
		t.Fatalf("alpaca %+v", p)
	}
	// The summary carries counts and dates, never values.
	var out bytes.Buffer
	if err := emit(&out, coverageSummary(r)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "13.5") || !strings.Contains(out.String(), "DisagreementsRetained") {
		t.Fatal(out.String())
	}
	raw, _ := json.Marshal(r)
	if !strings.Contains(string(raw), "13.5") {
		t.Fatal("private report lost its disagreement values")
	}
}

func TestBarsCoverageValidatesBeforeOpeningStore(t *testing.T) {
	dir := t.TempDir()
	report := filepath.Join(dir, "report.json")
	if err := os.WriteFile(report, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"bars-coverage"},
		{"bars-coverage", "--database-url", "invalid", "--assets", "a", "--calendar", "c", "--as-of", "2026-12-05T00:00:00Z", "--actions-journal", "j", "--dolthub-dir", dir, "--report", report},
		{"bars-coverage", "--database-url", "invalid", "--assets", "a", "--calendar", "c", "--as-of", "yesterday", "--actions-journal", "j", "--dolthub-dir", dir, "--report", filepath.Join(dir, "new.json")},
	} {
		var out bytes.Buffer
		if err := Run(context.Background(), args, &out, &out); err == nil {
			t.Fatal("invalid coverage run accepted", args)
		}
	}
}
