package main

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
)

func TestSeries(t *testing.T) {
	rng := rand.New(rand.NewPCG(487, 1))
	independent := make([]float64, 100)
	for i := range independent {
		independent[i] = rng.NormFloat64() + 1
	}
	for _, tc := range []struct {
		name                             string
		xs                               []float64
		plain, block, dependence, budget string
	}{
		{"constant", []float64{1, 1, 1, 1, 1, 1, 1, 1, 1, 1}, "zero_variance", "zero_variance", "unavailable", "unavailable"},
		{"short", []float64{1, 2, 3, 4, 5, 6}, "meets", "too_few_blocks", "unavailable", "unchanged"},
		{"persistent", []float64{0, 0, 0, 0, 0, 2, 2, 2, 2, 2}, "meets", "below", "meets_to_below", "meets_to_below"},
		{"independent", independent, "meets", "meets", "unchanged", "unchanged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := input{}.analyze(row{TrialID: "ft-a", OriginalK: 1}, []string{"ft-a"}, tc.xs, .05)
			if r.Plain.AtOriginalK != tc.plain || r.Block.AtOriginalK != tc.block || r.DependenceEffect != tc.dependence || r.BudgetEffect != tc.budget || r.Tail != len(tc.xs)%5 {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestProgrammeHistory(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	later := now.Add(time.Hour)
	a := forward.Assessment{At: now, TrialID: "ft-a", Programme: []string{"ft-a"}, ProgrammeTotal: 1, Status: "unavailable", Reason: "outage"}
	retry := a
	retry.At = later
	retry.Level = "0.025"
	retry.Programme = []string{"ft-a", "kft-b"}
	retry.ProgrammeTotal = 2
	retry.Daily = []forward.DailyReturn{{Date: "2026-01-01", Excess: "0.1"}, {Date: "2026-01-02", Excess: "0.2"}}
	stock := forwardtrial.Trial{ID: "ft-a", BookID: "one", AdmittedAt: now}
	in := input{Stocks: []forwardtrial.Trial{stock, stock}, Kalshi: []forwardtrial.KalshiTrial{{ID: "kft-b", BookID: "two", DeclaredAt: later}}, Assessments: []forward.Assessment{a, a, retry},
		Outcomes: []forwardtrial.KalshiOutcome{{At: later, TrialID: "kft-b", Assessment: forwardtrial.KalshiAssessment{Programme: []string{"kft-b", "kft-b", "ft-unknown"}, ProgrammeTotal: 3, Level: .05 / 3, Returns: []forwardtrial.KalshiEventReturn{{Return: 1}, {Return: 2}}}}}}
	before, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := report(in)
	if err != nil {
		t.Fatal(err)
	}
	after, err := json.Marshal(in)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("verdict bytes changed")
	}
	if len(rows) != 4 || rows[0].RegisteredK != 1 || rows[1].OriginalK != 1 || rows[0].DependenceEffect != "unavailable" || rows[2].RegisteredK != 2 || rows[2].OriginalK != 2 || rows[2].Plain.T == nil {
		t.Fatal(rows)
	}
	r := rows[3]
	if r.OriginalK != 3 || r.UniqueK != 2 || r.RegisteredK != 2 || r.DuplicateIDs[0] != "kft-b" || r.MissingFromRecord[0] != "ft-a" || r.MissingFromRegistry[0] != "ft-unknown" || r.Plain.T == nil {
		t.Fatal(r)
	}
}
