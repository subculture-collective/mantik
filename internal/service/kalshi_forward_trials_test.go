package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func kalshiTrialStore(t *testing.T, balance int64) (*storage.Memory, *kalshi.RecipeRegistry) {
	t.Helper()
	m := storage.NewMemory()
	if _, err := m.CreateKalshiBook(context.Background(), storage.KalshiBook{ID: "kalshi-book", InitialMicros: balance * 1_000_000}); err != nil {
		t.Fatal(err)
	}
	// The admission rules are tested on one recipe the history check can run
	// and one it cannot; the default registry holds more of the second kind.
	registry := kalshi.NewRecipeRegistry()
	maker, err := kalshi.DefaultWeatherMakerRecipe()
	if err != nil {
		t.Fatal(err)
	}
	longshot, err := kalshi.DefaultLongshotRecipe()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []kalshi.Recipe{maker, longshot} {
		if _, err := registry.Register(r); err != nil {
			t.Fatal(err)
		}
	}
	return m, registry
}

func TestAdmitKalshiForwardTrialsAdmitsTheTwoSidedMakerOnItsDeclaration(t *testing.T) {
	m, _ := kalshiTrialStore(t, 10000)
	registry, err := kalshi.DefaultRecipeRegistry()
	if err != nil {
		t.Fatal(err)
	}
	run, err := AdmitKalshiForwardTrials(context.Background(), m, calibratedWeather(t), "kalshi-book", registry, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := decisionFor(t, run, "kalshi-weather-two-sided-v1"); d.Status != forwardtrial.Admitted || d.Reason != forwardtrial.ReasonKalshiAdmitted || d.HistoryCheckID != "" {
		t.Fatal(d)
	}
}

// weatherHistory is retained forecasts and results for admission's
// calibration gate.
type weatherHistory struct {
	predictions []storage.KalshiWeatherPrediction
	settlements []storage.KalshiWeatherSettlement
}

func (w weatherHistory) KalshiWeatherPredictions(context.Context, time.Time) ([]storage.KalshiWeatherPrediction, error) {
	return w.predictions, nil
}

func (w weatherHistory) KalshiWeatherSettlements(context.Context, time.Time) ([]storage.KalshiWeatherSettlement, error) {
	return w.settlements, nil
}

// pairedWeather is weatherHistory with the rest of the record admission
// compares forecasts with the market on.
type pairedWeather struct{ weatherHistory }

func (pairedWeather) KalshiClaimsPredictions(context.Context, time.Time) ([]storage.KalshiClaimsPrediction, error) {
	return nil, nil
}

func (pairedWeather) KalshiMarketsAsOf(context.Context, time.Time) ([]storage.KalshiMarket, error) {
	return nil, nil
}

func (pairedWeather) KalshiResultAsOf(context.Context, string, time.Time) (storage.KalshiResult, bool, error) {
	return storage.KalshiResult{}, false, nil
}

// priced gives every forecast a fresh market midpoint: 30 cents where YES
// happened and 70 cents where it did not when the market was wrong, and the
// reverse when it was right.
func (w weatherHistory) priced(marketWrong bool) weatherHistory {
	for i := range w.predictions {
		bid := int64(690000)
		if w.settlements[i].Yes == marketWrong {
			bid = 290000
		}
		w.predictions[i].Benchmark = &storage.KalshiBenchmark{Status: "fresh", ObservedAt: w.predictions[i].AsOf, BidMicros: bid, AskMicros: bid + 20000, MidpointMicros: float64(bid + 10000)}
	}
	return w
}

// settledWeather is n settled forecasts of the baseline model at probability p.
func settledWeather(n int, p float64) weatherHistory {
	var w weatherHistory
	base := time.Date(2020, 1, 1, 15, 0, 0, 0, time.UTC)
	for i := range n {
		at := base.Add(time.Duration(i) * 24 * time.Hour)
		ticker := "KXHIGHCHI-DAY" + strconv.Itoa(i) + "-T50"
		w.predictions = append(w.predictions, storage.KalshiWeatherPrediction{ID: "p" + strconv.Itoa(i), MarketTicker: ticker, ModelVersion: kalshi.WeatherModelVersion, AsOf: at, RecordedAt: at, CloseTime: at.Add(time.Hour), Probability: p})
		w.settlements = append(w.settlements, storage.KalshiWeatherSettlement{MarketTicker: ticker, Yes: i%2 == 0, SettledAt: at.Add(2 * time.Hour), ObservedAt: at.Add(3 * time.Hour)})
	}
	return w
}

// calibratedWeather has 20 settled forecasts in the 50-60% bucket that were
// closer than the market's price, enough for both weather recipes to quote.
func calibratedWeather(t *testing.T) pairedWeather {
	t.Helper()
	return pairedWeather{settledWeather(20, .55).priced(true)}
}

func TestAdmitKalshiForwardTrialsWaitsForTheForecastToBeatTheMarket(t *testing.T) {
	ctx := context.Background()
	m, registry := kalshiTrialStore(t, 10000)
	for name, history := range map[string]weatherHistory{
		"market closer": settledWeather(40, .55).priced(false),
		"no prices":     settledWeather(40, .55),
	} {
		run, err := AdmitKalshiForwardTrials(ctx, m, pairedWeather{history}, "kalshi-book", registry, nil)
		if err != nil {
			t.Fatal(name, err)
		}
		if d := decisionFor(t, run, "kalshi-weather-maker-v1"); d.Status != forwardtrial.Skipped || d.Reason != forwardtrial.ReasonKalshiMarketBetter {
			t.Fatal(name, d)
		}
	}
	if trials, _ := m.KalshiForwardTrials(ctx); len(trials) != 0 {
		t.Fatal("a forecast worse than the market was trialled", trials)
	}
}

func TestAdmitKalshiForwardTrialsWaitsForCalibration(t *testing.T) {
	ctx := context.Background()
	m, registry := kalshiTrialStore(t, 10000)
	// 19 settled in a bucket it may quote in, and many in the 0-10% bucket,
	// where it may not quote: not yet.
	short := settledWeather(19, .55)
	low := settledWeather(60, .05)
	for i := range low.predictions {
		low.predictions[i].ID += "-low"
		low.predictions[i].MarketTicker += "L"
		low.settlements[i].MarketTicker += "L"
	}
	short.predictions = append(short.predictions, low.predictions...)
	short.settlements = append(short.settlements, low.settlements...)
	run, err := AdmitKalshiForwardTrials(ctx, m, pairedWeather{short}, "kalshi-book", registry, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := decisionFor(t, run, "kalshi-weather-maker-v1"); d.Status != forwardtrial.Skipped || d.Reason != forwardtrial.ReasonKalshiUncalibrated {
		t.Fatal(d)
	}
	if trials, _ := m.KalshiForwardTrials(ctx); len(trials) != 0 {
		t.Fatal("an uncalibrated recipe was trialled", trials)
	}
	if _, err := AdmitKalshiForwardTrials(ctx, m, nil, "kalshi-book", registry, nil); err == nil {
		t.Fatal("admitted a calibrated recipe without forecast history")
	}
	run, err = AdmitKalshiForwardTrials(ctx, m, calibratedWeather(t), "kalshi-book", registry, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := decisionFor(t, run, "kalshi-weather-maker-v1"); d.Status != forwardtrial.Admitted {
		t.Fatal(d)
	}
}

// recordKalshiCheck records a finished history check of identity.
func recordKalshiCheck(t *testing.T, m *storage.Memory, identity, suffix, verdict string, at time.Time) storage.KalshiHistoryCheck {
	t.Helper()
	ctx := context.Background()
	id := "khc-" + identity[:12] + "-" + at.UTC().Format("20060102T150405Z") + "-" + suffix
	if err := m.StartKalshiHistoryCheck(ctx, storage.KalshiHistoryCheckRun{ID: id, RecipeIdentity: identity, StartedAt: at}); err != nil {
		t.Fatal(err)
	}
	record := `{"verdict":"` + verdict + `","id":"` + id + `"}`
	sum := sha256.Sum256([]byte(record))
	c := storage.KalshiHistoryCheck{ID: id, RecipeIdentity: identity, Verdict: verdict, Record: record, SHA256: hex.EncodeToString(sum[:]), FinishedAt: at.Add(time.Minute)}
	if err := m.RecordKalshiHistoryCheck(ctx, c); err != nil {
		t.Fatal(err)
	}
	return c
}

func decisionFor(t *testing.T, run forwardtrial.KalshiRun, label string) forwardtrial.KalshiDecision {
	t.Helper()
	for _, d := range run.Decisions {
		if d.RecipeLabel == label {
			return d
		}
	}
	t.Fatal("no decision for", label, run)
	return forwardtrial.KalshiDecision{}
}

func TestKalshiTrialPolicyMatchesTheRecipes(t *testing.T) {
	if forwardtrial.KalshiEventPolicy != kalshi.ProspectiveKalshiEventPolicy {
		t.Fatal("Kalshi trial policy differs from the recipes' evaluation")
	}
	e := kalshi.ProspectiveKalshiEventEvaluation()
	if e.MinimumEvents != forwardtrial.KalshiMinimumEvents || e.WindowSessions != forwardtrial.KalshiWindowSessions {
		t.Fatal(e)
	}
}

func TestAdmitKalshiForwardTrialsDeclaresBeforeTheSleeveOpens(t *testing.T) {
	ctx := context.Background()
	m, registry := kalshiTrialStore(t, 10000)
	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	_, longshot, _ := registry.LookupLabel("kalshi-longshot-v1")
	_, maker, _ := registry.LookupLabel("kalshi-weather-maker-v1")

	// Longshot can be history-checked and has no check: it waits for a lead.
	// The maker cannot be checked: it is admitted on its declaration.
	run, err := AdmitKalshiForwardTrials(ctx, m, calibratedWeather(t), "kalshi-book", registry, clock)
	if err != nil || run.Venue != forwardtrial.VenueKalshi || run.Running != 1 || run.Programme != 1 || len(run.Decisions) != 2 {
		t.Fatal(run, err)
	}
	if d := decisionFor(t, run, "kalshi-longshot-v1"); d.Status != forwardtrial.Skipped || d.Reason != forwardtrial.ReasonKalshiNoLead {
		t.Fatal(d)
	}
	d := decisionFor(t, run, "kalshi-weather-maker-v1")
	if d.Status != forwardtrial.Admitted || d.Reason != forwardtrial.ReasonKalshiAdmitted || d.HistoryCheckID != "" {
		t.Fatal(d)
	}
	trials, err := m.KalshiForwardTrials(ctx)
	if err != nil || len(trials) != 1 {
		t.Fatal(trials, err)
	}
	tr := trials[0]
	spec, _ := registry.Lookup(maker)
	if tr.ID != d.TrialID || tr.RecipeIdentity != maker || tr.Venue != forwardtrial.VenueKalshi || tr.BudgetMicros != 1000*1_000_000 || tr.MinimumEvents != 60 || tr.WindowSessions != 126 ||
		strings.Join(tr.Series, ",") != strings.Join(spec.Spec().Scope.Series, ",") || !tr.DeclaredAt.Equal(now) || !tr.WindowStart.Equal(now) || tr.Validate() != nil {
		t.Fatal(tr)
	}
	var declared kalshi.RecipeSpec
	if err := json.Unmarshal(tr.Recipe, &declared); err != nil {
		t.Fatal(err)
	}
	if identity, err := kalshi.RecipeIdentity(declared); err != nil || identity != maker {
		t.Fatal("declared recipe is not the trialled identity", identity, err)
	}
	log, err := m.KalshiBookLog(ctx, "kalshi-book")
	if err != nil || len(log.Sleeves) != 1 || log.Sleeves[0].ID != tr.SleeveID || log.Sleeves[0].Label != storage.KalshiSleeveTrial || log.Sleeves[0].CapitalMicros != tr.BudgetMicros {
		t.Fatal(log, err)
	}
	book, err := kalshi.LoadPaperBook(log)
	if err != nil || book.Sleeves()[0].Recipe != maker {
		t.Fatal(book.Sleeves(), err)
	}

	// A dropped check keeps longshot out; a repeat of the maker is refused.
	recordKalshiCheck(t, m, longshot, "AAAAAAAA", "dropped", now.Add(-time.Hour))
	again, err := AdmitKalshiForwardTrials(ctx, m, calibratedWeather(t), "kalshi-book", registry, clock)
	if err != nil || again.Running != 1 || len(again.Reopened) != 0 {
		t.Fatal(again, err)
	}
	if d := decisionFor(t, again, "kalshi-longshot-v1"); d.Reason != forwardtrial.ReasonKalshiDropped {
		t.Fatal(d)
	}
	if d := decisionFor(t, again, "kalshi-weather-maker-v1"); d.Status != forwardtrial.Skipped || d.Reason != forwardtrial.ReasonKalshiTrialled {
		t.Fatal(d)
	}

	// A later failed run concludes nothing; a later pass makes it a lead.
	recordKalshiCheck(t, m, longshot, "BBBBBBBB", "failed", now.Add(-50*time.Minute))
	if run, err := AdmitKalshiForwardTrials(ctx, m, calibratedWeather(t), "kalshi-book", registry, clock); err != nil || decisionFor(t, run, "kalshi-longshot-v1").Reason != forwardtrial.ReasonKalshiDropped {
		t.Fatal(run, err)
	}
	pass := recordKalshiCheck(t, m, longshot, "CCCCCCCC", "passed_filter", now.Add(-40*time.Minute))
	led, err := AdmitKalshiForwardTrials(ctx, m, calibratedWeather(t), "kalshi-book", registry, clock)
	if err != nil || led.Running != 2 || led.Programme != 2 {
		t.Fatal(led, err)
	}
	if d := decisionFor(t, led, "kalshi-longshot-v1"); d.Status != forwardtrial.Admitted || d.HistoryCheckID != pass.ID || d.Reason != forwardtrial.ReasonKalshiHistoryOK {
		t.Fatal(d)
	}
	trials, _ = m.KalshiForwardTrials(ctx)
	if len(trials) != 2 || trials[1].HistoryCheckID != pass.ID || trials[1].HistoryCheckSHA256 != pass.SHA256 {
		t.Fatal(trials)
	}
}

func TestAdmitKalshiForwardTrialsKeepsTheOwnersLimits(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	// A book that cannot fund a $1,000 trial admits nothing.
	m, registry := kalshiTrialStore(t, 500)
	run, err := AdmitKalshiForwardTrials(ctx, m, calibratedWeather(t), "kalshi-book", registry, clock)
	if err != nil || decisionFor(t, run, "kalshi-weather-maker-v1").Reason != forwardtrial.ReasonKalshiNoBudget {
		t.Fatal(run, err)
	}

	// 8 running trials fill the places. Their declarations were recorded
	// without their sleeves, as a crash between the two leaves them, so the
	// run opens the sleeves first.
	m, registry = kalshiTrialStore(t, 10000)
	earlier := now.Add(-time.Hour)
	for i := range 8 {
		identity := strings.Repeat(string("01234567"[i]), 64)
		id, sleeve := forwardtrial.KalshiIDs(identity)
		end, deadline := forwardtrial.KalshiWindow(earlier, 126)
		tr := forwardtrial.KalshiTrial{Schema: forwardtrial.KalshiTrialSchema, ID: id, Venue: forwardtrial.VenueKalshi, BookID: "kalshi-book", SleeveID: sleeve, RecipeIdentity: identity,
			RecipeLabel: "kalshi-test-v1", Recipe: json.RawMessage(`{}`), Series: []string{"KXHIGHNY"}, BudgetMicros: forwardtrial.KalshiBudgetMicros, Policy: forwardtrial.KalshiEventPolicy,
			MinimumEvents: 60, WindowSessions: 126, MaximumDrawdown: .3, WindowStart: earlier, WindowEnd: end, OutcomeDeadline: deadline, DeclaredAt: earlier}
		if _, _, err := m.RecordKalshiForwardTrial(ctx, tr); err != nil {
			t.Fatal(err)
		}
	}
	run, err = AdmitKalshiForwardTrials(ctx, m, calibratedWeather(t), "kalshi-book", registry, clock)
	if err != nil || run.Running != 8 || len(run.Reopened) != 8 || decisionFor(t, run, "kalshi-weather-maker-v1").Reason != forwardtrial.ReasonKalshiFull {
		t.Fatal(run, err)
	}
	book, err := kalshi.OpenPaperBook(ctx, m, "kalshi-book")
	if err != nil || len(book.Sleeves()) != 8 || book.Report().UnallocatedMicros != 2000*1_000_000 {
		t.Fatal(book.Report(), err)
	}
	again, err := AdmitKalshiForwardTrials(ctx, m, calibratedWeather(t), "kalshi-book", registry, clock)
	if err != nil || len(again.Reopened) != 0 {
		t.Fatal(again, err)
	}
}

func TestProgrammeCountsStockAndKalshiTrials(t *testing.T) {
	ctx := context.Background()
	m, registry := kalshiTrialStore(t, 10000)
	now := time.Now().UTC()
	trialBook(t, m, "trial-book", account.BalanceFunded, now.Add(-time.Hour))
	recordLead(t, m, "LEE", []string{"LEE"}, 21, 0.6, now.Add(-48*time.Hour).Truncate(time.Second))
	if _, _, err := AdmitForwardTrials(ctx, m, "trial-book", now.Add(2*time.Hour), strings.Repeat("c", 64), nil); err != nil {
		t.Fatal(err)
	}
	run, err := AdmitKalshiForwardTrials(ctx, m, calibratedWeather(t), "kalshi-book", registry, nil)
	if err != nil || run.Programme != 2 {
		t.Fatal(run, err)
	}

	mux := http.NewServeMux()
	forwardTrialRoutes(mux, m)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/forward-trials", nil))
	var body ForwardTrialListing
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(body.Trials) != 1 || len(body.KalshiTrials) != 1 || body.KalshiTrials[0].Venue != forwardtrial.VenueKalshi ||
		body.Programme != (ForwardProgramme{Rule: forward.ProgrammeRule, Total: 2, Stock: 1, Kalshi: 1}) || !strings.Contains(w.Body.String(), `"venue":"kalshi"`) {
		t.Fatal(w.Body.String())
	}
}
