package marketdata

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// synthWorkbook builds an .xlsx from the documented RTDSM layout. No real
// RTDSM file or value is used. Each cell is "" (absent), "s:text" (shared
// string), "i:text" (inline string), "e:text" (error) or a number.
func synthWorkbook(t *testing.T, sheets int, rows [][]string) []byte {
	t.Helper()
	var shared []string
	var sheet strings.Builder
	sheet.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	for r, row := range rows {
		fmt.Fprintf(&sheet, `<row r="%d">`, r+1)
		for c, v := range row {
			ref := fmt.Sprintf("%s%d", xlsxColumn(c), r+1)
			kind, text, _ := strings.Cut(v, ":")
			switch {
			case v == "":
			case kind == "s" && text != "":
				shared = append(shared, text)
				fmt.Fprintf(&sheet, `<c r="%s" t="s"><v>%d</v></c>`, ref, len(shared)-1)
			case kind == "i":
				fmt.Fprintf(&sheet, `<c r="%s" t="inlineStr"><is><t>%s</t></is></c>`, ref, html.EscapeString(text))
			case kind == "e":
				fmt.Fprintf(&sheet, `<c r="%s" t="e"><v>%s</v></c>`, ref, html.EscapeString(text))
			default:
				fmt.Fprintf(&sheet, `<c r="%s" s="1"><v>%s</v></c>`, ref, v)
			}
		}
		sheet.WriteString(`</row>`)
	}
	sheet.WriteString(`</sheetData></worksheet>`)
	var sst strings.Builder
	sst.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	for i, s := range shared {
		if i == 0 && len(s) > 3 { // a rich-text run with a phonetic hint
			fmt.Fprintf(&sst, `<si><r><t>%s</t></r><r><t>%s</t></r><rPh sb="0" eb="1"><t>x</t></rPh></si>`, s[:3], s[3:])
			continue
		}
		fmt.Fprintf(&sst, `<si><t>%s</t></si>`, html.EscapeString(s))
	}
	sst.WriteString(`</sst>`)
	var book, rels strings.Builder
	book.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>`)
	rels.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i := 1; i <= sheets; i++ {
		fmt.Fprintf(&book, `<sheet name="Sheet%d" sheetId="%d" r:id="rId%d"/>`, i, i, i)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>`, i)
	}
	book.WriteString(`</sheets></workbook>`)
	rels.WriteString(`<Relationship Id="rIdS" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="/xl/sharedStrings.xml"/></Relationships>`)
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"[Content_Types].xml":        `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`,
		"xl/workbook.xml":            book.String(),
		"xl/_rels/workbook.xml.rels": rels.String(),
		"xl/worksheets/sheet1.xml":   sheet.String(),
		"xl/sharedStrings.xml":       sst.String(),
	} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func xlsxColumn(c int) string {
	name := ""
	for c++; c > 0; c = (c - 1) / 26 {
		name = string(rune('A'+(c-1)%26)) + name
	}
	return name
}

// employRows is a synthetic payroll workbook: each vintage holds months up to
// the one before it, with a #N/A error, a #N/A string and absent cells.
func employRows() [][]string {
	return [][]string{
		{"s:DATE", "s:EMPLOY06M11", "s:EMPLOY06M12", "i:EMPLOY07M1"},
		{"i:2006:08", "136000", "136010", "136020"},
		{"s:2006:09", "136100", "136110", "136120"},
		{"s:2006:10", "136200.50", "136210", "136220"},
		{"s:2006:11", "e:#N/A", "136300", "136310"},
		{"s:2006:12", "", "s:#N/A", "136400"},
		{},
	}
}

func TestRTDSMVintageClockUsesTheFirstNYSESessionOfTheNextMonth(t *testing.T) {
	for vintage, want := range map[string]time.Time{
		"2006-12": ny(2007, 1, 3, 9, 30),  // New Year's Day, then President Ford's funeral
		"2025-08": ny(2025, 9, 2, 9, 30),  // Labor Day
		"2024-05": ny(2024, 6, 3, 9, 30),  // Saturday 1 June
		"2025-02": ny(2025, 3, 3, 9, 30),  // standard time
		"2025-03": ny(2025, 4, 1, 9, 30),  // daylight time
		"1992-12": ny(1993, 1, 4, 9, 30),  // the calendar's first month
		"2012-09": ny(2012, 10, 1, 9, 30), // Hurricane Sandy closures came later in the month
	} {
		got, err := RTDSMVintageClock(vintage)
		if err != nil || !got.Equal(want) {
			t.Fatal(vintage, got, want, err)
		}
	}
	for _, bad := range []string{"1992-11", "2006-13", "2006:12"} {
		if _, err := RTDSMVintageClock(bad); !errors.Is(err, ErrRTDSM) {
			t.Fatal(bad, err)
		}
	}
	for at, want := range map[time.Time]string{
		ny(2007, 1, 3, 9, 29):  "2006-11",
		ny(2007, 1, 3, 9, 30):  "2006-12",
		ny(2007, 1, 2, 12, 0):  "2006-11", // a closure, not a session
		ny(2007, 1, 31, 23, 0): "2006-12",
		ny(2007, 2, 1, 9, 30):  "2007-01",
	} {
		if got, err := RTDSMVintageKnownAt(at); err != nil || got != want {
			t.Fatal(at, got, want, err)
		}
	}
}

func TestParseRTDSMWorkbookReadsTheDocumentedLayout(t *testing.T) {
	values, err := ParseRTDSMWorkbook("EMPLOY", synthWorkbook(t, 1, employRows()))
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, v := range values {
		counts[v.Vintage]++
	}
	if len(values) != 3+4+5 || counts["2006-11"] != 3 || counts["2006-12"] != 4 || counts["2007-01"] != 5 ||
		values[2] != (storage.RTDSMValue{Series: "EMPLOY", Vintage: "2006-11", Observation: "2006-10", Value: "136200.5"}) || values[len(values)-1].Vintage != "2007-01" {
		t.Fatal(values)
	}
	// One- and two-digit vintage months; two-digit years from 60 are 19yy.
	for header, want := range map[string]string{"IPT62M11": "1962-11", "IPT89M6": "1989-06", "IPT07M01": "2007-01", "IPT59M1": "2059-01"} {
		if got, ok := rtdsmVintageName("IPT", header); !ok || got != want {
			t.Fatal(header, got)
		}
	}
	for _, header := range []string{"IPT89M13", "IPT89M0", "EMPLOY89M6", "IPT8M6", "IPT+9M6", "IPT89M+6", "IPT89Q2", "IPT89M123"} {
		if got, ok := rtdsmVintageName("IPT", header); ok {
			t.Fatal(header, got)
		}
	}
}

func TestParseRTDSMWorkbookRefusesMalformedFiles(t *testing.T) {
	edit := func(f func([][]string) [][]string) [][]string { return f(employRows()) }
	for name, rows := range map[string][][]string{
		"own month":     edit(func(r [][]string) [][]string { r[4][1] = "1"; return r }),
		"later month":   edit(func(r [][]string) [][]string { r[5][2] = "1"; return r }),
		"text value":    edit(func(r [][]string) [][]string { r[1][1] = "s:n/a"; return r }),
		"other error":   edit(func(r [][]string) [][]string { r[1][1] = "e:#VALUE!"; return r }),
		"zero":          edit(func(r [][]string) [][]string { r[1][1] = "0"; return r }),
		"negative":      edit(func(r [][]string) [][]string { r[1][1] = "-1"; return r }),
		"exponent":      edit(func(r [][]string) [][]string { r[1][1] = "1.36E5"; return r }),
		"empty vintage": edit(func(r [][]string) [][]string { r[1][1], r[2][1], r[3][1] = "", "", ""; return r }),
		"other series":  edit(func(r [][]string) [][]string { r[0][2] = "s:IPT06M12"; return r }),
		"before first":  edit(func(r [][]string) [][]string { r[0][1] = "s:EMPLOY64M11"; return r }),
		"vintage order": edit(func(r [][]string) [][]string { r[0][1], r[0][2] = r[0][2], r[0][1]; return r }),
		"header gap":    edit(func(r [][]string) [][]string { r[0][2] = ""; return r }),
		"numeric head":  edit(func(r [][]string) [][]string { r[0][0] = "1"; return r }),
		"month gap":     edit(func(r [][]string) [][]string { return append(r[:3], r[4:]...) }),
		"month order":   edit(func(r [][]string) [][]string { r[2], r[3] = r[3], r[2]; return r }),
		"label":         edit(func(r [][]string) [][]string { r[1][0] = "s:2006M08"; return r }),
		"no label":      edit(func(r [][]string) [][]string { r[1][0] = ""; return r }),
		"numeric label": edit(func(r [][]string) [][]string { r[1][0] = "2006.08"; return r }),
		"extra column":  edit(func(r [][]string) [][]string { r[1] = append(r[1], "1"); return r }),
		"header only":   edit(func(r [][]string) [][]string { return r[:1] }),
	} {
		if _, err := ParseRTDSMWorkbook("EMPLOY", synthWorkbook(t, 1, rows)); !errors.Is(err, ErrRTDSM) {
			t.Fatal(name, err)
		}
	}
	if _, err := ParseRTDSMWorkbook("EMPLOY", synthWorkbook(t, 2, employRows())); !errors.Is(err, ErrRTDSM) {
		t.Fatal("second worksheet ignored", err)
	}
	if _, err := ParseRTDSMWorkbook("RUC", synthWorkbook(t, 1, employRows())); !errors.Is(err, ErrRTDSM) {
		t.Fatal("unaccepted series parsed", err)
	}
	for name, body := range map[string][]byte{"not a zip": []byte("PK no"), "empty": nil} {
		if _, err := ParseRTDSMWorkbook("EMPLOY", body); !errors.Is(err, ErrRTDSM) {
			t.Fatal(name, err)
		}
	}
}

func TestRTDSMFetchIsKeylessGetAndReadsUnderTheRule(t *testing.T) {
	workbook := synthWorkbook(t, 1, employRows())
	var calls atomic.Int32
	srv := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != RTDSMWorkbookPath+"employMvMd.xlsx" || r.URL.RawQuery != "" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("From") != "" || r.Header.Get("Cookie") != "" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		_, _ = w.Write(workbook)
	})))
	defer srv.Close()
	if status, err := loopbacktest.Probe(context.Background(), srv.URL); err != nil || status != http.StatusNotFound {
		t.Fatal(status, err)
	}
	ctx := context.Background()
	at := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	f := RTDSM{Base: srv.URL, Client: srv.Client(), Now: func() time.Time { return at }}
	store := storage.NewMemory()
	receipt, err := RetainRTDSM(ctx, store, f, "EMPLOY")
	if err != nil || receipt.NewVintages != 3 || receipt.Inserted != 12 || calls.Load() != 1 {
		t.Fatal(receipt, err, calls.Load())
	}
	res, err := store.RTDSMResponse(ctx, receipt.ResponseSHA256)
	if err != nil || !bytes.Equal(res.Body, workbook) || !res.ReceivedAt.Equal(at) || res.RequestURL != srv.URL+RTDSMWorkbookPath+"employMvMd.xlsx" {
		t.Fatal(res.RequestURL, res.ReceivedAt, err)
	}
	// A vintage received in 2026 counts from its rule clock, not its receipt.
	v, err := ReadRTDSMVintage(ctx, store, "EMPLOY", ny(2007, 1, 3, 9, 30), at)
	if err != nil || v.Vintage != "2006-12" || !v.KnownAt.Equal(ny(2007, 1, 3, 9, 30)) || v.Rule != RTDSMMonthlyVintage || v.ResponseSHA256 != receipt.ResponseSHA256 ||
		len(v.Observations) != 4 || v.Observations[3] != (RTDSMObservation{Month: "2006-11", Value: "136300"}) {
		t.Fatal(v, err)
	}
	if v, err = ReadRTDSMVintage(ctx, store, "EMPLOY", ny(2007, 1, 3, 9, 29), at); err != nil || v.Vintage != "2006-11" || len(v.Observations) != 3 || v.Observations[2].Value != "136200.5" {
		t.Fatal("next vintage seen before its clock", v, err)
	}
	for name, read := range map[string]func() error{
		"not retained": func() error { _, err := ReadRTDSMVintage(ctx, store, "EMPLOY", ny(2007, 3, 1, 12, 0), at); return err },
		"read clock": func() error {
			_, err := ReadRTDSMVintage(ctx, store, "EMPLOY", ny(2007, 1, 3, 9, 30), at.Add(-time.Second))
			return err
		},
		"first":  func() error { _, err := ReadRTDSMVintage(ctx, store, "PCPI", ny(1998, 11, 30, 12, 0), at); return err },
		"series": func() error { _, err := ReadRTDSMVintage(ctx, store, "RUC", ny(2007, 1, 3, 9, 30), at); return err },
	} {
		if err := read(); !errors.Is(err, ErrRTDSM) {
			t.Fatal(name, err)
		}
	}
	// A fetch before the latest vintage's month ended in New York is refused.
	early := RTDSM{Base: srv.URL, Client: srv.Client(), Now: func() time.Time { return ny(2007, 1, 31, 23, 59) }}
	if _, _, err := early.Fetch(ctx, "EMPLOY"); !errors.Is(err, ErrRTDSM) {
		t.Fatal("receipt inside the vintage month admitted", err)
	}
	if _, _, err := f.Fetch(ctx, "RUC"); !errors.Is(err, ErrRTDSM) || calls.Load() != 2 {
		t.Fatal("unaccepted series fetched", err, calls.Load())
	}
	// A retained receipt before the month ended is refused on read too.
	bad := storage.NewMemory()
	inside := ny(2006, 12, 20, 12, 0)
	if _, err := bad.RetainRTDSM(ctx, storage.RTDSMResponse{Series: "EMPLOY", RequestURL: "https://example.test", ReceivedAt: inside, Body: workbook, SHA256: receipt.ResponseSHA256},
		[]storage.RTDSMValue{{Series: "EMPLOY", Vintage: "2006-12", Observation: "2006-11", Value: "1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRTDSMVintage(ctx, bad, "EMPLOY", ny(2007, 1, 3, 9, 30), at); !errors.Is(err, ErrRTDSM) {
		t.Fatal("receipt inside the vintage month read", err)
	}
}
