package service

import (
	"bytes"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func feedbackPolicy(v portfolio.Venue) FeedbackPolicy {
	return FeedbackPolicy{ID: "synthetic", Book: "review", Sleeve: "main", StrategyID: "alpha", StrategyVersion: "v1",
		DeclaredAt: reviewBinding(true).Decision.At, Venue: v, CapMicros: 200_000_000, ReducedCapMicros: 100_000_000,
		MinClosed: 2, SuspendLosses: 2, RecoveryWins: 2, CutDrawdownMicros: 300_000, RetireDrawdownMicros: 600_000}
}

func feedbackAllocation(b pr.Binding) map[string]portfolio.Allocation {
	d := b.Decision
	cost := int64(2_000_300)
	if b.Plan.Market.Venue == "stock" {
		cost = 100_000_301
	}
	return map[string]portfolio.Allocation{b.Allocation: {Check: d, Status: "allocated", Quantity: d.Proposal.Quantity,
		FeeQuoteID: d.Quote.ID, FeeBoundMicros: 300, CostMicros: cost,
		Comparison: portfolio.Comparison{Opportunity: d.Proposal.Opportunity, EvidenceID: d.Evidence.ID, Basis: "synthetic", NetEdgeBPS: 1}}}
}

func TestPaperBudgetNativeReplay(t *testing.T) {
	store := storage.NewMemory()
	reviewContracts(t, store)
	ctx := t.Context()
	stock, err := store.CappedBook(ctx, "review")
	if err != nil {
		t.Fatal(err)
	}
	log, err := store.KalshiBookLog(ctx, "review")
	if err != nil {
		t.Fatal(err)
	}
	book := storage.PositionBook{Stock: stock, Kalshi: log}
	var histories []pr.History
	for _, v := range []bool{true, false} {
		h, err := store.ReviewPosition(ctx, reviewBinding(v), 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		histories = append(histories, h)
	}
	p := feedbackPolicy(portfolio.Stocks)
	at := func(sec int) time.Time { return p.DeclaredAt.Add(time.Duration(sec) * time.Second) }
	read := func(sec int) BudgetFeedback {
		t.Helper()
		got, err := ReviewPaperBudget(at(sec), p, book, histories, feedbackAllocation(reviewBinding(p.Venue == portfolio.Stocks)))
		if err != nil || len(got.Positions) != 1 {
			t.Fatal(got, err)
		}
		return got
	}
	original := workerplan.Hash(histories)
	early := read(5)
	if read(122).Positions[0].MarkedMicros != nil {
		t.Fatal("stale bid marked an open position")
	}
	if x := early.Positions[0]; early.Closed != 0 || early.ClosedNetMicros != 0 || x.RealizedMicros != 0 || x.MarkedMicros == nil || *x.MarkedMicros != 5_000_000 || x.Exposure != 3*time.Second {
		t.Fatal(early)
	}
	if x := read(125).Positions[0]; x.RealizedMicros != -500_000 || x.MarkedMicros != nil {
		t.Fatal(x)
	}
	closed := read(127)
	if x := closed.Positions[0]; closed.Closed != 1 || closed.ClosedNetMicros != 4_500_000 || x.FeesMicros != 0 || x.Exposure != 125*time.Second || x.MarkedMicros != nil || closed.Recommendation != "insufficient_evidence" {
		t.Fatal(closed)
	}
	if account.Qualification(book.Stock, p.Sleeve) != nil || closed.FutureEntryCapMicros != p.CapMicros {
		t.Fatal("a profitable fixture cannot qualify or raise a limit")
	}
	later := at(7 * 86400)
	deposits, err := stock.Config.DueDeposits(later)
	if err != nil || len(deposits) != 1 {
		t.Fatal(deposits, err)
	}
	book.Stock, err = account.ApplyCappedCommand(stock, deposits[0])
	if err != nil {
		t.Fatal(err)
	}
	if read(7*86400).ClosedNetMicros != closed.ClosedNetMicros || !reflect.DeepEqual(read(5), early) {
		t.Fatal("deposit or later close leaked into feedback")
	}
	p = feedbackPolicy(portfolio.Kalshi)
	if x := read(3).Positions[0]; x.RealizedMicros != 0 || x.MarkedMicros == nil || *x.MarkedMicros != -300_300 || x.FeesMicros != 300 {
		t.Fatal(x)
	}
	partial := read(5) // last sale exists in the book but review is still pending
	if x := partial.Positions[0]; partial.Closed != 0 || x.RealizedMicros != -200_500 || x.MarkedMicros != nil || x.FeesMicros != 600 {
		t.Fatal(partial)
	}
	final := read(6)
	if x := final.Positions[0]; final.ClosedNetMicros != -300_900 || x.FeesMicros != 900 || x.Exposure != 3*time.Second || final.Recommendation != "reduce" || final.FutureEntryCapMicros != p.ReducedCapMicros {
		t.Fatal(final)
	}
	p.RetireDrawdownMicros = 300_900
	if retired := read(6); retired.Recommendation != "retire" || retired.FutureEntryCapMicros != 0 ||
		histories[1].Records[2].Request.Quantity != 1 || workerplan.Hash(histories) != original {
		t.Fatal("retirement must leave protection and original reviews intact", retired)
	}
	b := reviewBinding(false)
	reject := func(h []pr.History, a map[string]portfolio.Allocation) {
		t.Helper()
		if got, err := ReviewPaperBudget(at(6), p, book, h, a); err == nil || got.Closed != 0 || got.FutureEntryCapMicros != 0 {
			t.Fatal("accepted incomplete evidence", got)
		}
	}
	reject(append(slices.Clone(histories), histories[1]), feedbackAllocation(b))
	reject(histories, nil)
	changed := slices.Clone(histories)
	changed[1].Records = slices.Clone(histories[1].Records)
	changed[1].Records[1].Request.Quantity++
	reject(changed, feedbackAllocation(b))
	p.StrategyVersion = "other"
	if got, err := ReviewPaperBudget(at(6), p, book, histories, nil); err != nil || len(got.Positions) != 0 || got.Closed != 0 {
		t.Fatal("unrelated strategy", got, err)
	}
	p.StrategyVersion = "v1"
	a := feedbackAllocation(b)
	d := a[b.Allocation]
	d.Quantity.Units, d.Status, d.CostMicros = 2, "reduced", 1_000_300
	a[b.Allocation] = d
	reject(histories, a)
	before := read(4)
	last := &book.Kalshi.Commands[len(log.Commands)-1]
	last.Payload = bytes.Replace(last.Payload, []byte(`"FeeMicros":300,`), nil, 1)
	reject(histories, feedbackAllocation(b))
	if !reflect.DeepEqual(read(4), before) {
		t.Fatal("future cost affected earlier review")
	}
}

func TestBudgetFeedbackRules(t *testing.T) {
	p := feedbackPolicy(portfolio.Stocks)
	at := p.DeclaredAt.Add(time.Hour)
	for _, tc := range []struct {
		want     string
		results  []int64
		cap      int64
		recovery bool
	}{
		{"insufficient_evidence", []int64{1}, p.CapMicros, false},
		{"hold", []int64{1, 1}, p.CapMicros, false},
		{"reduce", []int64{800_000, -300_000}, p.ReducedCapMicros, false},
		{"suspend", []int64{-1, -1}, 0, false},
		{"suspend", []int64{-1, -1, 3}, 0, false},
		{"suspend", []int64{-10, -10, 1, 1}, 0, false},
		{"suspend", []int64{-10, -10, 10, 10}, 0, true},
		{"retire", []int64{1, -600_000, 600_000, 1}, 0, false},
	} {
		rows := []PositionOutcome{{OpportunityID: "open", RealizedMicros: 1_000_000}}
		for i, v := range tc.results {
			rows = append(rows, PositionOutcome{OpportunityID: string(rune('a' + i)), ClosedAt: at, ReviewedAt: at, RealizedMicros: v})
		}
		slices.Reverse(rows)
		got, err := replayFeedback(at, p, rows)
		if err != nil || got.Closed != len(tc.results) || got.Recommendation != tc.want || got.FutureEntryCapMicros != tc.cap || got.RecoveryReview != tc.recovery {
			t.Fatal(got, err)
		}
	}
	if _, err := replayFeedback(at, p, []PositionOutcome{{ClosedAt: at, RealizedMicros: math.MaxInt64}, {ClosedAt: at, RealizedMicros: 1}}); err == nil {
		t.Fatal("overflow")
	}
	p.MinClosed = 0
	if p.valid(at) {
		t.Fatal("missing minimum")
	}
}
