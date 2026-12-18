package service

import (
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"testing"
	"time"
)

func TestStandingPolicyLifecycle(t *testing.T) {
	for _, test := range []string{"approved", "withdrawn", "changed schedule", "wrong version", "insufficient edge", "fee exceeds limit", "outside window", "no protection", "new plan", "unapproved sleeve", "hold too long"} {
		t.Run(test, func(t *testing.T) {
			ctx := t.Context()
			store := &cycleStore{Memory: storage.NewMemory()}
			b, at, k, in, s := runtimeInputs(t, store)
			spec := k.Recipe.Spec()
			rule := StandingRule{StrategyVersion: in.Kalshi[0].RecipeID, Sleeve: in.Dispatch.Sleeve, PlanVersion: k.Plan.Version, MinNetEdgeBPS: k.Cost.NetEdgeBPS, MaxEntryMicros: 1_000_000, MaxHolding: time.Hour}
			p := StandingPolicy{Schedule: s, MaxSessionMicros: 1_000_000}
			switch test {
			case "changed schedule":
				p.Schedule.End = s.End.Add(time.Minute)
			case "wrong version":
				rule.StrategyVersion = "other"
			case "insufficient edge":
				rule.MinNetEdgeBPS++
			case "fee exceeds limit":
				rule.MaxEntryMicros = 970000
			case "outside window":
				s.Start = at.Add(time.Second)
				p.Schedule = s
			case "new plan":
				rule.PlanVersion = "other"
			case "unapproved sleeve":
				rule.Sleeve = "other"
			case "hold too long":
				rule.MaxHolding = time.Minute
			}
			p.Strategies = map[string]StandingRule{spec.Name: rule}
			reads := 0
			now := func() time.Time { return at }
			start := func() *PortfolioRuntime {
				w, err := NewStandingPortfolioRuntime(s, nil, func() (PortfolioInbox, error) { return in, nil }, func() (StandingPolicy, error) {
					reads++
					if test == "withdrawn" && reads >= 3 {
						return StandingPolicy{}, errRuntime
					}
					return p, nil
				})
				if err != nil {
					t.Fatal(err)
				}
				w.recipes[in.Kalshi[0].RecipeID] = k.Recipe
				if test != "no protection" {
					w.protect(ctx, store, now)
				}
				w.review(ctx, store, now)
				return w
			}
			w := start()
			got := readReserved(t, store, b, at).ReservationVersion
			if test != "approved" {
				if got != 0 || w.status.Entry == "dispatched" || w.status.Preview == nil {
					t.Fatal(got, w.status, reads)
				}
				return
			}
			if got != 2 || w.status.Entry != "dispatched" {
				t.Fatal(got, w.status, reads)
			}
			at = at.Add(time.Second)
			start()
			if readReserved(t, store, b, at).ReservationVersion != got {
				t.Fatal("restart repeated an entry")
			}
		})
	}
}

func TestStandingSessionLimit(t *testing.T) {
	start := time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)
	s := standingStore{policy: StandingPolicy{Schedule: PortfolioSchedule{Start: start, End: start.Add(time.Minute)}, MaxSessionMicros: 100}}
	record := func(at time.Time, cost int64, n int64) portfolio.Record {
		return portfolio.Record{At: at, Command: portfolio.ReservationCommand{Kind: "reserve", ExpectedVersion: n, Terms: portfolio.Terms{AmountMicros: cost}}}
	}
	prior := []portfolio.Record{record(start.Add(-time.Second), 100, 0), record(start, 80, 1), {At: start, Command: portfolio.ReservationCommand{Kind: "release"}}}
	s.version = int64(len(prior))
	if left := s.sessionLeft(prior); left != 20 {
		t.Fatalf("displayed headroom %d", left)
	}
	s.cost = 21
	if s.fits(prior) || s.admits(prior, record(start, 21, s.version)) {
		t.Fatal("released funds replenished session")
	}
	s.cost = 20
	if !s.admits(prior, record(start, 20, s.version)) {
		t.Fatal("lost remaining capacity")
	}
	for _, r := range []portfolio.Record{record(start, 21, s.version), record(start, 20, s.version-1), record(s.policy.Schedule.End, 1, s.version), record(start, 0, s.version)} {
		if s.admits(prior, r) {
			t.Fatal("unsafe standing reserve")
		}
	}
}
