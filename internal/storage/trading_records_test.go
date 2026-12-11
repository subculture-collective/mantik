package storage

import (
	"testing"
	"time"
)

func TestPostgresContractsTradingRecords(t *testing.T) {
	p := timerPostgres(t, "tradingrecords")
	empty, err := p.TradingRecords(t.Context())
	if err != nil || len(empty.Books)+len(empty.Gates)+len(empty.Windows) != 0 {
		t.Fatal(empty, err)
	}
	d, at := forwardFixture(t, p)
	forwardTrial(t, p, d, "listed")
	if _, err = p.DeclareForward(t.Context(), d, func() time.Time { return at }); err != nil {
		t.Fatal(err)
	}
	got, err := p.TradingRecords(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Books) != 1 || got.Books[0].ID != d.BookID || len(got.Windows) != 1 || got.Windows[0].Declaration.ID != d.ID || len(got.Trials) != 1 || got.Trials[0].Starts != 1 {
		t.Fatalf("%+v", got)
	}
	found := false
	for _, g := range got.Gates {
		if g.ID == d.GateID {
			found = g.Family == d.Family && g.StrategyID == d.StrategyID && g.Decision != nil && len(g.Spec) > 0 && g.DeclaredAt.Location() == time.UTC
		}
	}
	if !found {
		t.Fatalf("%+v", got.Gates)
	}
}
