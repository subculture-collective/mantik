package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/secfilings"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type fakeSec struct {
	cik     string
	filings []secfilings.FilingEntry
	index   []string
	docs    map[string]string
	errs    map[string]error
	fetched map[string]int
}

func (f *fakeSec) GetSubmissions(context.Context, string) (secfilings.SubmissionsResult, error) {
	return secfilings.SubmissionsResult{Submissions: secfilings.Submissions{CIK: f.cik, Name: "Filer", Filings: f.filings}}, nil
}

func (f *fakeSec) GetDocument(_ context.Context, _, _, name string) (secfilings.DocumentResult, error) {
	f.fetched[name]++
	return secfilings.DocumentResult{Body: []byte(f.docs[name])}, f.errs[name]
}

func (f *fakeSec) FilingIndexFiles(context.Context, string, string) ([]string, secfilings.RawCapture, error) {
	return f.index, secfilings.RawCapture{}, f.errs["index.json"]
}

func (f *fakeSec) TickerDirectory(context.Context) (map[string]string, secfilings.RawCapture, error) {
	return map[string]string{"APPLE": "AAPL"}, secfilings.RawCapture{}, nil
}

type secDefectFixture struct {
	t      *testing.T
	source *fakeSec
	worker *SecCopyWorker
	j      *secfilings.Journal
	store  *storage.Memory
	at     time.Time
}

func newSecDefectFixture(t *testing.T, cik, form, primary string) *secDefectFixture {
	t.Helper()
	at := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	store := storage.NewMemory()
	hist, err := store.SocialHistory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cmd := socialwatch.PolicyCommand{ID: "create-watch", ReceiverID: hist.ReceiverID, Policy: socialwatch.Policy{
		ID: "watch", Provider: "sec-edgar", AccountID: cik, Symbols: []string{"AAPL"},
		Behavior: "research", MaxObservationDelaySeconds: 86400, Enabled: true,
	}}
	if _, err := store.ApplySocialCommand(context.Background(), socialwatch.Command{Policy: &cmd}, func() time.Time { return at.Add(-time.Hour) }); err != nil {
		t.Fatal(err)
	}
	j, err := secfilings.OpenJournal(filepath.Join(t.TempDir(), "sec"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	source := &fakeSec{
		cik:     cik,
		filings: []secfilings.FilingEntry{{Accession: "0000000000-26-000001", Form: form, FilingDate: at.Truncate(24 * time.Hour), PrimaryDocument: primary}},
		docs:    map[string]string{}, errs: map[string]error{}, fetched: map[string]int{},
	}
	w, err := NewSecCopyWorker(source, j)
	if err != nil {
		t.Fatal(err)
	}
	return &secDefectFixture{t: t, source: source, worker: w, j: j, store: store, at: at}
}

func (f *secDefectFixture) cycle(now time.Time) error {
	return f.worker.Cycle(context.Background(), f.store, now)
}

func (f *secDefectFixture) markers() []secfilings.FilingItem {
	f.t.Helper()
	names, err := f.j.List("filing-")
	if err != nil {
		f.t.Fatal(err)
	}
	var out []secfilings.FilingItem
	for _, name := range names {
		raw, err := f.j.Read(name, 64<<10)
		if err != nil {
			f.t.Fatal(err)
		}
		var item secfilings.FilingItem
		if err := json.Unmarshal(raw, &item); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, item)
	}
	return out
}

func TestSecCopyUnparseableFilingIsMarkedAndNotRetried(t *testing.T) {
	for _, form := range []string{"4", "144"} {
		f := newSecDefectFixture(t, "0001780525", form, "doc.xml")
		f.source.docs["doc.xml"] = "<html>not a filing</html>"
		for i := range 2 {
			if err := f.cycle(f.at.Add(time.Duration(i) * 5 * time.Minute)); err != nil {
				t.Fatalf("form %s: %v", form, err)
			}
		}
		m := f.markers()
		if f.source.fetched["doc.xml"] != 1 || len(m) != 1 || m[0].Failure == "" || m[0].EmittedCount != 0 {
			t.Fatalf("form %s: fetched=%d markers=%+v", form, f.source.fetched["doc.xml"], m)
		}
	}
}

func TestSecCopyPermanentFetchFailureIsMarked(t *testing.T) {
	f := newSecDefectFixture(t, "0001780525", "4", "doc.xml")
	f.source.errs["doc.xml"] = fmt.Errorf("%w: http 404", secfilings.ErrPermanent)
	for i := range 2 {
		if err := f.cycle(f.at.Add(time.Duration(i) * 5 * time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if m := f.markers(); f.source.fetched["doc.xml"] != 1 || len(m) != 1 || m[0].Failure == "" {
		t.Fatalf("fetched=%d markers=%+v", f.source.fetched["doc.xml"], m)
	}
}

func TestSecCopy13FTableFetchFailureLeavesNoMarker(t *testing.T) {
	f := newSecDefectFixture(t, "0001067983", "13F-HR", "primary_doc.xml")
	f.source.index = []string{"primary_doc.xml", "table.xml"}
	f.source.docs["primary_doc.xml"] = secTestForm13FCover
	f.source.docs["table.xml"] = secTestInformationTable
	f.source.errs["table.xml"] = errors.New("http 503")
	if err := f.cycle(f.at); err == nil {
		t.Fatal("a failed information table fetch must fail the watch")
	}
	if m := f.markers(); len(m) != 0 {
		t.Fatalf("transient failure wrote a marker: %+v", m)
	}
	delete(f.source.errs, "table.xml")
	if err := f.cycle(f.at.Add(5 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	if m := f.markers(); len(m) != 1 || m[0].EmittedCount != 1 || m[0].Failure != "" {
		t.Fatalf("markers = %+v", m)
	}
}

func TestSecCopyFutureDatedActivityDefersTheMarker(t *testing.T) {
	f := newSecDefectFixture(t, "0001780525", "4", "doc.xml")
	// The fixture's sale is dated 2026-12-01; run the first cycle before it.
	f.source.docs["doc.xml"] = secTestForm4
	f.source.filings[0].FilingDate = time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	if err := f.cycle(time.Date(2026, 11, 30, 15, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if m := f.markers(); f.source.fetched["doc.xml"] != 1 || len(m) != 0 {
		t.Fatalf("future-dated activity was marked processed: fetched=%d markers=%+v", f.source.fetched["doc.xml"], m)
	}
	if err := f.cycle(f.at); err != nil {
		t.Fatal(err)
	}
	if m := f.markers(); len(m) != 1 || m[0].EmittedCount != 2 {
		t.Fatalf("markers = %+v", m)
	}
}

func TestSecCopyMistakenFutureDateIsNotRetriedForever(t *testing.T) {
	f := newSecDefectFixture(t, "0001780525", "4", "doc.xml")
	f.source.docs["doc.xml"] = strings.ReplaceAll(secTestForm4, "2026-12-01", "2062-12-01")
	for range 2 {
		if err := f.cycle(f.at); err != nil {
			t.Fatal(err)
		}
	}
	if m := f.markers(); f.source.fetched["doc.xml"] != 1 || len(m) != 1 || m[0].EmittedCount != 0 {
		t.Fatalf("fetched=%d markers=%+v", f.source.fetched["doc.xml"], m)
	}
}
