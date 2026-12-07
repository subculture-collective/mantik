package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/cappedbook"
	"git.subcult.tv/subculture-collective/mantik/internal/recoverydrill"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func TestIncubationRefusesAMistypedRecoveryDrill(t *testing.T) {
	t.Setenv("MANTIK_RECOVERY_DRILL_DB", "postgres://unused")
	t.Setenv(recoverydrill.Env, "order-sent")
	var out, errOut bytes.Buffer
	err := Run(context.Background(), []string{"incubation", "--id", "book", "--database-env", "MANTIK_RECOVERY_DRILL_DB", "--action", "show"}, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), recoverydrill.Env) {
		t.Fatal("mistyped drill accepted", err)
	}
}

func TestPostgresContractsIncubationRecoveryIdentity(t *testing.T) {
	dsn := os.Getenv("MANTIK_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("new disposable database required")
	}
	ctx := context.Background()
	s, err := storage.OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	if _, err = s.CreateCappedBook(ctx, account.DefaultCappedConfig("recovery-identity-cli", "paper-recovery-identity", account.Cash, at)); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "paper")
	j, err := alpaca.OpenJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	// An intent the book never reserved: what a book restored from an older
	// backup than its journal looks like.
	intent := `{"client_order_id":"sized-orphan","symbol":"SPY","qty":"1","side":"buy","type":"limit","time_in_force":"day","limit_price":"100"}`
	if err = os.WriteFile(filepath.Join(dir, "paper-intent-sized-orphan.json"), []byte(intent), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MANTIK_RECOVERY_IDENTITY_DB", dsn)
	args := []string{"incubation", "--action", "recovery", "--id", "recovery-identity-cli", "--database-env", "MANTIK_RECOVERY_IDENTITY_DB", "--journal", dir}
	var out, errOut bytes.Buffer
	if err = Run(ctx, args, &out, &errOut); !errors.Is(err, alpaca.ErrJournalBusy) {
		t.Fatal("identity read a journal another process holds", err)
	}
	if err = j.Close(); err != nil {
		t.Fatal(err)
	}
	if err = Run(ctx, append(slices.Clone(args), "--account-id", "paper-recovery-identity"), &out, &errOut); err == nil {
		t.Fatal("recovery accepted broker flags")
	}
	out.Reset()
	if err = Run(ctx, args, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	var got cappedbook.RecoveryIdentity
	if err = json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Schema != cappedbook.RecoverySchema || got.Version != 0 || got.Cash != "2000.000000000" || !got.Replay.HistoryVerified || got.Journal.Intents != 1 || len(got.Findings) != 1 || got.Findings[0].Code != cappedbook.FindingIntentWithoutReservation || got.Findings[0].ClientOrderID != "sized-orphan" {
		t.Fatal(got)
	}
}
