package secfilings

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
)

// A hand-written page in the shape EDGAR's current-filings feed uses. The
// filing 0000999999-26-000001 is listed twice: once for its reporting owner
// and once for its issuer.
const testFeed = `<?xml version="1.0" encoding="ISO-8859-1" ?>
<feed xmlns="http://www.w3.org/2005/Atom">
<title>Latest Filings</title>
<entry>
<title>4 - Example Owner (0000888888) (Reporting)</title>
<link rel="alternate" type="text/html" href="https://www.sec.gov/Archives/edgar/data/888888/000099999926000001/0000999999-26-000001-index.htm"/>
<summary type="html"> &lt;b&gt;Filed:&lt;/b&gt; 2026-12-10 &lt;b&gt;AccNo:&lt;/b&gt; 0000999999-26-000001</summary>
<updated>2026-12-10T16:05:12-05:00</updated>
<category scheme="https://www.sec.gov/" label="form type" term="4"/>
<id>urn:tag:sec.gov,2008:accession-number=0000999999-26-000001</id>
</entry>
<entry>
<title>4 - Example Corp (0000777777) (Issuer)</title>
<link rel="alternate" type="text/html" href="https://www.sec.gov/Archives/edgar/data/777777/000099999926000001/0000999999-26-000001-index.htm"/>
<updated>2026-12-10T16:05:12-05:00</updated>
<category scheme="https://www.sec.gov/" label="form type" term="4"/>
<id>urn:tag:sec.gov,2008:accession-number=0000999999-26-000001</id>
</entry>
<entry>
<title>4/A - Other Corp (0000666666) (Issuer)</title>
<link rel="alternate" type="text/html" href="https://www.sec.gov/Archives/edgar/data/666666/000099999926000002/0000999999-26-000002-index.htm"/>
<updated>2026-12-10T15:00:00-05:00</updated>
<category scheme="https://www.sec.gov/" label="form type" term="4/A"/>
<id>urn:tag:sec.gov,2008:accession-number=0000999999-26-000002</id>
</entry>
</feed>`

func TestParseCurrentFilingsMergesFilersAndPrefersTheIssuer(t *testing.T) {
	filings, entries, err := ParseCurrentFilings([]byte(testFeed))
	if err != nil || entries != 3 || len(filings) != 2 {
		t.Fatal(filings, entries, err)
	}
	want := CurrentFiling{Accession: "0000999999-26-000001", Form: "4", FilerCIK: "0000777777", AcceptedAt: time.Date(2026, 12, 10, 21, 5, 12, 0, time.UTC)}
	if filings[0] != want {
		t.Fatalf("first filing = %+v, want %+v", filings[0], want)
	}
	if filings[1].Form != "4/A" || filings[1].FilerCIK != "0000666666" {
		t.Fatal(filings[1])
	}
	// The feed is ISO-8859-1, so a name may carry a byte that is not UTF-8.
	if filings, _, err := ParseCurrentFilings([]byte(strings.Replace(testFeed, "Example Owner", "Jos\xe9 Owner", 1))); err != nil || len(filings) != 2 {
		t.Fatal(filings, err)
	}
	// An empty page is a page, not an error.
	if filings, entries, err := ParseCurrentFilings([]byte(`<feed xmlns="http://www.w3.org/2005/Atom"></feed>`)); err != nil || entries != 0 || len(filings) != 0 {
		t.Fatal(filings, entries, err)
	}
}

func TestParseCurrentFilingsFailsOnAChangedFormat(t *testing.T) {
	for name, body := range map[string]string{
		"not atom":     `{"filings":[]}`,
		"html":         `<html><body>Request Rate Threshold Exceeded</body></html>`,
		"no accession": strings.Replace(testFeed, "accession-number=0000999999-26-000002", "filing=2", 1),
		"no form":      strings.Replace(testFeed, `term="4/A"`, `term=""`, 1),
		"no filer":     strings.Replace(testFeed, "/Archives/edgar/data/666666/", "/cgi-bin/browse-edgar/", 1),
		"no time":      strings.Replace(testFeed, "2026-12-10T15:00:00-05:00", "yesterday", 1),
	} {
		if _, _, err := ParseCurrentFilings([]byte(body)); !errors.Is(err, ErrConnectorUnavailable) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestCurrentFilingsPathAsksForOwnershipReportsOnly(t *testing.T) {
	path, err := CurrentFilingsPath("4", 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(path)
	if err != nil || u.Path != "/cgi-bin/browse-edgar" {
		t.Fatal(path, err)
	}
	q := u.Query()
	if q.Get("action") != "getcurrent" || q.Get("type") != "4" || q.Get("owner") != "only" || q.Get("start") != "100" || q.Get("count") != "100" || q.Get("output") != "atom" {
		t.Fatal(q)
	}
	for _, bad := range [][3]any{{"", 0, 100}, {"4&x=1", 0, 100}, {"4", -1, 100}, {"4", 0, 0}, {"4", 0, 101}} {
		if _, err := CurrentFilingsPath(bad[0].(string), bad[1].(int), bad[2].(int)); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%v: err = %v", bad, err)
		}
	}
}

func TestClientReadsTheFeedAndIssuerTickers(t *testing.T) {
	var asked []string
	server := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RequestURI())
		switch r.URL.Path {
		case "/cgi-bin/browse-edgar":
			_, _ = w.Write([]byte(testFeed))
		case "/files/company_tickers.json":
			_, _ = w.Write([]byte(`{"0":{"cik_str":777777,"ticker":"EXC","title":"Example Corp"},"1":{"cik_str":555555,"ticker":"TWOB","title":"Two Class Inc"},"2":{"cik_str":555555,"ticker":"TWOA","title":"Two Class Inc"},"3":{"cik_str":777777,"ticker":"exc","title":"Example Corp"}}`))
		default:
			http.NotFound(w, r)
		}
	})))
	defer server.Close()
	c, err := NewClientWithOrigins(server.URL, server.URL, testUA, nil)
	if err != nil {
		t.Fatal(err)
	}
	filings, entries, cap, err := c.CurrentFilings(t.Context(), "4", 0, 100)
	if err != nil || len(filings) != 2 || entries != 3 || cap.BodySHA256 == "" || len(cap.Body) == 0 {
		t.Fatal(filings, entries, err)
	}
	tickers, _, err := c.IssuerTickers(t.Context())
	if err != nil || !slices.Equal(tickers["0000777777"], []string{"EXC"}) || !slices.Equal(tickers["0000555555"], []string{"TWOA", "TWOB"}) {
		t.Fatal(tickers, err)
	}
	if len(asked) != 2 || !strings.Contains(asked[0], "owner=only") {
		t.Fatal(asked)
	}
}

const testInsiderForm4 = `<?xml version="1.0"?>
<ownershipDocument>
  <issuer><issuerCik>0000777777</issuerCik><issuerName>Example Corp</issuerName><issuerTradingSymbol>EXC</issuerTradingSymbol></issuer>
  <reportingOwner>
    <reportingOwnerId><rptOwnerCik>0000888888</rptOwnerCik><rptOwnerName>Example Owner</rptOwnerName></reportingOwnerId>
    <reportingOwnerRelationship><isDirector>1</isDirector><isOfficer>true</isOfficer><isTenPercentOwner>0</isTenPercentOwner><officerTitle>Chief Executive Officer</officerTitle></reportingOwnerRelationship>
  </reportingOwner>
  <reportingOwner>
    <reportingOwnerId><rptOwnerCik>0000888889</rptOwnerCik><rptOwnerName>Example Trust</rptOwnerName></reportingOwnerId>
    <reportingOwnerRelationship><isOther>1</isOther></reportingOwnerRelationship>
  </reportingOwner>
  <nonDerivativeTable>
    <nonDerivativeTransaction>
      <transactionDate><value>2026-12-09</value></transactionDate>
      <transactionCoding><transactionCode>P</transactionCode></transactionCoding>
      <transactionAmounts><transactionShares><value>10000</value></transactionShares><transactionPricePerShare><value>12.50</value></transactionPricePerShare><transactionAcquiredDisposedCode><value>A</value></transactionAcquiredDisposedCode></transactionAmounts>
    </nonDerivativeTransaction>
    <nonDerivativeTransaction>
      <transactionDate><value>2026-12-09</value></transactionDate>
      <transactionCoding><transactionCode>P</transactionCode></transactionCoding>
      <transactionAmounts><transactionShares><value>100.5</value></transactionShares><transactionPricePerShare><value>12.50</value></transactionPricePerShare><transactionAcquiredDisposedCode><value>A</value></transactionAcquiredDisposedCode></transactionAmounts>
    </nonDerivativeTransaction>
    <nonDerivativeTransaction>
      <transactionDate><value>2026-12-09</value></transactionDate>
      <transactionCoding><transactionCode>S</transactionCode></transactionCoding>
      <transactionAmounts><transactionShares><value>500</value></transactionShares><transactionPricePerShare><value>13</value></transactionPricePerShare><transactionAcquiredDisposedCode><value>D</value></transactionAcquiredDisposedCode></transactionAmounts>
    </nonDerivativeTransaction>
  </nonDerivativeTable>
</ownershipDocument>`

func TestForm4ReadsOwnerRolesAndTotalsOpenMarketPurchases(t *testing.T) {
	doc, err := ParseForm4([]byte(testInsiderForm4))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.OwnerRoles) != 2 {
		t.Fatal(doc.OwnerRoles)
	}
	ceo, trust := doc.OwnerRoles[0], doc.OwnerRoles[1]
	if !ceo.Director || !ceo.Officer || ceo.TenPercent || ceo.OfficerTitle != "Chief Executive Officer" || !ceo.Insider() {
		t.Fatalf("first owner = %+v", ceo)
	}
	if !trust.Other || trust.Insider() {
		t.Fatalf("second owner = %+v", trust)
	}
	// The fractional purchase cannot be totalled exactly, so it is left out
	// and counted; the sale is not a purchase.
	shares, cents, unread := doc.OpenMarketPurchases()
	if shares != 10000 || cents != 125_000_00 || unread != 1 {
		t.Fatal(shares, cents, unread)
	}
}
