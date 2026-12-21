package service

import (
	"context"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func TestAutomaticDispatch(t *testing.T) {
	for _, test := range []string{"approved", "revoked", "inbox instruction", "withdrawn source", "missing estimate", "changed terms", "expired", "no protection"} {
		t.Run(test, func(t *testing.T) { automaticSimulator(t, &cycleStore{Memory: storage.NewMemory()}, test) })
	}
}

func TestPostgresContractsAutomaticDispatch(t *testing.T) {
	automaticSimulator(t, qualificationPostgres(t), "approved")
}

func automaticSimulator(t *testing.T, store runtimeFixtureStore, test string) {
	t.Helper()
	ctx := t.Context()
	b, at, k, in, s := runtimeInputs(t, store)
	version := in.Kalshi[0].RecipeID
	s.AutoDispatch = true
	s.Reevaluate = true
	p := StandingPolicy{Schedule: s, MaxSessionMicros: 1_000_000, Strategies: map[string]StandingRule{
		k.Recipe.Spec().Name: {StrategyVersion: version, Sleeve: b.KalshiSleeveID, PlanVersion: "auto-v1", MinNetEdgeBPS: 1, MaxEntryMicros: 1_000_000, MaxHolding: time.Hour},
	}}
	if test != "inbox instruction" {
		in.Dispatch = nil
	}
	reads := 0
	start := func() *PortfolioRuntime {
		w, err := NewStandingPortfolioRuntime(s, nil, func() (PortfolioInbox, error) { return in, nil }, func() (StandingPolicy, error) {
			reads++
			if reads > 1 && test == "revoked" {
				return StandingPolicy{}, errRuntime
			}
			if reads > 1 && test == "changed terms" {
				p.MaxSessionMicros--
			}
			return p, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		w.recipes[version] = k.Recipe
		return w
	}
	w := start()
	if test == "withdrawn source" || test == "missing estimate" {
		if err := w.receive(ctx, store, in, at); err != nil {
			t.Fatal(err)
		}
		if test == "withdrawn source" {
			in.Kalshi = nil
		} else {
			in.Estimates = nil
		}
	}
	if test == "expired" {
		at = s.End
		in = PortfolioInbox{}
	}
	now := func() time.Time { return at }
	if test != "no protection" {
		w.protect(ctx, store, now)
	}
	w.review(ctx, store, now)
	versionSeen := readReserved(t, store, b, at).ReservationVersion
	if test != "approved" {
		if w.status.Entry == "dispatched" || versionSeen != 0 {
			t.Fatal(w.status, versionSeen)
		}
		return
	}
	if w.status.Entry != "dispatched" || versionSeen != 2 {
		t.Fatal(w.status, versionSeen)
	}
	bindings, err := store.PositionBindings(ctx)
	if err != nil || len(bindings) != 1 || bindings[0].Plan.Version != "auto-v1" || bindings[0].Plan.ThesisID != k.Terms.Plan.ThesisID {
		t.Fatal(err, bindings)
	}
	at = at.Add(time.Second)
	w = start()
	w.protect(ctx, store, now)
	w.review(ctx, store, now)
	if w.status.Protection != "healthy" || readReserved(t, store, b, at).ReservationVersion != versionSeen {
		t.Fatal("restart", w.status)
	}
	// Protection waits for an entry using the trader instead of failing.
	at = at.Add(time.Second)
	w.broker.Lock()
	done := make(chan struct{})
	go func() { w.protect(ctx, store, now); close(done) }()
	select {
	case <-done:
		t.Fatal("protection used the trader during an entry")
	case <-time.After(50 * time.Millisecond):
	}
	w.broker.Unlock()
	<-done
	if w.status.Protection != "healthy" || !w.status.ProtectedAt.Equal(at) {
		t.Fatal("protection did not resume", w.status)
	}
}

type automaticWeatherStore struct {
	*cycleStore
	forecasts []storage.KalshiWeatherPrediction
}

func (s *automaticWeatherStore) KalshiWeatherPredictions(context.Context, time.Time) ([]storage.KalshiWeatherPrediction, error) {
	return s.forecasts, nil
}

func TestNativeAutomaticMaker(t *testing.T) {
	t.Run("proportional book", func(t *testing.T) { nativeAutomaticMaker(t, false, 5) })
	t.Run("default", func(t *testing.T) { nativeAutomaticMaker(t, false, 0) })
	t.Run("small book", func(t *testing.T) { nativeAutomaticMaker(t, true, 0) })
}

func nativeAutomaticMaker(t *testing.T, single bool, contracts int64) {
	ctx := t.Context()
	store := &automaticWeatherStore{cycleStore: &cycleStore{Memory: storage.NewMemory()}}
	initial, sleeve := int64(100_000_000), int64(1_000_000)
	if single {
		initial, sleeve = 25_000_000, 25_000_000
	}
	if contracts != 0 {
		sleeve = initial
	}
	b, at := reservationFixtureWithCapital(t, store, initial, sleeve)
	b.Budget.StockLimitMicros = 0
	recordLongshotMarket(t, store, at)
	k := routeReview(t, store, b, at, "taker", 1_000_000)
	s := PortfolioSchedule{Binding: b, Policy: k.Policy, Interval: time.Second, Protect: true, Start: at, End: at.Add(time.Minute)}
	entryLimit := int64(1_000_000)
	if contracts != 0 {
		entryLimit = 5_000_000
		s.Policy.RemainingRiskMicros = entryLimit
	}
	rule := KalshiDiscoveryRule{SingleContract: single, MaxContracts: contracts}
	version, err := rule.recipe()
	if err != nil {
		t.Fatal(err)
	}
	id, err := kalshi.RecipeIdentity(version.Spec())
	if err != nil {
		t.Fatal(err)
	}
	s.Discovery = &PortfolioDiscovery{Kalshi: &KalshiDiscoveryRule{SingleContract: single, MaxContracts: contracts, ModelVersion: kalshi.WeatherModelVersion, Basis: "test", MaxForecastAge: time.Hour, UncertaintyBPS: 50, ExtraFeeMicros: 100}}
	s.AutoDispatch = true
	s.Reevaluate = true
	policy := StandingPolicy{Schedule: s, MaxSessionMicros: entryLimit, Strategies: map[string]StandingRule{
		kalshi.LongshotRecipeName: {StrategyVersion: id, Sleeve: b.KalshiSleeveID, PlanVersion: "maker-v1", MinNetEdgeBPS: 1, MaxEntryMicros: entryLimit, MaxHolding: time.Hour},
	}}
	w, err := NewStandingPortfolioRuntime(s, nil, nil, func() (StandingPolicy, error) { return policy, nil })
	if err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return at }
	w.protect(ctx, store, now)
	w.review(ctx, store, now)
	if w.status.Entry != "idle" {
		t.Fatal("missing forecast", w.status)
	}
	store.forecasts = []storage.KalshiWeatherPrediction{{ID: "prediction", ModelVersion: kalshi.WeatherModelVersion, MarketTicker: k.Decision.Subject, AsOf: at.Add(-time.Minute), RecordedAt: at, CloseTime: at.Add(6 * time.Hour).Truncate(time.Second), Probability: .005}}
	at = at.Add(time.Second)
	if single {
		// The same evidence is insufficient to authorize an oversized intent.
		original := *s.Discovery.Kalshi
		original.SingleContract = false
		in, err := discoverPortfolio(ctx, store, s, PortfolioDiscovery{Kalshi: &original}, at)
		if err != nil || len(in.Kalshi) != 0 {
			t.Fatal("oversized proposal admitted", err)
		}
	}
	w.review(ctx, store, now)
	r, err := ReadPortfolioReview(ctx, store, b, "")
	if err != nil || len(r.Inputs) != 1 || r.Inputs[0].Problem != "" || !r.Inputs[0].Signal.Proposal.PostOnly || w.status.Entry != "dispatched" {
		t.Fatalf("maker: err=%v inputs=%+v plan=%+v status=%+v", err, r.Inputs, r.Plan.Decisions, w.status)
	}
	book, err := kalshi.OpenPaperBook(ctx, store, b.KalshiBookID)
	if err != nil {
		t.Fatal(err)
	}
	if single || contracts != 0 {
		proposal := r.Inputs[0].Signal.Proposal
		if proposal.Opportunity.StrategyVersion != id || proposal.Quantity.Units != max(1, contracts) || retainedLongshot(id) == nil {
			t.Fatal("order lost its original identity or quantity")
		}
		thesis, ok, err := version.PortfolioThesis(ctx, store, book, b.KalshiSleeveID, k.Decision.Subject, "no", at)
		if err != nil || !ok || thesis.RecipeID != id {
			t.Fatal("thesis replay", ok, err)
		}
	}
	state, err := book.SleeveState(b.KalshiSleeveID)
	if err != nil || len(state.Resting) != 1 || len(state.Positions) != 0 {
		t.Fatal(err, state)
	}
}

func TestPortfolioOriginalIntentBookCap(t *testing.T) {
	ctx := t.Context()
	store := &cycleStore{Memory: storage.NewMemory()}
	b, at := reservationFixtureWithCapital(t, store, 25_000_000, 25_000_000)
	recordLongshotMarket(t, store, at)
	book, err := kalshi.OpenPaperBook(ctx, store, b.KalshiBookID)
	if err != nil {
		t.Fatal(err)
	}
	small, err := kalshi.PortfolioLongshotRecipe(true)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int64{10, 2, 1} {
		params := kalshi.DefaultLongshotParameters()
		params.MaxContracts = n
		recipe, err := kalshi.NewLongshotRecipe(params, small.Spec().Scope, kalshi.DefaultLongshotSafety(), kalshi.ProspectiveKalshiEventEvaluation())
		if err != nil {
			t.Fatal(err)
		}
		rows, err := recipe.PortfolioDecisions(ctx, store, book, b.KalshiSleeveID, at)
		if err != nil || len(rows) != 1 {
			t.Fatal(n, err)
		}
		row := rows[0]
		if row.Decision.Intents[0].Order.Contracts != n || (row.RecipeID == small.Identity()) != (n == 1) {
			t.Fatal("incorrect order or recipe", n)
		}
		terms, err := longshotDiscoveryTerms(row)
		if err != nil {
			t.Fatal(err)
		}
		shadow, err := ShadowKalshi(recipe.Spec(), row.Decision, terms)
		if err != nil {
			t.Fatal(err)
		}
		i := PortfolioInput{Signal: PortfolioSignal{Proposal: shadow.proposal, Kalshi: &row.Decision}}
		i.kalshiQuote(ctx, store, book, b, recipe, at)
		if n > 1 && i.Problem != "kalshi_book_cap" || n == 1 && i.Problem != "" {
			t.Fatal(n, i.Problem)
		}
		if n > 1 {
			i.kalshiQuote(ctx, store, book, b, small, at)
			if i.Problem != "unverified_kalshi_decision" {
				t.Fatal("recipe substitution", i.Problem)
			}
		}
	}
}

func TestLongshotCeilingValidation(t *testing.T) {
	for _, n := range []int64{-1, 11} {
		if _, err := kalshi.SizedPortfolioLongshot(n); err == nil {
			t.Fatal(n)
		}
	}
	if _, err := (KalshiDiscoveryRule{SingleContract: true, MaxContracts: 5}).recipe(); err == nil {
		t.Fatal("ambiguous ceiling")
	}
	if retainedLongshot("other") != nil {
		t.Fatal("unknown identity")
	}
}
