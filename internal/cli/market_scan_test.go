package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestServeMarketScanRequiresCompleteConfiguration(t *testing.T) {
	t.Setenv("DATABASE_URL", "must-not-open")
	for _, args := range [][]string{
		{"serve", "--market-scan"},
		{"serve", "--market-scan-journal", "/tmp/unused"},
		{"serve", "--market-scan-credentials-file", "missing.json"},
	} {
		if err := Run(context.Background(), args, new(bytes.Buffer), new(bytes.Buffer)); err == nil {
			t.Fatal("accepted partial market scan config", args)
		}
	}
}

func TestOpenMarketScan(t *testing.T) {
	dir := t.TempDir()
	credentials := filepath.Join(dir, "alpaca.json")
	if err := os.WriteFile(credentials, []byte(`{"key":"manufactured-provider-key","secret":"manufactured-provider-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(dir, "journal")
	for _, at := range []string{"16:00", "24:00", "4pm"} {
		if _, _, err := openMarketScan(marketScanFlags{enabled: true, credentials: credentials, journal: journal, at: at}); err == nil {
			t.Fatal("accepted scan time", at)
		}
	}
	if _, err := os.Stat(journal); !os.IsNotExist(err) {
		t.Fatal("a refused setting opened the journal", err)
	}
	worker, j, err := openMarketScan(marketScanFlags{enabled: true, credentials: credentials, journal: journal, at: "16:30"})
	if err != nil || worker == nil || j == nil {
		t.Fatal(err)
	}
	_ = j.Close()
	if worker, j, err := openMarketScan(marketScanFlags{at: "16:30"}); worker != nil || j != nil || err != nil {
		t.Fatal(worker, err)
	}
}
