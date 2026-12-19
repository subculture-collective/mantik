package account

import (
	"testing"
	"time"
)

func TestSharedAllocationOnlyBeforeActivity(t *testing.T) {
	at := time.Date(2026, 12, 18, 22, 0, 0, 0, time.UTC)
	cfg := CappedConfig{ID: "stocks", BrokerAccountID: "paper", SharedParent: "parent", Type: Cash, FundingMode: BalanceFunded, OpeningCash: "75", DepositAmount: "0", OpenedAt: at}
	s, err := NewCappedState(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c, err := SharedAllocation(cfg, 700_000_000, at)
	if err != nil || c.Amount != "625.000000" {
		t.Fatal(c, err)
	}
	funded, err := ApplyCappedCommand(s, c)
	if err != nil {
		t.Fatal(err)
	}
	again, err := ApplyCappedCommand(funded, c)
	if err != nil || again.Version != 1 || !again.Config.Equal(cfg) {
		t.Fatal("retry changed state", err)
	}
	check := func(s CappedState, want int64) {
		t.Helper()
		got, err := ReconcileSettlements(s, at, nil)
		if err != nil || got.AvailableMicros != want || got.PendingMicros != 0 {
			t.Fatal(got, err)
		}
	}
	check(CappedPrefix(funded, 0), 75_000_000)
	check(again, 700_000_000)
	r, err := replay(again)
	if err != nil {
		t.Fatal(err)
	}
	a, err := bookFillAttribution(again, r)
	if err != nil || a.Status != "no_fills" || a.Validate("700.000000000") != nil {
		t.Fatal(a, err)
	}
	for _, n := range []int64{-1, 0, 75_000_000, 1_000_000_000_000_000_000} {
		if _, err := SharedAllocation(cfg, n, at); err == nil {
			t.Fatal("accepted target", n)
		}
	}
	refuse := func(s CappedState, bad BookCommand) {
		t.Helper()
		if _, err := ApplyCappedCommand(s, bad); err == nil {
			t.Fatal("accepted invalid allocation", bad)
		}
	}
	second, err := SharedAllocation(cfg, 800_000_000, at)
	if err != nil {
		t.Fatal(err)
	}
	refuse(funded, second)
	used, err := ApplyCappedCommand(s, BookCommand{Kind: "halt", ID: "halt", At: at})
	if err != nil {
		t.Fatal(err)
	}
	refuse(used, c)
	for _, mutate := range []func(*BookCommand){
		func(c *BookCommand) { c.Amount = "626.000000" }, func(c *BookCommand) { c.Amount = "0.0000001" },
		func(c *BookCommand) { c.Amount = "invalid" }, func(c *BookCommand) { c.EffectiveAt = at.Add(time.Minute) },
		func(c *BookCommand) { c.Marks = map[string]string{"TEST": "10"} }, func(c *BookCommand) { c.ID = "generic" },
	} {
		bad := c
		mutate(&bad)
		refuse(s, bad)
	}
	for _, id := range []string{"", "other"} {
		other := s
		other.Config.SharedParent = id
		refuse(other, c)
	}
}
