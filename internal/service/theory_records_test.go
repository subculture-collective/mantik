package service

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theoryrecord"
)

func theorySubmission(symbol, name string, symbols []string, at time.Time) string {
	sub := theory.Submission{
		Symbol: symbol, NoteAt: at,
		Proposer: theory.Proposer{Provider: "claude", Model: "claude-sonnet-5-5", PromptSHA256: strings.Repeat("c", 64)},
		Evidence: []theory.Fact{{ID: "P1", Kind: "price", Source: "Alpaca prices", Text: "Move: -3.1%"}},
		Proposals: []theory.Proposal{{Spec: json.RawMessage(`{"name":"` + name + `","score":{"op":"sub","args":[{"op":"const","value":0},{"op":"return","window":5,"args":[{"op":"field","field":"close"}]}]},"gross":0.5,"long_only":true,"universe":false}`),
			Symbols: symbols, Reason: "A fall may reverse.", Evidence: []string{"P1"}}},
	}
	raw, _ := json.Marshal(sub)
	return string(raw)
}

func TestTheoryRecordsAndRepeats(t *testing.T) {
	clock := &brokerAccountClock{now: time.Date(2026, 12, 12, 5, 0, 0, 0, time.UTC)}
	m := storage.NewMemory()
	h := handlerWithOptions(m, "token", clock, ServiceOptions{})
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(context.Background())
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	post := func(body string) theory.Set {
		t.Helper()
		w := call("POST", "/v1/theories", body)
		var set theory.Set
		if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &set) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return set
	}
	day := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	first := post(theorySubmission("LEE", "lee_fall", []string{"LEE"}, day))
	if first.Theories[0].Status != theory.Kept {
		t.Fatal(first.Theories)
	}
	// While the first waits for its check, a renamed copy is a repeat.
	waiting := post(theorySubmission("LEE", "lee_bounce", []string{"LEE"}, day.Add(time.Hour)))
	if got := waiting.Theories[0]; got.Status != theory.Dropped || got.Repeats == nil || got.Repeats.SetID != first.ID || !strings.Contains(got.Dropped, "which is waiting for its history check") {
		t.Fatalf("%+v", got)
	}
	// The history check drops the first; a later copy names that.
	check := theory.Check{Schema: theory.CheckSchema, SetID: first.ID, Number: 1, Attempt: 1, Symbol: "LEE", StrategyID: first.Theories[0].StrategyID, Status: theory.Dropped, Reason: "it lost 4.0% after costs over the whole window",
		Inputs: theory.CheckInputs{Assets: []theory.CheckAsset{}, Trials: []string{"tc-base"}, CutoffNote: "cutoff unknown"}, StartedAt: day.Add(2 * time.Hour), CheckedAt: day.Add(2 * time.Hour)}
	if _, _, err := m.RecordTheoryCheck(context.Background(), check); err != nil {
		t.Fatal(err)
	}
	failed := post(theorySubmission("LEE", "lee_dip", []string{"LEE"}, day.Add(24*time.Hour)))
	if got := failed.Theories[0]; got.Status != theory.Dropped || !strings.Contains(got.Dropped, "which the history check dropped: it lost 4.0% after costs") {
		t.Fatalf("%+v", got)
	}
	// The same rule on another stock is a new theory.
	other := post(theorySubmission("GCI", "lee_fall", []string{"GCI"}, day.Add(25*time.Hour)))
	if other.Theories[0].Status != theory.Kept {
		t.Fatalf("%+v", other.Theories[0])
	}
	// Sending a stored note again returns it unchanged.
	if w := call("POST", "/v1/theories", theorySubmission("LEE", "lee_fall", []string{"LEE"}, day)); w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"kept"`) {
		t.Fatal(w.Code, w.Body)
	}

	read := func(path string) []theoryrecord.Record {
		t.Helper()
		w := call("GET", path, "")
		var got TheoryRecords
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Records == nil {
			t.Fatal(path, w.Code, w.Body)
		}
		return got.Records
	}
	lee := read("/v1/theory-records/stocks/LEE")
	if len(lee) != 3 || lee[0].SetID != failed.ID || lee[0].Stage != theoryrecord.Repeat || lee[2].SetID != first.ID || lee[2].Stage != theoryrecord.Dropped || !lee[2].Failed {
		t.Fatalf("%+v", lee)
	}
	if lee[2].Rule == "" || len(lee[2].Checks) != 1 || lee[2].Checks[0].Reason != check.Reason {
		t.Fatalf("%+v", lee[2])
	}
	// A strategy ID names the spec, not the stocks: the GCI copy shares it.
	if got := read("/v1/theory-records/strategies/" + first.Theories[0].StrategyID); len(got) != 2 || got[0].SetID != other.ID || got[1].SetID != first.ID || got[0].Rule == got[1].Rule {
		t.Fatalf("%+v", got)
	}
	if got := read("/v1/theory-records"); len(got) != 4 || got[0].SetID != other.ID {
		t.Fatalf("%+v", got)
	}
	if got := read("/v1/theory-records/stocks/NWSA"); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	// The counts: two repeats, one kept theory dropped by its check and
	// one waiting, both expressions reading returns, daily.
	w := call("GET", "/v1/theory-outcomes", "")
	var counts theory.Outcomes
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &counts) != nil || counts.Validate() != nil {
		t.Fatal(w.Code, w.Body)
	}
	pair := theory.OutcomeCounts{Tried: 2, Waiting: 1, CheckDropped: 1}
	if counts.Investigations != 4 || counts.Limited || counts.Proposed != 4 || counts.Repeats != 2 || counts.NotKept != 0 || counts.Kept != pair || !counts.AsOf.Equal(clock.now) ||
		len(counts.Kinds) != 1 || counts.Kinds[0] != (theory.OutcomeRow{Value: "expression", OutcomeCounts: pair}) ||
		len(counts.Signals) != 1 || counts.Signals[0].Value != "return" || len(counts.Cadences) != 1 || counts.Cadences[0].Value != "daily" {
		t.Fatalf("%+v", counts)
	}
	for path, want := range map[string]int{"/v1/theory-outcomes?x=1": 400, "/v1/theory-records/stocks/lee": 400, "/v1/theory-records/strategies/strategy-1": 400, "/v1/theory-records?limit=1": 400, "/v1/theory-records/stocks/LEE?x=1": 400} {
		if w := call("GET", path, ""); w.Code != want {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}

func TestAdmitForwardTrialsSkipsARepeat(t *testing.T) {
	ctx := context.Background()
	m := storage.NewMemory()
	now := time.Now().UTC()
	trialBook(t, m, "trial-book", account.BalanceFunded, now.Add(-time.Hour))
	noteAt := now.Add(-48 * time.Hour).Truncate(time.Second)
	original := recordLead(t, m, "LEE", []string{"LEE"}, 21, 0.5, noteAt)
	// A copy of the same rule on the same stocks, stored before step 6 and
	// checked to a better score, is not admitted.
	set, err := m.TheorySet(ctx, original.SetID)
	if err != nil {
		t.Fatal(err)
	}
	twin := set
	twin.ID, twin.NoteAt, twin.RecordedAt = theory.SetID("LEE", noteAt.Add(time.Hour)), noteAt.Add(time.Hour), noteAt.Add(time.Hour+time.Minute)
	if _, _, err := m.RecordTheorySet(ctx, twin); err != nil {
		t.Fatal(err)
	}
	copied := original
	copied.SetID, copied.Attempt = twin.ID, 1
	score := 0.9
	copied.Score = &score
	if _, _, err := m.RecordTheoryCheck(ctx, copied); err != nil {
		t.Fatal(err)
	}
	run, created, err := AdmitForwardTrials(ctx, m, "trial-book", now.Add(2*time.Hour), strings.Repeat("c", 64), nil)
	if err != nil || !created || len(run.Decisions) != 2 {
		t.Fatal(run, created, err)
	}
	skipped, admitted := run.Decisions[0], run.Decisions[1]
	if skipped.SetID != twin.ID || skipped.Status != forwardtrial.Skipped || !strings.Contains(skipped.Reason, "it repeats theory "+original.SetID+"/1") || !strings.Contains(skipped.Reason, "which is a lead") {
		t.Fatalf("%+v", skipped)
	}
	if admitted.SetID != original.SetID || admitted.Status != forwardtrial.Admitted {
		t.Fatalf("%+v", admitted)
	}
}
