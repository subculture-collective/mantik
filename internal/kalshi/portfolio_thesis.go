package kalshi

import (
	"context"
	"maps"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// PortfolioThesis is a fresh, replayable assessment of an already-held
// longshot. Empty State means the retained inputs do not establish a position
// instruction. In particular, missing data, stale data, and ordinary
// abstentions are not a thesis change.
type PortfolioThesis struct {
	RecipeID, ID, State     string
	ObservedAt, AvailableAt time.Time
}

// PortfolioLongshotThesis reruns the registered longshot rule from one
// retained as-of snapshot. It removes only the held market from the temporary
// sleeve view so the rule can assess the condition that justified that exact
// position. It neither writes the book nor treats its normal position_held
// abstention as evidence.
func PortfolioLongshotThesis(ctx context.Context, store PortfolioSource, book *PaperBook, sleeve, ticker, side string, at time.Time) (PortfolioThesis, bool, error) {
	recipe, err := DefaultLongshotRecipe()
	if err != nil {
		return PortfolioThesis{}, false, err
	}
	return recipe.PortfolioThesis(ctx, store, book, sleeve, ticker, side, at)
}

// PortfolioThesis replays the position's original sizing variant.
func (recipe *LongshotRecipe) PortfolioThesis(ctx context.Context, store PortfolioSource, book *PaperBook, sleeve, ticker, side string, at time.Time) (PortfolioThesis, bool, error) {
	if recipe == nil || store == nil || book == nil || sleeve == "" || ticker == "" || (side != "yes" && side != "no") || at.IsZero() {
		return PortfolioThesis{}, false, nil
	}
	at = at.UTC()
	identity := recipe.identity
	markets, err := store.KalshiMarketsAsOf(ctx, at)
	if err != nil {
		return PortfolioThesis{}, false, err
	}
	all := make(map[string]storage.KalshiMarket, len(markets))
	for _, market := range markets {
		all[market.Ticker] = market
	}
	cycle, err := readCycleSnapshot(ctx, store, []Recipe{recipe}, all, at)
	if err != nil || cycle.stale(recipe.Spec(), at) != "" {
		return PortfolioThesis{}, false, err
	}
	state, err := book.SleeveState(sleeve)
	if err != nil {
		return PortfolioThesis{}, false, err
	}
	state.Positions = maps.Clone(state.Positions)
	delete(state.Positions, ticker+"/yes")
	delete(state.Positions, ticker+"/no")
	state.Resting = slices.DeleteFunc(state.Resting, func(order RestingIntent) bool { return order.MarketTicker == ticker })
	cycle.base.Sleeve = state
	decisions, err := RunRecipe(recipe, cycle.base)
	if err != nil {
		return PortfolioThesis{}, false, err
	}
	for _, decision := range decisions {
		if decision.Subject != ticker {
			continue
		}
		state := ""
		if slices.ContainsFunc(decision.Intents, func(intent RecipeIntent) bool { return intent.Order.Side == side }) {
			state = "intact"
		} else if len(decision.Intents) > 0 {
			// A fresh opposite-side recommendation contradicts the held thesis.
			state = "invalidated"
		} else if decision.Reason == "no_longshot" {
			// The edge faded without a contrary side. The frozen plan decides
			// whether its configured cumulative trim has units remaining.
			state = "weakened"
		}
		if state == "" {
			return PortfolioThesis{}, false, nil
		}
		observed, hashes, ok := longshotThesisEvidence(cycle.base, ticker)
		if !ok {
			return PortfolioThesis{}, false, nil
		}
		id := workerplan.Hash(struct {
			RecipeID, Ticker, Side, State, Reason string
			Hashes                                []string
		}{identity, ticker, side, state, decision.Reason, hashes})
		return PortfolioThesis{RecipeID: identity, ID: id, State: state, ObservedAt: observed, AvailableAt: at}, true, nil
	}
	return PortfolioThesis{}, false, nil
}

func longshotThesisEvidence(snapshot RecipeSnapshot, ticker string) (time.Time, []string, bool) {
	var market storage.KalshiMarket
	var book storage.KalshiOrderBook
	for _, row := range snapshot.Markets {
		if row.Ticker == ticker && row.ObservedAt.After(market.ObservedAt) {
			market = row
		}
	}
	for _, row := range snapshot.Books {
		if row.MarketTicker == ticker && row.ObservedAt.After(book.ObservedAt) {
			book = row
		}
	}
	if market.Ticker == "" || book.MarketTicker == "" || market.EventTicker == "" || market.SHA256 == "" || book.SHA256 == "" {
		return time.Time{}, nil, false
	}
	var event SnapshotEvent
	for _, row := range snapshot.Events {
		if row.Ticker == market.EventTicker && row.ObservedAt.After(event.ObservedAt) {
			event = row
		}
	}
	if event.Ticker == "" || event.SHA256 == "" {
		return time.Time{}, nil, false
	}
	// The executable book is the input that determines whether the longshot
	// condition still holds. A later event receipt does not make an older book
	// current for a held-side assessment.
	observed := book.ObservedAt
	return observed, []string{market.SHA256, book.SHA256, event.SHA256}, !observed.IsZero()
}
