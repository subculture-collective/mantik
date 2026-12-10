package secfilings

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
)

func TestDeriveTerminalReturn(t *testing.T) {
	// Cash consideration $50 on last close $100 -> -50%.
	ret, basis := DeriveTerminalReturn("100", "50", "", "", false)
	if ret != "-0.500000000" || basis != "cash" {
		t.Fatalf("cash = %q %q", ret, basis)
	}
	// Stock: 0.5 acquirer shares at $120 = $60 -> -40%.
	ret, basis = DeriveTerminalReturn("100", "", "120", "0.5", false)
	if ret != "-0.400000000" || basis != "stock" {
		t.Fatalf("stock = %q %q", ret, basis)
	}
	// Mixed: $25 cash + $60 stock = $85 -> -15%.
	ret, basis = DeriveTerminalReturn("100", "25", "120", "0.5", false)
	if ret != "-0.150000000" || basis != "cash_stock" {
		t.Fatalf("mixed = %q %q", ret, basis)
	}
	// Zero recovery bankruptcy.
	ret, basis = DeriveTerminalReturn("100", "", "", "", true)
	if ret != "-1" || basis != "zero_recovery" {
		t.Fatalf("zero = %q %q", ret, basis)
	}
	// No facts: unavailable, never a guessed -30%.
	ret, basis = DeriveTerminalReturn("100", "", "", "", false)
	if ret != "" || basis != "unavailable" {
		t.Fatalf("none = %q %q", ret, basis)
	}
	// Bad close: unavailable.
	ret, basis = DeriveTerminalReturn("0", "50", "", "", false)
	if ret != "" || basis != "unavailable" {
		t.Fatalf("bad close = %q %q", ret, basis)
	}
}

func TestParseForm25AndCollect(t *testing.T) {
	body := []byte("FORM 25\nNotification of removal from listing\nExchange: New York Stock Exchange\nSubject Company: Example Widgets Inc.\n")
	facts, err := ParseForm25(body)
	if err != nil || facts.Exchange != "New York Stock Exchange" || facts.SubjectCompany != "Example Widgets Inc." {
		t.Fatalf("facts = %+v %v", facts, err)
	}
	if _, err := ParseForm25([]byte("unrelated text")); err == nil {
		t.Fatal("unparseable layout accepted")
	}

	// Collector over a fake EDGAR server (loopback-wrapped per repo rules).
	mux := http.NewServeMux()
	mux.HandleFunc("/submissions/CIK0000000329.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"cik":"0000000329","name":"EXAMPLE WIDGETS INC","tickers":["EXW"],"filings":{"recent":{"accessionNumber":["0000000329-26-000001"],"form":["25-NSE"],"filingDate":["2026-01-05"],"reportDate":[""],"acceptanceDateTime":["2026-01-05T21:30:00Z"],"primaryDocument":["form25.htm"]}}}`))
	})
	mux.HandleFunc("/Archives/edgar/data/329/000000032926000001/form25.htm", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	})
	srv := httptest.NewServer(loopbacktest.GoClientOnly(mux))
	defer srv.Close()
	client, err := NewClientWithOrigins(srv.URL, srv.URL, testUA, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	out, err := CollectDelistings(context.Background(), client, "0000000329")
	if err != nil || len(out) != 1 || out[0].Accession != "0000000329-26-000001" || out[0].AcceptanceAt.IsZero() {
		t.Fatalf("collected = %+v %v", out, err)
	}
	_ = time.Now
	_ = strings.Contains
}
