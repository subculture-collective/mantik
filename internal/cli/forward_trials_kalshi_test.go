package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"github.com/jackc/pgx/v5"
)

func TestForwardTrialsKalshiArguments(t *testing.T) {
	t.Setenv("MANTIK_TEST_UNUSED_URL", "postgres://unused")
	for _, args := range [][]string{
		{"forward-trials", "--database-env", "MANTIK_TEST_UNUSED_URL", "--action", "admit", "--venue", "polymarket", "--book", "b"},
		{"forward-trials", "--database-env", "MANTIK_TEST_UNUSED_URL", "--action", "admit", "--venue", "kalshi"},
		{"forward-trials", "--database-env", "MANTIK_TEST_UNUSED_URL", "--action", "admit", "--venue", "kalshi", "--book", "b", "--credentials-file", "/tmp/x"},
		{"forward-trials", "--database-env", "MANTIK_TEST_UNUSED_URL", "--action", "admit", "--venue", "kalshi", "--book", "b", "--journal", "/tmp/x"},
	} {
		var out, errOut bytes.Buffer
		if err := Run(context.Background(), args, &out, &errOut); err == nil {
			t.Fatal("accepted", args)
		}
	}
}

func TestPostgresContractsForwardTrialsKalshiCLI(t *testing.T) {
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
	db := "mantik_test_kalshi_trials_" + strings.ToLower(rand.Text())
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
	t.Setenv("MANTIK_TEST_KALSHI_TRIALS_URL", u.String())
	store, err := storage.OpenPostgres(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if _, err = store.CreateKalshiBook(ctx, storage.KalshiBook{ID: "kalshi-book", InitialMicros: 10000 * 1_000_000}); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) []byte {
		t.Helper()
		var out, errOut bytes.Buffer
		if err := Run(ctx, append([]string{"forward-trials", "--database-env", "MANTIK_TEST_KALSHI_TRIALS_URL"}, args...), &out, &errOut); err != nil {
			t.Fatal(args, err, errOut.String())
		}
		return out.Bytes()
	}
	var waiting forwardtrial.KalshiRun
	if err := json.Unmarshal(run("--action", "admit", "--venue", "kalshi", "--book", "kalshi-book"), &waiting); err != nil {
		t.Fatal(err)
	}
	// With no settled forecasts the weather recipes wait for calibration.
	for _, d := range waiting.Decisions {
		if d.RecipeLabel != "kalshi-longshot-v1" && (d.Status != forwardtrial.Skipped || d.Reason != forwardtrial.ReasonKalshiUncalibrated) {
			t.Fatal(waiting)
		}
	}
	if waiting.Running != 0 || waiting.Programme != 0 {
		t.Fatal(waiting)
	}
	seedSettledWeather(t, ctx, 20)
	var admitted forwardtrial.KalshiRun
	if err := json.Unmarshal(run("--action", "admit", "--venue", "kalshi", "--book", "kalshi-book"), &admitted); err != nil {
		t.Fatal(err)
	}
	// Calibrated and closer than the market, the weather maker and the two-sided maker are admitted on
	// their declarations; longshot waits for a history check.
	if admitted.Running != 2 || admitted.Programme != 2 || len(admitted.Decisions) != 3 {
		t.Fatal(admitted)
	}
	var again forwardtrial.KalshiRun
	if err := json.Unmarshal(run("--action", "admit", "--venue", "kalshi", "--book", "kalshi-book"), &again); err != nil {
		t.Fatal(err)
	}
	for _, d := range again.Decisions {
		if d.Status != forwardtrial.Skipped {
			t.Fatal("a recipe was admitted twice", again)
		}
	}
	var shown struct {
		KalshiTrials []forwardtrial.KalshiTrial `json:"kalshi_trials"`
		Programme    service.ForwardProgramme   `json:"programme"`
	}
	if err := json.Unmarshal(run(), &shown); err != nil || len(shown.KalshiTrials) != 2 || shown.Programme.Total != 2 || shown.Programme.Kalshi != 2 {
		t.Fatal(shown, err)
	}
	book, err := kalshi.OpenPaperBook(ctx, store, "kalshi-book")
	if err != nil || len(book.Sleeves()) != 2 {
		t.Fatal(book.Sleeves(), err)
	}
	trialled := map[string]bool{}
	for _, tr := range shown.KalshiTrials {
		trialled[tr.RecipeIdentity] = true
	}
	for _, s := range book.Sleeves() {
		if s.Label != storage.KalshiSleeveTrial || !trialled[s.Recipe] {
			t.Fatal(book.Sleeves())
		}
	}
}

// seedSettledWeather writes n settled forecasts of the baseline model in the
// 50-60% bucket, recorded a year ago. It writes the rows directly, with the
// tables' triggers off for this session in this disposable database, because
// the storage path stamps recorded_at with the current time and refuses a
// forecast after its market closed.
func seedSettledWeather(t *testing.T, ctx context.Context, n int) {
	t.Helper()
	conn, err := pgx.Connect(ctx, os.Getenv("MANTIK_TEST_KALSHI_TRIALS_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err = conn.Exec(ctx, "SET session_replication_role = replica"); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().AddDate(-1, 0, 0).Truncate(time.Hour)
	for i := range n {
		at := base.Add(time.Duration(i) * 24 * time.Hour)
		ticker := "KXHIGHCHI-SEED" + strconv.Itoa(i) + "-T50"
		id := strings.Repeat("0", 60) + fmt.Sprintf("%04d", i)
		// The market leaned the wrong way each day, so the forecast beat it.
		bid := int64(690000)
		if i%2 == 0 {
			bid = 290000
		}
		benchmark, err := json.Marshal(storage.KalshiBenchmark{Status: "fresh", ObservedAt: at, BidMicros: bid, AskMicros: bid + 20000, MidpointMicros: float64(bid + 10000)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = conn.Exec(ctx, `INSERT INTO mantik_kalshi_weather_predictions(id,market_ticker,model_version,as_of,close_time,recorded_at,probability,payload,benchmark) VALUES($1,$2,$3,$4,$5,$4,0.55,'{}',$6)`, id, ticker, kalshi.WeatherModelVersion, at, at.Add(time.Hour), benchmark); err != nil {
			t.Fatal(err)
		}
		payload, err := json.Marshal(storage.KalshiWeatherSettlement{MarketTicker: ticker, Yes: i%2 == 0, SettledAt: at.Add(2 * time.Hour), ObservedAt: at.Add(3 * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = conn.Exec(ctx, `INSERT INTO mantik_kalshi_weather_settlements(market_ticker,observed_at,recorded_at,payload) VALUES($1,$2,$2,$3)`, ticker, at.Add(3*time.Hour), payload); err != nil {
			t.Fatal(err)
		}
	}
}
