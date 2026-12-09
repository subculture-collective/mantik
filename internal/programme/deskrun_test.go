package programme

import "testing"

// TestDeskRunBinding covers the L11 registry binding for non-gate consumers:
// a runnable, cited entry binds; spent, unknown, already-ran and exhausted
// entries are refused under the same rules as a gate run.
func TestDeskRunBinding(t *testing.T) {
	r := load(t)

	t.Run("runnable cited entry binds", func(t *testing.T) {
		h, budget, err := r.DeskRun("trend5-sma210", nil)
		if err != nil {
			t.Fatal(err)
		}
		if h.Name != "trend5-sma210" || budget.K != 8 || budget.Spent != 2 || budget.Open != 6 {
			t.Fatalf("entry = %+v budget = %+v", h.Name, budget)
		}
	})

	t.Run("spent entry never binds", func(t *testing.T) {
		if _, _, err := r.DeskRun("j3-spy-tsmom", nil); err == nil {
			t.Fatal("spent entry bound")
		}
		if _, _, err := r.RunBinding("j3-sector-mom", nil); err == nil {
			t.Fatal("spent entry bound via RunBinding")
		}
	})

	t.Run("unknown entry refused", func(t *testing.T) {
		if _, _, err := r.DeskRun("no-such-hypothesis", nil); err == nil {
			t.Fatal("unknown entry bound")
		}
	})

	t.Run("already ran refused for desk but binds for naming", func(t *testing.T) {
		ran := []string{"rp6-invvol63"}
		if _, _, err := r.DeskRun("rp6-invvol63", ran); err == nil {
			t.Fatal("already-ran entry bound for desk")
		}
		h, budget, err := r.RunBinding("rp6-invvol63", ran)
		if err != nil || h.Name != "rp6-invvol63" || budget.Ran != 1 || budget.Open != 5 {
			t.Fatalf("binding = %+v %+v %v", h.Name, budget, err)
		}
	})

	t.Run("exhausted budget refused", func(t *testing.T) {
		ran := []string{"trend5-sma210", "rp6-invvol63", "lowvol-sector3", "tom-spy", "cpi-filter-spy", "tbill-filter-spy"}
		if _, _, err := r.DeskRun("trend5-sma210", ran); err == nil {
			t.Fatal("exhausted budget bound")
		}
	})
}
