package portfolio

import (
	"strings"
	"testing"
	"time"
)

func TestReservationTransitions(t *testing.T) {
	hash := strings.Repeat("a", 64)
	reserve := Record{PortfolioID: "paper", PolicyVersion: "v1", BindingSHA256: hash, At: clock,
		Command: ReservationCommand{ID: "one", OpportunityID: "entry", Kind: "reserve",
			Terms: Terms{Venue: Stocks, OrderID: "order", AmountMicros: 100, ApprovalSHA256: hash, SnapshotSHA256: hash, SnapshotAt: clock, ExpiresAt: clock.Add(time.Minute)}}}
	event := func(kind string, when time.Time) Record {
		r := reserve
		r.Command = ReservationCommand{ID: "two", Kind: kind, OpportunityID: "entry", ExpectedVersion: 1}
		r.At = when
		return r
	}
	atExpiry := reserve.Command.Terms.ExpiresAt
	replay := func(want bool, rows ...Record) Reservations {
		t.Helper()
		j, err := ReplayReservations("paper", "v1", hash, rows)
		if (err == nil) != want || want && j.Version != int64(len(rows)) {
			t.Fatalf("replay %v: %v", rows, err)
		}
		return j
	}
	for _, tc := range []struct {
		name   string
		change func(*Record)
	}{
		{"policy", func(r *Record) { r.PolicyVersion = "changed" }},
		{"portfolio", func(r *Record) { r.PortfolioID = "second" }},
		{"binding", func(r *Record) { r.BindingSHA256 = strings.Repeat("f", 64) }},
		{"future", func(r *Record) { r.Command.Terms.SnapshotAt = clock.Add(1) }},
		{"invalid approval", func(r *Record) { r.Command.Terms.ApprovalSHA256 = "unverified" }},
		{"expired", func(r *Record) { r.At = atExpiry }},
		{"venue", func(r *Record) { r.Command.Terms.Venue = "other" }},
		{"no opportunity", func(r *Record) { r.Command.OpportunityID = "" }},
		{"gap", func(r *Record) { r.Command.ExpectedVersion = 1 }},
		{"negative", func(r *Record) { r.Command.Terms.AmountMicros = -1 }},
	} {
		t.Run(tc.name, func(t *testing.T) { r := reserve; tc.change(&r); replay(false, r) })
	}
	replay(false, reserve, reserve)
	replay(false, reserve, event("cancel", clock.Add(-1)))
	replay(false, reserve, event("expire", atExpiry.Add(-1)))
	replay(false, reserve, event("dispatch", atExpiry))
	replay(false, reserve, event("other", clock))
	replay(true, reserve, event("expire", atExpiry))
	replay(true, reserve, event("cancel", clock))
	dispatched := event("dispatch", atExpiry.Add(-1))
	j := replay(true, reserve, dispatched)
	if got, ok := j.Retry("one"); !ok || got != reserve || j.ByOpportunity["entry"].Status != "dispatched" {
		t.Fatal(j)
	}
	for _, kind := range []string{"cancel", "expire", "dispatch"} {
		c := event(kind, atExpiry)
		c.Command.ID = "third"
		c.Command.ExpectedVersion = 2
		replay(false, reserve, dispatched, c)
	}
	reused := reserve
	reused.Command.ID = "next"
	reused.Command.ExpectedVersion = 2
	replay(false, reserve, event("cancel", clock), reused)
	reused.Command.OpportunityID = "different"
	replay(false, reserve, event("cancel", clock), reused)
	reused.Command.Terms.OrderID = "different"
	replay(false, reserve, event("cancel", clock), reused) // same approval
	reused.Command.Terms.ApprovalSHA256 = strings.Repeat("b", 64)
	replay(true, reserve, event("cancel", clock), reused)
}
