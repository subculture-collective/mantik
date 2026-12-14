package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
	"git.subcult.tv/subculture-collective/mantik/internal/routing"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theorycheck"
)

// researchService has an open case about POST, a holding in TEST, and a
// followed account that names TEST. It counts the cases it closes. Extra
// answers are added to it.
func researchService(t *testing.T, closed *[]string, extra ...map[string]any) string {
	t.Helper()
	at := time.Now().UTC().Add(-time.Hour)
	c := domain.RoutingCase{ID: "case-1", Owner: routing.OwnedSocialResearchSource, Behavior: "research", Status: "open", UpdatedAt: at}
	answers := map[string]any{
		"/v1/cases": http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			now := c
			if len(*closed) > 0 {
				now.Status = "closed"
			}
			_ = json.NewEncoder(w).Encode(domain.CaseCatalog{Routing: []domain.RoutingCase{now, {ID: "case-2", Owner: "someone-else", Behavior: "research", Status: "open"}}})
		}),
		"/v1/cases/case-1":       domain.CaseInspection{Routing: &c, LastDefinition: &domain.TriggerDefinition{Requirements: domain.SourceRequirements{Symbol: "POST"}}},
		"/v1/market/stocks/POST": testStock("POST"),
		"/v1/market/quotes":      service.MarketQuotes{Quotes: []alpaca.StockQuote{{Symbol: "TEST", Price: 110, PreviousClose: 100}}},
		"/v1/routing-cases/case-1/close": http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			*closed = append(*closed, "case-1")
			_, _ = w.Write([]byte(`{"status":"closed"}`))
		}),
	}
	for _, e := range extra {
		maps.Copy(answers, e)
	}
	return tuiService(t, answers)
}

func TestResearchInvestigatesWhatIsDue(t *testing.T) {
	var closed []string
	var out bytes.Buffer
	asked := map[string]string{}
	env := &tuiEnv{ctx: t.Context(), base: researchService(t, &closed), dir: t.TempDir()}
	r := autoResearch{env: env, again: 20 * time.Hour, max: 1, now: time.Now, out: &out, write: func(_ context.Context, v stockNote) (noteWriteUp, error) {
		asked[v.Symbol] = v.Question
		return noteWriteUp{Summary: "Fine."}, nil
	}}
	// The stock a post asked about comes first, and answering closes its case.
	if err := r.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || !strings.Contains(asked["POST"], "posted about") || len(closed) != 1 {
		t.Fatal(asked, closed)
	}
	// Then the one held and followed, which moved 10%.
	r.max = 5
	notes, err := env.notes()
	if err != nil || len(notes) != 1 || notes[0].WriteUp == nil {
		t.Fatal(notes, err)
	}
	env.forget()
	if err := r.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(asked["TEST"], "+10.00%") || !strings.Contains(out.String(), "Investigated TEST") {
		t.Fatal(asked, out.String())
	}
	// A stock with a fresh note is not due again.
	due, err := researchDue(t.Context(), env, time.Now(), 20*time.Hour, 0)
	if err != nil || len(due) != 0 {
		t.Fatal(due, err)
	}
	if due, err = researchDue(t.Context(), env, time.Now().Add(21*time.Hour), 20*time.Hour, 0); err != nil || len(due) != 1 || due[0].Symbol != "TEST" {
		t.Fatal(due, err)
	}
}

func TestResearchQueuesScanPicksLast(t *testing.T) {
	var closed []string
	row := func(symbol, reason string) marketscan.Row {
		return marketscan.Row{AssetID: "id-" + symbol, Symbol: symbol, Reason: reason}
	}
	scan := marketscan.Scan{Picks: []marketscan.Row{row("TEST", "It rose 10.0%."), row("MOVE", "It rose 14.0% on 5.0 times its usual volume."), row("GAPS", "It fell 3.0%."), row("LAST", "It rose 1.0%.")}}
	env := &tuiEnv{ctx: t.Context(), base: researchService(t, &closed, map[string]any{"/v1/market/scan": scan}), dir: t.TempDir()}
	symbols := func(due []researchTask) string {
		out := []string{}
		for _, d := range due {
			out = append(out, d.Symbol)
		}
		return strings.Join(out, ",")
	}
	// The top three picks come after the post's stock and the held one; TEST
	// is due already, so it is not added twice.
	due, err := researchDue(t.Context(), env, time.Now(), 20*time.Hour, 3)
	if err != nil || symbols(due) != "POST,TEST,MOVE,GAPS" || due[2].Question != "It rose 14.0% on 5.0 times its usual volume. What explains that?" {
		t.Fatal(symbols(due), due, err)
	}
	if due, err = researchDue(t.Context(), env, time.Now(), 20*time.Hour, 0); err != nil || symbols(due) != "POST,TEST" {
		t.Fatal(symbols(due), err)
	}
	// A pick with a fresh note is not due.
	if _, err := saveInvestigation(filepath.Join(env.dir, "investigations"), stockNote{Schema: investigationSchema, Symbol: "MOVE", At: time.Now().UTC().Truncate(time.Second), Evidence: []noteEvidence{}, Missing: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	env.forget()
	if due, err = researchDue(t.Context(), env, time.Now(), 20*time.Hour, 3); err != nil || symbols(due) != "POST,TEST,GAPS" {
		t.Fatal(symbols(due), err)
	}
}

// A case an insider filing opened is investigated first, with the filing's
// own question, and closed by the note that answers it.
func TestResearchAsksWhatAnInsiderFilingSaid(t *testing.T) {
	var closed []string
	at := time.Now().UTC().Add(-time.Hour)
	c := domain.RoutingCase{ID: "case-sec", Owner: routing.OwnedSECMarketSource, Behavior: "research", Status: "open", UpdatedAt: at}
	question := "A director bought $250K of FILE on the open market. What in the other evidence explains the purchase?"
	base := tuiService(t, map[string]any{
		"/v1/cases":          domain.CaseCatalog{Routing: []domain.RoutingCase{c}},
		"/v1/cases/case-sec": domain.CaseInspection{Routing: &c, LastDefinition: &domain.TriggerDefinition{Requirements: domain.SourceRequirements{Symbol: "FILE"}}},
		"/v1/sec-market-research": storage.SECMarketResearchCatalog{Capacity: 256, Records: []domain.SECMarketResearchDispatch{
			{CaseID: "case-sec", Command: domain.SECMarketResearchCommand{Symbol: "FILE", Question: question}}}},
		"/v1/market/stocks/FILE": testStock("FILE"),
		"/v1/routing-cases/case-sec/close": http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			closed = append(closed, "case-sec")
			_, _ = w.Write([]byte(`{"status":"closed"}`))
		}),
	})
	asked := map[string]string{}
	env := &tuiEnv{ctx: t.Context(), base: base, dir: t.TempDir()}
	r := autoResearch{env: env, again: 20 * time.Hour, max: 1, now: time.Now, out: &bytes.Buffer{}, write: func(_ context.Context, v stockNote) (noteWriteUp, error) {
		asked[v.Symbol] = v.Question
		return noteWriteUp{Summary: "Fine."}, nil
	}}
	if err := r.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if asked["FILE"] != question || len(closed) != 1 {
		t.Fatal(asked, closed)
	}
}

func TestResearchSavesNoNoteWhenTheModelCannotBeCalled(t *testing.T) {
	var closed []string
	var out bytes.Buffer
	fail := errors.New("not signed in")
	env := &tuiEnv{ctx: t.Context(), base: researchService(t, &closed), dir: t.TempDir()}
	r := autoResearch{env: env, again: 20 * time.Hour, max: 5, now: time.Now, out: &out, write: func(context.Context, stockNote) (noteWriteUp, error) { return noteWriteUp{}, fail }}
	if err := r.run(t.Context()); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	fail = errCallsUsedUp // not a fault: the next day has more
	if err := r.run(t.Context()); err != nil || !strings.Contains(out.String(), "used up") {
		t.Fatal(err, out.String())
	}
	if list, err := loadInvestigations(filepath.Join(env.dir, "investigations"), 9); err != nil || len(list) != 0 || len(closed) != 0 {
		t.Fatal(list, closed, err)
	}
	// An unusable reply is saved, so it is not asked for again at once.
	fail = &replyError{"the model's reply cited no evidence"}
	if err := r.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if list, _ := env.notes(); len(list) != 2 || list[0].WriteUpFailure == "" {
		t.Fatal(list)
	}
}

func TestResearchCommand(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var closed []string
	var out, diag bytes.Buffer
	base := researchService(t, &closed)
	if err := Run(t.Context(), []string{"research", "--api-url", base, "--dir", t.TempDir(), "--show"}, &out, &diag); err != nil || !strings.Contains(out.String(), "POST") || !strings.Contains(out.String(), "TEST") || len(closed) != 0 {
		t.Fatal(out.String(), closed, err)
	}
	for _, args := range [][]string{{"--max", "0"}, {"--writer", "nobody"}, {"--again", "1s"}, {"extra"}} {
		if err := Run(t.Context(), append([]string{"research"}, args...), &out, &diag); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Error(args, err)
		}
	}
}

// A collector run before its window opened is not a missed one.
func TestCycleState(t *testing.T) {
	opens := time.Date(2026, 12, 14, 14, 30, 0, 0, time.UTC)
	windows := []forward.Record{{Declaration: forward.Declaration{ID: "window-1", WindowStart: opens}}}
	for _, c := range []struct {
		record service.QualCycleRecord
		want   string
	}{
		{service.QualCycleRecord{Status: "missed", DeclarationID: "window-1", At: opens.Add(-time.Hour)}, "too early"},
		{service.QualCycleRecord{Status: "early", DeclarationID: "window-1", At: opens.Add(-time.Hour)}, "too early"},
		{service.QualCycleRecord{Status: "missed", DeclarationID: "window-1", At: opens.Add(time.Hour)}, "missed"},
		{service.QualCycleRecord{Status: "missed", DeclarationID: "window-2", At: opens.Add(-time.Hour)}, "missed"},
		{service.QualCycleRecord{Status: "failed", DeclarationID: "window-1", At: opens.Add(time.Hour)}, "failed"},
	} {
		if got, _, _ := cycleState(c.record, windows); got != c.want {
			t.Errorf("%+v is %q, want %q", c.record, got, c.want)
		}
	}
}

func TestUnitState(t *testing.T) {
	next := time.Now().Add(time.Hour)
	for want, u := range map[string]tuiUnit{
		"waits for its next run": {Unit: "mantik-qual-collect.service", Active: "inactive", Sub: "dead", Timed: true, Next: next},
		"inactive (dead)":        {Unit: "mantik-other.service", Active: "inactive", Sub: "dead"},
		"failed (failed)":        {Unit: "mantik-qual-collect.service", Active: "failed", Sub: "failed", Timed: true},
		"running":                {Unit: supervisorUnit, Active: "active", Sub: "running"},
		"next run " + next.Local().Format(localClock): {Unit: "mantik-qual-collect.timer", Active: "active", Sub: "waiting", Timed: true, Next: next},
		"up 2 hours (healthy)":                        {Unit: "mantik-dev-postgres-1", Active: "active", Sub: "Up 2 hours (healthy)", Docker: true},
	} {
		if got, _ := u.state(); got != want {
			t.Errorf("%s is %q, want %q", u.Unit, got, want)
		}
	}
}

func TestWindowState(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	window := func(id string, declared, start time.Duration) forward.Record {
		return forward.Record{DeclaredAt: now.Add(declared), Declaration: forward.Declaration{ID: id, BookID: "book", SleeveID: "sleeve", StrategyID: "strategy", WindowStart: now.Add(start), WindowEnd: now.Add(start + 90*24*time.Hour), EligibilityTTLSeconds: 365 * 24 * 3600, OutcomeDeadline: now.Add(start + 120*24*time.Hour)}}
	}
	old, next := window("old", -2*time.Hour, -time.Hour), window("next", -time.Hour, 72*time.Hour)
	for name, c := range map[string]struct {
		window forward.Record
		all    []forward.Record
		want   string
	}{
		"alone":    {old, []forward.Record{old}, "open"},
		"replaced": {old, []forward.Record{next, old}, "replaced"},
		"newest":   {next, []forward.Record{next, old}, "opens in 3 days"},
	} {
		if got, _ := windowState(c.window, c.all, now); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// An any-stock watch names no stocks of its own: research follows the cases
// its posts open.
func TestResearchFollowsAnyStockPosts(t *testing.T) {
	at := time.Now().UTC().Add(-time.Hour)
	c := domain.RoutingCase{ID: "case-1", Owner: routing.OwnedSocialResearchSource, Behavior: "research", Status: "open", UpdatedAt: at}
	policy := socialwatch.Policy{ID: "watch-someone", Provider: "bluesky", AccountID: "did:plc:someone", Symbols: []string{}, AnyStock: true, Behavior: "research", MaxObservationDelaySeconds: 86400, Enabled: true}
	env := &tuiEnv{ctx: t.Context(), dir: t.TempDir(), base: tuiService(t, map[string]any{
		"/v1/cases":          domain.CaseCatalog{Routing: []domain.RoutingCase{c}},
		"/v1/cases/case-1":   domain.CaseInspection{Routing: &c, LastDefinition: &domain.TriggerDefinition{Requirements: domain.SourceRequirements{Symbol: "CSCO"}}},
		"/v1/social-history": socialwatch.Catalog{ReceiverID: "receiver-1", Watches: []socialwatch.WatchView{{Policy: socialwatch.PolicyRecord{Command: socialwatch.PolicyCommand{Policy: policy}}}}, History: []socialwatch.Entry{}},
	})}
	due, err := researchDue(t.Context(), env, time.Now(), 20*time.Hour, 0)
	if err != nil || len(due) == 0 || due[0].Symbol != "CSCO" || !strings.Contains(due[0].Question, "posted about") {
		t.Fatal(due, err)
	}
	for _, task := range due {
		if !stockSymbol.MatchString(task.Symbol) {
			t.Fatal(due)
		}
	}
}

// theoryWriteUp proposes one theory that compiles and one that does not.
func theoryWriteUp(_ context.Context, v stockNote) (noteWriteUp, error) {
	return noteWriteUp{Provider: "claude", Model: "claude-sonnet-5-5", PromptSHA256: strings.Repeat("d", 64), Summary: "Fine.",
		Findings: []noteFinding{{Text: "Cited.", Evidence: []string{"P1"}}},
		Theories: []theory.Proposal{
			{Spec: json.RawMessage(`{"name":"fall","score":{"op":"sub","args":[{"op":"const","value":0},{"op":"return","window":5,"args":[{"op":"field","field":"close"}]}]},"gross":0.5,"long_only":true,"universe":false}`),
				Symbols: []string{v.Symbol}, Reason: "A fall may reverse.", Evidence: []string{"P1"}},
			{Spec: json.RawMessage(`{"name":"magic","score":{"op":"forecast"}}`), Symbols: []string{v.Symbol}, Reason: "Magic.", Evidence: []string{"P1"}},
		}}, nil
}

func TestResearchRecordsTheories(t *testing.T) {
	var closed []string
	var got []theory.Submission
	recorder := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var sub theory.Submission
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&sub) != nil {
			w.WriteHeader(400)
			return
		}
		got = append(got, sub)
		set, err := theorycheck.Build(sub, time.Now())
		if err != nil {
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(set)
	})
	env := &tuiEnv{ctx: t.Context(), base: researchService(t, &closed, map[string]any{"/v1/theories": recorder}), dir: t.TempDir()}
	r := autoResearch{env: env, again: 20 * time.Hour, max: 1, now: time.Now, out: &bytes.Buffer{}, write: theoryWriteUp}
	if err := r.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Symbol != "POST" || len(got[0].Evidence) == 0 || got[0].Proposer.Model != "claude-sonnet-5-5" {
		t.Fatalf("%+v", got)
	}
	notes, err := env.notes()
	if err != nil || len(notes) != 1 || notes[0].Theories == nil || notes[0].TheoriesFailure != "" {
		t.Fatal(notes, err)
	}
	ts := notes[0].Theories.Theories
	if len(ts) != 2 || ts[0].Status != theory.Kept || ts[1].Status != theory.Dropped {
		t.Fatalf("%+v", ts)
	}
	text := strings.Join(stockNoteLines(notes[0], 120), "\n")
	if !strings.Contains(text, "THEORIES") || !strings.Contains(text, "1. fall, daily rule on POST: A fall may reverse. [P1]") || !strings.Contains(text, "2. Dropped, because its spec does not compile") {
		t.Fatal(text)
	}
}

func TestResearchKeepsTheNoteWhenTheoriesCannotBeRecorded(t *testing.T) {
	var closed []string
	env := &tuiEnv{ctx: t.Context(), base: researchService(t, &closed, map[string]any{"/v1/theories": 503}), dir: t.TempDir()}
	r := autoResearch{env: env, again: 20 * time.Hour, max: 1, now: time.Now, out: &bytes.Buffer{}, write: theoryWriteUp}
	if err := r.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	notes, err := env.notes()
	if err != nil || len(notes) != 1 || notes[0].Theories != nil || notes[0].TheoriesFailure == "" || len(notes[0].WriteUp.Theories) != 2 || len(closed) != 1 {
		t.Fatal(notes, err, closed)
	}
	if text := strings.Join(stockNoteLines(notes[0], 120), "\n"); !strings.Contains(text, "2 theories proposed but not recorded") {
		t.Fatal(text)
	}
}

func TestResearchFunnel(t *testing.T) {
	at := time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)
	var closed []string
	id := theory.SetID("POST", at)
	scan := marketscan.Scan{SessionDate: "2026-12-14", ObservedAt: at, Picks: []marketscan.Row{{Symbol: "POST"}}}
	reason := "at 20 basis points of slippage it returned -1%"
	for _, available := range []bool{false, true} {
		answers := map[string]any{
			"/v1/market/scan":                http.HandlerFunc(http.NotFound),
			"/v1/theories/" + id:             theory.Set{ID: id, Theories: []theory.Theory{{Number: 1, Status: theory.Kept}}},
			"/v1/theory-checks/" + id + "/1": theory.Check{SetID: id, Number: 1, Attempt: 2, Status: theory.Dropped, Reason: reason},
		}
		if available {
			answers["/v1/market/scan"] = scan
		}
		e := &tuiEnv{ctx: t.Context(), base: researchService(t, &closed, answers), dir: t.TempDir()}
		run := researchRun{Started: at.Add(-time.Minute), Notes: map[string]noteCounts{}}
		if available {
			run.Started = at.Add(time.Minute)
		}
		if _, err := researchQueue(t.Context(), e, run.Started, time.Hour, 10, &run); err != nil {
			t.Fatal(err)
		}
		if available && (run.Picks == nil || *run.Picks != 1 || !run.ObservedAt.Before(run.Started)) || !available && (run.Picks != nil || run.Scan != "unavailable") {
			t.Fatal(run)
		}
		n := stockNote{Symbol: "POST", At: at, WriteUp: &noteWriteUp{Theories: []theory.Proposal{{}}}, TheoriesFailure: "lost acknowledgement"}
		run.saved(n)
		run.saved(n)
		run.saved(stockNote{Symbol: "TEST", At: at, WriteUp: &noteWriteUp{}})
		var log, out bytes.Buffer
		if err := run.save(e.dir, &log); err != nil {
			t.Fatal(err)
		}
		name := strings.Fields(log.String())[2]
		if err := runResearch(t.Context(), []string{"--api-url", e.base, "--dir", e.dir, "--funnel", name}, &out, &log); err != nil {
			t.Fatal(err)
		}
		var got funnelCounts
		if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Notes != 2 || got.ProseOnly != 1 || got.DeliveryErrors != 1 || got.RecoveredSets != 1 || got.Kept != 1 || got.Attempts != 2 || got.Drops[reason] != 1 || got.TypedProposals != 1 {
			t.Fatal(err, got)
		}
	}
}
