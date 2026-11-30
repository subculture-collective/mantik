package options

import (
	"math"
	"slices"
	"testing"
)

func TestReserveCoversWorstReachableState(t *testing.T) {
	c := structureChain(t)
	condor := Structure{"iron_condor", []Leg{leg("SPY260116P00090000", 1, 1), leg("SPY260116P00095000", -1, 2), leg("SPY260116C00105000", -1, 2), leg("SPY260116C00110000", 1, 1)}}
	seq, err := AnalyzeExecution(c, condor, 1, Sequential)
	if err != nil {
		t.Fatal(err)
	}
	atomic, err := AnalyzeExecution(c, condor, 1, Atomic)
	if err != nil {
		t.Fatal(err)
	}
	// Longs-only is reachable one leg at a time, but not for an all-or-none package.
	if math.Abs(seq.Reserve-506) > .011 || math.Abs(atomic.Reserve-308) > .011 || atomic.MaxLoss != seq.MaxLoss || !slices.Equal(atomic.FillOrder, seq.FillOrder) {
		t.Fatal(seq, atomic)
	}
	// A long option's complete fill is its only nonempty state: count its premium once.
	long, err := Analyze(c, Structure{"long_options", []Leg{leg("SPY260116C00100000", 1, 3)}}, 1)
	if err != nil || math.Abs(long.Reserve-302) > .011 {
		t.Fatal(long, err)
	}
	if _, err := AnalyzeExecution(c, condor, 1, "legged"); err != StructureError("option_invalid_execution") {
		t.Fatal(err)
	}
}

func TestReachableStates(t *testing.T) {
	condor := Structure{"iron_condor", []Leg{{Contracts: 1}, {Contracts: -1}, {Contracts: -1}, {Contracts: 1}}}
	none := []bool{false, false, false, false}
	for name, tt := range map[string]struct {
		x         Execution
		filled    []bool
		cancelled bool
		want      []int
	}{
		// Every subset of the longs, then both longs with any shorts.
		"sequential pending": {Sequential, none, false, []int{0, 1, 8, 9, 11, 13, 15}},
		"sequential longs":   {Sequential, []bool{true, false, false, true}, false, []int{9, 11, 13, 15}},
		"atomic pending":     {Atomic, none, false, []int{0, 15}},
		"atomic filled":      {Atomic, []bool{true, true, true, true}, false, []int{15}},
		"cancelled partial":  {Sequential, []bool{true, false, false, false}, true, []int{1}},
	} {
		if got := ReachableStates(condor, tt.x, tt.filled, tt.cancelled); !slices.Equal(got, tt.want) {
			t.Errorf("%s: got %v want %v", name, got, tt.want)
		}
	}
}
