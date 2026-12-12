package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

// The fixtures in web/src/api/testdata are real Go values marshalled with
// encoding/json. web/src/api/types.test.ts type-checks each against its
// generated type, which proves the mappings that are hardest to see in the
// output: a nil slice and a nil pointer are null, a json.RawMessage is any
// JSON, a time is a string and an embedded struct is flattened.
// Run with UPDATE_WEB_TYPE_FIXTURES=1 to rewrite them.
func TestFixturesMatchGoEncoding(t *testing.T) {
	at := time.Date(2026, 12, 12, 20, 44, 0, 123456789, time.UTC)
	cases := map[string]any{
		"gate-listing.json": storage.GateListing{
			ID: "gate-1", Family: "momentum", StrategyID: "s-1", Policy: "p", Benchmark: "SPY", Account: "a-1",
			Spec:       json.RawMessage(`{"window":20,"long_only":true}`),
			DeclaredAt: at,
			// Assets and Decision stay nil.
		},
		"theory-outcomes.json": theory.Outcomes{
			Schema: "theory-outcomes-v1", AsOf: at, Investigations: 2, Proposed: 5, NotKept: 1, Repeats: 1,
			Kept:  theory.OutcomeCounts{Tried: 3, Leads: 1},
			Kinds: []theory.OutcomeRow{{Value: "expression", OutcomeCounts: theory.OutcomeCounts{Tried: 3, Leads: 1}}},
			// Signals and Cadences stay nil.
		},
	}
	for name, value := range cases {
		want, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, '\n')
		path := filepath.Join("..", "..", "web", "src", "api", "testdata", name)
		if os.Getenv("UPDATE_WEB_TYPE_FIXTURES") != "" {
			if err := os.WriteFile(path, want, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s is out of date; run UPDATE_WEB_TYPE_FIXTURES=1 go test ./scripts/webtypes", name)
		}
	}
}
