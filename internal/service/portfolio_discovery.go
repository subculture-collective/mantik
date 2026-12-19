package service

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// PortfolioDiscovery is an explicit, opt-in producer for entries whose
// source evidence is already retained. It does not grant funding authority.
// Stock rules describe an approved pretrade payoff model. Kalshi longshots
// are reproduced from the promoted sleeve, and priced from a retained
// pretrade forecast for the same market and close.
type PortfolioDiscovery struct {
	Stocks []StockDiscoveryRule
	Kalshi *KalshiDiscoveryRule
}

// KalshiDiscoveryRule names the retained weather forecast model that may
// price a current longshot decision. The uncertainty allowance is subtracted
// from the selected YES or NO probability before fee-adjusted edge is scored.
// There are no implicit model, fee or probability defaults.
type KalshiDiscoveryRule struct {
	MaxContracts        int64 `json:",omitempty"`
	SingleContract      bool  `json:",omitempty"`
	ModelVersion, Basis string
	MaxForecastAge      time.Duration
	UncertaintyBPS      int64
	ExtraFeeMicros      int64
}

func (k KalshiDiscoveryRule) recipe() (*kalshi.LongshotRecipe, error) {
	if k.MaxContracts != 0 {
		if k.SingleContract {
			return nil, errPortfolioDiscovery
		}
		return kalshi.SizedPortfolioLongshot(k.MaxContracts)
	}
	return kalshi.PortfolioLongshotRecipe(k.SingleContract)
}

// StockDiscoveryRule ties a fixed, prospective payoff assumption to one
// immutable strategy version. TargetMicros and FailureMicros are per-share
// exit prices. SpreadPenaltyMicros and FeePerUnitMicros are subtracted before
// the resulting edge is recorded.
type StockDiscoveryRule struct {
	StrategyID, StrategyVersion, Basis string
	Terms                              ShadowTerms
	Lifetime, MaxHolding               time.Duration
	SuccessBPS                         int64
	TargetMicros, FailureMicros        int64
	SpreadPenaltyMicros                int64
	FeePerUnitMicros                   int64
}

var errPortfolioDiscovery = errors.New("invalid or unavailable portfolio discovery")

func (d PortfolioDiscovery) valid() bool {
	seen := map[string]bool{}
	for _, r := range d.Stocks {
		if r.StrategyID == "" || r.StrategyVersion == "" || r.Basis == "" || !r.Terms.ExpiresAt.IsZero() ||
			r.Terms.MaxEvidenceAge <= 0 || r.Terms.MaxQuoteAge <= 0 || r.Terms.MinPriceMicros <= 0 ||
			r.Terms.Plan.ThesisID == "" || !r.Terms.Plan.ExitBy.IsZero() || r.Lifetime <= 0 || r.MaxHolding <= 0 ||
			r.Lifetime >= r.MaxHolding || r.SuccessBPS < 1 || r.SuccessBPS > 9_999 ||
			r.TargetMicros < 1 || r.FailureMicros < 1 || r.SpreadPenaltyMicros < 0 || r.FeePerUnitMicros < 0 ||
			seen[r.StrategyVersion] {
			return false
		}
		seen[r.StrategyVersion] = true
	}
	if k := d.Kalshi; k != nil && (k.MaxContracts < 0 || k.MaxContracts > kalshi.DefaultLongshotParameters().MaxContracts || k.SingleContract && k.MaxContracts != 0) {
		return false
	}
	if d.Kalshi != nil && (d.Kalshi.ExtraFeeMicros >= 1_000_000 || d.Kalshi.ModelVersion == "" || d.Kalshi.Basis == "" || d.Kalshi.MaxForecastAge <= 0 || d.Kalshi.UncertaintyBPS < 0 || d.Kalshi.UncertaintyBPS >= 10_000 || d.Kalshi.ExtraFeeMicros < 0) {
		return false
	}
	return len(d.Stocks) > 0 || d.Kalshi != nil
}

// discoverPortfolio produces only source-backed signals and quote-bound
// estimates. It is intentionally read-only. An absent current quote, an
// expired decision, or an unavailable Kalshi probability yields no entry.
func discoverPortfolio(ctx context.Context, store PortfolioRuntimeStore, s PortfolioSchedule, d PortfolioDiscovery, at time.Time) (PortfolioInbox, error) {
	var out PortfolioInbox
	if store == nil || !s.Binding.valid() || !d.valid() || at.IsZero() {
		return out, errPortfolioDiscovery
	}
	at = at.UTC()
	stockRules := map[string]StockDiscoveryRule{}
	for _, rule := range d.Stocks {
		stockRules[rule.StrategyVersion] = rule
	}
	if len(stockRules) != 0 {
		source, ok := any(store).(interface {
			PaperDecisions(context.Context, storage.PaperDecisionEvaluator) (storage.PaperDecisionCatalog, error)
		})
		if !ok {
			return out, errPortfolioDiscovery
		}
		catalog, err := source.PaperDecisions(ctx, evaluateOwnedPaperDecision)
		if err != nil {
			return out, err
		}
		feed, err := store.FeedEvidence(ctx)
		if err != nil {
			return out, err
		}
		latest := map[string]storage.PaperDecisionRecord{}
		for _, record := range catalog.Records {
			key := record.Command.StrategySHA256 + "/" + record.Command.RegistrationID
			prior, found := latest[key]
			if !found || prior.FinalizedAt.Before(record.FinalizedAt) || prior.FinalizedAt.Equal(record.FinalizedAt) && prior.Command.ID < record.Command.ID {
				latest[key] = record
			}
		}
		records := make([]storage.PaperDecisionRecord, 0, len(latest))
		for _, record := range latest {
			records = append(records, record)
		}
		slices.SortFunc(records, func(a, b storage.PaperDecisionRecord) int {
			if a.Command.ID < b.Command.ID {
				return -1
			}
			if a.Command.ID > b.Command.ID {
				return 1
			}
			return 0
		})
		for _, record := range records {
			rule, ok := stockRules[record.Command.StrategySHA256]
			if !ok || record.Command.StrategyID != rule.StrategyID || record.FinalizedAt.After(at) {
				continue
			}
			src, err := store.PaperDecisionSources(ctx, record.Command.ID, evaluateOwnedPaperDecision)
			if err != nil {
				return PortfolioInbox{}, err
			}
			safety := src.Basis.Strategy.Command.Definition.Safety
			if src.Decision.SHA256 != record.SHA256 || rule.TargetMicros > safety.TargetCents*10_000 ||
				rule.FailureMicros > max(rule.Terms.Plan.InvalidateAtMicros, safety.StopCents*10_000) ||
				rule.MaxHolding > time.Duration(safety.MaxHoldingSeconds)*time.Second {
				continue
			}
			terms := rule.Terms
			terms.ExpiresAt = record.FinalizedAt.Add(rule.Lifetime)
			terms.Plan.ExitBy = record.FinalizedAt.Add(rule.MaxHolding)
			signal, err := ShadowStock(src.Decision, src.Basis.Strategy, terms)
			if err != nil || !signal.proposal.ProposedAt.Equal(record.FinalizedAt) || !at.Before(signal.proposal.ExpiresAt) {
				continue
			}
			input := PortfolioInput{Signal: PortfolioSignal{Proposal: signal.proposal, Stock: &src.Decision.Command}}
			input.stockQuote(ctx, feed, at)
			if input.Problem != "" || input.Quote.ID == "" {
				continue
			}
			edge, fee, ok := stockDiscoveryEdge(signal.proposal, input.Quote, rule)
			if !ok {
				continue
			}
			out.Stocks = append(out.Stocks, PortfolioStockSignal{DecisionID: record.Command.ID, Terms: terms})
			out.Estimates = append(out.Estimates, PortfolioEstimate{
				Observation: tp.Observation{ID: "discovery-" + workerplan.Hash([]string{record.SHA256, input.Quote.ID, workerplan.Hash(rule)}), ObservedAt: latestDiscoveryTime(record.FinalizedAt, input.Quote.ObservedAt, input.Quote.AvailableAt), AvailableAt: latestDiscoveryTime(record.FinalizedAt, input.Quote.AvailableAt)},
				SourceID:    signal.proposal.Opportunity.ID, EvidenceID: signal.proposal.EvidenceID, QuoteID: input.Quote.ID, Basis: rule.Basis, NetEdgeBPS: edge, FeeBoundMicros: &fee,
			})
		}
	}
	if d.Kalshi != nil {
		book, err := kalshi.OpenPaperBook(ctx, store, s.Binding.KalshiBookID)
		if err != nil {
			return PortfolioInbox{}, err
		}
		recipe, err := d.Kalshi.recipe()
		if err != nil {
			return PortfolioInbox{}, err
		}
		rows, err := recipe.PortfolioDecisions(ctx, store, book, s.Binding.KalshiSleeveID, at)
		if err != nil {
			return PortfolioInbox{}, err
		}
		if len(rows) == 0 {
			return out, nil
		}
		forecasts, err := store.KalshiWeatherPredictions(ctx, at)
		if err != nil {
			return PortfolioInbox{}, err
		}
		retained, _, err := readReviewEntries(ctx, store, s.Binding, "")
		if err != nil {
			return PortfolioInbox{}, err
		}
		for _, row := range rows {
			terms, err := longshotDiscoveryTerms(row)
			if err != nil {
				continue
			}
			if len(row.Decision.Intents) != 1 {
				continue
			}
			evidence, err := book.CheckPortfolioEntry(ctx, store, s.Binding.KalshiSleeveID, recipe, row.Decision, at)
			if err != nil || evidence.CheckCurrent(ctx, store, row.Decision.Intents[0].Order.MarketTicker, at) != nil {
				continue
			}
			if prior := priorLongshot(retained, row.RecipeID, row.Decision.Intents[0], evidence.BookSHA256); prior != nil {
				// Preserve the original decision clock through retries and
				// permission checks. A timer cannot renew an expired quote.
				row.Decision = *prior.Kalshi
				terms = dispatchTerms(prior.Proposal)
				if !at.Before(terms.ExpiresAt) || at.Sub(prior.Proposal.ProposedAt) > terms.MaxEvidenceAge {
					continue
				}
			}
			if s.Recurrence != nil {
				expires, active := s.entryExpiry(at, terms.ExpiresAt, "kalshi")
				if !active {
					continue
				}
				terms.ExpiresAt = expires
			}
			forecast, ok := kalshiDiscoveryForecast(forecasts, row.Decision.Intents[0].Order.MarketTicker, evidence.CloseTime, *d.Kalshi, at)
			if !ok {
				continue
			}
			edge, fee, ok := kalshiDiscoveryEdge(row.Decision, evidence, forecast, *d.Kalshi)
			if !ok {
				continue
			}
			signal, err := ShadowKalshi(recipe.Spec(), row.Decision, terms)
			if err != nil || !at.Before(signal.proposal.ExpiresAt) {
				continue
			}
			out.Kalshi = append(out.Kalshi, PortfolioKalshiSignal{RecipeID: row.RecipeID, Decision: row.Decision, Terms: terms})
			observed := latestDiscoveryTime(row.Decision.Intents[0].Order.At, forecast.AsOf, forecast.RecordedAt, evidence.BookAt, evidence.MarketAt)
			out.Estimates = append(out.Estimates, PortfolioEstimate{Observation: tp.Observation{ID: "discovery-" + workerplan.Hash([]string{signal.proposal.EvidenceID, forecast.ID, evidence.BookSHA256, workerplan.Hash(d.Kalshi)}), ObservedAt: observed, AvailableAt: observed}, SourceID: signal.proposal.Opportunity.ID, EvidenceID: signal.proposal.EvidenceID, QuoteID: evidence.BookSHA256, Basis: d.Kalshi.Basis, NetEdgeBPS: edge, FeeBoundMicros: &fee})
		}
	}
	return out, nil
}

// Longshot IntentID includes the review clock. Retain one opportunity per
// recipe, market, side and unchanged book instead of producing a fresh order
// identity on every timer pass. A new book can be reviewed as a new quote.
func priorLongshot(entries []reviewEntry, recipe string, current kalshi.RecipeIntent, bookSHA string) *PortfolioSignal {
	for _, entry := range entries {
		signal := entry.Signal
		if signal == nil || signal.Kalshi == nil || signal.Proposal.Opportunity.StrategyVersion != recipe || signal.Proposal.Opportunity.Market.Instrument != current.Order.MarketTicker || signal.Proposal.Opportunity.Market.Side != current.Order.Side {
			continue
		}
		for _, cost := range entries {
			if cost.Estimate != nil && cost.Estimate.SourceID == signal.Proposal.Opportunity.ID && cost.Estimate.QuoteID == bookSHA {
				return signal
			}
		}
	}
	return nil
}

func kalshiDiscoveryForecast(rows []storage.KalshiWeatherPrediction, ticker, close string, rule KalshiDiscoveryRule, at time.Time) (storage.KalshiWeatherPrediction, bool) {
	closeAt, err := time.Parse(time.RFC3339, close)
	if err != nil || !at.Before(closeAt) {
		return storage.KalshiWeatherPrediction{}, false
	}
	var best storage.KalshiWeatherPrediction
	for _, row := range rows {
		if row.MarketTicker != ticker || row.ModelVersion != rule.ModelVersion || row.ID == "" || row.AsOf.IsZero() || row.AsOf.After(row.RecordedAt) || row.RecordedAt.After(at) || !row.CloseTime.Equal(closeAt) || at.Sub(row.AsOf) > rule.MaxForecastAge || math.IsNaN(row.Probability) || math.IsInf(row.Probability, 0) || row.Probability <= 0 || row.Probability >= 1 {
			continue
		}
		if best.ID == "" || best.RecordedAt.Before(row.RecordedAt) || best.RecordedAt.Equal(row.RecordedAt) && best.ID < row.ID {
			best = row
		}
	}
	return best, best.ID != ""
}

func kalshiDiscoveryEdge(d kalshi.RecipeDecision, quote kalshi.EntryEvidence, forecast storage.KalshiWeatherPrediction, rule KalshiDiscoveryRule) (edge, fee int64, ok bool) {
	if len(d.Intents) != 1 || quote.AskMicros < 1 || quote.AskMicros >= 1_000_000 {
		return 0, 0, false
	}
	in := d.Intents[0]
	n := in.Order.Contracts
	if n < 1 || n > 1_000_000 || in.FeeBoundMicros < 0 || rule.ExtraFeeMicros < 0 || rule.ExtraFeeMicros >= 1_000_000 {
		return 0, 0, false
	}
	price := quote.AskMicros
	if in.PostOnly {
		limit, err := kalshi.DollarsMicros(in.Order.Limit)
		if err != nil || limit < 1 || limit >= price {
			return 0, 0, false
		}
		price = limit
	} else if n > quote.AskQuantity {
		return 0, 0, false
	}
	// Only the recipe's fee bound is reservable. Additional friction
	// reduces the pretrade estimate but cannot alter the native order.
	fee = in.FeeBoundMicros
	if fee > 1_000_000*n {
		return 0, 0, false
	}
	cost := price + (fee+n-1)/n + rule.ExtraFeeMicros
	probability := forecast.Probability
	switch in.Order.Side {
	case "no":
		probability = 1 - probability
	case "yes":
	default:
		return 0, 0, false
	}
	expected := int64(math.Floor(probability*1_000_000)) - rule.UncertaintyBPS*100
	if expected <= cost {
		return 0, 0, false
	}
	edge = (expected - cost) * 10_000 / cost
	return edge, fee, edge > 0
}

func latestDiscoveryTime(times ...time.Time) time.Time {
	var latest time.Time
	for _, at := range times {
		if at.After(latest) {
			latest = at
		}
	}
	return latest.UTC()
}

func stockDiscoveryEdge(p tp.Proposal, q tp.Quote, r StockDiscoveryRule) (edge, fee int64, ok bool) {
	if q.ID == "" || q.AskMicros < 1 || q.AskQuantity < 1 || p.Quantity.Units < 1 || p.Quantity.Units > q.AskQuantity {
		return 0, 0, false
	}
	fee = r.FeePerUnitMicros * p.Quantity.Units
	if r.FeePerUnitMicros != 0 && fee/r.FeePerUnitMicros != p.Quantity.Units {
		return 0, 0, false
	}
	if r.SpreadPenaltyMicros > math.MaxInt64-q.AskMicros || r.FeePerUnitMicros > math.MaxInt64-q.AskMicros-r.SpreadPenaltyMicros {
		return 0, 0, false
	}
	denom := q.AskMicros + r.SpreadPenaltyMicros + r.FeePerUnitMicros
	if denom < 1 {
		return 0, 0, false
	}
	if r.SuccessBPS > math.MaxInt64/r.TargetMicros || 10_000-r.SuccessBPS > math.MaxInt64/r.FailureMicros {
		return 0, 0, false
	}
	win := r.SuccessBPS * r.TargetMicros
	loss := (10_000 - r.SuccessBPS) * r.FailureMicros
	if loss > math.MaxInt64-win {
		return 0, 0, false
	}
	exit := win + loss
	expected := exit / 10_000
	if expected <= denom {
		return 0, 0, false
	}
	edge = (expected - denom) * 10_000 / denom
	return edge, fee, edge > 0
}

func longshotDiscoveryTerms(row kalshi.PortfolioLongshotDecision) (ShadowTerms, error) {
	if len(row.Decision.Intents) != 1 {
		return ShadowTerms{}, errPortfolioDiscovery
	}
	in := row.Decision.Intents[0]
	exit := in.ExpiresAt.Add(5 * time.Minute)
	if row.CloseAt.Before(exit) {
		exit = row.CloseAt
	}
	if !exit.After(in.ExpiresAt) {
		return ShadowTerms{}, errPortfolioDiscovery
	}
	return ShadowTerms{ExpiresAt: in.ExpiresAt, MaxEvidenceAge: 2 * time.Minute, MaxQuoteAge: 2 * time.Minute, MinPriceMicros: 2, Plan: tp.Plan{ThesisID: "kalshi-longshot-fade-v1", InvalidateAtMicros: 1, ExitBy: exit}}, nil
}
