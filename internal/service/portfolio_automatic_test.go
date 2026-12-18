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
}

type automaticWeatherStore struct {
	*cycleStore
	forecasts []storage.KalshiWeatherPrediction
}

func (s *automaticWeatherStore) KalshiWeatherPredictions(context.Context, time.Time) ([]storage.KalshiWeatherPrediction, error) {
	return s.forecasts, nil
}

func TestNativeAutomaticMaker(t *testing.T) {
	ctx := t.Context()
	store := &automaticWeatherStore{cycleStore: &cycleStore{Memory: storage.NewMemory()}}
	b, at, k, _, s := runtimeInputs(t, store)
	version, err := kalshi.DefaultLongshotRecipe()
	if err != nil {
		t.Fatal(err)
	}
	id, err := kalshi.RecipeIdentity(version.Spec())
	if err != nil {
		t.Fatal(err)
	}
	s.Discovery = &PortfolioDiscovery{Kalshi: &KalshiDiscoveryRule{ModelVersion: kalshi.WeatherModelVersion, Basis: "test", MaxForecastAge: time.Hour, UncertaintyBPS: 50, ExtraFeeMicros: 100}}
	s.AutoDispatch = true
	s.Reevaluate = true
	policy := StandingPolicy{Schedule: s, MaxSessionMicros: 1_000_000, Strategies: map[string]StandingRule{
		kalshi.LongshotRecipeName: {StrategyVersion: id, Sleeve: b.KalshiSleeveID, PlanVersion: "maker-v1", MinNetEdgeBPS: 1, MaxEntryMicros: 1_000_000, MaxHolding: time.Hour},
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
	w.review(ctx, store, now)
	r, err := ReadPortfolioReview(ctx, store, b, "")
	if err != nil || len(r.Inputs) != 1 || r.Inputs[0].Problem != "" || !r.Inputs[0].Signal.Proposal.PostOnly || w.status.Entry != "dispatched" {
		t.Fatalf("maker: err=%v inputs=%+v plan=%+v status=%+v", err, r.Inputs, r.Plan.Decisions, w.status)
	}
	book, err := kalshi.OpenPaperBook(ctx, store, b.KalshiBookID)
	if err != nil {
		t.Fatal(err)
	}
	state, err := book.SleeveState(b.KalshiSleeveID)
	if err != nil || len(state.Resting) != 1 || len(state.Positions) != 0 {
		t.Fatal(err, state)
	}
}
