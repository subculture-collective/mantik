package service

import (
	"errors"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/paperstrategy"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// ShadowTerms supplies explicit entry and exit constraints for one observation.
// Native limits can tighten these terms. There are no default trading rules.
type ShadowTerms struct {
	ExpiresAt                   time.Time
	MaxEvidenceAge, MaxQuoteAge time.Duration
	MinPriceMicros              int64
	Plan                        tradeproposal.Plan
}

// ShadowSignal pins a single entry to its native record, independent of delivery.
type ShadowSignal struct {
	proposal tradeproposal.Proposal
	postOnly bool
}

// Opportunity identifies the source for quote and cost matching.
func (s ShadowSignal) Opportunity() tradeproposal.Opportunity { return s.proposal.Opportunity }

func shadowSignal(o tradeproposal.Opportunity, evidence string, at time.Time, units, limit int64, t ShadowTerms) ShadowSignal {
	t.Plan.ExitBy = t.Plan.ExitBy.UTC()
	return ShadowSignal{proposal: tradeproposal.Proposal{
		Version: tradeproposal.Version, Opportunity: o, EvidenceID: evidence,
		ProposedAt: at.UTC(), ExpiresAt: t.ExpiresAt.UTC(), MaxEvidenceAge: t.MaxEvidenceAge,
		MaxQuoteAge: t.MaxQuoteAge, MinPriceMicros: t.MinPriceMicros, MaxPriceMicros: limit,
		Quantity: tradeproposal.Quantity{Units: units}, Plan: t.Plan,
	}}
}

// ShadowStock consumes an owner-replayed finalized entry and its pinned strategy.
func ShadowStock(r storage.PaperDecisionRecord, strategy paperstrategy.Record, t ShadowTerms) (ShadowSignal, error) {
	c, e, d := r.Command, r.Evaluation, strategy.Command.Definition
	if r.Validate() != nil || strategy.Validate() != nil || c.StrategySHA256 != strategy.SHA256 ||
		c.ReceiverID != strategy.Command.ReceiverID || c.StrategyID != d.ID || strategy.RegisteredAt.After(r.FinalizedAt) ||
		e.Action != "entry_candidate" || !e.Signal || e.Coverage.Spec.Symbol != d.Symbol ||
		e.PriceCents <= d.Safety.StopCents || e.PriceCents > d.EntryAtOrBelowCents {
		return ShadowSignal{}, errors.New("expected a finalized stock entry matching its strategy")
	}
	o := tradeproposal.Opportunity{
		ID: "stock-" + workerplan.Hash([2]string{c.ReceiverID, c.ID}), StrategyID: c.StrategyID, StrategyVersion: c.StrategySHA256,
		Market: tradeproposal.Market{Venue: tradeproposal.AlpacaPaper, Instrument: d.Symbol, Side: "buy"},
	}
	t.MaxQuoteAge = min(t.MaxQuoteAge, time.Duration(d.Safety.MaxQuoteAgeSeconds)*time.Second)
	t.Plan.InvalidateAtMicros = max(t.Plan.InvalidateAtMicros, d.Safety.StopCents*10_000)
	return shadowSignal(o, r.SHA256, r.FinalizedAt, d.Quantity, d.EntryAtOrBelowCents*10_000, t), nil
}

// ShadowKalshi consumes one decision from RunRecipe. The ask-based planner
// defers post-only observations and cannot split a set of legs.
func ShadowKalshi(spec kalshi.RecipeSpec, d kalshi.RecipeDecision, t ShadowTerms) (ShadowSignal, error) {
	version, err := kalshi.RecipeIdentity(spec)
	if err != nil {
		return ShadowSignal{}, err
	}
	if len(d.Intents) != 1 || d.Reason == "" {
		return ShadowSignal{}, errors.New("expected a single Kalshi entry")
	}
	in := d.Intents[0]
	o := in.Order
	limit, err := kalshi.DollarsMicros(o.Limit)
	if err != nil || limit <= 0 || limit >= 1_000_000 || (in.Maker != nil && !in.PostOnly) || o.Action != "buy" ||
		o.ID == "" || len(o.ID) > 128 || in.FeeBoundMicros < 0 || in.ReservedMicros < 0 || o.At.IsZero() || !in.ExpiresAt.After(o.At) || d.Subject != o.MarketTicker ||
		!spec.Scope.Contains(o.MarketTicker) || (o.Side != "yes" && o.Side != "no") || o.Contracts < 1 || o.Contracts > 1_000_000 {
		return ShadowSignal{}, errors.New("expected an in-scope Kalshi buy")
	}
	op := tradeproposal.Opportunity{
		ID: "kalshi-" + workerplan.Hash([2]string{version, o.ID}), StrategyID: spec.Name, StrategyVersion: version,
		Market: tradeproposal.Market{Venue: tradeproposal.KalshiSim, Instrument: o.MarketTicker, Side: o.Side},
	}
	if in.ExpiresAt.Before(t.ExpiresAt) {
		t.ExpiresAt = in.ExpiresAt
	}
	t.MaxQuoteAge = min(t.MaxQuoteAge, spec.Safety.MaxBookAge)
	signal := shadowSignal(op, workerplan.Hash(d), o.At, o.Contracts, limit, t)
	signal.postOnly = in.PostOnly
	return signal, nil
}
