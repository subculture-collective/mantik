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
	"git.subcult.tv/subculture-collective/mantik/internal/secfilings"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// The Go-http-client prefix keeps loopbacktest.GoClientOnly from rejecting
// EDGAR's required custom declared User-Agent as a non-Go client.
const secTestUA = "Go-http-client/2.0 Mantik Research mantik@example.com"

const secTestForm4 = `<?xml version="1.0"?>
<ownershipDocument>
  <issuer><issuerCik>0000320193</issuerCik><issuerName>Apple Inc.</issuerName><issuerTradingSymbol>AAPL</issuerTradingSymbol></issuer>
  <reportingOwner><reportingOwnerId><rptOwnerCik>0001780525</rptOwnerCik><rptOwnerName>Newstead Jennifer</rptOwnerName></reportingOwnerId></reportingOwner>
  <nonDerivativeTable>
    <nonDerivativeTransaction>
      <transactionDate><value>2026-12-01</value></transactionDate>
      <transactionCoding><transactionCode>S</transactionCode></transactionCoding>
      <transactionAmounts>
        <transactionShares><value>2398</value></transactionShares>
        <transactionPricePerShare><value>350.93</value></transactionPricePerShare>
        <transactionAcquiredDisposedCode><value>D</value></transactionAcquiredDisposedCode>
      </transactionAmounts>
      <postTransactionAmounts><sharesOwnedFollowingTransaction><value>20404</value></sharesOwnedFollowingTransaction></postTransactionAmounts>
    </nonDerivativeTransaction>
    <nonDerivativeTransaction>
      <transactionDate><value>2026-11-20</value></transactionDate>
      <transactionCoding><transactionCode>A</transactionCode></transactionCoding>
      <transactionAmounts>
        <transactionShares><value>1000</value></transactionShares>
        <transactionPricePerShare><value>0</value></transactionPricePerShare>
        <transactionAcquiredDisposedCode><value>A</value></transactionAcquiredDisposedCode>
      </transactionAmounts>
      <postTransactionAmounts><sharesOwnedFollowingTransaction><value>22802</value></sharesOwnedFollowingTransaction></postTransactionAmounts>
    </nonDerivativeTransaction>
  </nonDerivativeTable>
</ownershipDocument>`

const secTestForm144 = `<?xml version="1.0" encoding="UTF-8"?>
<edgarSubmission xmlns="http://www.sec.gov/edgar/ownership">
  <formData>
    <issuerInfo>
      <issuerCik>0000320193</issuerCik>
      <issuerName>APPLE INC.</issuerName>
      <nameOfPersonForWhoseAccountTheSecuritiesAreToBeSold>Khan Trust</nameOfPersonForWhoseAccountTheSecuritiesAreToBeSold>
    </issuerInfo>
    <securitiesInformation>
      <noOfUnitsSold>55000</noOfUnitsSold>
      <approxSaleDate>11/27/2026</approxSaleDate>
    </securitiesInformation>
    <noticeSignature><noticeDate>11/27/2026</noticeDate></noticeSignature>
  </formData>
</edgarSubmission>`

const secTestSchedule13D = `<html><body>
<p>Apple Inc.<br>(Name of Issuer)</p>
<table>
<tr><td>November 18, 2026<br>(Date of Event which Requires Filing of this Statement)</td></tr>
<tr><td>1<br>NAMES OF REPORTING PERSONS</td><td>Example Capital LP</td></tr>
<tr><td>2<br>CHECK THE APPROPRIATE BOX IF A<br>MEMBER OF A GROUP</td><td>(a) &#9744; (b) &#9744;</td></tr>
<tr><td>11<br>AGGREGATE AMOUNT BENEFICIALLY<br>OWNED BY EACH REPORTING PERSON</td><td>1,500,000</td></tr>
<tr><td>13<br>PERCENT OF CLASS REPRESENTED BY<br>AMOUNT IN ROW (11)</td><td>0.01%</td></tr>
</table>
</body></html>`

const secTestSchedule13G = `<?xml version="1.0" encoding="UTF-8"?>
<edgarSubmission xmlns="http://www.sec.gov/edgar/schedule13g">
  <formData>
    <coverPageHeader>
      <eventDateRequiresFilingThisStatement>10/31/2026</eventDateRequiresFilingThisStatement>
      <issuerInfo>
        <issuerCik>0000320193</issuerCik>
        <issuerName>Apple Inc</issuerName>
      </issuerInfo>
    </coverPageHeader>
    <coverPageHeaderReportingPersonDetails>
      <reportingPersonName>Example Passive LP</reportingPersonName>
      <reportingPersonBeneficiallyOwnedAggregateNumberOfShares>2500000</reportingPersonBeneficiallyOwnedAggregateNumberOfShares>
      <classPercent>0.02</classPercent>
    </coverPageHeaderReportingPersonDetails>
  </formData>
</edgarSubmission>`

const secTestForm13FCover = `<?xml version="1.0"?>
<edgarSubmission xmlns="http://www.sec.gov/edgar/thirteenffiler">
  <headerData><filerInfo><periodOfReport>09-30-2026</periodOfReport></filerInfo></headerData>
  <formData><coverPage>
    <reportCalendarOrQuarter>09-30-2026</reportCalendarOrQuarter>
    <filingManager><name>Berkshire Hathaway Inc</name></filingManager>
  </coverPage></formData>
</edgarSubmission>`

const secTestInformationTable = `<?xml version="1.0"?>
<informationTable xmlns="http://www.sec.gov/edgar/thirteenffiler">
  <infoTable><nameOfIssuer>APPLE INC</nameOfIssuer><cusip>037833100</cusip><value>300000</value><shrsOrPrnAmt><sshPrnamt>1000</sshPrnamt><sshPrnamtType>SH</sshPrnamtType></shrsOrPrnAmt></infoTable>
  <infoTable><nameOfIssuer>APPLE INC</nameOfIssuer><cusip>037833100</cusip><value>150000</value><shrsOrPrnAmt><sshPrnamt>500</sshPrnamt><sshPrnamtType>SH</sshPrnamtType></shrsOrPrnAmt></infoTable>
  <infoTable><nameOfIssuer>APPLE INC</nameOfIssuer><cusip>037833100</cusip><value>999000</value><shrsOrPrnAmt><sshPrnamt>999</sshPrnamt><sshPrnamtType>SH</sshPrnamtType></shrsOrPrnAmt><putCall>Call</putCall></infoTable>
  <infoTable><nameOfIssuer>COCA COLA CO</nameOfIssuer><cusip>191216100</cusip><value>140000</value><shrsOrPrnAmt><sshPrnamt>2000</sshPrnamt><sshPrnamtType>SH</sshPrnamtType></shrsOrPrnAmt></infoTable>
  <infoTable><nameOfIssuer>ALLY FINL INC</nameOfIssuer><cusip>02005N100</cusip><value>21000</value><shrsOrPrnAmt><sshPrnamt>700</sshPrnamt><sshPrnamtType>SH</sshPrnamtType></shrsOrPrnAmt></infoTable>
</informationTable>`

func secSubmissionsJSON(cik, name, ticker string, accessions, forms, filingDates, primaryDocs []string) string {
	quote := func(items []string) string {
		parts := make([]string, len(items))
		for i, s := range items {
			parts[i] = fmt.Sprintf("%q", s)
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	empty := make([]string, len(accessions))
	tickers := "[]"
	if ticker != "" {
		tickers = fmt.Sprintf("[%q]", ticker)
	}
	return fmt.Sprintf(`{"cik":%q,"name":%q,"tickers":%s,"filings":{"recent":{`+
		`"accessionNumber":%s,"form":%s,"filingDate":%s,"reportDate":%s,"acceptanceDateTime":%s,"primaryDocument":%s}}}`,
		cik, name, tickers, quote(accessions), quote(forms), quote(filingDates), quote(empty), quote(empty), quote(primaryDocs))
}

func TestSecCopyWorkerIntakeLinkingAndDedup(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	createdAt := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	insiderCIK := "0001780525"
	issuerCIK := "0000320193"

	edgar := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/submissions/CIK0001780525.json":
			_, _ = w.Write([]byte(secSubmissionsJSON(insiderCIK, "Newstead Jennifer", "", []string{"0001140361-26-046868"}, []string{"4"}, []string{"2026-12-03"}, []string{"xslF345X06/form4.xml"})))
		case "/submissions/CIK0000320193.json":
			_, _ = w.Write([]byte(secSubmissionsJSON(issuerCIK, "Apple Inc.", "AAPL", []string{"0001950047-26-011560", "0001193125-26-999999", "0000315066-26-002692"}, []string{"144", "SC 13D", "SCHEDULE 13G/A"}, []string{"2026-11-27", "2026-11-20", "2026-11-05"}, []string{"xsl144X01/primary_doc.xml", "dtest13d.htm", "xslSCHEDULE_13G_X02/primary_doc.xml"})))
		case "/Archives/edgar/data/1780525/000114036126046868/form4.xml":
			_, _ = w.Write([]byte(secTestForm4))
		case "/Archives/edgar/data/320193/000195004726011560/primary_doc.xml":
			_, _ = w.Write([]byte(secTestForm144))
		case "/Archives/edgar/data/320193/000119312526999999/dtest13d.htm":
			_, _ = w.Write([]byte(secTestSchedule13D))
		case "/Archives/edgar/data/320193/000031506626002692/primary_doc.xml":
			_, _ = w.Write([]byte(secTestSchedule13G))
		case "/submissions/CIK0001067983.json":
			_, _ = w.Write([]byte(secSubmissionsJSON("0001067983", "BERKSHIRE HATHAWAY INC", "", []string{"0001193125-26-463399"}, []string{"13F-HR"}, []string{"2026-11-16"}, []string{"xslForm13F_X02/primary_doc.xml"})))
		case "/Archives/edgar/data/1067983/000119312526463399/primary_doc.xml":
			_, _ = w.Write([]byte(secTestForm13FCover))
		case "/Archives/edgar/data/1067983/000119312526463399/index.json":
			_, _ = w.Write([]byte(`{"directory":{"item":[{"name":"primary_doc.xml"},{"name":"60471.xml"},{"name":"0001193125-26-463399-index.html"}]}}`))
		case "/Archives/edgar/data/1067983/000119312526463399/60471.xml":
			_, _ = w.Write([]byte(secTestInformationTable))
		case "/files/company_tickers.json":
			_, _ = w.Write([]byte(`{"0":{"cik_str":320193,"ticker":"AAPL","title":"Apple Inc."},"1":{"cik_str":2212,"ticker":"KO","title":"Coca-Cola Company"},"2":{"cik_str":1393438,"ticker":"ALLY","title":"Ally Financial Inc."},"3":{"cik_str":1160870,"ticker":"GOOGL","title":"Alphabet Inc."},"4":{"cik_str":1652044,"ticker":"GOOG","title":"Alphabet Inc."}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})))
	defer edgar.Close()

	store := storage.NewMemory()
	hist, err := store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	owner := hist.ReceiverID
	createWatch := func(id, provider, account string, at time.Time) {
		t.Helper()
		cmd := socialwatch.PolicyCommand{
			ID: "create-" + id, ReceiverID: owner,
			Policy: socialwatch.Policy{
				ID: id, Provider: provider, AccountID: account,
				Symbols: []string{"AAPL"}, Behavior: "research",
				MaxObservationDelaySeconds: 86400, Enabled: true,
			},
		}
		if _, err := store.ApplySocialCommand(ctx, socialwatch.Command{Policy: &cmd}, func() time.Time { return at }); err != nil {
			t.Fatal(err)
		}
	}
	createWatch("sec-insider", "sec-edgar", insiderCIK, createdAt)
	createWatch("sec-issuer", "sec-edgar", issuerCIK, createdAt)
	{
		cmd := socialwatch.PolicyCommand{
			ID: "create-sec-manager", ReceiverID: owner,
			Policy: socialwatch.Policy{
				ID: "sec-manager", Provider: "sec-edgar", AccountID: "0001067983",
				Symbols: []string{"AAPL", "KO"}, Behavior: "research",
				MaxObservationDelaySeconds: 86400, Enabled: true,
			},
		}
		if _, err := store.ApplySocialCommand(ctx, socialwatch.Command{Policy: &cmd}, func() time.Time { return createdAt }); err != nil {
			t.Fatal(err)
		}
	}

	// Retained Bluesky announcement about the same issuer, inside the
	// candidate-link window before the Form 4 transaction date.
	aliceDID := "did:plc:alice1111111111111111111"
	announcePost := "at://" + aliceDID + "/app.bsky.feed.post/3n464announce1"
	createWatch("bsky-alice", "bluesky", aliceDID, time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC))
	announceAt := time.Date(2026, 11, 30, 14, 0, 0, 0, time.UTC)
	announceOriginal := socialwatch.Original{
		Schema:     "mantik-social-recording-v1",
		Source:     socialwatch.SourceRef{Provider: "bluesky", AccountID: aliceDID, PostID: announcePost},
		Revision:   1,
		Kind:       "post",
		OccurredAt: announceAt,
		ObservedAt: announceAt.Add(time.Minute),
		Text:       "AAPL insider selling ahead of filing",
		Symbols:    []string{"AAPL"},
	}
	rawAnnounce, err := json.Marshal(announceOriginal)
	if err != nil {
		t.Fatal(err)
	}
	policies, err := store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var alicePolicySHA string
	for _, w := range policies.Watches {
		if w.Policy.Command.Policy.ID == "bsky-alice" {
			alicePolicySHA = w.Policy.SHA256
		}
	}
	announceCmd := socialwatch.CaptureCommand{
		ID: "announce-cap-1", ReceiverID: owner, WatchID: "bsky-alice", PolicySHA256: alicePolicySHA,
		EvidenceClass: "recorded_social_unqualified",
		Original:      string(rawAnnounce), OriginalSHA256: workerplan.Digest(rawAnnounce),
	}
	if _, err := store.ApplySocialCommand(ctx, socialwatch.Command{Capture: &announceCmd}, func() time.Time { return announceAt.Add(5 * time.Minute) }); err != nil {
		t.Fatal(err)
	}

	client, err := secfilings.NewClientWithOrigins(edgar.URL, edgar.URL, secTestUA, nil)
	if err != nil {
		t.Fatal(err)
	}
	j, err := secfilings.OpenJournal(filepath.Join(t.TempDir(), "sec-intake"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()
	worker, err := NewSecCopyWorker(client, j)
	if err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock(at)
	handler, err := HandlerWithOptions(store, "test-token", clock, ServiceOptions{SecCopy: worker})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(loopbacktest.GoClientOnly(handler))
	defer srv.Close()

	if err := worker.Cycle(ctx, store, at); err != nil {
		t.Fatal(err)
	}

	cat, err := store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var fill, claimed *socialwatch.CaptureRecord
	var holdings []*socialwatch.CaptureRecord
	copyCount := 0
	for i := range cat.History {
		c := cat.History[i].Capture
		if c == nil || c.Source.Activity == nil {
			continue
		}
		copyCount++
		if c.ExecutionAvailable || c.IndependentEvidenceCredit || c.QualificationCredit {
			t.Fatalf("unexpected authority flag on copy capture: %+v", c)
		}
		if c.Copy == nil || c.Copy.ProviderObservationVerified || c.Copy.FinancialEffectAvailable {
			t.Fatalf("unexpected copy observation flags: %+v", c.Copy)
		}
		switch c.Source.Activity.Kind {
		case "observed_fill":
			fill = c
		case "observed_holding":
			holdings = append(holdings, c)
		case "claimed_trade":
			claimed = c
		}
	}
	if copyCount != 7 || fill == nil || len(holdings) != 5 || claimed == nil {
		t.Fatalf("expected fill+5 holdings+claimed captures, got %d (fill=%v holdings=%d claimed=%v)", copyCount, fill != nil, len(holdings), claimed != nil)
	}
	if fill.Source.Activity.State != "reported" || fill.Source.Activity.Side != "sell" || fill.Source.Activity.QuantityUnits != 2398 || fill.Source.Activity.PriceCents != 35093 {
		t.Fatalf("fill activity = %+v", fill.Source.Activity)
	}
	if fill.Source.Activity.Announcement == nil || fill.Source.Activity.Announcement.PostID != announcePost {
		t.Fatalf("expected candidate announcement link on fill, got %+v", fill.Source.Activity.Announcement)
	}
	if fill.Copy.AnnouncementStatus != "retained_reference_not_verified_correlation" || fill.Copy.AnnouncementCorrelationVerified {
		t.Fatalf("expected unverified-correlation announcement status, got %+v", fill.Copy)
	}
	holdingByQty := map[int64]*socialwatch.CaptureRecord{}
	for _, h := range holdings {
		holdingByQty[h.Source.Activity.QuantityUnits] = h
	}
	form4Holding := holdingByQty[20404]
	holding13D := holdingByQty[1500000]
	holding13G := holdingByQty[2500000]
	holding13FApple := holdingByQty[1500]
	holding13FKO := holdingByQty[2000]
	if form4Holding == nil || form4Holding.Source.Activity.Side != "long" || form4Holding.Source.Activity.PriceCents != 0 {
		t.Fatalf("form4 holding activity = %+v", form4Holding)
	}
	if holding13D == nil || holding13D.Source.Activity.Side != "long" || holding13D.Source.Activity.PriceCents != 0 || !strings.Contains(holding13D.Source.Text, "Schedule 13D") || !strings.Contains(holding13D.Source.Text, "Example Capital LP") {
		t.Fatalf("13D holding activity = %+v", holding13D)
	}
	if holding13G == nil || holding13G.Source.Activity.Side != "long" || holding13G.Source.Activity.PriceCents != 0 || !strings.Contains(holding13G.Source.Text, "Schedule 13G") || !strings.Contains(holding13G.Source.Text, "Example Passive LP") {
		t.Fatalf("13G holding activity = %+v", holding13G)
	}
	if holding13FApple == nil || holding13FApple.Source.Activity.Symbol != "AAPL" || !strings.Contains(holding13FApple.Source.Text, "Berkshire Hathaway Inc") {
		t.Fatalf("13F AAPL holding activity = %+v", holding13FApple)
	}
	if holding13FKO == nil || holding13FKO.Source.Activity.Symbol != "KO" {
		t.Fatalf("13F KO holding activity = %+v", holding13FKO)
	}
	if form4Holding.Source.Activity.MappingVersion != "sec-edgar-form4-v1" || holding13D.Source.Activity.MappingVersion != "sec-edgar-schedule13d-v1" || holding13G.Source.Activity.MappingVersion != "sec-edgar-schedule13g-v1" || holding13FApple.Source.Activity.MappingVersion != "sec-edgar-form13f-name-v1" {
		t.Fatalf("mapping versions = %q / %q / %q / %q", form4Holding.Source.Activity.MappingVersion, holding13D.Source.Activity.MappingVersion, holding13G.Source.Activity.MappingVersion, holding13FApple.Source.Activity.MappingVersion)
	}
	if claimed.Source.Activity.State != "declared" || claimed.Source.Activity.Side != "sell" || claimed.Source.Activity.QuantityUnits != 55000 || claimed.Source.Source.PostID == "" {
		t.Fatalf("claimed activity = %+v source=%+v", claimed.Source.Activity, claimed.Source.Source)
	}
	if len(cat.ResearchRequests) != 0 {
		t.Fatalf("copy intake must not queue research at capture time, got %d requests", len(cat.ResearchRequests))
	}

	// Watch view + readiness reflect verified intake without dispatch.
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/social-watches/sec-insider", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var watch socialwatch.WatchView
	if err := json.NewDecoder(res.Body).Decode(&watch); err != nil {
		res.Body.Close()
		t.Fatal(err)
	}
	res.Body.Close()
	if watch.ConnectorStatus != "connector_active" || !watch.ProviderAccessVerified || watch.DispatchAvailable || watch.ConnectorHandle != "Newstead Jennifer" {
		t.Fatalf("unexpected watch view: %+v", watch)
	}
	readyReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/readyz?scope="+SecCopyWorkerCapability, nil)
	readyReq.Header.Set("Authorization", "Bearer test-token")
	readyRes, err := http.DefaultClient.Do(readyReq)
	if err != nil {
		t.Fatal(err)
	}
	defer readyRes.Body.Close()
	var rep domain.ReadinessReport
	if err := json.NewDecoder(readyRes.Body).Decode(&rep); err != nil {
		t.Fatal(err)
	}
	if readyRes.StatusCode != 200 || !rep.Ready || rep.Capabilities[SecCopyWorkerCapability].Code != "sec_copy_current" {
		t.Fatalf("readiness = %d %+v", readyRes.StatusCode, rep)
	}

	// Second cycle: filing markers deduplicate, no new captures.
	if err := worker.Cycle(ctx, store, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	cat2, err := store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	count2 := 0
	for _, e := range cat2.History {
		if e.Capture != nil && e.Capture.Source.Activity != nil {
			count2++
		}
	}
	if count2 != 7 {
		t.Fatalf("expected deduplicated copy captures to stay at 7, got %d", count2)
	}
}

func TestSecCopyWorkerScopedFailuresAndReconnect(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	okCIK := "0000320193"
	badCIK := "0001780525"

	var mu sync.Mutex
	badMode := "mismatch"
	edgar := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		mode := badMode
		mu.Unlock()
		switch r.URL.Path {
		case "/submissions/CIK0000320193.json":
			_, _ = w.Write([]byte(secSubmissionsJSON(okCIK, "Apple Inc.", "AAPL", nil, nil, nil, nil)))
		case "/submissions/CIK0001780525.json":
			switch mode {
			case "mismatch":
				_, _ = w.Write([]byte(secSubmissionsJSON("0000789019", "Someone Else", "", nil, nil, nil, nil)))
			case "missing":
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"No such company"}`))
			default:
				_, _ = w.Write([]byte(secSubmissionsJSON(badCIK, "Recovered Person", "", nil, nil, nil, nil)))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})))
	defer edgar.Close()

	store := storage.NewMemory()
	hist, err := store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{"sec-ok", okCIK}, {"sec-bad", badCIK}} {
		cmd := socialwatch.PolicyCommand{
			ID: "create-" + pair[0], ReceiverID: hist.ReceiverID,
			Policy: socialwatch.Policy{
				ID: pair[0], Provider: "sec-edgar", AccountID: pair[1],
				Symbols: []string{"AAPL"}, Behavior: "research",
				MaxObservationDelaySeconds: 86400, Enabled: true,
			},
		}
		if _, err := store.ApplySocialCommand(ctx, socialwatch.Command{Policy: &cmd}, func() time.Time { return at.Add(-time.Hour) }); err != nil {
			t.Fatal(err)
		}
	}
	client, err := secfilings.NewClientWithOrigins(edgar.URL, edgar.URL, secTestUA, nil)
	if err != nil {
		t.Fatal(err)
	}
	j, err := secfilings.OpenJournal(filepath.Join(t.TempDir(), "sec-scoped"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()
	worker, err := NewSecCopyWorker(client, j)
	if err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock(at)
	handler, err := HandlerWithOptions(store, "test-token", clock, ServiceOptions{SecCopy: worker})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(loopbacktest.GoClientOnly(handler))
	defer srv.Close()

	checkReady := func(wantCode int, wantReady bool, wantReason string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/readyz?scope="+SecCopyWorkerCapability, nil)
		req.Header.Set("Authorization", "Bearer test-token")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var rep domain.ReadinessReport
		if err := json.NewDecoder(res.Body).Decode(&rep); err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != wantCode || rep.Ready != wantReady || rep.Capabilities[SecCopyWorkerCapability].Code != wantReason {
			t.Fatalf("status=%d report=%+v", res.StatusCode, rep)
		}
	}

	if err := worker.Cycle(ctx, store, at); err == nil {
		t.Fatal("expected identity mismatch error")
	}
	checkReady(http.StatusServiceUnavailable, false, "account_identity_mismatch")

	mu.Lock()
	badMode = "missing"
	mu.Unlock()
	clock.mu.Lock()
	clock.at = at.Add(10 * time.Second)
	clock.mu.Unlock()
	if err := worker.Cycle(ctx, store, at.Add(10*time.Second)); err == nil {
		t.Fatal("expected account unavailable error")
	}
	checkReady(http.StatusServiceUnavailable, false, "account_unavailable")

	mu.Lock()
	badMode = "ok"
	mu.Unlock()
	clock.mu.Lock()
	clock.at = at.Add(20 * time.Second)
	clock.mu.Unlock()
	if err := worker.Cycle(ctx, store, at.Add(20*time.Second)); err != nil {
		t.Fatalf("expected recovery, got %v", err)
	}
	checkReady(http.StatusOK, true, "sec_copy_current")
}

const secTestSchedule13DXML = `<?xml version="1.0" encoding="UTF-8"?>
<edgarSubmission xmlns="http://www.sec.gov/edgar/schedule13D">
  <formData>
    <coverPageHeader>
      <dateOfEvent>11/16/2026</dateOfEvent>
      <issuerInfo><issuerCIK>0000320193</issuerCIK><issuerName>Apple Inc.</issuerName></issuerInfo>
    </coverPageHeader>
    <reportingPersons>
      <reportingPersonInfo>
        <reportingPersonName>Example Activist LP</reportingPersonName>
        <aggregateAmountOwned>3000000.00</aggregateAmountOwned>
        <percentOfClass>0.02</percentOfClass>
      </reportingPersonInfo>
    </reportingPersons>
  </formData>
</edgarSubmission>`

func TestSecCopyWorkerStructuredSchedule13D(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	cik := "0000320193"
	accessions := []string{"0000000000-26-000001", "0000000000-26-000002", "0000000000-26-000003", "0000000000-26-000004"}
	docs := map[string]string{
		"/Archives/edgar/data/320193/000000000026000001/primary_doc.xml": secTestSchedule13DXML,
		"/Archives/edgar/data/320193/000000000026000002/primary_doc.xml": strings.Replace(secTestSchedule13DXML, "3000000.00", "3500000", 1),
		// Filed about another company, so not this watch's holding.
		"/Archives/edgar/data/320193/000000000026000003/primary_doc.xml": strings.Replace(secTestSchedule13DXML, "<issuerCIK>0000320193", "<issuerCIK>0000789019", 1),
		"/Archives/edgar/data/320193/000000000026000004/primary_doc.xml": secTestSchedule13D,
	}
	var mu sync.Mutex
	fetched := map[string]int{}
	edgar := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/submissions/CIK0000320193.json" {
			primary := "xslSCHEDULE_13D_X01/primary_doc.xml"
			_, _ = w.Write([]byte(secSubmissionsJSON(cik, "Apple Inc.", "AAPL", accessions,
				[]string{"SCHEDULE 13D", "SCHEDULE 13D/A", "SCHEDULE 13D", "SCHEDULE 13D"},
				[]string{"2026-12-01", "2026-12-02", "2026-12-02", "2026-12-02"},
				[]string{primary, primary, primary, primary})))
			return
		}
		doc, ok := docs[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		mu.Lock()
		fetched[r.URL.Path]++
		mu.Unlock()
		_, _ = w.Write([]byte(doc))
	})))
	defer edgar.Close()

	store := storage.NewMemory()
	hist, err := store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cmd := socialwatch.PolicyCommand{ID: "create-watch", ReceiverID: hist.ReceiverID, Policy: socialwatch.Policy{
		ID: "watch", Provider: "sec-edgar", AccountID: cik, Symbols: []string{"AAPL"},
		Behavior: "research", MaxObservationDelaySeconds: 86400, Enabled: true,
	}}
	if _, err := store.ApplySocialCommand(ctx, socialwatch.Command{Policy: &cmd}, func() time.Time { return at.AddDate(0, 0, -1) }); err != nil {
		t.Fatal(err)
	}
	client, err := secfilings.NewClientWithOrigins(edgar.URL, edgar.URL, secTestUA, nil)
	if err != nil {
		t.Fatal(err)
	}
	j, err := secfilings.OpenJournal(filepath.Join(t.TempDir(), "sec-intake"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()
	worker, err := NewSecCopyWorker(client, j)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if err := worker.Cycle(ctx, store, at.Add(time.Duration(i)*SecCopyWorkerInterval)); err != nil {
			t.Fatal(err)
		}
	}

	hist, err = store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, e := range hist.History {
		if e.Capture == nil {
			continue
		}
		s := e.Capture.Source
		if !e.Capture.SourceAccepted || s.Activity.Kind != "observed_holding" || s.Activity.State != "snapshot" || s.Activity.Side != "long" ||
			s.Activity.MappingVersion != "sec-edgar-schedule13d-xml-v1" || !s.OccurredAt.Equal(time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)) ||
			!strings.Contains(s.Text, "Example Activist LP") || !strings.Contains(s.Text, "(0.02% of class)") {
			t.Fatalf("capture = %+v", e.Capture)
		}
		got[s.Source.PostID] = s.Activity.QuantityUnits
	}
	if len(got) != 2 || got[accessions[0]+"-h1"] != 3000000 || got[accessions[1]+"-h1"] != 3500000 {
		t.Fatalf("holdings = %v", got)
	}
	for path := range docs {
		if fetched[path] != 1 {
			t.Fatalf("%s fetched %d times", path, fetched[path])
		}
	}
	markers := (&secDefectFixture{t: t, j: j}).markers()
	failures := 0
	for _, m := range markers {
		if m.Failure != "" {
			failures++
			if m.Accession != accessions[3] {
				t.Fatalf("unexpected failure marker %+v", m)
			}
		}
	}
	if len(markers) != 4 || failures != 1 {
		t.Fatalf("markers = %+v", markers)
	}
}
