package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// sleeveCycle finds a sleeve's part of a cycle report.
func sleeveCycle(t *testing.T, r kalshi.CycleReport, id string) kalshi.SleeveCycle {
	t.Helper()
	for _, s := range r.Sleeves {
		if s.Sleeve == id {
			return s
		}
	}
	t.Fatalf("no sleeve %s in %+v", id, r)
	return kalshi.SleeveCycle{}
}

// makerOnlyRegistry admits one trial, so these tests follow a single trial
// whatever else the default registry holds.
func makerOnlyRegistry(t *testing.T) *kalshi.RecipeRegistry {
	t.Helper()
	registry := kalshi.NewRecipeRegistry()
	maker, err := kalshi.DefaultWeatherMakerRecipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Register(maker); err != nil {
		t.Fatal(err)
	}
	return registry
}

func TestKalshiCycleStopsATrialAtItsWindowEndAndAssessesIt(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	s, w := newCycleFixture(t, at)
	registry := makerOnlyRegistry(t)
	run, err := AdmitKalshiForwardTrials(ctx, s, calibratedWeather(t), "kalshi", registry, func() time.Time { return at })
	if err != nil {
		t.Fatal(err)
	}
	maker := decisionFor(t, run, "kalshi-weather-maker-v1")
	trials, _ := s.KalshiForwardTrials(ctx)
	if maker.Status != forwardtrial.Admitted || len(trials) != 1 {
		t.Fatal(run)
	}
	trial := trials[0]

	// Inside the window the trial sleeve is not stopped by its trial.
	if _, err := w.Cycle(ctx, s, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	days, _ := s.KalshiCycleDays(ctx, "kalshi")
	if len(days) != 1 || days[0] != "2026-12-14" {
		t.Fatal("cycle date not marked", days)
	}
	// Once the window ends it places nothing new.
	r, err := w.Cycle(ctx, s, trial.WindowEnd.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got := sleeveCycle(t, r, trial.SleeveID); got.Stopped != KalshiStopWindowEnded {
		t.Fatalf("trial sleeve after its window %+v", got)
	}
	if outcomes, _ := s.KalshiTrialOutcomes(ctx); len(outcomes) != 0 {
		t.Fatal("assessed before its outcome deadline", outcomes)
	}
	// After the deadline it is assessed once. No cycled session in a
	// 126-session window is an outage, not a result.
	if _, err := w.Cycle(ctx, s, trial.OutcomeDeadline.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	outcomes, _ := s.KalshiTrialOutcomes(ctx)
	if len(outcomes) != 1 || outcomes[0].Status != forwardtrial.KalshiStatusAbortedOperation || outcomes[0].Reason != forwardtrial.KalshiReasonMissedCycles ||
		outcomes[0].Assessment.ProgrammeTotal != 1 || outcomes[0].Assessment.CycledSessions != 0 || outcomes[0].Assessment.WindowSessions != 126 {
		t.Fatalf("outcome %+v", outcomes)
	}
	if _, err := w.Cycle(ctx, s, trial.OutcomeDeadline.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.KalshiTrialOutcomes(ctx); len(again) != 1 || !again[0].At.Equal(outcomes[0].At) {
		t.Fatal("assessed twice", again)
	}
	standings, err := KalshiTrialStandings(ctx, s, trials)
	if err != nil || standings[trial.ID].Outcome == nil || standings[trial.ID].Promotion != "" {
		t.Fatal(standings, err)
	}
}

func TestOverseeKalshiBookPromotesAPassAndReviewsItDaily(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	s, _ := newCycleFixture(t, at)
	registry := makerOnlyRegistry(t)
	if _, err := AdmitKalshiForwardTrials(ctx, s, calibratedWeather(t), "kalshi", registry, func() time.Time { return at }); err != nil {
		t.Fatal(err)
	}
	trials, _ := s.KalshiForwardTrials(ctx)
	trial := trials[0]
	pass := forwardtrial.KalshiOutcome{Schema: forwardtrial.KalshiOutcomeSchema, TrialID: trial.ID, Venue: forwardtrial.VenueKalshi, BookID: trial.BookID, SleeveID: trial.SleeveID,
		RecipeIdentity: trial.RecipeIdentity, RecipeLabel: trial.RecipeLabel, Status: forwardtrial.KalshiStatusPassed, Reason: forwardtrial.KalshiReasonPassed, At: trial.OutcomeDeadline,
		Assessment: forwardtrial.KalshiAssessment{Policy: forwardtrial.KalshiEventPolicy, Programme: []string{trial.ID}, ProgrammeTotal: 1, Returns: []forwardtrial.KalshiEventReturn{}}}
	if _, _, err := s.RecordKalshiTrialOutcome(ctx, pass); err != nil {
		t.Fatal(err)
	}
	now := trial.OutcomeDeadline.Add(time.Hour)
	book, err := kalshi.OpenPaperBook(ctx, s, "kalshi")
	if err != nil {
		t.Fatal(err)
	}
	o, err := OverseeKalshiBook(ctx, s, book, now)
	promoted := forwardtrial.KalshiPromotedSleeveID(trial.RecipeIdentity)
	if err != nil || len(o.Concluded) != 0 || len(o.Promoted) != 1 || o.Promoted[0] != promoted || len(o.Reviews) != 1 || o.Reviews[0].Action != forwardtrial.KalshiReviewHold {
		t.Fatalf("%+v %v", o, err)
	}
	if o.Controls[trial.SleeveID].Stop != KalshiStopWindowEnded || o.Controls[promoted] != (kalshi.SleeveControl{}) {
		t.Fatal(o.Controls)
	}
	if err := book.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	// The qualified share is 20% of the $10,000 book.
	var sleeve kalshi.PaperSleeve
	book, _ = kalshi.OpenPaperBook(ctx, s, "kalshi")
	for _, sl := range book.Sleeves() {
		if sl.ID == promoted {
			sleeve = sl
		}
	}
	if sleeve.Label != storage.KalshiSleevePromoted || sleeve.Recipe != trial.RecipeIdentity || sleeve.CapitalMicros != 2000*1_000_000 {
		t.Fatalf("promoted sleeve %+v", sleeve)
	}
	// The same day reviews nothing again; the next day does.
	if o, err = OverseeKalshiBook(ctx, s, book, now.Add(time.Minute)); err != nil || len(o.Reviews) != 0 || len(o.Promoted) != 0 {
		t.Fatalf("%+v %v", o, err)
	}
	if o, err = OverseeKalshiBook(ctx, s, book, now.Add(24*time.Hour)); err != nil || len(o.Reviews) != 1 {
		t.Fatalf("%+v %v", o, err)
	}
	// A retirement recorded for a day stops the sleeve.
	retire := o.Reviews[0]
	retire.Day = NewYorkDay(now.Add(48 * time.Hour))
	retire.ID, retire.At, retire.Action, retire.Scale, retire.Reasons = forwardtrial.KalshiReviewID(promoted, retire.Day), now.Add(48*time.Hour), forwardtrial.KalshiReviewRetire, 0, []string{"drawdown_twice_budget"}
	if _, _, err := s.RecordKalshiSleeveReview(ctx, retire); err != nil {
		t.Fatal(err)
	}
	if o, err = OverseeKalshiBook(ctx, s, book, now.Add(48*time.Hour)); err != nil || o.Controls[promoted].Stop != KalshiStopRetired {
		t.Fatalf("%+v %v", o, err)
	}
	standings, err := KalshiTrialStandings(ctx, s, trials)
	if err != nil || standings[trial.ID].Promotion != "retired" || standings[trial.ID].Review.Action != forwardtrial.KalshiReviewRetire {
		t.Fatal(standings, err)
	}

	// The route lists the standing beside the trial.
	mux := http.NewServeMux()
	forwardTrialRoutes(mux, s.Memory)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/forward-trials", nil))
	var listing ForwardTrialListing
	if err := json.Unmarshal(rec.Body.Bytes(), &listing); err != nil || rec.Code != 200 || listing.KalshiStandings[trial.ID].Promotion != "retired" {
		t.Fatal(rec.Code, rec.Body.String(), err)
	}
}

func TestOverseeKalshiBookWaitsForCapital(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	s, _ := newCycleFixture(t, at)
	registry, _ := kalshi.DefaultRecipeRegistry()
	if _, err := AdmitKalshiForwardTrials(ctx, s, calibratedWeather(t), "kalshi", registry, func() time.Time { return at }); err != nil {
		t.Fatal(err)
	}
	trials, _ := s.KalshiForwardTrials(ctx)
	trial := trials[0]
	book, _ := kalshi.OpenPaperBook(ctx, s, "kalshi")
	if err := book.OpenSleeve("filler", storage.KalshiSleeveRehearsal, book.Report().UnallocatedMicros-500*1_000_000, at); err != nil {
		t.Fatal(err)
	}
	if err := book.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	pass := forwardtrial.KalshiOutcome{Schema: forwardtrial.KalshiOutcomeSchema, TrialID: trial.ID, Venue: forwardtrial.VenueKalshi, BookID: trial.BookID, SleeveID: trial.SleeveID,
		RecipeIdentity: trial.RecipeIdentity, RecipeLabel: trial.RecipeLabel, Status: forwardtrial.KalshiStatusPassed, Reason: forwardtrial.KalshiReasonPassed, At: trial.OutcomeDeadline,
		Assessment: forwardtrial.KalshiAssessment{Policy: forwardtrial.KalshiEventPolicy, Programme: []string{trial.ID}, ProgrammeTotal: 1, Returns: []forwardtrial.KalshiEventReturn{}}}
	if _, _, err := s.RecordKalshiTrialOutcome(ctx, pass); err != nil {
		t.Fatal(err)
	}
	book, _ = kalshi.OpenPaperBook(ctx, s, "kalshi")
	o, err := OverseeKalshiBook(ctx, s, book, trial.OutcomeDeadline.Add(time.Hour))
	if err != nil || len(o.Promoted) != 0 || len(o.Waiting) != 1 || len(o.Reviews) != 0 {
		t.Fatalf("%+v %v", o, err)
	}
	standings, _ := KalshiTrialStandings(ctx, s, trials)
	if standings[trial.ID].Promotion != "waiting" {
		t.Fatal(standings)
	}
}
