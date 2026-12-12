package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestServeTheoryCheckRequiresCompleteConfiguration(t *testing.T) {
	t.Setenv("DATABASE_URL", "must-not-open")
	for _, args := range [][]string{
		{"serve", "--theory-check"},
		{"serve", "--theory-check", "--theory-check-journal", "/tmp/unused"},
		{"serve", "--theory-check-journal", "/tmp/unused"},
		{"serve", "--theory-check-cash", "500"},
	} {
		if err := Run(context.Background(), args, new(bytes.Buffer), new(bytes.Buffer)); err == nil {
			t.Fatal("accepted partial theory check config", args)
		}
	}
}

func TestOpenTheoryCheck(t *testing.T) {
	dir := t.TempDir()
	credentials := filepath.Join(dir, "alpaca.json")
	if err := os.WriteFile(credentials, []byte(`{"key":"manufactured-provider-key","secret":"manufactured-provider-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(dir, "journal")
	for _, cash := range []string{"0", "-1", "1e3", "ten"} {
		if _, _, err := openTheoryCheck(theoryCheckFlags{enabled: true, journal: journal, cash: cash}, credentials); err == nil {
			t.Fatal("accepted cash", cash)
		}
	}
	if _, _, err := openTheoryCheck(theoryCheckFlags{enabled: true, journal: journal}, ""); err == nil {
		t.Fatal("a check without credentials")
	}
	if _, err := os.Stat(journal); !os.IsNotExist(err) {
		t.Fatal("a refused setting opened the journal", err)
	}
	worker, j, err := openTheoryCheck(theoryCheckFlags{enabled: true, journal: journal}, credentials)
	if err != nil || worker == nil || j == nil {
		t.Fatal(err)
	}
	_ = j.Close()
	if worker, j, err := openTheoryCheck(theoryCheckFlags{}, credentials); worker != nil || j != nil || err != nil {
		t.Fatal(worker, err)
	}
	// The market scan's credentials file serves the check without the scan.
	if worker, j, err := openMarketScan(marketScanFlags{credentials: credentials, shared: true, at: "16:30"}); worker != nil || j != nil || err != nil {
		t.Fatal(worker, err)
	}
	if _, _, err := openMarketScan(marketScanFlags{credentials: credentials, at: "16:30"}); err == nil {
		t.Fatal("credentials without the scan or the check were accepted")
	}
}
