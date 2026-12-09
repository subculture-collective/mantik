package secfilings

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
)

// EDGAR requires a custom declared User-Agent, which loopbacktest.GoClientOnly
// would 404 as a non-Go client; the Go-http-client prefix keeps Go's test
// guard while still carrying the declared identity EDGAR requires.
const testUA = "Go-http-client/2.0 Mantik Research mantik@example.com"

func TestValidationAndOrigins(t *testing.T) {
	for in, want := range map[string]string{"320193": "0000320193", "0000320193": "0000320193", " 1780525 ": "0001780525"} {
		got, ok := NormalizeCIK(in)
		if !ok || got != want {
			t.Fatalf("NormalizeCIK(%q) = %q,%v want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "abc", "12345678901", "12-34", "000032019X"} {
		if _, ok := NormalizeCIK(bad); ok {
			t.Fatalf("expected invalid CIK %q", bad)
		}
	}
	if !ValidCIK("0000320193") || ValidCIK("320193") {
		t.Fatal("ValidCIK must require the padded form")
	}
	if !ValidUserAgent(testUA) || ValidUserAgent("") || ValidUserAgent("nospaces") || ValidUserAgent("Name no-contact") || ValidUserAgent("Name a@b.c\nInjected: x") {
		t.Fatal("user-agent validation mismatch")
	}
	for _, origin := range []string{"http://example.com", "ftp://example.com", "https://user@example.com", "https://example.com/path?x=1"} {
		if _, err := NewClientWithOrigins(origin, "", testUA, nil); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for submissions origin %q, got %v", origin, err)
		}
	}
	if _, err := NewClientWithOrigins("", "", testUA, nil); err != nil {
		t.Fatalf("empty origins should keep production defaults, got %v", err)
	}
	if _, err := NewClient(""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty user agent, got %v", err)
	}
	doc, err := DocumentPath("320193", "0001140361-26-046868", "xslF345X06/form4.xml")
	if err != nil || doc != "/Archives/edgar/data/320193/000114036126046868/form4.xml" {
		t.Fatalf("xsl document path = %q, %v", doc, err)
	}
	if _, err := DocumentPath("320193", "0001140361-26-046868", "../secret.xml"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected traversal rejection, got %v", err)
	}
	if _, err := DocumentPath("320193", "not-an-accession", "form4.xml"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected accession rejection, got %v", err)
	}
}

const sampleSubmissions = `{"cik":"0000320193","name":"Apple Inc.","tickers":["AAPL"],` +
	`"filings":{"recent":{"accessionNumber":["0001140361-26-046868","0001950047-26-011560"],` +
	`"form":["4","144"],"filingDate":["2026-12-03","2026-11-27"],"reportDate":["2026-12-01",""],` +
	`"acceptanceDateTime":["2026-12-03T21:05:00Z","2026-11-27T22:10:00Z"],` +
	`"primaryDocument":["xslF345X06/form4.xml","xsl144X01/primary_doc.xml"]}}}`

func TestClientSubmissionsDocumentAndTicker(t *testing.T) {
	mode := "ok"
	srv := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != testUA {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch {
		case r.URL.Path == "/submissions/CIK0000320193.json":
			switch mode {
			case "mismatch":
				_, _ = w.Write([]byte(strings.Replace(sampleSubmissions, `"cik":"0000320193"`, `"cik":"0000789019"`, 1)))
			case "missing":
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"No such company"}`))
			case "ragged":
				_, _ = w.Write([]byte(`{"cik":"0000320193","name":"Apple Inc.","tickers":["AAPL"],"filings":{"recent":{"accessionNumber":["0001140361-26-046868"],"form":[]}}}`))
			default:
				_, _ = w.Write([]byte(sampleSubmissions))
			}
		case strings.HasPrefix(r.URL.Path, "/Archives/edgar/data/320193/000114036126046868/"):
			if r.URL.Path != "/Archives/edgar/data/320193/000114036126046868/form4.xml" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`<ownershipDocument/>`))
		case r.URL.Path == "/files/company_tickers.json":
			_, _ = w.Write([]byte(`{"0":{"cik_str":320193,"ticker":"AAPL","title":"Apple Inc."},"1":{"cik_str":1780525,"ticker":"ZZZZ","title":"Example Holdings"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})))
	defer srv.Close()

	client, err := NewClientWithOrigins(srv.URL, srv.URL, testUA, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	subs, err := client.GetSubmissions(ctx, "320193")
	if err != nil || subs.Submissions.CIK != "0000320193" || len(subs.Submissions.Filings) != 2 || subs.Submissions.Tickers[0] != "AAPL" {
		t.Fatalf("submissions = %+v, %v", subs.Submissions, err)
	}
	if subs.Submissions.Filings[0].Form != "4" || subs.Submissions.Filings[0].Accession != "0001140361-26-046868" {
		t.Fatalf("first filing = %+v", subs.Submissions.Filings[0])
	}
	doc, err := client.GetDocument(ctx, "0000320193", "0001140361-26-046868", "xslF345X06/form4.xml")
	if err != nil || !strings.Contains(string(doc.Body), "ownershipDocument") {
		t.Fatalf("document = %q, %v", doc.Body, err)
	}
	res, _, err := client.LookupTicker(ctx, "aapl")
	if err != nil || res.CIK != "0000320193" || res.Name != "Apple Inc." {
		t.Fatalf("ticker resolution = %+v, %v", res, err)
	}
	if _, _, err := client.LookupTicker(ctx, "NOPE"); !errors.Is(err, ErrFilingUnavailable) {
		t.Fatalf("expected ErrFilingUnavailable for unknown ticker, got %v", err)
	}

	mode = "mismatch"
	if _, err := client.GetSubmissions(ctx, "0000320193"); !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("expected ErrIdentityMismatch, got %v", err)
	}
	mode = "missing"
	if _, err := client.GetSubmissions(ctx, "0000320193"); !errors.Is(err, ErrFilingUnavailable) {
		t.Fatalf("expected ErrFilingUnavailable, got %v", err)
	}
	mode = "ragged"
	if _, err := client.GetSubmissions(ctx, "0000320193"); !errors.Is(err, ErrConnectorUnavailable) {
		t.Fatalf("expected ErrConnectorUnavailable for ragged arrays, got %v", err)
	}
	mode = "ok"
	if _, err := client.GetSubmissions(ctx, "bad"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
}
