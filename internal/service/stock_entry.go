package service

import (
	"errors"
	"math/big"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/paperstrategy"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

var errStockEntry = errors.New("stock entry disabled, stale or inconsistent")

// StockReview is a complete, current shadow window from a trusted reader.
// At pins the evaluation being authorized. Deliveries come from ShadowStock
// or ShadowKalshi. Session is the retained exchange session, including early close.
type StockReview struct {
	screen *PortfolioInput
	stress map[string]int64
	ShadowReview
	OpportunityID, Sleeve string
	Strategy              paperstrategy.Record
	Session               alpaca.Session
	Plan                  pr.Plan
}

// StockEntry identifies one proposed dispatch. SHA256 is a reference for
// independent approval. Computing it grants no authority.
type StockEntry struct {
	SHA256   string
	Position pr.Binding
	Funding  portfolio.Allocation
	Session  alpaca.Session
}

// Replay the whole comparison against the original reserved read. Never
// size against just the native books or count our own claim a second time.
func (r StockReview) entry(read PortfolioReadback, journal string, now time.Time) (StockEntry, error) {
	b := read.Binding
	if r.At.UTC() != read.At || r.At.After(now) || r.Policy.ID != b.PolicyVersion || r.Policy.Budget != b.Budget ||
		(r.Trigger != ShadowEvent && r.Trigger != ShadowTimer) || !paperaccount.ID.MatchString(r.Sleeve) ||
		len(r.Deliveries) > maxShadowRows || len(r.Quotes) > maxShadowRows || len(r.Costs) > maxShadowRows {
		return StockEntry{}, errStockEntry
	}
	cycle := NewShadowCycle(b)
	// A later visible quote or cost must invalidate approval, even if the
	// reader retained the earlier evaluation timestamp.
	r.At = now
	if err := cycle.ingest(r.ShadowReview); err != nil {
		return StockEntry{}, err
	}
	batch, timing := cycle.candidates(read.At)
	if r.Policy.Entry != nil && r.Policy.Entry.StockRisk {
		if r.screen == nil {
			return StockEntry{}, errStockEntry
		}
		for j := range batch {
			batch[j].StockRiskMicros = r.stress[batch[j].Proposal.Opportunity.ID]
		}
	}
	plan, err := portfolio.AllocatePaper(read.At, r.Policy, []portfolio.Statement{read.Stocks.Statement, read.Kalshi.Statement}, r.Owners, batch)
	if err != nil {
		return StockEntry{}, err
	}
	i := slices.IndexFunc(plan.Decisions, func(d portfolio.Allocation) bool { return d.Check.Proposal.Opportunity.ID == r.OpportunityID })
	if i < 0 {
		return StockEntry{}, errStockEntry
	}
	d := plan.Decisions[i]
	p := d.Check.Proposal
	def := r.Strategy.Command.Definition
	valid := r.Strategy.Validate() == nil && p.Opportunity.StrategyVersion == r.Strategy.SHA256 && def.ID == p.Opportunity.StrategyID && def.Symbol == p.Opportunity.Market.Instrument &&
		r.Plan.MaxHolding <= time.Duration(def.Safety.MaxHoldingSeconds)*time.Second && r.Plan.TargetMicros == def.Safety.TargetCents*10_000
	if i := r.screen; i != nil {
		valid = i.screenValid(now) && i.Signal.Proposal == p && i.Quote == d.Check.Quote && i.Screen.Session == r.Session &&
			r.Plan.TargetMicros == i.Screen.target() && r.Plan.MaxHolding <= i.Screen.Model.MaxHolding && dispatchPlanMatches(p, r.Plan)
	}
	cost := timing[r.OpportunityID].Cost
	if (d.Status != "allocated" && d.Status != "reduced") || p.Opportunity.Market.Venue != tradeproposal.AlpacaPaper ||
		!valid ||
		cost.ID == "" || cost.AvailableAt.After(read.At) || timing[r.OpportunityID].ReceivedAt.After(read.At) ||
		r.Plan.MaxHolding <= 0 {
		return StockEntry{}, errStockEntry
	}
	// Policy.Instruments has struct keys. Preserve both dimensions in
	// canonical JSON, including limits which did not bind this allocation.
	rules := map[portfolio.Venue]map[string]portfolio.InstrumentRule{}
	for k, rule := range r.Policy.Instruments {
		if rules[k.Venue] == nil {
			rules[k.Venue] = map[string]portfolio.InstrumentRule{}
		}
		rules[k.Venue][k.Symbol] = rule
	}
	id, err := strategygate.Hash([]any{read.SHA256, plan, timing, r.Owners, r.Policy.ComparisonBasis,
		r.Policy.RemainingRiskMicros, r.Policy.Strategies, r.Policy.Groups, rules})
	if err != nil {
		return StockEntry{}, err
	}
	funded, ok := d.FundedUnits(d.Check)
	if !ok {
		return StockEntry{}, errStockEntry
	}
	r.Plan.ExitBy = r.Plan.ExitBy.UTC()
	position := pr.Binding{Book: b.StockBookID, Sleeve: r.Sleeve, Allocation: journal + "-" + id,
		Decision: d.Check, StockNanos: funded, Plan: r.Plan}
	if r.Policy.Entry != nil && r.Policy.Entry.StockRisk {
		if d.StockRiskMicros == 0 || d.StockRiskMicros != r.screen.stockRisk() {
			return StockEntry{}, errStockEntry
		}
		position.StockRiskMicros = d.StockRiskMicros
		position.StockFeeMicros = d.FeeBoundMicros
	}
	if _, err := (pr.History{Binding: position}).Advance(pr.Tick{At: read.At}, nil); err != nil {
		return StockEntry{}, err
	}
	entry := StockEntry{Position: position, Funding: d, Session: r.Session}
	entry.SHA256, err = strategygate.Hash(entry)
	if err != nil {
		return StockEntry{}, err
	}
	if err := entry.current(now, b.Budget.MaxAge); err != nil {
		return StockEntry{}, err
	}
	return entry, nil
}

func (e StockEntry) current(now time.Time, maxAge time.Duration) error {
	d, session := e.Position.Decision, e.Session
	if now.Before(d.At) || now.Sub(d.At) > maxAge || session.InputID == "" || session.Revision < 1 ||
		session.Date != exchangecalendar.NewYork(now).Format(time.DateOnly) ||
		exchangecalendar.NewYork(session.OpenAt).Format(time.DateOnly) != session.Date || exchangecalendar.NewYork(session.CloseAt).Format(time.DateOnly) != session.Date ||
		d.Quote.ObservedAt.Before(session.OpenAt) || !now.Before(session.CloseAt) || exchangecalendar.PhaseAt(now) != exchangecalendar.Regular ||
		tradeproposal.Evaluate(now, d.Proposal, d.Evidence, d.Quote).Status != tradeproposal.Eligible {
		return errStockEntry
	}
	return nil
}

func (e StockEntry) order(at time.Time) (account.BookOrder, error) {
	b := e.Position
	d := b.Decision
	quantity := big.NewRat(b.StockNanos, pr.StockUnitsPerShare)
	price := big.NewRat(d.Quote.AskMicros, 1_000_000)
	amount, exact := stockMicros(new(big.Rat).Mul(quantity, price))
	if !exact || amount != e.Funding.CostMicros-e.Funding.FeeBoundMicros {
		return account.BookOrder{}, errStockEntry
	}
	o := account.BookOrder{ID: b.EntryID(), Symbol: d.Quote.Market.Instrument, Side: "buy", Quantity: quantity.FloatString(9),
		Limit: price.FloatString(6), Fee: big.NewRat(e.Funding.FeeBoundMicros, 1_000_000).FloatString(6),
		AllocationID: b.Allocation, SleeveID: b.Sleeve, StrategyID: d.Proposal.Opportunity.StrategyID, At: at}
	err := (alpaca.StockOrder{ClientOrderID: o.ID, Symbol: o.Symbol, Qty: o.Quantity, Side: o.Side, Type: "limit", TimeInForce: "day", LimitPrice: o.Limit}).Validate()
	return o, err
}
