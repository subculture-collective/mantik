package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"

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
	var admitted forwardtrial.KalshiRun
	if err := json.Unmarshal(run("--action", "admit", "--venue", "kalshi", "--book", "kalshi-book"), &admitted); err != nil {
		t.Fatal(err)
	}
	if admitted.Running != 1 || admitted.Programme != 1 || len(admitted.Decisions) != 2 {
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
	if err := json.Unmarshal(run(), &shown); err != nil || len(shown.KalshiTrials) != 1 || shown.Programme.Total != 1 || shown.Programme.Kalshi != 1 {
		t.Fatal(shown, err)
	}
	book, err := kalshi.OpenPaperBook(ctx, store, "kalshi-book")
	if err != nil || len(book.Sleeves()) != 1 || book.Sleeves()[0].Label != storage.KalshiSleeveTrial || book.Sleeves()[0].Recipe != shown.KalshiTrials[0].RecipeIdentity {
		t.Fatal(book.Sleeves(), err)
	}
}
