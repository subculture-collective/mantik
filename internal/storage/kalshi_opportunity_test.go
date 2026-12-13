package storage

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/migrations"
)

type kalshiOpportunityBackend interface {
	RecordKalshiOpportunities(context.Context, []KalshiOpportunity) (int, error)
	KalshiOpportunities(context.Context, int) ([]KalshiOpportunity, error)
}

func TestMemoryKalshiOpportunities(t *testing.T) { kalshiOpportunityContracts(t, NewMemory()) }
func TestPostgresContractsKalshiOpportunities(t *testing.T) {
	p := timerPostgres(t, "kalshi_opportunities")
	kalshiOpportunityContracts(t, p)
	before, err := p.KalshiOpportunities(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := p.pool.Exec(context.Background(), migrations.KalshiOpportunities); err != nil {
			t.Fatal("opportunity migration replay", err)
		}
	}
	after, err := p.KalshiOpportunities(context.Background(), 10)
	if err != nil || len(after) != len(before) {
		t.Fatal("migration replay changed the log", err)
	}
	for _, sql := range []string{"UPDATE mantik_kalshi_opportunities SET reason='other'", "DELETE FROM mantik_kalshi_opportunities", "TRUNCATE mantik_kalshi_opportunities"} {
		if _, err := p.pool.Exec(context.Background(), sql); err == nil {
			t.Fatal("immutable table operation admitted", sql)
		}
	}
}

func testOpportunity(event, side string, at time.Time, taken int64) KalshiOpportunity {
	identity := strings.Repeat("a", 64)
	reason := "below_margin"
	if taken > 0 {
		reason = "taken"
	}
	return KalshiOpportunity{ID: KalshiOpportunityID(identity, event, side, at), RecipeIdentity: identity, RecipeLabel: "kalshi-bucket-arb-v1", EventTicker: event, Side: side, Markets: 2, AsOf: at, Sets: 3, TakenSets: taken, CostMicros: 2900000, FeeMicros: 40000, PayoutMicros: 3000000, EdgeMicros: 100000, MarginMicros: 20000, Reason: reason, Legs: `[{"market_ticker":"A"},{"market_ticker":"B"}]`}
}

func kalshiOpportunityContracts(t *testing.T, s kalshiOpportunityBackend) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	first := testOpportunity("KXEV-1", "yes", at, 2)
	later := testOpportunity("KXEV-1", "no", at.Add(time.Minute), 0)
	if n, err := s.RecordKalshiOpportunities(ctx, []KalshiOpportunity{first, later}); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err := s.RecordKalshiOpportunities(ctx, []KalshiOpportunity{first}); err != nil || n != 0 {
		t.Fatal("identical retry stored again", n, err)
	}
	rows, err := s.KalshiOpportunities(ctx, 10)
	if err != nil || len(rows) != 2 || rows[0] != later || rows[1] != first {
		t.Fatal(rows, err)
	}
	if rows, err := s.KalshiOpportunities(ctx, 1); err != nil || len(rows) != 1 || rows[0] != later {
		t.Fatal(rows, err)
	}
	if _, err := s.KalshiOpportunities(ctx, 0); err == nil {
		t.Fatal("empty page accepted")
	}
	// Changed content at a stored identity is refused with its whole batch.
	changed := first
	changed.Reason, changed.TakenSets = "no_cash", 0
	fresh := testOpportunity("KXEV-2", "yes", at, 0)
	if _, err := s.RecordKalshiOpportunities(ctx, []KalshiOpportunity{fresh, changed}); err == nil {
		t.Fatal("changed identity admitted")
	}
	if rows, _ := s.KalshiOpportunities(ctx, 10); len(rows) != 2 {
		t.Fatal("partial batch committed")
	}
	for name, bad := range map[string]func(*KalshiOpportunity){
		"wrong id":        func(v *KalshiOpportunity) { v.ID = strings.Repeat("b", 64) },
		"edge mismatch":   func(v *KalshiOpportunity) { v.EdgeMicros++ },
		"no edge":         func(v *KalshiOpportunity) { v.CostMicros, v.EdgeMicros = 3000000, 0 },
		"taken reason":    func(v *KalshiOpportunity) { v.TakenSets = 0 },
		"one market":      func(v *KalshiOpportunity) { v.Markets = 1 },
		"legs count":      func(v *KalshiOpportunity) { v.Legs = `[{}]` },
		"bad side":        func(v *KalshiOpportunity) { v.Side = "both" },
		"no margin":       func(v *KalshiOpportunity) { v.MarginMicros = 0 },
		"invalid legs":    func(v *KalshiOpportunity) { v.Legs = "{" },
		"fees above cost": func(v *KalshiOpportunity) { v.FeeMicros = v.CostMicros + 1 },
	} {
		v := testOpportunity("KXEV-3", "yes", at, 1)
		bad(&v)
		if _, err := s.RecordKalshiOpportunities(ctx, []KalshiOpportunity{v}); err == nil {
			t.Fatal(name, "admitted")
		}
	}
	raw, err := json.Marshal(first)
	var decoded map[string]any
	if err != nil || json.Unmarshal(raw, &decoded) != nil || decoded["legs"] == nil || decoded["sets"] != float64(3) {
		t.Fatal(string(raw), err)
	}
}
