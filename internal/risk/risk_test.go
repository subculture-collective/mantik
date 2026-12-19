package risk

import (
	"slices"
	"testing"
	"time"
)

func TestEveryHardLimitHasAReasonAndAllowsOnlyReducingExits(t *testing.T) {
	at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	s, e := Observe(State{}, at, "2000", "0")
	if e != nil {
		t.Fatal(e)
	}
	base := OrderView{StrategyID: "trend", Equity: "2000", CashAfter: "1000", Gross: "1000", Position: "90", Sleeve: "390"}
	for _, tc := range []struct {
		name   string
		change func(*State, *OrderView)
		reason string
	}{
		{"gross", func(_ *State, v *OrderView) { v.Gross = "2000.01" }, "risk_gross_limit"},
		{"position", func(_ *State, v *OrderView) { v.Position = "100.000000001" }, "risk_position_limit"},
		{"sleeve", func(_ *State, v *OrderView) { v.Sleeve = "400.01" }, "risk_sleeve_limit"},
		{"reserve", func(_ *State, v *OrderView) { v.CashAfter = "399.99" }, "risk_cash_reserve"},
		{"incubation", func(_ *State, v *OrderView) { v.Incubation = "100.01" }, "risk_incubation_pool"},
		{"model", func(_ *State, v *OrderView) { v.ModelVersion = "20.01" }, "risk_model_version_limit"},
		{"kill", func(s *State, _ *OrderView) { s.Kill = true }, "risk_kill_switch"},
		{"halt", func(s *State, _ *OrderView) { s.Halted = true }, "risk_hard_halt"},
		{"reduce", func(s *State, _ *OrderView) { s.ReduceOnly = true }, "risk_reduce_only"},
		{"breaker", func(s *State, _ *OrderView) { s.Breakers = map[string]bool{"trend": true} }, "risk_strategy_breaker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, v := s, base
			tc.change(&state, &v)
			reasons, e := Check(state, v)
			if e != nil || !slices.Contains(reasons, tc.reason) {
				t.Fatal(reasons, e)
			}
			v.Reducing = true
			if r, e := Check(state, v); e != nil || len(r) != 0 {
				t.Fatal("reducing exit blocked", r, e)
			}
		})
	}
}

func TestManagedLimitsReplaceOnlyTheIncubationAndCashSlice(t *testing.T) {
	at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	s, err := Observe(State{}, at, "700", "0")
	if err != nil {
		t.Fatal(err)
	}
	v := OrderView{
		StrategyID:      "alpha",
		Equity:          "700",
		CashAfter:       "0",
		Gross:           "700",
		Position:        "50",
		Sleeve:          "200",
		Incubation:      "700",
		ManagedStock:    "700",
		ManagedPosition: "50",
		ManagedStrategy: "200",
	}
	if reasons, err := Check(s, v); err != nil || len(reasons) != 0 {
		t.Fatalf("approved limits were refused: %v %v", reasons, err)
	}
	for _, tc := range []struct {
		name, field, value, reason string
	}{
		{"stock", "stock", "700.000001", "risk_stock_limit"},
		{"position", "position", "50.000001", "risk_position_limit"},
		{"strategy", "strategy", "200.000001", "risk_strategy_limit"},
		{"cash", "cash", "-0.000001", "risk_cash_reserve"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := v
			switch tc.field {
			case "stock":
				bad.Gross = tc.value
			case "position":
				bad.Position = tc.value
			case "strategy":
				bad.Sleeve = tc.value
			case "cash":
				bad.CashAfter = tc.value
			}
			reasons, err := Check(s, bad)
			if err != nil || !slices.Contains(reasons, tc.reason) {
				t.Fatalf("missing %s: %v %v", tc.reason, reasons, err)
			}
		})
	}
	missing := v
	missing.ManagedStock = ""
	if _, err := Check(s, missing); err == nil {
		t.Fatal("partial managed terms were accepted")
	}
}
func TestLossesIgnoreDepositsAndHardHaltSurvivesRecoveryAndResume(t *testing.T) {
	at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	s, e := Observe(State{}, at, "2000", "0")
	if e != nil {
		t.Fatal(e)
	}
	s, e = Observe(s, at.Add(time.Hour), "2500", "500")
	if e != nil || s.NAV != "1.000000000000000000" || s.Warn {
		t.Fatal("deposit became profit", s, e)
	}
	s, e = Observe(s, at.Add(2*time.Hour), "2375", "500")
	if e != nil || !s.Warn || !s.Paused || s.PauseReason != "risk_daily_loss" {
		t.Fatal(s, e)
	}
	s, e = Observe(s, at.Add(3*time.Hour), "2250", "500")
	if e != nil || s.PauseReason != "risk_drawdown_pause" {
		t.Fatal(s, e)
	}
	s, e = Observe(s, at.Add(4*time.Hour), "2125", "500")
	if e != nil || !s.Halted {
		t.Fatal(s, e)
	}
	s, e = Observe(s, at.AddDate(0, 0, 1), "3000", "1000")
	if e != nil || !s.Halted {
		t.Fatal("new day/deposit cleared halt", s, e)
	}
	s, e = ApplyControl(s, Control{Action: "resume"})
	if e != nil || !s.Halted {
		t.Fatal("resume cleared halt", s, e)
	}
	s, e = ApplyControl(s, Control{Action: "owner_clear_halt"})
	if e != nil || s.Halted {
		t.Fatal(s, e)
	}
}

func TestInsolvencyPersistsHaltButAllowsAnActualReduction(t *testing.T) {
	at := time.Now().UTC()
	s, e := Observe(State{}, at, "2000", "0")
	if e != nil {
		t.Fatal(e)
	}
	s, e = Observe(s, at.Add(time.Second), "-100", "0")
	if e != nil || !s.Halted {
		t.Fatal(s, e)
	}
	v := OrderView{Equity: "-100", CashAfter: "-100", Gross: "2200", Position: "2200", Sleeve: "2200", Reducing: true}
	if reasons, e := Check(s, v); e != nil || len(reasons) > 0 {
		t.Fatal("insolvency trapped exit", reasons, e)
	}
	if _, e = ApplyControl(s, Control{Action: "owner_clear_halt"}); e == nil {
		t.Fatal("insolvent book cleared")
	}
}

// TestDeclaredGrossLeverageCeiling covers Epic L #257: a declared ceiling
// above 1.0 replaces both the 1.0 gross limit and the 20% cash-reserve
// floor with the leverage-consistent bounds; margin rules elsewhere still
// apply. Empty ceiling keeps the legacy limits exactly.
func TestDeclaredGrossLeverageCeiling(t *testing.T) {
	at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	s, e := Observe(State{}, at, "2000", "0")
	if e != nil {
		t.Fatal(e)
	}
	levered := OrderView{StrategyID: "trend", Equity: "2000", CashAfter: "-500", Gross: "2500", Position: "100", Sleeve: "400", GrossLimit: "1.5"}
	reasons, e := Check(s, levered)
	if e != nil || len(reasons) != 0 {
		t.Fatalf("levered within ceiling refused: %v %v", reasons, e)
	}
	levered.Gross = "3000.01"
	if reasons, e = Check(s, levered); e != nil || !slices.Contains(reasons, "risk_gross_limit") {
		t.Fatalf("above ceiling admitted: %v %v", reasons, e)
	}
	levered.Gross = "2500"
	levered.CashAfter = "-1000.01"
	if reasons, e = Check(s, levered); e != nil || !slices.Contains(reasons, "risk_cash_reserve") {
		t.Fatalf("debit beyond ceiling admitted: %v %v", reasons, e)
	}
	legacy := levered
	legacy.GrossLimit = ""
	legacy.Gross = "2500"
	legacy.CashAfter = "-500"
	if reasons, e = Check(s, legacy); e != nil || !slices.Contains(reasons, "risk_gross_limit") || !slices.Contains(reasons, "risk_cash_reserve") {
		t.Fatalf("legacy limits changed: %v %v", reasons, e)
	}
	bad := levered
	bad.GrossLimit = "0"
	if _, e = Check(s, bad); e == nil {
		t.Fatal("zero gross limit accepted")
	}
}
