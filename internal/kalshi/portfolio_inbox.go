package kalshi

import (
	"context"
	"errors"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// PortfolioSource is the read-only portion of the retained Kalshi record
// needed to reproduce a longshot decision. It deliberately has no command or
// result-watch methods.
type PortfolioSource interface {
	SimulationStore
	WeatherHistory
	ResultReader
	TradeReader
	KalshiEventAsOf(context.Context, string, time.Time) (storage.KalshiEvent, bool, error)
}

// PortfolioLongshotDecision is one current longshot proposal and
// the market cutoff retained with it.
type PortfolioLongshotDecision struct {
	Decision RecipeDecision
	RecipeID string
	CloseAt  time.Time
}

// PortfolioLongshotRecipe pins the order size before the decision is hashed.
// A separate identity keeps small-book orders distinct from ordinary trials.
func PortfolioLongshotRecipe(singleContract bool) (*LongshotRecipe, error) {
	if !singleContract {
		return DefaultLongshotRecipe()
	}
	return SizedPortfolioLongshot(1)
}

// SizedPortfolioLongshot binds the requested ceiling into the immutable
// identity before book risk checks. Never resize a historical intent.
func SizedPortfolioLongshot(contracts int64) (*LongshotRecipe, error) {
	params := DefaultLongshotParameters()
	if contracts < 1 || contracts > params.MaxContracts {
		return nil, errors.New("invalid portfolio contract ceiling")
	}
	params.MaxContracts = contracts
	return NewLongshotRecipe(params, RecipeScope{Series: WeatherSeries(WeatherModelVersion)}, DefaultLongshotSafety(), ProspectiveKalshiEventEvaluation())
}

// Identity is the immutable recipe key used by discovery and position review.
func (recipe *LongshotRecipe) Identity() string { return recipe.identity }

// PortfolioLongshot reads one current retained cut for a promoted sleeve. It
// never changes the paper book or retained source rows. A stale source,
// multi-leg decision, or conflicting inventory yields no proposal. Keep
// post-only intents so the runtime can explicitly defer them.
func PortfolioLongshot(ctx context.Context, store PortfolioSource, book *PaperBook, sleeve string, at time.Time) ([]PortfolioLongshotDecision, error) {
	recipe, err := DefaultLongshotRecipe()
	if err != nil {
		return nil, err
	}
	return recipe.PortfolioDecisions(ctx, store, book, sleeve, at)
}

// PortfolioDecisions generates intents with exactly the recipe used for replay.
func (recipe *LongshotRecipe) PortfolioDecisions(ctx context.Context, store PortfolioSource, book *PaperBook, sleeve string, at time.Time) ([]PortfolioLongshotDecision, error) {
	if recipe == nil || store == nil || book == nil || sleeve == "" || at.IsZero() {
		return nil, errors.New("invalid portfolio longshot source")
	}
	at = at.UTC()
	markets, err := store.KalshiMarketsAsOf(ctx, at)
	if err != nil {
		return nil, err
	}
	all := make(map[string]storage.KalshiMarket, len(markets))
	for _, market := range markets {
		all[market.Ticker] = market
	}
	// readCycleSnapshot only calls the read methods shared by PortfolioSource
	// for the longshot recipe because it declares no forecast dependency.
	cycle, err := readCycleSnapshot(ctx, store, []Recipe{recipe}, all, at)
	if err != nil || cycle.stale(recipe.Spec(), at) != "" {
		return nil, err
	}
	sleeves := book.Sleeves()
	if book.Paused() || len(sleeves) != 1 || sleeves[0].ID != sleeve || sleeves[0].Label != storage.KalshiSleevePromoted || sleeves[0].Recipe != "" {
		return nil, nil
	}
	state, err := book.SleeveState(sleeve)
	if err != nil {
		return nil, err
	}
	cycle.base.Sleeve = state
	decisions, err := RunRecipe(recipe, cycle.base)
	if err != nil {
		return nil, err
	}
	var out []PortfolioLongshotDecision
	for _, decision := range decisions {
		if len(decision.Intents) != 1 || !portfolioFree(state, decision.Intents[0]) {
			continue
		}
		closeAt, err := portfolioClose(cycle.base.Markets, decision.Intents[0].Order.MarketTicker)
		if err != nil || !closeAt.After(decision.Intents[0].ExpiresAt) {
			continue
		}
		out = append(out, PortfolioLongshotDecision{Decision: decision, RecipeID: recipe.identity, CloseAt: closeAt})
	}
	return out, nil
}

func portfolioClose(markets []storage.KalshiMarket, ticker string) (time.Time, error) {
	for _, market := range markets {
		if market.Ticker == ticker {
			return time.Parse(time.RFC3339, market.CloseTime)
		}
	}
	return time.Time{}, errors.New("portfolio market absent")
}

func portfolioFree(state SleeveState, in RecipeIntent) bool {
	o := in.Order
	if o.Action != "buy" || (o.Side != "yes" && o.Side != "no") || o.Contracts < 1 || state.Positions[o.MarketTicker+"/yes"] != 0 || state.Positions[o.MarketTicker+"/no"] != 0 || slices.Contains(state.Settled, o.MarketTicker) {
		return false
	}
	for _, resting := range state.Resting {
		if resting.ID == o.ID || resting.MarketTicker == o.MarketTicker {
			return false
		}
	}
	return true
}
