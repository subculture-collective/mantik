package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// The rehearsal book's brief lists the forward trials, read separately.
func TestDailyBriefListsForwardTrials(t *testing.T) {
	ctx := context.Background()
	store := storage.NewMemory()
	b := briefTestBook(t)
	if _, e := store.CreateCappedBook(ctx, b.Config); e != nil {
		t.Fatal(e)
	}
	now := time.Now().UTC().Truncate(time.Second)
	handler := HandlerWithClock(store, "brief-token", briefClock{now})
	source := func() BriefSource {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/capped-books/brief/daily-brief-source", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer brief-token")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		var src BriefSource
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &src) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return src
	}
	render := func(src BriefSource) (DailyBrief, string) {
		t.Helper()
		brief, err := BuildDailyBrief(src, nil)
		if err != nil {
			t.Fatal(err)
		}
		var text bytes.Buffer
		if err = RenderDailyBrief(&text, brief); err != nil {
			t.Fatal(err)
		}
		return brief, text.String()
	}
	// Without trials the brief is unchanged.
	if src := source(); src.ForwardTrials != nil {
		t.Fatal("a brief without trials carries a trials read")
	}

	trialBook(t, store, "trial-book", account.BalanceFunded, now.Add(-time.Hour))
	recordLead(t, store, "GCI", []string{"GCI", "NWSA"}, 22, 0.9, now.Add(-48*time.Hour))
	if _, _, err := AdmitForwardTrials(ctx, store, "trial-book", now.Add(2*time.Hour), strings.Repeat("c", 64), nil); err != nil {
		t.Fatal(err)
	}
	src := source()
	if src.ForwardTrials == nil || len(src.ForwardTrials.Trials) != 1 || src.ForwardTrials.Books["trial-book"].Unavailable != "" {
		t.Fatal(src.ForwardTrials)
	}
	brief, text := render(src)
	if len(brief.Trials) != 1 || brief.Trials[0].State != "waiting" || !strings.Contains(text, "Forward trial ft-") || !strings.Contains(text, "[GCI NWSA]") || !strings.Contains(text, "budget none yet") {
		t.Fatal(brief.Trials, text)
	}

	// A read older than the brief's clock is not presented as current.
	stale := src
	stale.ForwardTrials = &BriefForwardTrials{Trials: src.ForwardTrials.Trials, Books: src.ForwardTrials.Books, ObservedAt: src.AsOf.Add(-time.Second)}
	if brief, text = render(stale); len(brief.Trials) != 0 || !strings.Contains(text, "Forward trials: unavailable (observed_before_brief_clock)") {
		t.Fatal(text)
	}
}

func TestBriefTrialsDropFinishedTrialsAfterAWeek(t *testing.T) {
	at := time.Date(2027, 9, 1, 20, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	trial := func(id string, deadline time.Time) forwardtrial.Trial {
		return forwardtrial.Trial{ID: id, BookID: "trial-book", SleeveID: "s-" + id, WindowStart: deadline.Add(-200 * day), WindowEnd: deadline.Add(-60 * day), OutcomeDeadline: deadline}
	}
	f := &BriefForwardTrials{ObservedAt: at, Trials: []forwardtrial.Trial{trial("old", at.Add(-8*day)), trial("recent", at.Add(-2*day)), trial("held", at.Add(-30*day)), trial("closing", at.Add(day))},
		Books: map[string]ForwardTrialBook{"trial-book": {Sleeves: map[string]account.SleeveRecord{"s-held": {Holdings: map[string]string{"LEE": "3"}}}}}}
	got, why := briefTrials(f, at)
	states := map[string]string{}
	for _, t := range got {
		states[t.TrialID] = t.State
	}
	if why != "" || len(got) != 3 || states["recent"] != "finished" || states["held"] != "closing" || states["closing"] != "closing" {
		t.Fatal(states, why)
	}
}

// A concluded trial says how it was assessed and what came of it; a promoted
// trial stays in the brief as a qualified sleeve.
func TestBriefTrialsShowAssessmentAndPromotion(t *testing.T) {
	at := time.Date(2027, 9, 1, 20, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	trial := func(id string) forwardtrial.Trial {
		return forwardtrial.Trial{ID: id, BookID: "trial-book", SleeveID: "s-" + id, WindowStart: at.Add(-300 * day), WindowEnd: at.Add(-111 * day), OutcomeDeadline: at.Add(-21 * day)}
	}
	f := &BriefForwardTrials{ObservedAt: at, Trials: []forwardtrial.Trial{trial("passed"), trial("failed")},
		Books: map[string]ForwardTrialBook{"trial-book": {Sleeves: map[string]account.SleeveRecord{}, Standings: map[string]TrialStanding{
			"s-passed": {Status: "passed", Reason: "forward_only_alpha_passed", Promotion: "promoted", Review: "hold: no_policy_threshold_crossed"},
			"s-failed": {Status: "failed", Reason: "no_forward_trades"},
		}}}}
	got, why := briefTrials(f, at)
	if why != "" || len(got) != 1 || got[0].TrialID != "passed" || got[0].State != "qualified" || got[0].Promotion != "promoted" || got[0].Outcome != "passed (forward_only_alpha_passed)" {
		t.Fatal(got, why)
	}
	var text bytes.Buffer
	if err := RenderDailyBrief(&text, DailyBrief{Trials: got}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text.String(), "assessed passed (forward_only_alpha_passed); promoted; last review hold: no_policy_threshold_crossed") {
		t.Fatal(text.String())
	}
}
