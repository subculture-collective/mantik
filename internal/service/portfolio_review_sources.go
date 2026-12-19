package service

import (
	"context"
	"errors"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// Require the current coverage winner, even when only an older quote has
// usable dimensions or a matching cost.
func (i *PortfolioInput) stockQuote(ctx context.Context, f storage.FeedEvidenceSnapshot, at time.Time) {
	i.Problem = "missing_quote"
	c, p := i.Signal.Stock, i.Signal.Proposal
	reg := f.Collectors.Entries[c.RegistrationID].Registration
	if f.ReceiverID != c.ReceiverID || reg.Symbol != p.Opportunity.Market.Instrument {
		return
	}
	coverage, err := inspectFeedCoverage(f, c.RegistrationID, at)
	if err != nil || !coverage.OperationalEvidenceSatisfied || !coverage.Evidence.Quote.RegularSessionEligible || coverage.Evidence.Session.Status != "open" {
		return
	}
	rows, err := SelectPaperExecutionQuotes(ctx, f, storage.PaperExecutionQuoteQuery{RegistrationID: c.RegistrationID, Symbol: reg.Symbol, Feed: reg.Feed, EvidenceClass: reg.EvidenceClass, MaxQuoteAgeSeconds: int64(p.MaxQuoteAge / time.Second), Through: at})
	if err != nil {
		return
	}
	for _, row := range rows {
		q := row.Quote
		if q.ID != "quote-"+workerplan.Hash(coverage.Evidence.Quote.InputID) {
			continue
		}
		i.Quote = tp.Quote{Observation: tp.Observation{ID: q.SourceSHA256, ObservedAt: q.OccurredAt, AvailableAt: q.ReceivedAt}, Market: p.Opportunity.Market, Tradable: true, BidMicros: q.BidCents * 10000, AskMicros: q.AskCents * 10000, AskQuantity: q.AskQuantity}
		i.Problem = ""
		return
	}
}

func (i *PortfolioInput) kalshiQuote(ctx context.Context, store kalshi.CycleStore, book *kalshi.PaperBook, b PortfolioBinding, recipe kalshi.Recipe, at time.Time) {
	i.Problem = "unverified_kalshi_decision"
	if recipe == nil {
		return
	}
	p := i.Signal.Proposal
	version, err := kalshi.RecipeIdentity(recipe.Spec())
	if err != nil || version != p.Opportunity.StrategyVersion {
		return
	}
	src, err := book.CheckPortfolioEntry(ctx, store, b.KalshiSleeveID, recipe, *i.Signal.Kalshi, at)
	if err != nil {
		if errors.Is(err, kalshi.ErrPortfolioBookCap) {
			i.Problem = "kalshi_book_cap"
		}
		return
	}
	i.Kalshi = &src
	if err = src.CheckCurrent(ctx, store, p.Opportunity.Market.Instrument, at); err != nil {
		i.Problem = "kalshi_terms_changed_or_unavailable"
		return
	}
	closeAt, err := time.Parse(time.RFC3339, src.CloseTime)
	if err != nil || p.Plan.ExitBy.After(closeAt) {
		i.Problem = "exit_after_close"
		return
	}
	i.Quote = tp.Quote{Observation: tp.Observation{ID: src.BookSHA256, ObservedAt: src.BookAt, AvailableAt: src.BookAt}, Market: p.Opportunity.Market, Tradable: true, BidMicros: src.BidMicros, AskMicros: src.AskMicros, AskQuantity: src.AskQuantity}
	i.Problem = ""
}

// Attribute claims from their opportunity and native orders from their
// journal identity. Never infer ownership from a symbol alone.
func (r *PortfolioReview) attribute(books storage.PortfolioBooks, j portfolio.Reservations, positions []pr.Binding, report kalshi.NotionalReport) {
	b := r.Snapshot.Binding
	known := map[string]portfolio.Attribution{}
	stockOwners := map[string]pr.Binding{}
	stockClaimsByID := map[string]*stockClaim{}
	if r.Policy.Entry != nil && r.Policy.Entry.StockRisk {
		// The native capital snapshot has already validated these same events.
		claims, _, err := stockClaims(books.Stock.Events)
		if err != nil {
			r.Problem = "unclassified_commitment"
			return
		}
		for _, c := range claims {
			stockClaimsByID["stock-"+c.order.ID] = c
		}
	}
	for _, c := range books.Stock.Events {
		if c.Kind != "reserve" && c.Kind != "portfolio_reserve" {
			continue
		}
		o := c.Order
		if o.StrategyID != "" {
			known["stock-"+o.ID] = portfolio.Attribution{OpportunityID: "order-" + o.ID, StrategyID: o.StrategyID, Symbol: o.Symbol}
		}
	}
	for _, p := range positions {
		v, ok := j.ByOpportunity[p.ID()]
		if !ok || v.OrderID != p.EntryID() || p.Decision.At.After(r.Snapshot.At) {
			continue
		}
		o := p.Decision.Proposal.Opportunity
		owner := portfolio.Attribution{OpportunityID: o.ID, StrategyID: o.StrategyID, Symbol: o.Market.Instrument}
		switch {
		case v.Venue == portfolio.Stocks && p.Book == b.StockBookID && o.Market.Venue == tp.AlpacaPaper:
			known["stock-"+v.OrderID] = owner
			if r.Policy.Entry != nil && r.Policy.Entry.StockRisk {
				stockOwners["stock-"+v.OrderID] = p
				owner.RiskMicros = retainedStockRisk(p, nil, false)
			}
		case v.Venue == portfolio.Kalshi && p.Book == b.KalshiBookID && p.Sleeve == b.KalshiSleeveID && o.Market.Venue == tp.KalshiSim:
			known[kalshiCommitmentID(p.Book, "order", v.OrderID)] = owner
		default:
			continue
		}
		known["claim-"+v.ApprovalSHA256] = owner
	}
	// Kalshi capital aggregates holdings by ticker and side. Attribute
	// only when every contributing buy names the same retained entry.
	for _, fill := range report.Fills {
		if fill.Action != "buy" {
			continue
		}
		key := kalshiCommitmentID(b.KalshiBookID, "position", fill.MarketTicker+"/"+fill.Side)
		owner := known[kalshiCommitmentID(b.KalshiBookID, "order", fill.OrderID)]
		if prior, ok := known[key]; ok && prior != owner || owner.Symbol != fill.MarketTicker {
			owner = portfolio.Attribution{}
		}
		known[key] = owner
	}
	r.Owners = map[string]portfolio.Attribution{}
	for _, source := range []PortfolioSource{r.Snapshot.Stocks, r.Snapshot.Kalshi} {
		for _, c := range source.Statement.Commitments {
			owner, ok := known[c.ID]
			_, strategy := r.Policy.Strategies[owner.StrategyID]
			_, symbol := r.Policy.Instruments[portfolio.Instrument{Venue: source.Statement.Venue, Symbol: owner.Symbol}]
			if !ok || !strategy || !symbol {
				r.Problem = "unclassified_commitment"
				continue
			}
			if pos, ok := stockOwners[c.ID]; ok && stockClaimsByID[c.ID] != nil {
				owner.RiskMicros = retainedStockRisk(pos, stockClaimsByID[c.ID], c.PendingMicros > 0)
			}
			r.Owners[c.ID] = owner
		}
	}
}
