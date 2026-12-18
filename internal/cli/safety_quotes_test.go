package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
)

// The supervisor must accept the file that safety-quotes writes.
func TestSafetyQuotesFeedTheSupervisor(t *testing.T) {
	ctx, root, now := context.Background(), t.TempDir(), time.Now().UTC()
	bid, fail := "99.99", error(nil)
	s := safetyQuotes{symbols: []string{"SPY", "MSFT"}, path: filepath.Join(root, "quotes.json"), journal: root}
	s.fetch = func(_ context.Context, q alpaca.Query) (alpaca.Response, error) {
		if fail != nil {
			return alpaca.Response{}, fail
		}
		rows := []string{}
		for _, symbol := range q.Symbols {
			rows = append(rows, fmt.Sprintf(`%q:{"t":%q,"ap":100.01,"as":2,"bp":%s,"bs":3}`, symbol, now.Add(-time.Second).Format(time.RFC3339Nano), bid))
		}
		body := `{"quotes":{` + strings.Join(rows, ",") + `}}`
		return alpaca.Response{Original: body, SHA256: alpaca.Digest(body), ReceivedAt: now}, nil
	}
	read := func() string {
		t.Helper()
		quotes, err := incubationSafetyFile(s.path).Quotes(ctx, s.symbols, now)
		if err != nil {
			t.Fatal(err)
		}
		return quotes["MSFT"].Bid + " " + quotes["SPY"].Bid
	}
	kept := func() int {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(root, "quotes-"+now.Format(time.DateOnly)+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(raw), "\n")
	}
	for range 2 {
		if err := s.refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// The unchanged second response is not kept again.
	if got := read(); got != "99.99 99.99" || kept() != 1 {
		t.Fatal(got, kept())
	}
	bid = "99.98"
	if err := s.refresh(ctx); err != nil || read() != "99.98 99.98" || kept() != 2 {
		t.Fatal(err, read(), kept())
	}
	// A failed read leaves the last file, whose quotes soon expire.
	fail = errors.New("unreachable")
	if err := s.refresh(ctx); err == nil || read() != "99.98 99.98" {
		t.Fatal(err, read())
	}
	fail, s.symbols = nil, []string{"SPY", "MSFT", "SPY"}
	if err := s.refresh(ctx); err != nil {
		t.Fatal("repeated symbol refused", err)
	}
	s.fetch = func(context.Context, alpaca.Query) (alpaca.Response, error) {
		return alpaca.Response{Original: `{"quotes":{}}`, ReceivedAt: now}, nil
	}
	if err := s.refresh(ctx); err == nil || read() != "99.98 99.98" {
		t.Fatal("missing quote accepted", err)
	}
}

func TestPartialSafetyPageKeepsOriginalEvidence(t *testing.T) {
	now := time.Now().UTC()
	root := t.TempDir()
	s := safetyQuotes{symbols: []string{"MSFT", "REGN", "BWET", "CRM"}, path: filepath.Join(root, "quotes.json"), journal: root}
	body := fmt.Sprintf(`{"quotes":{"MSFT":{"t":%q,"ap":110,"bp":109,"as":1,"bs":1},"REGN":{"t":"invalid"},"BWET":{"ap":"invalid"}}}`, now.Add(-time.Second).Format(time.RFC3339Nano))
	s.fetch = func(context.Context, alpaca.Query) (alpaca.Response, error) {
		return alpaca.Response{Original: body, SHA256: alpaca.Digest(body), ReceivedAt: now}, nil
	}
	ctx := context.Background()
	if err := s.refresh(ctx); err == nil || !strings.Contains(err.Error(), "partial update") {
		t.Fatal(err)
	}
	got, err := incubationSafetyFile(s.path).Quotes(ctx, []string{"MSFT"}, now)
	if err != nil || len(got) != 1 || got["MSFT"].Bid != "109" || got["MSFT"].SourceSHA256 != alpaca.Digest(body) {
		t.Fatal(got, err)
	}
	if _, _, err := latestQuotes(ctx, s.fetch, s.symbols); err == nil {
		t.Fatal("malformed page accepted for qualification")
	}
}
