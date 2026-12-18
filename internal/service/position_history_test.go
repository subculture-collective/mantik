package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

// Present the synthetic review commands as a detached main-book fixture with
// a fixed opening clock and a controllable journal prefix.
type historyStore struct {
	*storage.Memory
	log storage.KalshiBookLog
}

func (s *historyStore) KalshiBookLog(context.Context, string) (storage.KalshiBookLog, error) {
	return s.log, nil
}

func TestPositionHistory(t *testing.T) {
	m := storage.NewMemory()
	reviewContracts(t, m)
	held := reviewBinding(false)
	start := held.Decision.At
	b := PortfolioBinding{StockBookID: "stocks", BrokerAccountID: "private-owner", KalshiBookID: held.Book, KalshiSleeveID: held.Sleeve, PolicyVersion: "test",
		Budget: portfolio.Budget{ID: "test", Currency: "USD", AuthorizedMicros: 100000000, MaxAge: time.Minute}}
	if _, err := m.CreateCappedBook(t.Context(), account.CappedConfig{ID: b.StockBookID, BrokerAccountID: b.BrokerAccountID, Type: account.Cash, FundingMode: account.BalanceFunded, OpeningCash: "100", DepositAmount: "0", OpenedAt: start}); err != nil {
		t.Fatal(err)
	}
	log, err := m.KalshiBookLog(t.Context(), held.Book)
	if err != nil {
		t.Fatal(err)
	}
	log.Book.CreatedAt = start
	log.Sleeves[0].Label = storage.KalshiSleevePromoted
	log.Commands[0].Payload = bytes.ReplaceAll(log.Commands[0].Payload, []byte("rehearsal"), []byte("promoted"))
	store := &historyStore{m, log}
	store.log.Commands, store.log.Version = log.Commands[:5], 5
	a := feedbackAllocation(held)
	funded := a[held.Allocation]
	funded.Reasons = []string{"request_met", "unfinalized narrative"}
	funded.Comparison.Basis = "private-comparison"
	a[held.Allocation] = funded
	d := held.Decision
	d.Proposal.Opportunity.ID = "missed"
	d.Proposal.ProposedAt = start.Add(-time.Minute)
	d.Proposal.ExpiresAt = start
	a["expired"] = portfolio.Allocation{Check: tp.Evaluate(start, d.Proposal, d.Evidence, d.Quote), Status: "deferred", Reasons: []string{"entry_expired"}}
	e := overviewEvidence{Binding: b, PositionAllocations: a}
	path := filepath.Join(t.TempDir(), "private.json")
	save := func() {
		raw, err := json.Marshal(e)
		if err != nil || os.WriteFile(path, raw, 0600) != nil {
			t.Fatal("saving synthetic evidence", err)
		}
	}
	save()
	clock := &brokerAccountClock{now: start.Add(4 * time.Second)}
	const token = "synthetic-token"
	read := func(method, query, key, auth string, status int) string {
		t.Helper()
		h := handlerWithOptions(store, key, clock, ServiceOptions{PortfolioOverviewFile: path})
		req := httptest.NewRequest(method, "/v1/position-history"+query, nil)
		req.Header.Set("Authorization", "Bearer "+auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		body := w.Body.String()
		if w.Code != status || status == 200 && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code, body)
		}
		for _, secret := range []string{token, "private-owner", "private-comparison", "unfinalized narrative", held.EntryID(), "exit-", "SPY", `"paper"`, path} {
			if strings.Contains(body, secret) {
				t.Fatal("unexpected private or unrelated data", secret)
			}
		}
		return body
	}
	read("GET", "", token, "", 401)
	read("GET", "", "", "", 503)
	read("GET", "?book=other", token, token, 400)
	read("POST", "", token, token, 405)
	view := func() string { return read("GET", "", token, token, 200) }
	partial := view()
	for _, want := range []string{"Partial exit", "-$0.2005", "$0.0006", "$0.5001", "stop_loss", "Exit request", "Exit fill", "Review 2", "Current mark unavailable", "Expired · missed entry", "No trade", "request met"} {
		if !strings.Contains(partial, want) {
			t.Fatal("missing", want, partial)
		}
	}
	if strings.Contains(partial, "Closed loss") || strings.Contains(partial, "Review 3") || view() != partial {
		t.Fatal("future or unstable history")
	}
	// The same HTTP answer drives the terminal and web drill-down tests.
	fixture := filepath.Join("..", "..", "web", "src", "sections", "testdata", "position-history.json")
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, []byte(partial), "", "  "); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("UPDATE_WEB_FIXTURES") == "1" {
		if err := os.WriteFile(fixture, formatted.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if raw, err := os.ReadFile(fixture); err != nil || !bytes.Equal(raw, formatted.Bytes()) {
		t.Fatal("refresh with UPDATE_WEB_FIXTURES=1 go test ./internal/service -run '^TestPositionHistory$'")
	}
	store.log = log
	clock.now = start.Add(5 * time.Second)
	if got := view(); !strings.Contains(got, "awaits review") || strings.Contains(got, "Closed loss") {
		t.Fatal(got)
	}
	clock.now = start.Add(6 * time.Second)
	if got := view(); !strings.Contains(got, "Closed loss") || !strings.Contains(got, "-$0.3009") {
		t.Fatal(got)
	}
	delete(a, held.Allocation)
	save()
	if got := view(); !strings.Contains(got, "allocation missing") || strings.Contains(got, "request met") {
		t.Fatal(got)
	}
	e.Binding.BrokerAccountID = "other"
	save()
	read("GET", "", token, token, 503)
}

func TestPositionHistoryStock(t *testing.T) {
	m := storage.NewMemory()
	reviewContracts(t, m)
	b := reviewBinding(true)
	h, err := m.ReviewPosition(t.Context(), b, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	stock, err := m.CappedBook(t.Context(), b.Book)
	if err != nil {
		t.Fatal(err)
	}
	at := b.Decision.At.Add(125 * time.Second)
	source, err := feedbackSource(at, feedbackPolicy(portfolio.Stocks), storage.PositionBook{Stock: stock})
	if err != nil {
		t.Fatal(err)
	}
	trace, err := reviewTrace(h, source, feedbackAllocation(b)[b.Allocation], at)
	if err != nil || trace.State != "Partial exit" {
		t.Fatal(trace, err)
	}
	raw, _ := json.Marshal(trace)
	for _, want := range []string{"0.500000001 shares", "-$0.50", "About $50.000000100", "holding_deadline", "bid_unavailable"} {
		if !bytes.Contains(raw, []byte(want)) {
			t.Fatal(want, string(raw))
		}
	}
	delete(source.fills, "first")
	trace, err = reviewTrace(h, source, portfolio.Allocation{}, at)
	raw, _ = json.Marshal(trace)
	if err != nil || !bytes.Contains(raw, []byte("Fill costs or exact result unavailable")) || bytes.Contains(raw, []byte("Realized net")) {
		t.Fatal(string(raw), err)
	}
	h.Records[1].Result.Reason = "unfinalized narrative"
	if _, err = reviewTrace(h, source, portfolio.Allocation{}, at); err != pr.ErrHistory {
		t.Fatal("tampered review accepted")
	}
}

func TestPositionHistoryOfflineExpiry(t *testing.T) {
	m, b, at := portfolioFixture(t)
	r, err := ReadPortfolioSnapshot(t.Context(), m, b, at)
	if err != nil {
		t.Fatal(err)
	}
	e := overviewEvidence{Binding: b, Allocation: overviewPlan(t, r)}
	v, err := readPositionHistory(t.Context(), m, m, e, at)
	if err != nil || len(v.Positions) != 1 || v.Positions[0].Opportunity != "old" || v.Positions[0].State != "Expired · missed entry" {
		t.Fatal(v, err)
	}
	stale, err := readPositionHistory(t.Context(), m, m, e, at.Add(b.Budget.MaxAge+1))
	if err != nil || len(stale.Positions) != 0 || stale.Notice == "" {
		t.Fatal(stale, err)
	}
}
