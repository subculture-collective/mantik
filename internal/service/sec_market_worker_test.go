package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/routing"
	"git.subcult.tv/subculture-collective/mantik/internal/secfilings"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// secMarketClock moves only when the worker waits, so request spacing is
// measured in its time.
type secMarketClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *secMarketClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.at }
func (c *secMarketClock) Wait(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
	return nil
}

// pacedSource notes the worker's clock at each EDGAR request.
type pacedSource struct {
	SecMarketSource
	clock *secMarketClock
	mu    sync.Mutex
	at    []time.Time
}

func (p *pacedSource) note() {
	p.mu.Lock()
	p.at = append(p.at, p.clock.Now())
	p.mu.Unlock()
}
func (p *pacedSource) CurrentFilings(ctx context.Context, form string, start, count int) ([]secfilings.CurrentFiling, int, secfilings.RawCapture, error) {
	p.note()
	return p.SecMarketSource.CurrentFilings(ctx, form, start, count)
}
func (p *pacedSource) FilingIndexFiles(ctx context.Context, cik, accession string) ([]string, secfilings.RawCapture, error) {
	p.note()
	return p.SecMarketSource.FilingIndexFiles(ctx, cik, accession)
}
func (p *pacedSource) GetDocument(ctx context.Context, cik, accession, doc string) (secfilings.DocumentResult, error) {
	p.note()
	return p.SecMarketSource.GetDocument(ctx, cik, accession, doc)
}
func (p *pacedSource) IssuerTickers(ctx context.Context) (map[string][]string, secfilings.RawCapture, error) {
	p.note()
	return p.SecMarketSource.IssuerTickers(ctx)
}

type testOwner struct {
	cik, name, title              string
	director, officer, ten, other bool
}

type testTx struct {
	code, shares, price, ad string
}

func testForm4(issuerCIK, symbol string, owners []testOwner, txs []testTx) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<?xml version="1.0"?><ownershipDocument><issuer><issuerCik>%s</issuerCik><issuerName>Issuer %s</issuerName><issuerTradingSymbol>%s</issuerTradingSymbol></issuer>`, issuerCIK, symbol, symbol)
	flag := func(on bool) string { return map[bool]string{true: "1", false: "0"}[on] }
	for _, o := range owners {
		fmt.Fprintf(&b, `<reportingOwner><reportingOwnerId><rptOwnerCik>%s</rptOwnerCik><rptOwnerName>%s</rptOwnerName></reportingOwnerId><reportingOwnerRelationship><isDirector>%s</isDirector><isOfficer>%s</isOfficer><isTenPercentOwner>%s</isTenPercentOwner><isOther>%s</isOther><officerTitle>%s</officerTitle></reportingOwnerRelationship></reportingOwner>`,
			o.cik, o.name, flag(o.director), flag(o.officer), flag(o.ten), flag(o.other), o.title)
	}
	b.WriteString(`<nonDerivativeTable>`)
	for _, t := range txs {
		fmt.Fprintf(&b, `<nonDerivativeTransaction><transactionDate><value>2026-12-09</value></transactionDate><transactionCoding><transactionCode>%s</transactionCode></transactionCoding><transactionAmounts><transactionShares><value>%s</value></transactionShares><transactionPricePerShare><value>%s</value></transactionPricePerShare><transactionAcquiredDisposedCode><value>%s</value></transactionAcquiredDisposedCode></transactionAmounts></nonDerivativeTransaction>`,
			t.code, t.shares, t.price, t.ad)
	}
	b.WriteString(`</nonDerivativeTable></ownershipDocument>`)
	return b.String()
}

type testFiling struct {
	n         int
	issuerCIK string
	accepted  time.Time
	doc       string
}

func (f testFiling) accession() string { return fmt.Sprintf("0000999999-26-%06d", f.n) }

// fakeEDGAR serves a current-filings feed of the filings it holds, their
// indexes and documents, and the tickers directory. It counts requests.
type fakeEDGAR struct {
	mu       sync.Mutex
	filings  []testFiling
	requests map[string]int
	feedCode int
}

func (e *fakeEDGAR) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.requests[r.URL.Path]++
	if r.URL.Path == "/files/company_tickers.json" {
		_, _ = w.Write([]byte(`{"0":{"cik_str":777771,"ticker":"ALFA","title":"Alpha"},"1":{"cik_str":777772,"ticker":"BETA","title":"Beta"},"2":{"cik_str":777773,"ticker":"GAMA","title":"Gamma"},` +
			`"3":{"cik_str":777774,"ticker":"DELT","title":"Delta"},"4":{"cik_str":777775,"ticker":"EPSI","title":"Epsilon"},"5":{"cik_str":777776,"ticker":"ZETA","title":"Zeta"},` +
			`"6":{"cik_str":555555,"ticker":"TWOA","title":"Two"},"7":{"cik_str":555555,"ticker":"TWOB","title":"Two"},"8":{"cik_str":777779,"ticker":"IOTA","title":"Iota"},"9":{"cik_str":777780,"ticker":"KAPA","title":"Kappa"}}`))
		return
	}
	if r.URL.Path == "/cgi-bin/browse-edgar" {
		if e.feedCode != 0 {
			w.WriteHeader(e.feedCode)
			return
		}
		if r.URL.Query().Get("start") != "0" {
			http.Error(w, "only one page", http.StatusBadRequest)
			return
		}
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="ISO-8859-1" ?><feed xmlns="http://www.w3.org/2005/Atom">`)
		for i := len(e.filings) - 1; i >= 0; i-- {
			f := e.filings[i]
			cik := strings.TrimLeft(f.issuerCIK, "0")
			fmt.Fprintf(&b, `<entry><title>4 - Issuer (%s) (Issuer)</title><link rel="alternate" type="text/html" href="https://www.sec.gov/Archives/edgar/data/%s/%s/%s-index.htm"/><updated>%s</updated><category scheme="https://www.sec.gov/" label="form type" term="4"/><id>urn:tag:sec.gov,2008:accession-number=%s</id></entry>`,
				f.issuerCIK, cik, strings.ReplaceAll(f.accession(), "-", ""), f.accession(), f.accepted.Format(time.RFC3339), f.accession())
		}
		b.WriteString(`</feed>`)
		_, _ = w.Write([]byte(b.String()))
		return
	}
	for _, f := range e.filings {
		dir := "/Archives/edgar/data/" + strings.TrimLeft(f.issuerCIK, "0") + "/" + strings.ReplaceAll(f.accession(), "-", "") + "/"
		switch r.URL.Path {
		case dir + "index.json":
			_, _ = w.Write([]byte(`{"directory":{"item":[{"name":"` + f.accession() + `-index.htm"},{"name":"form4.xml"}]}}`))
			return
		case dir + "form4.xml":
			_, _ = w.Write([]byte(f.doc))
			return
		}
	}
	http.NotFound(w, r)
}

func (e *fakeEDGAR) count(suffix string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for path, c := range e.requests {
		if strings.HasSuffix(path, suffix) {
			n += c
		}
	}
	return n
}

func director(cik string) testOwner {
	return testOwner{cik: cik, name: "Director " + cik, director: true}
}

func buy(shares, price string) testTx { return testTx{"P", shares, price, "A"} }

func TestSecMarketWorkerOpensBoundedResearchCasesForLargeInsiderBuys(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 12, 10, 21, 30, 0, 0, time.UTC) // 16:30 in New York
	accepted := func(minutes int) time.Time { return start.Add(time.Duration(minutes-120) * time.Minute) }
	edgar := &fakeEDGAR{requests: map[string]int{}, filings: []testFiling{
		{1, "0000777771", accepted(1), testForm4("0000777771", "ALFA", []testOwner{director("0000100001")}, []testTx{buy("10000", "25")})},
		{2, "0000777772", accepted(2), testForm4("0000777772", "BETA", []testOwner{{cik: "0000100002", name: "Cfo", officer: true, title: "Chief Financial Officer"}}, []testTx{buy("6000", "25.00")})},
		{3, "0000777773", accepted(3), testForm4("0000777773", "GAMA", []testOwner{director("0000100003"), director("0000100004")}, []testTx{buy("40000", "30"), {"A", "500", "0", "A"}})},
		{4, "0000777774", accepted(4), testForm4("0000777774", "DELT", []testOwner{{cik: "0000100005", name: "Fund", ten: true}}, []testTx{buy("20000", "25")})},
		{5, "0000777775", accepted(5), testForm4("0000777775", "EPSI", []testOwner{director("0000100006")}, []testTx{buy("2000", "25")})},
		{6, "0000777776", accepted(6), testForm4("0000777776", "ZETA", []testOwner{{cik: "0000100007", name: "Ceo", officer: true, title: "CEO"}}, []testTx{{"S", "100000", "40", "D"}})},
		{7, "0000555555", accepted(7), testForm4("0000555555", "TWOC", []testOwner{director("0000100008")}, []testTx{buy("20000", "25")})},
		{8, "0000444444", accepted(8), testForm4("0000444444", "NONE", []testOwner{director("0000100009")}, []testTx{buy("20000", "25")})},
		{9, "0000777779", accepted(9), testForm4("0000777779", "IOTA", []testOwner{{cik: "0000100010", name: "Trust", other: true}}, []testTx{buy("20000", "25")})},
		// The filing names one of its issuer's two tickers, so it qualifies;
		// the day's three cases are already open.
		{10, "0000555555", accepted(10), testForm4("0000555555", "TWOB", []testOwner{director("0000100011")}, []testTx{buy("20000", "25")})},
	}}
	server := httptest.NewServer(loopbacktest.GoClientOnly(edgar))
	defer server.Close()
	client, err := secfilings.NewClientWithOrigins(server.URL, server.URL, secTestUA, nil)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := secfilings.OpenJournal(filepath.Join(t.TempDir(), "sec"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = journal.Close() }()
	clock := &secMarketClock{at: start}
	source := &pacedSource{SecMarketSource: client, clock: clock}
	w, err := NewSecMarketWorker(source, journal)
	if err != nil {
		t.Fatal(err)
	}
	store := storage.NewMemory()

	// Never claim ready before the first poll.
	if r := w.Readiness(clock.Now()); r.Ready || r.Status != "pending" || r.Code != "sec_market_not_polled" {
		t.Fatal(r)
	}
	if err := w.Cycle(ctx, store, clock); err != nil {
		t.Fatal(err)
	}
	if r := w.Readiness(clock.Now()); !r.Ready || r.Code != "sec_market_current" {
		t.Fatal(r)
	}

	outcomes := map[string]secfilings.MarketFiling{}
	for _, f := range w.Filings().Filings {
		outcomes[f.Accession[len(f.Accession)-1:]] = f
	}
	want := map[string]string{"1": "case_opened", "2": "case_opened", "3": "case_opened", "4": "ten_percent_owner_only", "5": "below_threshold",
		"6": "sale_recorded", "7": "multi_ticker_issuer", "8": "unmapped_issuer", "9": "not_insider", "0": "daily_limit"}
	for n, outcome := range want {
		if outcomes[n].Outcome != outcome {
			t.Errorf("filing %s: outcome %q, want %q", n, outcomes[n].Outcome, outcome)
		}
	}
	if outcomes["0"].Symbol != "TWOB" {
		t.Errorf("filing 10 symbol = %q, want TWOB", outcomes["0"].Symbol)
	}
	if q := outcomes["3"].Question; q != "Two directors bought $1.2M of GAMA on the open market. What in the other evidence explains the purchase?" {
		t.Errorf("question = %q", q)
	}
	if q := outcomes["2"].Question; !strings.HasPrefix(q, "An officer (Chief Financial Officer) bought $150K of BETA") {
		t.Errorf("question = %q", q)
	}
	if outcomes["4"].Question != "" || outcomes["6"].Sales != 1 || outcomes["3"].Other != 1 || outcomes["1"].DocumentSHA256 == "" {
		t.Errorf("summaries = %+v", outcomes)
	}

	opened, err := store.SECMarketResearch(ctx)
	if err != nil || len(opened.Records) != SecMarketMaxCasesPerDay {
		t.Fatal(opened, err)
	}
	for _, r := range opened.Records {
		if r.Command.Symbol != "ALFA" && r.Command.Symbol != "BETA" && r.Command.Symbol != "GAMA" {
			t.Errorf("case for %s", r.Command.Symbol)
		}
	}
	// Research input only: no copy observation, follow, decision or action.
	snap, err := store.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range snap.State.Routing.Definitions {
		if d.Owner == routing.OwnedSECMarketSource && d.Behavior != "research" {
			t.Fatal(d)
		}
	}
	history, err := store.SocialHistory(ctx)
	if err != nil || len(history.History) != 0 || len(history.FollowProposals) != 0 || len(history.FollowExecutionIntents) != 0 {
		t.Fatalf("social history touched: %+v %v", history, err)
	}

	// Every request was at least half a second after the one before.
	source.mu.Lock()
	times := append([]time.Time(nil), source.at...)
	source.mu.Unlock()
	if len(times) != 2+2*len(edgar.filings) {
		t.Fatalf("%d requests", len(times))
	}
	for i := 1; i < len(times); i++ {
		if gap := times[i].Sub(times[i-1]); gap < SecMarketRequestInterval {
			t.Fatalf("request %d came %v after the one before", i, gap)
		}
	}
	if names, _ := journal.List("raw-"); len(names) != len(times) {
		t.Fatalf("%d raw responses retained for %d requests", len(names), len(times))
	}

	// A filing already read is not fetched again, and a new large buy the
	// same New York day is over the limit.
	clock.at = clock.at.Add(SecMarketWorkerInterval)
	edgar.mu.Lock()
	edgar.filings = append(edgar.filings, testFiling{10, "0000777780", clock.at.Add(-time.Minute), testForm4("0000777780", "KAPA", []testOwner{director("0000100011")}, []testTx{buy("20000", "25")})})
	edgar.mu.Unlock()
	if err := w.Cycle(ctx, store, clock); err != nil {
		t.Fatal(err)
	}
	if n := edgar.count("form4.xml"); n != 10 {
		t.Fatalf("documents fetched %d times, want once each", n)
	}
	if f := w.Filings().Filings; f[len(f)-1].Outcome != "daily_limit" {
		t.Fatal(f[len(f)-1])
	}

	// The next New York day has room again.
	clock.at = time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	edgar.mu.Lock()
	edgar.filings = append(edgar.filings, testFiling{11, "0000777774", clock.at.Add(-time.Minute), testForm4("0000777774", "DELT", []testOwner{director("0000100012")}, []testTx{buy("20000", "25")})})
	edgar.mu.Unlock()
	if err := w.Cycle(ctx, store, clock); err != nil {
		t.Fatal(err)
	}
	if f := w.Filings().Filings; f[len(f)-1].Outcome != "case_opened" || f[len(f)-1].CaseID == "" {
		t.Fatal(f[len(f)-1])
	}

	// A restarted worker shows what it read before.
	again, err := NewSecMarketWorker(source, journal)
	if err != nil || len(again.Filings().Filings) != 11 {
		t.Fatal(len(again.Filings().Filings), err)
	}
}

func TestSecMarketWorkerStopsWhenEDGARThrottles(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 12, 10, 21, 30, 0, 0, time.UTC)
	edgar := &fakeEDGAR{requests: map[string]int{}, feedCode: http.StatusTooManyRequests, filings: []testFiling{
		{1, "0000777771", start.Add(-time.Minute), testForm4("0000777771", "ALFA", []testOwner{director("0000100001")}, []testTx{buy("10000", "25")})},
	}}
	server := httptest.NewServer(loopbacktest.GoClientOnly(edgar))
	defer server.Close()
	client, err := secfilings.NewClientWithOrigins(server.URL, server.URL, secTestUA, nil)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := secfilings.OpenJournal(filepath.Join(t.TempDir(), "sec"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = journal.Close() }()
	clock := &secMarketClock{at: start}
	w, err := NewSecMarketWorker(client, journal)
	if err != nil {
		t.Fatal(err)
	}
	store := storage.NewMemory()
	if err := w.Cycle(ctx, store, clock); err == nil {
		t.Fatal("a throttled feed passed")
	}
	if r := w.Readiness(clock.Now()); r.Ready || r.Status != "degraded" || r.Code != "connector_unavailable" {
		t.Fatal(r)
	}
	// The throttled answer is retained, and nothing past the feed was asked.
	if names, _ := journal.List("raw-"); len(names) != 2 || edgar.count("index.json") != 0 {
		t.Fatal(names, edgar.requests)
	}
	edgar.mu.Lock()
	edgar.feedCode = 0
	edgar.mu.Unlock()
	if err := w.Cycle(ctx, store, clock); err != nil {
		t.Fatal(err)
	}
	if r := w.Readiness(clock.Now()); !r.Ready {
		t.Fatal(r)
	}
	if r := w.Readiness(clock.Now().Add(time.Hour)); r.Ready || r.Code != "sec_market_stale" {
		t.Fatal(r)
	}
}

func TestSecMarketRoutesAndReadiness(t *testing.T) {
	store := storage.NewMemory()
	clock := &secMarketClock{at: time.Date(2026, 12, 10, 21, 30, 0, 0, time.UTC)}
	get := func(h http.Handler, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	off, err := HandlerWithOptions(store, "", clock, ServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var filings SecMarketFilings
	if rec := get(off, "/v1/sec-market-filings"); rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &filings) != nil || filings.Configured || filings.ThresholdCents != SecMarketPurchaseThresholdCents {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var report domain.ReadinessReport
	if rec := get(off, "/v1/readiness/sec_market_intake"); rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &report) != nil || report.Ready || report.Capabilities["sec_market_intake"].Code != "sec_market_not_configured" {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := get(off, "/v1/sec-market-research"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"capacity":256`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := get(off, "/v1/sec-market-filings?x=1"); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
	journal, err := secfilings.OpenJournal(filepath.Join(t.TempDir(), "sec"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = journal.Close() }()
	w, err := NewSecMarketWorker(&pacedSource{clock: clock}, journal)
	if err != nil {
		t.Fatal(err)
	}
	on, err := HandlerWithOptions(store, "", clock, ServiceOptions{SecMarket: w})
	if err != nil {
		t.Fatal(err)
	}
	if rec := get(on, "/v1/sec-market-filings"); rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &filings) != nil || !filings.Configured {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := get(on, "/v1/readiness/sec_market_intake"); json.Unmarshal(rec.Body.Bytes(), &report) != nil || report.Capabilities["sec_market_intake"].Status != "pending" {
		t.Fatal(rec.Body.String())
	}
}
