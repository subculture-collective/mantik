package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

func overviewPlan(t *testing.T, r PortfolioReadback) *allocationEvidence {
	t.Helper()
	at := r.At
	p := portfolio.Policy{ID: r.Binding.PolicyVersion, Budget: r.Binding.Budget, ComparisonBasis: "synthetic", RemainingRiskMicros: 10_000_000,
		Strategies: map[string]int64{"signal": 25_000_000},
		Instruments: map[portfolio.Instrument]portfolio.InstrumentRule{
			{Venue: portfolio.Stocks, Symbol: "TEST"}: {LimitMicros: 100_000_000, EntryAllowed: true, Groups: []string{}},
		}}
	owners := map[string]portfolio.Attribution{"stock-entry": {OpportunityID: "prior", StrategyID: "signal", Symbol: "TEST", RiskMicros: 4_000_000}}
	o := tradeproposal.Opportunity{ID: "new", StrategyID: "signal", StrategyVersion: "v1", Market: tradeproposal.Market{Venue: tradeproposal.AlpacaPaper, Instrument: "TEST", Side: "buy"}}
	obs := tradeproposal.Observation{ID: "source", ObservedAt: at, AvailableAt: at}
	c := portfolio.Candidate{
		Proposal: tradeproposal.Proposal{
			Version: tradeproposal.Version, Opportunity: o, EvidenceID: obs.ID,
			ProposedAt: at, ExpiresAt: at.Add(time.Minute), MaxEvidenceAge: time.Minute, MaxQuoteAge: time.Minute,
			MinPriceMicros: 3_000_000, MaxPriceMicros: 3_000_000, Quantity: tradeproposal.Quantity{Units: 2},
			Plan: tradeproposal.Plan{ThesisID: "test", InvalidateAtMicros: 1_000_000, ExitBy: at.Add(time.Hour)},
		},
		Evidence:   tradeproposal.Evidence{Observation: obs, Opportunity: o, SupportsEntry: true},
		Quote:      tradeproposal.Quote{Observation: obs, Market: o.Market, Tradable: true, BidMicros: 2_990_000, AskMicros: 3_000_000, AskQuantity: 2},
		Comparison: portfolio.Comparison{Opportunity: o, EvidenceID: obs.ID, Basis: p.ComparisonBasis, NetEdgeBPS: 1}, FeeQuoteID: obs.ID,
	}
	expired := c
	expired.Proposal.Opportunity.ID = "old"
	expired.Proposal.ProposedAt, expired.Proposal.ExpiresAt = at.Add(-time.Minute), at
	plan, err := portfolio.Allocate(at, p, []portfolio.Statement{r.Stocks.Statement, r.Kalshi.Statement}, owners, []portfolio.Candidate{expired, c})
	if err != nil {
		t.Fatal(err)
	}
	return &allocationEvidence{StockSHA256: r.Stocks.StateSHA256, KalshiSHA256: r.Kalshi.StateSHA256, Owners: owners, Plan: plan}
}

func TestPortfolioOverview(t *testing.T) {
	store, b, at := portfolioFixture(t)
	r, err := ReadPortfolioSnapshot(t.Context(), store, b, at)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "overview.json")
	clock := &brokerAccountClock{now: at.Add(time.Second)}
	const token = "synthetic"
	handler := func(key, file string) http.Handler {
		return handlerWithOptions(store, key, clock, ServiceOptions{PortfolioOverviewFile: file})
	}
	h := handler(token, path)
	var lastAnswer string
	request := func(h http.Handler, method, query, key string, want int) PortfolioOverview {
		t.Helper()
		req := httptest.NewRequest(method, "/v1/portfolio-overview"+query, nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		body := w.Body.String()
		lastAnswer = body
		if w.Code != want || strings.Contains(body, `"paper"`) || strings.Contains(body, `"contracts"`) || strings.Contains(body, "stock-entry") {
			t.Fatalf("unexpected response %d %s", w.Code, body)
		}
		var o PortfolioOverview
		if want == 200 {
			if w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &o) != nil {
				t.Fatal(body)
			}
		} else if strings.Contains(body, "Authorized") || strings.Contains(body, "Ceiling") {
			t.Fatal(body)
		}
		return o
	}
	request(h, "GET", "", "", 401)
	request(h, "GET", "", "wrong", 401)
	request(handler("", path), "GET", "", "", 503)
	request(handler(token, ""), "GET", "", token, 404)
	request(h, "POST", "", token, 405)
	request(h, "GET", "?book=override", token, 400)
	request(h, "GET", "", token, 503)
	e := overviewEvidence{Binding: b, Allocation: overviewPlan(t, r)}
	read := func(status int) PortfolioOverview {
		t.Helper()
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return request(h, "GET", "", token, status)
	}
	o := read(200)
	if o.Authorized != "$100.00" || o.Committed != "$20.15" || o.Reserve != "$10.00" || o.Uncommitted != "$69.85" ||
		o.Kalshi.Locked != "$25.00" || o.Stocks.Ceiling != "$69.85" || o.Stocks.Commitments[0].Strategy != "signal" || o.Allocation == nil {
		t.Fatal(o)
	}
	if len(o.Strategies) != 1 || o.Strategies[0].Pending != "$20.15" || o.Strategies[0].OpenRisk != "$4.00" || o.Strategies[0].Strategy != "signal" || o.Stocks.Commitments[0].OpenRisk != "$4.00" {
		t.Fatal(o.Strategies)
	}
	rows := o.Allocation.Decisions
	if len(rows) != 2 || rows[0].Status != "reduced" || rows[0].Reasons[0] != "strategy" || rows[0].Cost != "$3.00" || rows[1].Reasons[0] != "entry_expired" || o.Allocation.Idle != "$66.85" {
		t.Fatal(rows)
	}
	e.Binding.PolicyVersion = "new-version"
	if o = read(200); o.Policy != "new-version" || o.Allocation != nil || o.Stocks.Commitments[0].Strategy != "" || o.Stocks.Commitments[0].OpenRisk != "Unavailable" {
		t.Fatal(o)
	}
	e.Binding = b
	e.Binding.Budget.AuthorizedMicros = 20_000_000
	e.Binding.Budget.StockLimitMicros = 10_000_000
	if o = read(200); o.Deficit != "$10.15" || o.Stocks.Deficit != "$10.15" || o.Kalshi.Ceiling != "$0.00" || o.Allocation != nil {
		t.Fatal(o)
	}
	e.Binding = b
	e.Allocation.Plan.IdleMicros++
	if o = read(200); o.Allocation != nil {
		t.Fatal(o)
	}
	e.Allocation.Plan.IdleMicros--
	e.Allocation.KalshiSHA256 = "changed"
	if o = read(200); o.Allocation != nil {
		t.Fatal(o)
	}
	e.Allocation = nil
	if o = read(200); o.Allocation != nil || o.AllocationProblem == "" {
		t.Fatal(o)
	}
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	missing := strings.Replace(string(raw), `"ReserveMicros":10000000,`, "", 1)
	if err = os.WriteFile(path, []byte(missing), 0600); err != nil {
		t.Fatal(err)
	}
	request(h, "GET", "", token, 503)
	e.Binding.KalshiBookID = "missing"
	read(503)
	if !strings.Contains(lastAnswer, "Kalshi simulation is unavailable") {
		t.Fatal(lastAnswer)
	}
	e.Binding = b
	clock.now = at.Add(b.Budget.MaxAge + 1)
	read(503)
	if !strings.Contains(lastAnswer, "Stock marks are stale or missing") {
		t.Fatal(lastAnswer)
	}
}

func TestOverviewRiskFallsBackToCostOnlyWithVerifiedAttribution(t *testing.T) {
	c := portfolio.Commitment{PendingMicros: 1_250_000, DeployedMicros: 750_000}
	if got, ok := overviewCommitmentRisk(portfolio.Stocks, c, portfolio.Attribution{}, true); !ok || got != 2_000_000 {
		t.Fatal("legacy stock risk", got, ok)
	}
	if got, ok := overviewCommitmentRisk(portfolio.Kalshi, c, portfolio.Attribution{RiskMicros: 1}, true); !ok || got != 2_000_000 {
		t.Fatal("Kalshi maximum loss", got, ok)
	}
	if _, ok := overviewCommitmentRisk(portfolio.Stocks, c, portfolio.Attribution{}, false); ok {
		t.Fatal("unverified risk was disclosed")
	}
	at := time.Date(2026, 1, 1, 15, 0, 0, 0, time.UTC)
	p := portfolio.Plan{Snapshot: portfolio.Snapshot{At: at}, Decisions: []portfolio.Allocation{{
		Check:      tradeproposal.Decision{Proposal: tradeproposal.Proposal{Opportunity: tradeproposal.Opportunity{ID: "legacy"}}},
		CostMicros: 2_000_000,
	}}}
	if got := overviewAllocation(p).Decisions[0].Risk; got != "$2.00" {
		t.Fatal("legacy allocation risk", got)
	}
}
