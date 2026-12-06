package backtest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// macroVintages retains synthetic PCPI vintages 2023-01 to 2024-12 as two
// workbook responses, split at 2023-09, and returns their SHA-256s. Each
// vintage holds 2020-01 to the month before it; values rise with the month
// and every vintage revises them up by its own month index.
func macroVintages(t *testing.T, received time.Time) (*storage.Memory, []string) {
	t.Helper()
	m := storage.NewMemory()
	shas := []string{}
	for part, vintages := range [][2]string{{"2023-01", "2023-09"}, {"2023-10", "2024-12"}} {
		values := []storage.RTDSMValue{}
		from, _ := time.Parse("2006-01", vintages[0])
		for v := from; v.Format("2006-01") <= vintages[1]; v = v.AddDate(0, 1, 0) {
			for o, _ := time.Parse("2006-01", "2020-01"); o.Before(v); o = o.AddDate(0, 1, 0) {
				values = append(values, storage.RTDSMValue{Series: "PCPI", Vintage: v.Format("2006-01"), Observation: o.Format("2006-01"), Value: fmt.Sprintf("%d.%d", 100+o.Year()-2020+int(o.Month()), int(v.Month()))})
			}
		}
		body := []byte(fmt.Sprintf("synthetic PCPI workbook %d", part))
		resp := storage.RTDSMResponse{Series: "PCPI", RequestURL: "https://example.test/pcpi", ReceivedAt: received, Body: body, SHA256: workerplan.Digest(body)}
		if _, err := m.RetainRTDSM(context.Background(), resp, values); err != nil {
			t.Fatal(err)
		}
		shas = append(shas, resp.SHA256)
	}
	slices.Sort(shas)
	return m, shas
}

// macroGate turns the pooled fixture's candidates into rules that hold B
// while PCPI rose over the last month in the vintage known at the decision.
func macroGate(t *testing.T) (WalkForwardGate, map[string][]storage.DailyBar, []alpacarecord.CorporateActionSnapshot, []storage.CashRate) {
	t.Helper()
	g, retained, pages, rates := pooledFixture(t, 280, 0)
	for i := range g.Candidates {
		def := *g.Candidates[i].Expression
		pcpi := &strategyspec.Expr{Op: "macro", Field: "PCPI"}
		rising := &strategyspec.Expr{Op: "gt", Args: []*strategyspec.Expr{pcpi, {Op: "lag", Window: 1, Args: []*strategyspec.Expr{{Op: "macro", Field: "PCPI"}}}}}
		def.Score = &strategyspec.Expr{Op: "where", Args: []*strategyspec.Expr{rising, {Op: "const", Value: 1}, {Op: "const", Value: 0}}}
		g.Candidates[i].Expression = &def
	}
	return g, retained, pages, rates
}

func TestGateReadsDeclaredVintagesAndNamesTheirResponses(t *testing.T) {
	ctx := context.Background()
	g, retained, pages, rates := macroGate(t)
	store, shas := macroVintages(t, time.Date(2025, 1, 15, 12, 0, 0, 0, time.UTC))
	p, err := PrepareWalkForwardGate(ctx, g, retained, pages, rates, nil, store)
	if err != nil {
		t.Fatal(err)
	}
	// The first decision, after the 20-session warm-up, is on 2023-06-29,
	// when vintage 2023-05 is known; the last session, on 2024-06-26, knows
	// 2024-05.
	if g.Calendar[20] != "2023-06-29" || g.Calendar[len(g.Calendar)-1] != "2024-06-26" {
		t.Fatal(g.Calendar[20], g.Calendar[len(g.Calendar)-1])
	}
	want := []strategygate.MacroVintages{{Series: "PCPI", Rule: marketdata.RTDSMMonthlyVintage, From: "2023-05", To: "2024-05", Vintages: 13, Responses: shas}}
	m := p.Declaration.Measurement
	if len(m.Macro) != 1 || fmt.Sprint(m.Macro) != fmt.Sprint(want) || fmt.Sprint(p.Evidence.Measurement.Macro) != fmt.Sprint(want) {
		t.Fatalf("macro record %+v", m.Macro)
	}
	plain, retained2, pages2, rates2 := pooledFixture(t, 280, 0)
	q, err := PrepareWalkForwardGate(ctx, plain, retained2, pages2, rates2, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if q.Declaration.DataSHA256 == p.Declaration.DataSHA256 || q.Declaration.Measurement.Macro != nil {
		t.Fatal("vintages did not change the data identity, or a plain gate recorded vintages")
	}
	s := storage.NewMemory()
	if _, err = DeclareGate(ctx, s, p.Declaration); err != nil {
		t.Fatal(err)
	}
	x, err := RunGateTrials(ctx, s, p.Declaration, p.Source, &p.Cash, p.Candidates, "historical_market_unqualified")
	if err != nil || len(x.Runs) != 6 {
		t.Fatal(len(x.Runs), err)
	}
	for _, r := range x.Runs {
		if r.Error != "" {
			t.Fatal(r.TrialID, r.Error)
		}
	}
	// The source serves exactly the vintage known at a clock, never an
	// older one.
	v, err := p.Source.MacroVintage(ctx, "PCPI", time.Date(2023, 9, 1, 13, 30, 0, 0, time.UTC))
	if err != nil || v.Vintage != "2023-08" || v.ResponseSHA256 == "" {
		t.Fatal(v.Vintage, err)
	}
	if _, err := p.Source.MacroVintage(ctx, "PCPI", time.Date(2024, 8, 1, 21, 0, 0, 0, time.UTC)); err == nil {
		t.Fatal("served a vintage the gate did not read")
	}
}

func TestGateRefusesMissingOrEarlyVintages(t *testing.T) {
	ctx := context.Background()
	g, retained, pages, rates := macroGate(t)
	store, _ := macroVintages(t, time.Date(2025, 1, 15, 12, 0, 0, 0, time.UTC))
	if _, err := PrepareWalkForwardGate(ctx, g, retained, pages, rates, nil, nil); err == nil || !strings.Contains(err.Error(), "no retained vintages") {
		t.Errorf("no vintages: %v", err)
	}
	// Vintages retained after the read clock are not there to read.
	late, _ := macroVintages(t, g.AsOf.Add(time.Hour))
	if _, err := PrepareWalkForwardGate(ctx, g, retained, pages, rates, nil, late); err == nil || !strings.Contains(err.Error(), "not retained") {
		t.Errorf("late vintages: %v", err)
	}
	// A window whose first decision precedes PCPI's first known vintage is
	// refused.
	early := g
	early.Calendar = slices.Clone(g.Calendar)
	for i := range early.Calendar {
		early.Calendar[i] = strings.NewReplacer("2023-", "1998-", "2024-", "1999-").Replace(early.Calendar[i])
	}
	if _, err := PrepareWalkForwardGate(ctx, early, retained, pages, rates, nil, store); err == nil || !strings.Contains(err.Error(), "before PCPI has a vintage") {
		t.Errorf("early window: %v", err)
	}
}
