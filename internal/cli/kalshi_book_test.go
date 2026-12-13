package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"github.com/jackc/pgx/v5"
)

func TestKalshiBookCLIArguments(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := Run(context.Background(), []string{"kalshi-book", "--help"}, &out, &errOut); err != nil || !strings.Contains(errOut.String(), "paper balance") {
		t.Fatal(err, errOut.String())
	}
	for _, args := range [][]string{
		{"kalshi-book", "--database-url", "", "--book", "b"},
		{"kalshi-book", "--database-url", "postgres://unused", "--action", "init", "--book", "b"},
		{"kalshi-book", "--database-url", "postgres://unused", "--action", "init", "--book", "b", "--balance", "-5"},
		{"kalshi-book", "--database-url", "postgres://unused", "--action", "open", "--book", "b", "--capital", "5"},
		{"kalshi-book", "--database-url", "postgres://unused", "--action", "close", "--book", "b"},
		{"kalshi-book", "--database-url", "postgres://unused", "--action", "show"},
		{"kalshi-book", "--database-url", "postgres://unused", "--action", "add-rehearsal", "--book", "b"},
		{"kalshi-book", "--database-url", "postgres://unused", "--action", "add-rehearsal", "--book", "b", "--recipe", "kalshi-unknown-v1"},
		{"kalshi-book", "--database-url", "postgres://unused", "--action", "add-rehearsal", "--book", "b", "--recipe", "kalshi-longshot-v1", "--label", "trial"},
		{"kalshi-book", "--database-url", "postgres://unused", "--action", "show", "--book", "b", "--recipe", "kalshi-longshot-v1"},
	} {
		if err := Run(context.Background(), args, &out, &errOut); err == nil {
			t.Fatal("accepted", args)
		}
	}
}

func kalshiHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func TestPostgresContractsKalshiBookCLI(t *testing.T) {
	base := os.Getenv("MANTIK_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("use make test-integration")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	db := "mantik_test_kalshi_book_" + strings.ToLower(rand.Text())
	if _, err = conn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{db}.Sanitize()+" TEMPLATE template0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := conn.Exec(ctx, "DROP DATABASE "+pgx.Identifier{db}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Error(err)
		}
		_ = conn.Close(ctx)
	})
	u.Path = "/" + db
	dsn := u.String()
	store, err := storage.OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	run := func(args ...string) kalshi.PaperBookReport {
		t.Helper()
		var out, errOut bytes.Buffer
		if err := Run(ctx, append([]string{"kalshi-book", "--database-url", dsn, "--book", "weather"}, args...), &out, &errOut); err != nil {
			t.Fatal(args, err, errOut.String())
		}
		var r kalshi.PaperBookReport
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			t.Fatal(err, out.String())
		}
		return r
	}
	if r := run("--action", "init", "--balance", "1000"); r.Kind != kalshi.PaperBookKind || r.InitialMicros != 1000000000 || r.Version != 0 || len(r.Sleeves) != 0 {
		t.Fatal(r)
	}
	run("--action", "init", "--balance", "1000")
	var out, errOut bytes.Buffer
	if err := Run(ctx, []string{"kalshi-book", "--database-url", dsn, "--book", "weather", "--action", "init", "--balance", "5"}, &out, &errOut); err == nil {
		t.Fatal("book reused with another balance")
	}
	run("--action", "open", "--sleeve", "rehearsal", "--label", "rehearsal", "--capital", "100")
	r := run("--action", "open", "--sleeve", "trial", "--label", "trial", "--capital", "250.50")
	if r.Version != 2 || r.UnallocatedMicros != 649500000 || len(r.Sleeves) != 2 || r.Sleeves[0].EarnsCredit || !strings.Contains(r.Sleeves[0].Credit, "no credit") {
		t.Fatal(r)
	}

	// Record sources, trade a sleeve through the stored book and reload it.
	at := time.Date(2026, 11, 15, 15, 0, 0, 0, time.UTC)
	series := `{"series":{"ticker":"KXTEST","fee_type":"quadratic","fee_multiplier":1}}`
	page := `{"markets":[{"ticker":"KXTEST","event_ticker":"KXTEST-EVENT","status":"active","close_time":"2026-11-16T15:00:00Z"}]}`
	levels := `{"yes_dollars":[["0.55","8"]],"no_dollars":[["0.40","3"],["0.35","2.75"]]}`
	source := `{"orderbook_fp":` + levels + `}`
	market := storage.KalshiMarket{Ticker: "KXTEST", EventTicker: "KXTEST-EVENT", SeriesTicker: "KXTEST", ResolutionSource: "NWS", ResolutionURL: "https://weather.test", Status: "active", CloseTime: "2026-11-16T15:00:00Z", ObservedAt: at.Add(-time.Hour), Original: page, SHA256: kalshiHash(page), SeriesOriginal: series, SeriesSHA256: kalshiHash(series)}
	book := storage.KalshiOrderBook{MarketTicker: "KXTEST", ObservedAt: at.Add(time.Minute), Book: json.RawMessage(levels), Original: source, SHA256: kalshiHash(source)}
	if _, err := store.RecordKalshiData(ctx, []storage.KalshiMarket{market}, []storage.KalshiOrderBook{book}); err != nil {
		t.Fatal(err)
	}
	eventRaw := `{"event":{"event_ticker":"KXTEST-EVENT","series_ticker":"KXTEST","fee_type_override":null,"fee_multiplier_override":null}}`
	event := kalshi.EventObservation{Ticker: "KXTEST-EVENT", Original: eventRaw, SHA256: kalshiHash(eventRaw), ObservedAt: at}
	paper, err := kalshi.OpenPaperBook(ctx, store, "weather")
	if err != nil {
		t.Fatal(err)
	}
	order := kalshi.SimOrder{ID: "o1", MarketTicker: "KXTEST", Side: "yes", Action: "buy", Limit: "0.65", Contracts: 4, At: at}
	if fills, err := paper.Execute(ctx, store, "trial", order, at.Add(2*time.Minute), event); err != nil || len(fills) != 2 {
		t.Fatal(fills, err)
	}
	settledAt := at.Add(25 * time.Hour)
	resultRaw, _ := json.Marshal(map[string]any{"market": map[string]any{"ticker": "KXTEST", "status": "finalized", "result": "yes", "close_time": at.Add(24 * time.Hour), "settlement_ts": settledAt}})
	// Recording an official result needs a stored forecast for the market;
	// the result alone is enough to settle the book.
	result := kalshiResults{{MarketTicker: "KXTEST", Yes: true, SettledAt: settledAt, ObservedAt: settledAt, Original: string(resultRaw), SHA256: kalshiHash(string(resultRaw))}}
	if err := paper.Settle(ctx, result, "trial", "KXTEST", settledAt); err != nil {
		t.Fatal(err)
	}
	stale, err := kalshi.OpenPaperBook(ctx, store, "weather")
	if err != nil {
		t.Fatal(err)
	}
	if err := paper.Save(ctx, store); err != nil {
		t.Fatal(err)
	}
	want := paper.Report()
	reloaded, err := kalshi.OpenPaperBook(ctx, store, "weather")
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Report(); !reflect.DeepEqual(got, want) || want.Version != 6 || want.Sleeves[1].Report.PayoutMicros != 4000000 {
		t.Fatalf("reloaded report differs\n%+v\n%+v", got, want)
	}
	// A writer that read the earlier version is refused.
	if err := stale.Pause(at); err != nil {
		t.Fatal(err)
	}
	if err := stale.Save(ctx, store); err != kalshi.ErrPaperBookStale {
		t.Fatal("stale writer saved", err)
	}

	if r := run("--action", "pause"); !r.Paused || r.Version != 7 {
		t.Fatal(r)
	}
	if err := Run(ctx, []string{"kalshi-book", "--database-url", dsn, "--book", "weather", "--action", "pause"}, &out, &errOut); err == nil {
		t.Fatal("paused twice")
	}
	if r := run("--action", "resume"); r.Paused || r.Version != 8 {
		t.Fatal(r)
	}
	registry, err := kalshi.DefaultRecipeRegistry()
	if err != nil {
		t.Fatal(err)
	}
	_, identity, _ := registry.LookupLabel("kalshi-weather-maker-v1")
	added := run("--action", "add-rehearsal", "--recipe", "kalshi-weather-maker-v1", "--capital", "100")
	if s := added.Sleeves[2]; added.Version != 9 || s.ID != "rehearsal-kalshi-weather-maker-v1" || s.Label != storage.KalshiSleeveRehearsal || s.Recipe != identity || s.EarnsCredit || s.CapitalMicros != 100000000 {
		t.Fatal(added)
	}
	shown := run("--action", "show")
	if shown.Version != 9 || shown.Sleeves[2].Recipe != identity || !reflect.DeepEqual(shown.Sleeves[1].Report.Positions, want.Sleeves[1].Report.Positions) || shown.Sleeves[1].Report.CashMicros != want.Sleeves[1].Report.CashMicros || len(shown.Sleeves[1].Report.Fills) != 2 {
		t.Fatal(shown)
	}
}

type kalshiResults []storage.KalshiWeatherSettlement

func (r kalshiResults) KalshiWeatherSettlements(context.Context, time.Time) ([]storage.KalshiWeatherSettlement, error) {
	return r, nil
}
