package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theoryhistory"
)

// checkSource is a fake provider for the history check: each symbol's
// history cut to the requested range, and one terminal corporate-action
// page, without actions, for each request.
type checkSource struct {
	assets   alpaca.AssetSnapshot
	history  map[string][]alpaca.Bar
	received time.Time
	fail     error
	assetN   int
	bars     []scanBarCall
	actions  [][]string
}

func (s *checkSource) Assets(context.Context) (alpaca.AssetSnapshot, error) {
	s.assetN++
	if s.fail != nil {
		return alpaca.AssetSnapshot{}, s.fail
	}
	return s.assets, nil
}

func (s *checkSource) Bars(_ context.Context, symbols []string, start, end time.Time) (alpaca.DailyBars, error) {
	s.bars = append(s.bars, scanBarCall{slices.Clone(symbols), start.Format(time.DateOnly), end.Format(time.DateOnly)})
	if s.fail != nil {
		return alpaca.DailyBars{}, s.fail
	}
	out := alpaca.DailyBars{Symbols: symbols, Start: start, End: end, Bars: map[string][]alpaca.Bar{}, Pages: []alpaca.Response{{ReceivedAt: s.received}}}
	for _, symbol := range symbols {
		for _, b := range s.history[symbol] {
			if !b.Time.Before(start) && !b.Time.After(end) {
				out.Bars[symbol] = append(out.Bars[symbol], b)
			}
		}
	}
	return out, nil
}

func (s *checkSource) CorporateActions(_ context.Context, symbols []string, start, end time.Time) ([]alpaca.CorporateActionSnapshot, error) {
	s.actions = append(s.actions, slices.Clone(symbols))
	if s.fail != nil {
		return nil, s.fail
	}
	none := ""
	return []alpaca.CorporateActionSnapshot{{CaptureID: "actions-" + strconv.Itoa(len(s.actions)), Contract: alpacarecord.CorporateActionContract, Symbols: slices.Clone(symbols),
		Start: start.Format(time.DateOnly), End: end.Format(time.DateOnly), NextPageToken: &none, PageState: "terminal_page_only", ReceivedAt: s.received, AvailableAt: s.received,
		Records: []alpacarecord.CorporateActionRecord{}}}, nil
}

// checkTheorySet keeps one rule on symbol that always holds it.
func checkTheorySet(t *testing.T, symbol string, noteAt time.Time) theory.Set {
	t.Helper()
	def := spec.Definition{Name: "hold", Gross: 1, LongOnly: true, Cadence: "weekly", Score: &spec.Expr{Op: "mean", Window: 20, Args: []*spec.Expr{{Op: "field", Field: "close"}}}}
	compiled, err := spec.CompileFor(def, 1)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := compiled.Spec().ID()
	raw, _ := json.Marshal(def)
	s := theory.Set{ID: theory.SetID(symbol, noteAt), Schema: theory.Schema, Symbol: symbol, NoteAt: noteAt, RecordedAt: noteAt.Add(time.Minute), Summary: "It rose.",
		Proposer: theory.Proposer{Provider: "claude", Model: "claude-sonnet-5-5", PromptSHA256: strings.Repeat("e", 64)},
		Evidence: []theory.Fact{{ID: "P1", Kind: "price", Source: "Alpaca prices", Text: "Move: +1%"}},
		Theories: []theory.Theory{{Number: 1, Spec: raw, Symbols: []string{symbol}, Reason: "It keeps rising.", Evidence: []string{"P1"}, Status: theory.Kept, StrategyID: id, Name: "hold", Kind: "expression", Cadence: "weekly", Warmup: 20}}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

type checkFixture struct {
	source *checkSource
	store  *storage.Memory
	worker *TheoryCheckWorker
	start  time.Time
	sets   []theory.Set
}

// newCheckFixture lists RISE, two years of a rising price through the
// session 2026-12-11, and keeps a
// theory on RISE and one on GONE, which Alpaca does not list.
func newCheckFixture(t *testing.T) *checkFixture {
	t.Helper()
	days := scanSessions("2026-12-11", 500)
	history := scanHistory(days, func(i int) float64 { return 100 * math.Exp(0.001*float64(i)+0.01*math.Sin(float64(i))) }, func(int) int64 { return 1000000 })
	received := time.Date(2026, 12, 11, 22, 0, 0, 0, time.UTC)
	source := &checkSource{received: received, history: map[string][]alpaca.Bar{"RISE": history},
		assets: alpaca.AssetSnapshot{ObservedAt: received, Assets: []alpaca.StockAsset{{ID: "id-rise", Symbol: "RISE", Class: "us_equity", Exchange: "NYSE", Status: "active", Tradable: true}}}}
	worker, err := NewTheoryCheckWorker(source, "1000")
	if err != nil {
		t.Fatal(err)
	}
	f := &checkFixture{source: source, store: storage.NewMemory(), worker: worker, start: received.Add(5 * time.Minute)}
	note := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	for i, symbol := range []string{"RISE", "GONE"} {
		set := checkTheorySet(t, symbol, note.Add(time.Duration(i)*time.Hour))
		if _, _, err := f.store.RecordTheorySet(context.Background(), set); err != nil {
			t.Fatal(err)
		}
		f.sets = append(f.sets, set)
	}
	return f
}

func TestTheoryCheckWorkerChecksEachKeptTheory(t *testing.T) {
	f := newCheckFixture(t)
	if cap := f.worker.Readiness(f.start); cap.Ready || cap.Code != "theory_check_not_started" {
		t.Fatalf("%+v", cap)
	}
	clock := &scanClock{at: f.start, stop: 4}
	f.worker.Run(context.Background(), f.store, clock)
	ctx := context.Background()
	rise, err := f.store.TheoryCheck(ctx, f.sets[0].ID, 1)
	if err != nil || rise.Status != theory.Lead || rise.Score == nil || rise.Attempt != 1 || rise.Inputs.To != "2026-12-11" || rise.Inputs.Assets[0].Last != "2026-12-11" {
		t.Fatalf("%+v %v", rise, err)
	}
	// The bars were backfilled into the store from five years before the
	// session; the stored rows keep the time they were fetched.
	if len(f.source.bars) != 1 || f.source.bars[0].symbols[0] != "RISE" || f.source.bars[0].start != "2021-12-11" || rise.Inputs.BarsInserted != 500 || rise.Inputs.Requests != 3 {
		t.Fatalf("%+v %+v", f.source.bars, rise.Inputs)
	}
	stored, err := f.store.DailyBarsAsOf(ctx, "id-rise", clock.at)
	if err != nil || len(stored) != 500 || !stored[0].AvailableAt.Equal(f.source.received) {
		t.Fatal(len(stored), err)
	}
	// A theory on a stock Alpaca does not list is dropped without a run.
	gone, err := f.store.TheoryCheck(ctx, f.sets[1].ID, 1)
	if err != nil || gone.Status != theory.Dropped || !strings.Contains(gone.Reason, "GONE is not an active, tradable US stock") || gone.BaseStarted() {
		t.Fatalf("%+v %v", gone, err)
	}
	// The asset list was read once and the action read named RISE only.
	if f.source.assetN != 1 || len(f.source.actions) != 1 || !slices.Equal(f.source.actions[0], []string{"RISE"}) {
		t.Fatal(f.source.assetN, f.source.actions)
	}
	// Every run is a trial in the check's family.
	for _, id := range rise.Inputs.Trials {
		if rec, err := f.store.StrategyTrial(ctx, id); err != nil || rec.Start.Family != theoryhistory.Family {
			t.Fatal(id, rec, err)
		}
	}
	cap := f.worker.Readiness(clock.at)
	if !cap.Ready || cap.Code != "theory_check_running" || !slices.Equal(cap.EvidenceRefs, []string{"theory_check:" + f.sets[1].ID + "/1"}) {
		t.Fatalf("%+v", cap)
	}
	// Nothing is left to check.
	if due, err := f.store.DueTheoryChecks(ctx, clock.at, 10); err != nil || len(due) != 0 {
		t.Fatal(due, err)
	}
	if cap := f.worker.Readiness(clock.at.Add(time.Hour)); cap.Ready || cap.Code != "theory_check_not_started" {
		t.Fatalf("a worker that stopped reading its queue is ready: %+v", cap)
	}
	var off *TheoryCheckWorker
	if cap := off.Readiness(clock.at); cap.Status != "not_configured" || cap.Code != "theory_check_not_configured" {
		t.Fatalf("%+v", cap)
	}
}

func TestTheoryCheckWorkerOutageCostsNoAttemptAtFirst(t *testing.T) {
	f := newCheckFixture(t)
	f.source.fail = errors.New("provider down")
	ctx := context.Background()
	// Three failed cycles 5 and 10 minutes apart record nothing.
	clock := &scanClock{at: f.start, stop: 4}
	f.worker.Run(ctx, f.store, clock)
	if f.source.assetN != 3 {
		t.Fatal(f.source.assetN)
	}
	if list, _ := f.store.TheoryChecks(ctx, 10); len(list) != 0 {
		t.Fatalf("an outage cost an attempt: %+v", list)
	}
	if cap := f.worker.Readiness(clock.at); cap.Ready || cap.Code != "theory_check_failing" {
		t.Fatalf("%+v", cap)
	}
	// After two hours of failures the first theory's attempt is recorded as
	// failed, and the next theory is due.
	clock.stop = 44
	f.worker.Run(ctx, f.store, clock)
	failed, err := f.store.TheoryCheck(ctx, f.sets[0].ID, 1)
	if err != nil || failed.Status != theory.Failed || failed.Attempt != 1 || !strings.Contains(failed.Reason, "could not be read: asset list: provider down") || failed.BaseStarted() {
		t.Fatalf("%+v %v", failed, err)
	}
	if failed.CheckedAt.Sub(f.start) < theoryCheckProviderGrace {
		t.Fatalf("recorded after %s", failed.CheckedAt.Sub(f.start))
	}
	// Once the provider is back, the failed theory waits its hour and is
	// checked again as its second attempt.
	f.source.fail = nil
	clock.waits, clock.stop = 0, 120
	f.worker.Run(ctx, f.store, clock)
	again, err := f.store.TheoryCheck(ctx, f.sets[0].ID, 1)
	if err != nil || again.Attempt != 2 || again.Status != theory.Lead {
		t.Fatalf("%+v %v", again, err)
	}
	if again.StartedAt.Before(failed.CheckedAt.Add(theoryCheckRetry)) {
		t.Fatal("retried before its hour", again.StartedAt, failed.CheckedAt)
	}
}

func TestNewTheoryCheckWorker(t *testing.T) {
	for cash, ok := range map[string]bool{"1000": true, "2500.50": true, "0": false, "-5": false, "1e3": false, "": false, "10.005": false, "1000000000": false} {
		if _, err := NewTheoryCheckWorker(&checkSource{}, cash); (err == nil) != ok {
			t.Errorf("%q: %v", cash, err)
		}
	}
	if _, err := NewTheoryCheckWorker(nil, "1000"); err == nil {
		t.Fatal("a worker without a source")
	}
}

func TestTheoryCheckRoutes(t *testing.T) {
	f := newCheckFixture(t)
	clock := &scanClock{at: f.start, stop: 4}
	get := func(h http.Handler, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	off := handlerWithOptions(f.store, "token", clock, ServiceOptions{})
	var report domain.ReadinessReport
	if err := json.Unmarshal(get(off, "/v1/readiness/theory_check").Body.Bytes(), &report); err != nil || report.Ready || report.Capabilities["theory_check"].Status != "not_configured" {
		t.Fatalf("%+v %v", report, err)
	}
	var list struct {
		Checks []theory.Check `json:"checks"`
	}
	if w := get(off, "/v1/theory-checks"); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || list.Checks == nil || len(list.Checks) != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.worker.Run(context.Background(), f.store, clock)
	on := handlerWithOptions(f.store, "token", clock, ServiceOptions{TheoryCheck: f.worker})
	rise := "/v1/theory-checks/" + f.sets[0].ID
	for path, want := range map[string]int{
		"/v1/theory-checks":                 200,
		rise + "/1":                         200,
		rise + "/2":                         404,
		rise + "/x":                         400,
		rise + "/0":                         400,
		"/v1/theory-checks/nope/1":          400,
		"/v1/theory-checks?limit=5":         400,
		"/v1/theory-checks/" + f.sets[0].ID: 404,
	} {
		if w := get(on, path); w.Code != want {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	if w := get(on, rise+"/2"); !strings.Contains(w.Body.String(), "theory_check_not_found") {
		t.Fatal(w.Body.String())
	}
	if w := get(on, "/v1/theory-checks"); json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Checks) != 2 || list.Checks[0].SetID != f.sets[1].ID {
		t.Fatal(w.Body.String())
	}
	var one theory.Check
	if w := get(on, rise+"/1"); json.Unmarshal(w.Body.Bytes(), &one) != nil || one.Status != theory.Lead {
		t.Fatal(w.Body.String())
	}
	report = domain.ReadinessReport{}
	if err := json.Unmarshal(get(on, "/v1/readiness/theory_check").Body.Bytes(), &report); err != nil || !report.Capabilities["theory_check"].Ready {
		t.Fatalf("%+v %v", report, err)
	}
}

func TestTheoryCheckWorkerDropsARepeatWithoutReading(t *testing.T) {
	f := newCheckFixture(t)
	ctx := context.Background()
	// A renamed copy of RISE's rule, stored without the repeat filter, as a
	// set stored before research loop step 6 would be.
	copySet := checkTheorySet(t, "RISE", f.sets[1].NoteAt.Add(time.Hour))
	var def spec.Definition
	if err := json.Unmarshal(copySet.Theories[0].Spec, &def); err != nil {
		t.Fatal(err)
	}
	def.Name = "hold_again"
	c, err := spec.CompileFor(def, 1)
	if err != nil {
		t.Fatal(err)
	}
	copySet.Theories[0].Spec, _ = json.Marshal(def)
	copySet.Theories[0].StrategyID, _ = c.Spec().ID()
	copySet.Theories[0].Name = "hold_again"
	if _, _, err := f.store.RecordTheorySet(ctx, copySet); err != nil {
		t.Fatal(err)
	}
	f.worker.Run(ctx, f.store, &scanClock{at: f.start, stop: 6})
	repeat, err := f.store.TheoryCheck(ctx, copySet.ID, 1)
	if err != nil || repeat.Status != theory.Dropped || repeat.Repeats == nil || *repeat.Repeats != (theory.Ref{SetID: f.sets[0].ID, Number: 1}) ||
		!strings.Contains(repeat.Reason, "it repeats theory "+f.sets[0].ID+"/1") || !strings.Contains(repeat.Reason, "which is a lead") || repeat.BaseStarted() || repeat.Results != nil {
		t.Fatalf("%+v %v", repeat, err)
	}
	// Only RISE's own check read bars and actions.
	if len(f.source.bars) != 1 || len(f.source.actions) != 1 || f.source.assetN != 1 {
		t.Fatal(f.source.bars, f.source.actions, f.source.assetN)
	}
	if due, err := f.store.DueTheoryChecks(ctx, f.start.Add(24*time.Hour), 10); err != nil || len(due) != 0 {
		t.Fatal(due, err)
	}
}
