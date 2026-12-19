package portfolio

import (
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

var stock = Instrument{Stocks, "TEST"}
var contract = Instrument{Kalshi, "EVENT"}

func allocationFixture() (Policy, []Statement) {
	b, books := fixture()
	b.AuthorizedMicros, b.ReserveMicros = 400*cent, 50*cent
	b.StockLimitMicros, b.KalshiLimitMicros = 500*cent, 500*cent
	for i := range books {
		books[i].Balance = &Balance{NetCapitalMicros: 500 * cent, SettledMicros: 500 * cent, AvailableMicros: 500 * cent}
		books[i].Commitments = []Commitment{}
	}
	return Policy{
		ID: "synthetic", Budget: b, ComparisonBasis: "one-day-net-v1", RemainingRiskMicros: 500 * cent,
		Strategies: map[string]int64{"s": 500 * cent, "k": 500 * cent},
		Groups:     map[string]int64{"sector": 500 * cent, "shared": 500 * cent},
		Instruments: map[Instrument]InstrumentRule{
			stock:    {EntryAllowed: true, Fractionable: true, LimitMicros: 500 * cent, Groups: []string{"shared", "sector"}},
			contract: {EntryAllowed: true, LimitMicros: 500 * cent, Groups: []string{"shared"}},
		},
	}, books
}

func entry(id string, key Instrument, edge int64) Candidate {
	m := tradeproposal.Market{Venue: tradeproposal.AlpacaPaper, Instrument: key.Symbol, Side: "buy"}
	price, strategy, units := int64(300*cent), "s", int64(1)
	if key == contract {
		m.Venue, m.Side = tradeproposal.KalshiSim, "no"
		price, strategy, units = 40*cent, "k", 4
	}
	o := tradeproposal.Opportunity{ID: id, StrategyID: strategy, StrategyVersion: "v1", Market: m}
	obs := tradeproposal.Observation{ID: "e-" + id, ObservedAt: clock, AvailableAt: clock}
	p := tradeproposal.Proposal{Version: tradeproposal.Version, Opportunity: o, EvidenceID: obs.ID,
		ProposedAt: clock, ExpiresAt: clock.Add(time.Minute), MaxEvidenceAge: time.Minute, MaxQuoteAge: time.Second,
		MinPriceMicros: price, MaxPriceMicros: price, Quantity: tradeproposal.Quantity{Units: units},
		Plan: tradeproposal.Plan{ThesisID: "test", InvalidateAtMicros: cent, ExitBy: clock.Add(time.Hour)}}
	e := tradeproposal.Evidence{Observation: obs, Opportunity: o, SupportsEntry: true}
	obs.ID = "quote-" + key.Symbol
	q := tradeproposal.Quote{Observation: obs, Market: m, Tradable: true, BidMicros: price - cent, AskMicros: price, AskQuantity: units}
	return Candidate{Proposal: p, Evidence: e, Quote: q, Comparison: Comparison{Opportunity: o, EvidenceID: e.ID, Basis: "one-day-net-v1", NetEdgeBPS: edge}, FeeQuoteID: q.ID}
}

func allocate(t *testing.T, p Policy, books []Statement, candidates ...Candidate) Plan {
	t.Helper()
	got, err := Allocate(clock, p, books, nil, candidates)
	if err != nil || !got.Snapshot.Fits(got.StockMicros, got.KalshiMicros) ||
		got.StockMicros+got.KalshiMicros+got.IdleMicros != got.Snapshot.UncommittedMicros ||
		got.RemainingRiskMicros != p.RemainingRiskMicros-got.StockMicros-got.KalshiMicros || got.RemainingRiskMicros < 0 {
		t.Fatalf("invalid allocation: %+v, %v", got, err)
	}
	return got
}

func TestAllocateCompetingEntries(t *testing.T) {
	p, books := allocationFixture()
	a, b := entry("a", stock, 10), entry("b", contract, 10)
	b.FeeBoundMicros = 10 * cent
	got := allocate(t, p, books, b, a)
	if got.StockMicros != 300*cent || got.KalshiMicros != 50*cent || got.IdleMicros != 0 ||
		got.Decisions[0].Status != "allocated" || got.Decisions[1].Status != "reduced" ||
		got.Decisions[1].Quantity != (tradeproposal.Quantity{Units: 1}) ||
		!slices.Equal(got.Decisions[1].Reasons, []string{"portfolio_after_reserve"}) {
		t.Fatal(got)
	}
	slices.Reverse(books)
	if !reflect.DeepEqual(got, allocate(t, p, books, a, b)) {
		t.Fatal("tie depends on input order")
	}

	b.Comparison.NetEdgeBPS++
	got = allocate(t, p, books, a, b)
	if got.KalshiMicros != 170*cent || got.StockMicros != 180*cent ||
		got.Decisions[1].Quantity != (tradeproposal.Quantity{Nanos: 600_000_000}) {
		t.Fatal(got)
	}
	p.Groups["shared"] = 270 * cent
	got = allocate(t, p, books, b, a)
	if got.StockMicros != 0 || got.IdleMicros != 180*cent ||
		!slices.Equal(got.Decisions[1].Reasons, []string{"group/shared", "minimum_stock_order"}) {
		t.Fatal("a third of a $3 share rounds below $1", got)
	}
	p.Groups["shared"]++
	got = allocate(t, p, books, b, a)
	if got.StockMicros != 100*cent+1 || got.Decisions[1].Quantity.Nanos != 333_333_666 {
		t.Fatal(got)
	}
}

func TestAllocateEnforcesEveryLimit(t *testing.T) {
	for _, tc := range []struct {
		reason string
		set    func(*Policy, []Statement)
	}{
		{"remaining_risk", func(p *Policy, _ []Statement) { p.RemainingRiskMicros = 125 * cent }},
		{"strategy", func(p *Policy, _ []Statement) { p.Strategies["k"] = 125 * cent }},
		{"instrument", func(p *Policy, _ []Statement) {
			r := p.Instruments[contract]
			r.LimitMicros = 125 * cent
			p.Instruments[contract] = r
		}},
		{"venue_limit", func(p *Policy, _ []Statement) { p.Budget.KalshiLimitMicros = 125 * cent }},
		{"venue_cash", func(_ *Policy, b []Statement) {
			b[1].Balance.AvailableMicros = 125 * cent
			b[1].Balance.LockedMicros = 375 * cent
		}},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			p, books := allocationFixture()
			tc.set(&p, books)
			got := allocate(t, p, books, entry("k", contract, 1))
			d := got.Decisions[0]
			if d.Status != "reduced" || d.Quantity != (tradeproposal.Quantity{Units: 3}) || got.KalshiMicros != 120*cent || !slices.Equal(d.Reasons, []string{tc.reason}) {
				t.Fatal(got)
			}
		})
	}
}

func TestAllocateLegacyLimitReasonsKeepTheirOrder(t *testing.T) {
	p, books := allocationFixture()
	p.RemainingRiskMicros, p.Strategies["k"] = 100*cent, 100*cent
	p.Entry = &EntryLimits{TradeMicros: 100 * cent, RiskMicros: 500 * cent, SettledMicros: 500 * cent}
	got := allocate(t, p, books, entry("k", contract, 1))
	if got.Decisions[0].Status != "reduced" || !slices.Equal(got.Decisions[0].Reasons, []string{"remaining_risk", "strategy", "trade_risk"}) {
		t.Fatal(got)
	}
}

func TestAllocateOutstandingExposure(t *testing.T) {
	p, books := allocationFixture()
	books[0].Commitments = []Commitment{{ID: "reservation", OriginalMicros: 150 * cent, PendingMicros: 40 * cent, DeployedMicros: 60 * cent, ReleasedMicros: 50 * cent}}
	books[0].Balance.SettledMicros = 440 * cent
	books[0].Balance.AvailableMicros = 400 * cent
	owners := map[string]Attribution{"reservation": {OpportunityID: "old", StrategyID: "s", Symbol: "TEST"}}
	p.Strategies["s"], p.Groups["sector"], p.Groups["shared"] = 250*cent, 250*cent, 290*cent
	r := p.Instruments[stock]
	r.LimitMicros = 250 * cent
	p.Instruments[stock] = r
	got, err := Allocate(clock, p, books, owners, []Candidate{entry("old", stock, 10), entry("new", stock, 5), entry("other", contract, 1)})
	if err != nil || got.StockMicros != 150*cent || got.KalshiMicros != 40*cent ||
		!slices.Equal(got.Decisions[0].Reasons, []string{"strategy", "instrument", "group/sector"}) ||
		got.Decisions[1].Reasons[0] != "group/shared" || got.Decisions[2].Reasons[0] != "already_committed" {
		t.Fatal(got, err)
	}
	if _, err := Allocate(clock, p, books, nil, nil); err == nil {
		t.Fatal("ignored unclassified commitment")
	}
}

func TestAllocateCashOnly(t *testing.T) {
	for _, tc := range []struct {
		reason string
		change func(*Candidate)
	}{
		{"stale_quote", func(c *Candidate) { c.Quote.ObservedAt = clock.Add(-time.Second - time.Nanosecond) }},
		{"future_evidence", func(c *Candidate) { c.Evidence.AvailableAt = clock.Add(time.Nanosecond) }},
		{"entry_expired", func(c *Candidate) { c.Proposal.ProposedAt = clock.Add(-time.Minute); c.Proposal.ExpiresAt = clock }},
		{"incomparable_evidence", func(c *Candidate) { c.Comparison.Basis = "raw_probability" }},
		{"incomparable_evidence", func(c *Candidate) { c.Comparison.EvidenceID = "other" }},
		{"incomparable_evidence", func(c *Candidate) { c.Comparison.Opportunity.StrategyVersion = "v2" }},
		{"nonpositive_net_edge", func(c *Candidate) { c.Comparison.NetEdgeBPS = 0 }},
		{"invalid_fee_bound", func(c *Candidate) { c.FeeQuoteID = "" }},
		{"invalid_fee_bound", func(c *Candidate) { c.FeeBoundMicros = -1 }},
		{"portfolio_after_reserve", func(c *Candidate) { c.FeeBoundMicros = math.MaxInt64 }},
		{"invalid_quantity", func(c *Candidate) { c.Proposal.Quantity.Nanos = 1 }},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			p, books := allocationFixture()
			c := entry("k", contract, math.MaxInt64)
			tc.change(&c)
			got := allocate(t, p, books, c)
			d := got.Decisions[0]
			if got.IdleMicros != 350*cent || d.Status != "deferred" || d.Reasons[0] != tc.reason || d.Quantity != (tradeproposal.Quantity{}) || d.CostMicros != 0 {
				t.Fatal(got)
			}
		})
	}
	p, books := allocationFixture()
	p.RemainingRiskMicros = 0
	got := allocate(t, p, books, entry("a", stock, 1), entry("b", contract, 2))
	if got.IdleMicros != 350*cent || got.Decisions[0].Reasons[0] != "remaining_risk" || got.Decisions[1].Reasons[0] != "remaining_risk" {
		t.Fatal(got)
	}
}

func TestAllocateStockPrecisionAndDepth(t *testing.T) {
	p, books := allocationFixture()
	a, b := entry("a", stock, 1), entry("b", stock, 2)
	b.Proposal.Quantity = tradeproposal.Quantity{Nanos: 500_000_001}
	got := allocate(t, p, books, a, b)
	if got.StockMicros != 300*cent+1 || got.Decisions[0].CostMicros != 150*cent+1 ||
		got.Decisions[1].Quantity.Nanos != 499_999_999 || got.Decisions[1].Reasons[0] != "shared_depth" {
		t.Fatal(got)
	}
	r := p.Instruments[stock]
	r.Fractionable = false
	p.Instruments[stock] = r
	p.RemainingRiskMicros = 300*cent - 1
	got = allocate(t, p, books, a, b)
	if got.StockMicros != 0 || got.Decisions[1].Reasons[0] != "fractional_ineligible" {
		t.Fatal(got)
	}
	r.EntryAllowed = false
	p.Instruments[stock] = r
	if allocate(t, p, books, a).Decisions[0].Reasons[0] != "instrument_ineligible" {
		t.Fatal("ineligible stock")
	}
}

func TestAllocateLargeProducts(t *testing.T) {
	p, books := allocationFixture()
	p.Budget.AuthorizedMicros, p.Budget.StockLimitMicros, p.RemainingRiskMicros = math.MaxInt64, math.MaxInt64, math.MaxInt64
	books[0].Balance = &Balance{NetCapitalMicros: math.MaxInt64, SettledMicros: math.MaxInt64, AvailableMicros: math.MaxInt64}
	p.Instruments[stock] = InstrumentRule{LimitMicros: math.MaxInt64, EntryAllowed: true, Fractionable: true, Groups: []string{}}
	p.Strategies["s"] = math.MaxInt64
	c := entry("a", stock, 1)
	c.Proposal.Quantity.Units = 1_000_000
	c.Proposal.MaxPriceMicros, c.Quote.AskMicros, c.Quote.AskQuantity = 1_000_000_000_000, 1_000_000_000_000, math.MaxInt64
	if got := allocate(t, p, books, c); got.StockMicros != 1_000_000_000_000_000_000 {
		t.Fatal(got)
	}
}

func TestAllocateRejectsAmbiguousCycle(t *testing.T) {
	p, books := allocationFixture()
	a, b := entry("a", stock, 1), entry("b", stock, 1)
	b.Quote.AskQuantity++
	for _, batch := range [][]Candidate{{a, a}, {a, b}} {
		if got, err := Allocate(clock, p, books, nil, batch); err == nil || !reflect.DeepEqual(got, Plan{}) {
			t.Fatal(got, err)
		}
	}
	if _, err := Allocate(clock.Add(time.Nanosecond), p, books, nil, []Candidate{a}); err == nil {
		t.Fatal("stale balance")
	}
	for _, groups := range [][]string{nil, {"missing"}, {"shared", "shared"}} {
		r := p.Instruments[stock]
		r.Groups = groups
		p.Instruments[stock] = r
		if _, err := Allocate(clock, p, books, nil, []Candidate{a}); err == nil {
			t.Fatal("invalid groups", groups)
		}
	}
}

func TestAllocateIgnoresUnrankableEntries(t *testing.T) {
	p, books := allocationFixture()
	p.RemainingRiskMicros = 100 * cent
	raw, stale := entry("raw", stock, math.MaxInt64), entry("stale", contract, math.MaxInt64)
	raw.Comparison.Basis = "stock-only-score"
	stale.Quote.ObservedAt = clock.Add(-time.Minute)
	valid := entry("valid", contract, 1)
	got := allocate(t, p, books, stale, raw, valid)
	if got.KalshiMicros != 80*cent || got.RemainingRiskMicros != 20*cent ||
		got.Decisions[0].Check.Proposal.Opportunity.ID != "valid" ||
		got.Decisions[1].Reasons[0] != "incomparable_evidence" || got.Decisions[2].Reasons[0] != "stale_quote" ||
		!reflect.DeepEqual(got, allocate(t, p, books, valid, raw, stale)) {
		t.Fatal(got)
	}
}

func TestAllocateOppositeOutcomesDoNotNet(t *testing.T) {
	p, books := allocationFixture()
	p.Instruments[contract] = InstrumentRule{LimitMicros: 200 * cent, Groups: []string{}, EntryAllowed: true}
	no, yes := entry("no", contract, 2), entry("yes", contract, 1)
	yes.Proposal.Opportunity.Market.Side = "yes"
	yes.Evidence.Opportunity = yes.Proposal.Opportunity
	yes.Comparison.Opportunity = yes.Proposal.Opportunity
	yes.Quote.Market = yes.Proposal.Opportunity.Market
	yes.Quote.ID, yes.FeeQuoteID = "yes-quote", "yes-quote"
	got := allocate(t, p, books, yes, no)
	if got.KalshiMicros != 200*cent || got.Decisions[1].Quantity.Units != 1 ||
		got.Decisions[1].Reasons[0] != "instrument" {
		t.Fatal(got)
	}
}

func TestAllocateNoImplicitLimits(t *testing.T) {
	for _, change := range []func(*Policy){
		func(p *Policy) { p.ComparisonBasis = "" },
		func(p *Policy) { p.RemainingRiskMicros = -1 },
		func(p *Policy) { p.Groups["shared"] = -1 },
		func(p *Policy) { p.Strategies["s"] = -1 },
	} {
		p, books := allocationFixture()
		change(&p)
		if _, err := Allocate(clock, p, books, nil, []Candidate{entry("a", stock, 1)}); err == nil {
			t.Fatal("accepted invalid policy", p)
		}
	}
	p, books := allocationFixture()
	delete(p.Strategies, "s")
	if got := allocate(t, p, books, entry("a", stock, 1)); got.StockMicros != 0 || got.Decisions[0].Reasons[0] != "unknown_strategy" {
		t.Fatal(got)
	}
}

func TestFundedUnits(t *testing.T) {
	p, books := allocationFixture()
	a, b := entry("a", stock, 10), entry("b", contract, 20)
	b.FeeBoundMicros = 10 * cent
	got := allocate(t, p, books, a, b)
	for i, want := range []int64{4, 600_000_000} {
		d := got.Decisions[i]
		if n, ok := d.FundedUnits(d.Check); !ok || n != want {
			t.Fatal(d, n, ok)
		}
		for _, change := range []func(*Allocation){
			func(a *Allocation) { a.Status = "deferred" },
			func(a *Allocation) { a.CostMicros++ },
			func(a *Allocation) { a.Comparison.EvidenceID = "other" },
			func(a *Allocation) { a.FeeQuoteID = "" },
			func(a *Allocation) { a.Quantity.Nanos++ },
		} {
			bad := d
			change(&bad)
			if _, ok := bad.FundedUnits(d.Check); ok {
				t.Fatal(bad)
			}
		}
	}
}

func TestAllocateStockRiskSeparatesCapitalFromLoss(t *testing.T) {
	p, books := allocationFixture()
	for i := range books {
		books[i].Balance = &Balance{NetCapitalMicros: 10_000 * cent, SettledMicros: 10_000 * cent, AvailableMicros: 10_000 * cent}
	}
	p.Budget.AuthorizedMicros, p.Budget.ReserveMicros, p.Budget.StockLimitMicros, p.Budget.KalshiLimitMicros = 10_000*cent, 0, 10_000*cent, 10_000*cent
	p.Strategies["s"], p.Strategies["k"], p.Groups["shared"], p.Groups["sector"] = 10_000*cent, 10_000*cent, 10_000*cent, 10_000*cent
	p.Instruments[stock] = InstrumentRule{EntryAllowed: true, Fractionable: true, LimitMicros: 10_000 * cent, Groups: []string{"shared", "sector"}}
	p.Instruments[contract] = InstrumentRule{EntryAllowed: true, LimitMicros: 10_000 * cent, Groups: []string{"shared"}}
	p.Entry = &EntryLimits{StockRisk: true, TradeMicros: 500 * cent, RiskMicros: 2_000 * cent, SettledMicros: 10_000 * cent}
	p.RemainingRiskMicros = 2_000 * cent
	stockEntry := entry("stock", stock, 2)
	stockEntry.Proposal.Quantity = tradeproposal.Quantity{Units: 10}
	stockEntry.Proposal.Plan.InvalidateAtMicros = 280 * cent
	stockEntry.Quote.AskQuantity = 10
	stockEntry.StockRiskMicros = 20 * cent
	contractEntry := entry("contract", contract, 1)
	plan, err := AllocatePaper(clock, p, books, nil, []Candidate{stockEntry, contractEntry})
	if err != nil {
		t.Fatal(err)
	}
	var gotStock, gotContract Allocation
	for _, d := range plan.Decisions {
		switch d.Check.Proposal.Opportunity.ID {
		case "stock":
			gotStock = d
		case "contract":
			gotContract = d
		}
	}
	if gotStock.Status != "allocated" || gotStock.CostMicros != 30*100*cent || gotStock.RiskMicros != 2*100*cent ||
		gotStock.StockRiskMicros != 20*cent || plan.StockMicros != gotStock.CostMicros ||
		gotContract.RiskMicros != gotContract.CostMicros || plan.RemainingRiskMicros != 2_000*cent-gotStock.RiskMicros-gotContract.RiskMicros {
		t.Fatal(plan)
	}
	if units, ok := gotStock.FundedUnits(gotStock.Check); !ok || units != 10*nanos {
		t.Fatal(units, ok, gotStock)
	}
	for _, mutate := range []func(*Allocation){
		func(a *Allocation) { a.StockRiskMicros-- },
		func(a *Allocation) { a.RiskMicros++ },
	} {
		bad := gotStock
		mutate(&bad)
		if _, ok := bad.FundedUnits(gotStock.Check); ok {
			t.Fatal("accepted changed retained risk", bad)
		}
	}
}

func TestAllocateStockRiskBoundsAndCommitments(t *testing.T) {
	p, books := allocationFixture()
	for i := range books {
		books[i].Balance = &Balance{NetCapitalMicros: 10_000 * cent, SettledMicros: 10_000 * cent, AvailableMicros: 10_000 * cent}
	}
	p.Budget.AuthorizedMicros, p.Budget.ReserveMicros, p.Budget.StockLimitMicros, p.Budget.KalshiLimitMicros = 10_000*cent, 0, 10_000*cent, 10_000*cent
	p.Strategies["s"], p.Strategies["k"], p.Groups["shared"], p.Groups["sector"] = 10_000*cent, 10_000*cent, 10_000*cent, 10_000*cent
	p.Instruments[stock] = InstrumentRule{EntryAllowed: true, Fractionable: true, LimitMicros: 10_000 * cent, Groups: []string{"shared", "sector"}}
	p.Entry = &EntryLimits{StockRisk: true, TradeMicros: 500 * cent, RiskMicros: 500 * cent, SettledMicros: 10_000 * cent}
	p.RemainingRiskMicros = 500 * cent
	c := entry("stock", stock, 1)
	c.Proposal.Quantity = tradeproposal.Quantity{Units: 10}
	c.Proposal.Plan.InvalidateAtMicros = 280 * cent
	c.Quote.AskQuantity = 10
	c.StockRiskMicros = 20 * cent

	tooSmall := c
	tooSmall.StockRiskMicros = 10 * cent
	if got := allocate(t, p, books, tooSmall); got.Decisions[0].Reasons[0] != "invalid_stock_risk" {
		t.Fatal(got)
	}
	tooLarge := c
	tooLarge.StockRiskMicros = 301 * cent
	if got := allocate(t, p, books, tooLarge); got.Decisions[0].Reasons[0] != "invalid_stock_risk" {
		t.Fatal(got)
	}

	books[0].Commitments = []Commitment{{ID: "held", OriginalMicros: 500 * cent, PendingMicros: 500 * cent}}
	books[0].Balance.AvailableMicros -= 500 * cent
	owners := map[string]Attribution{"held": {OpportunityID: "old", StrategyID: "s", Symbol: stock.Symbol, RiskMicros: 25 * cent}}
	got, err := Allocate(clock, p, books, owners, []Candidate{c})
	if err != nil || got.Decisions[0].RiskMicros != 200*cent || got.RemainingRiskMicros != 275*cent {
		t.Fatal(got, err)
	}
	owners["held"] = Attribution{OpportunityID: "old", StrategyID: "s", Symbol: stock.Symbol}
	got, err = Allocate(clock, p, books, owners, []Candidate{c})
	if err != nil || got.RemainingRiskMicros != 0 || got.Decisions[0].Status != "deferred" {
		t.Fatal(got, err)
	}
}

func TestStockLossMicrosRoundsUp(t *testing.T) {
	q := tradeproposal.Quantity{Nanos: 333_333_333}
	if got, ok := StockLossMicros(3, q, 1); !ok || got != 2 {
		t.Fatal(got, ok)
	}
	for _, tc := range []struct {
		perShare, fee int64
		quantity      tradeproposal.Quantity
	}{{0, 0, q}, {1, -1, q}, {1, 0, tradeproposal.Quantity{}}, {1, 0, tradeproposal.Quantity{Units: 18_446_744_074}}} {
		if _, ok := StockLossMicros(tc.perShare, tc.quantity, tc.fee); ok {
			t.Fatal(tc)
		}
	}
}

func TestAllocatePaperStockStep(t *testing.T) {
	p, books := allocationFixture()
	a := entry("a", stock, 2)
	a.FeeBoundMicros = 500
	// At $3 per share, the smallest exact step is one millionth of
	// a share. At least 333334 such steps are needed to spend $1.
	p.RemainingRiskMicros = 1_000_001 + a.FeeBoundMicros
	plan, err := AllocatePaper(clock, p, books, nil, []Candidate{a})
	if err != nil || plan.StockMicros != 0 || !slices.Contains(plan.Decisions[0].Reasons, "minimum_stock_order") {
		t.Fatal(plan, err)
	}
	p.RemainingRiskMicros += 2
	plan, err = AllocatePaper(clock, p, books, nil, []Candidate{a})
	if err != nil {
		t.Fatal(err)
	}
	d := plan.Decisions[0]
	units, valid := d.FundedUnits(d.Check)
	if !valid || units != 333_334_000 || plan.StockMicros != 1_000_502 || plan.RemainingRiskMicros != 1 ||
		!slices.Contains(d.Reasons, "stock_cost_precision") {
		t.Fatal(plan)
	}
}

func TestManagedLimitsReconcileOnce(t *testing.T) {
	p, books := allocationFixture()
	p.Entry = &EntryLimits{TradeMicros: 220 * cent, RiskMicros: 300 * cent, SettledMicros: 225 * cent}
	s := books[0].Balance
	books[0].Commitments = []Commitment{{ID: "held", OriginalMicros: 100 * cent, PendingMicros: 75 * cent, DeployedMicros: 25 * cent}}
	s.SettledMicros -= 25 * cent
	s.AvailableMicros -= 100 * cent
	owners := map[string]Attribution{"held": {OpportunityID: "old", Symbol: stock.Symbol, StrategyID: "s"}}
	check := func() Plan {
		t.Helper()
		plan, err := AllocatePaper(clock, p, books, owners, []Candidate{entry("stock", stock, 10), entry("contract", contract, 5)})
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	got := check()
	if got.StockMicros > 150*cent || got.StockMicros < 149*cent || got.StockMicros+got.KalshiMicros+got.RemainingRiskMicros != 200*cent {
		t.Fatalf("unexpected funding %+v", got)
	}
	p.Entry.StockReason = "legacy_pdt_limit"
	got = check()
	if got.StockMicros != 0 || got.KalshiMicros == 0 {
		t.Fatal("stock restriction leaked into simulator")
	}
	p.Entry.Reason = "daily_loss_limit"
	got = check()
	if got.StockMicros+got.KalshiMicros != 0 {
		t.Fatal("loss limit bypassed")
	}
	p.Entry = &EntryLimits{TradeMicros: 150 * cent, SettledMicros: 500 * cent, RiskMicros: 500 * cent}
	got = check()
	if got.StockMicros > 150*cent || got.KalshiMicros > 150*cent || got.StockMicros == 0 || got.KalshiMicros == 0 {
		t.Fatal("per trade limit", got)
	}
}
