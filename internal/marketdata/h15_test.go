package marketdata

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// h15Message is an invented H.15 release in the Board's SDMX compact layout.
// No value in it is a real rate.
func h15Message(series string) string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="no"?>
<message:MessageGroup xmlns:message="http://www.SDMX.org/resources/SDMXML/schemas/v1_0/message" xmlns:common="http://www.SDMX.org/resources/SDMXML/schemas/v1_0/common" xmlns:frb="http://www.federalreserve.gov/structure/compact/common">
  <message:Header>
    <message:ID>H15</message:ID>
    <message:Prepared>2026-12-04T21:15:00Z</message:Prepared>
  </message:Header>
  <frb:DataSet id="H15" xmlns:kf="http://www.federalreserve.gov/structure/compact/H15_H15">
    <kf:Series SERIES_NAME="RIFSGFSM03_N.WF" FREQ="20" INSTRUMENT="TB" MATURITY="M3" UNIT="Percent:_Per_Year" UNIT_MULT="1" CURRENCY="NA">
      <frb:Obs OBS_STATUS="NC" OBS_VALUE="x" TIME_PERIOD="2025-01-03" />
    </kf:Series>
` + series + `
  </frb:DataSet>
  <frb:DataSet id="discontinued" xmlns:kf="http://www.federalreserve.gov/structure/compact/H15_discontinued">
    <kf:Series SERIES_NAME="RIFSPFF_N.B" FREQ="9" INSTRUMENT="FF" MATURITY="O" UNIT="Percent:_Per_Year" UNIT_MULT="1" CURRENCY="NA">
      <frb:Obs OBS_STATUS="A" OBS_VALUE="1.01" TIME_PERIOD="2025-01-02" />
    </kf:Series>
  </frb:DataSet>
</message:MessageGroup>
`
}

const h15Open = `<kf:Series SERIES_NAME="RIFSGFSM03_N.B" FREQ="9" INSTRUMENT="TB" MATURITY="M3" UNIT="Percent:_Per_Year" UNIT_MULT="1" CURRENCY="NA">
      <frb:Annotations>
        <common:Annotation>
          <common:AnnotationType>Short Description</common:AnnotationType>
          <common:AnnotationText>Invented test series</common:AnnotationText>
        </common:Annotation>
      </frb:Annotations>
`

func h15Series(obs ...string) string {
	return h15Open + strings.Join(obs, "\n") + "\n    </kf:Series>"
}

func h15Obs(date, status, value string) string {
	return `      <frb:Obs OBS_STATUS="` + status + `" OBS_VALUE="` + value + `" TIME_PERIOD="` + date + `" />`
}

var h15Valid = h15Message(h15Series(
	h15Obs("2024-12-31", "A", "1.25"),
	h15Obs("2025-01-01", "ND", "-9999"),
	h15Obs("2025-01-02", "A", "1.50"),
	h15Obs("2025-01-03", "A", "1.75"),
	h15Obs("2025-01-06", "NA", "-9999"),
))

type h15Member struct {
	name, body string
	store      bool
}

func h15Zip(t testing.TB, members ...h15Member) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, m := range members {
		h := &zip.FileHeader{Name: m.name, Method: zip.Deflate}
		if m.store {
			h.Method = zip.Store
		}
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(m.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func h15Release(t testing.TB, message string) []byte {
	return h15Zip(t, h15Member{name: "H15_H15.xsd", body: "<xs:schema/>"}, h15Member{name: H15DataMember, body: message}, h15Member{name: "H15_struct.xml", body: "<message:Structure/>"})
}

func TestBoardFetchIsOneKeylessGetAndRetainsTheExactRelease(t *testing.T) {
	release := h15Release(t, h15Valid)
	var calls atomic.Int32
	srv := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != H15XMLPath || r.URL.RawQuery != "" || r.Header.Get("User-Agent") != BoardUserAgent || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/x-zip-compressed")
		_, _ = w.Write(release)
	})))
	defer srv.Close()
	if status, err := loopbacktest.Probe(context.Background(), srv.URL); err != nil || status != http.StatusNotFound {
		t.Fatal(status, err)
	}
	at := time.Date(2026, 12, 4, 22, 0, 0, 0, time.UTC)
	b := Board{Base: srv.URL, Client: srv.Client(), Now: func() time.Time { return at }}
	store := storage.NewMemory()
	receipt, err := RetainBoard(context.Background(), store, b, H15TB3)
	if err != nil || receipt.Inserted != 3 || calls.Load() != 1 {
		t.Fatal(receipt, err, calls.Load())
	}
	res, err := store.CashRateResponse(context.Background(), receipt.ResponseSHA256)
	if err != nil || !bytes.Equal(res.Body, release) || !res.ReceivedAt.Equal(at) || res.RequestURL != srv.URL+H15XMLPath || res.Series != H15TB3 {
		t.Fatal(res.RequestURL, res.ReceivedAt, err)
	}
	view, fromRule, err := ReadCashRates(context.Background(), store, H15TB3, at)
	if err != nil || view.Rule != FRBH15TB3SecondWeekday || fromRule != 3 || len(view.Rates) != 3 || view.Rates[2].Date != "2025-01-03" || view.Rates[2].Percent != "1.75" || !view.Rates[2].KnownAt.Equal(ny(2025, 1, 7, 17, 0)) {
		t.Fatal(view, fromRule, err)
	}
	// The same file again writes nothing; the first receipt stays the proof.
	if receipt, err = RetainBoard(context.Background(), store, Board{Base: srv.URL, Client: srv.Client(), Now: func() time.Time { return at.Add(time.Hour) }}, H15TB3); err != nil || !receipt.Duplicate || receipt.Inserted != 0 || calls.Load() != 2 {
		t.Fatal(receipt, err)
	}
	for _, series := range []string{"DTB3", "RIFSGFSM03_N.M", ""} {
		if _, _, err := b.Fetch(context.Background(), series); !errors.Is(err, ErrBoard) || calls.Load() != 2 {
			t.Fatal("unreviewed series fetched", series, err)
		}
	}
}

func TestBoardFetchRefusesAnErrorStatus(t *testing.T) {
	srv := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "closed", http.StatusServiceUnavailable)
	})))
	defer srv.Close()
	if _, _, err := (Board{Base: srv.URL, Client: srv.Client()}).Fetch(context.Background(), H15TB3); !errors.Is(err, ErrBoard) || !strings.Contains(err.Error(), "503") {
		t.Fatal(err)
	}
}

func TestParseH15XMLRefusesUnexpectedShapes(t *testing.T) {
	ok := h15Obs("2025-01-02", "A", "1.5")
	corrupt := h15Zip(t, h15Member{name: H15DataMember, body: h15Valid, store: true})
	i := bytes.Index(corrupt, []byte("1.50"))
	corrupt[i] = '7'
	for name, body := range map[string][]byte{
		"not a zip":      []byte("observation_date,DTB3\n2025-01-02,1.5\n"),
		"no data member": h15Zip(t, h15Member{name: "H15_struct.xml", body: h15Valid}),
		"two members":    h15Zip(t, h15Member{name: H15DataMember, body: h15Valid}, h15Member{name: H15DataMember, body: h15Valid}),
		"checksum":       corrupt,
		"malformed":      h15Release(t, strings.TrimSuffix(h15Valid, "</message:MessageGroup>\n")),
		"root":           h15Release(t, strings.ReplaceAll(h15Valid, "message:MessageGroup", "message:Structure")),
		"no series":      h15Release(t, h15Message("")),
		"twice":          h15Release(t, h15Message(h15Series(ok)+"\n"+h15Series(h15Obs("2025-01-03", "A", "1.5")))),
		"frequency":      h15Release(t, h15Message(strings.Replace(h15Series(ok), `FREQ="9"`, `FREQ="20"`, 1))),
		"instrument":     h15Release(t, h15Message(strings.Replace(h15Series(ok), `INSTRUMENT="TB"`, `INSTRUMENT="AH"`, 1))),
		"maturity":       h15Release(t, h15Message(strings.Replace(h15Series(ok), `MATURITY="M3"`, `MATURITY="M6"`, 1))),
		"multiplier":     h15Release(t, h15Message(strings.Replace(h15Series(ok), `UNIT_MULT="1"`, `UNIT_MULT=".01"`, 1))),
		"status":         h15Release(t, h15Message(h15Series(ok, h15Obs("2025-01-03", "NC", "-9999")))),
		"no status":      h15Release(t, h15Message(h15Series(ok, `      <frb:Obs OBS_VALUE="1.5" TIME_PERIOD="2025-01-03" />`))),
		"value":          h15Release(t, h15Message(h15Series(ok, h15Obs("2025-01-03", "A", "n/a")))),
		"sentinel":       h15Release(t, h15Message(h15Series(ok, h15Obs("2025-01-03", "A", "-9999")))),
		"order":          h15Release(t, h15Message(h15Series(h15Obs("2025-01-03", "A", "1.5"), ok))),
		"repeat":         h15Release(t, h15Message(h15Series(ok, ok))),
		"date":           h15Release(t, h15Message(h15Series(h15Obs("2025-01", "A", "1.5")))),
		"no rates":       h15Release(t, h15Message(h15Series(h15Obs("2025-01-01", "ND", "-9999")))),
		"nested":         h15Release(t, h15Message(h15Series(`<frb:Attributes>`+ok+`</frb:Attributes>`))),
	} {
		if _, err := ParseH15XML(H15TB3, body); !errors.Is(err, ErrBoard) {
			t.Fatal(name, err)
		}
	}
	if _, err := ParseH15XML("DTB3", h15Release(t, h15Valid)); !errors.Is(err, ErrBoard) {
		t.Fatal("DTB3 parsed as a Board series", err)
	}
}

func TestParseH15XMLSkipsNoDataAndReadsOnlyItsSeries(t *testing.T) {
	got, err := ParseH15XML(H15TB3, h15Release(t, h15Valid))
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	want := []storage.CashRate{{Series: H15TB3, Date: "2024-12-31", Percent: "1.25"}, {Series: H15TB3, Date: "2025-01-02", Percent: "1.5"}, {Series: H15TB3, Date: "2025-01-03", Percent: "1.75"}}
	for i := range want {
		if got[i] != want[i] {
			t.Fatal(i, got[i], want[i])
		}
	}
}
