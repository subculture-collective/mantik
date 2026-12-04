package backtest

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// v1 and v2 declarations carry none of the later measurement fields, so their
// decisions must replay exactly as the code that recorded them computed them.
// The golden file was written by the evaluator before gate measurement (#156)
// changed; regenerate it only for a deliberate, reviewed policy change.
func TestGateV1AndV2DecisionsReplayUnchanged(t *testing.T) {
	type replay struct {
		Policy, Status, Stage, EvidenceClass, Minimum string
		SearchTotal                                   int64
		Checks                                        []strategygate.Check
		Diagnostics                                   []strategygate.Diagnostic
	}
	got := []replay{}
	for _, policy := range []string{strategygate.PolicyV1, strategygate.PolicyV2} {
		s, d, cs, cfg := gateFixture(t)
		d.Policy, d.Coverage, d.Availability = policy, true, true
		ctx := context.Background()
		if _, e := DeclareGate(ctx, s, d); e != nil {
			t.Fatal(e)
		}
		trial := engine.Trial{ID: d.ExperimentID, Family: d.Family, DataSHA256: d.DataSHA256, EvidenceClass: "historical_market_unqualified"}
		if _, e := WalkForward(ctx, s, cfg, d.Calendar, Design{d.Train, d.Test, d.Purge, d.Embargo}, engine.CostModel{Version: "stress", FeeBps: "1", SlippageBps: "5"}, cs, trial); e != nil {
			t.Fatal(e)
		}
		r, e := EvaluateGate(ctx, s, d.ID)
		if e != nil || r.Decision == nil {
			t.Fatal(r, e)
		}
		x := r.Decision
		got = append(got, replay{x.Policy, x.Status, x.Stage, x.EvidenceClass, x.Minimum, x.SearchTotal, x.Checks, x.Diagnostics})
	}
	raw, e := json.MarshalIndent(got, "", " ")
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join("testdata", "gate_replay_v1_v2.json")
	if os.Getenv("MANTIK_UPDATE_GOLDEN") == "1" {
		if e = os.WriteFile(path, append(raw, '\n'), 0o644); e != nil {
			t.Fatal(e)
		}
	}
	want, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(bytes.TrimSpace(want), raw) {
		t.Fatalf("v1/v2 decisions changed:\n%s", raw)
	}
}
