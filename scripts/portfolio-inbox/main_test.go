package main

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

func TestTermsForLongshot(t *testing.T) {
	at := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	decision := kalshi.RecipeDecision{Subject: "KXHIGHCHI-E1-B1", Reason: "longshot_faded_taker", Intents: []kalshi.RecipeIntent{{Order: kalshi.SimOrder{ID: "longshot-1", MarketTicker: "KXHIGHCHI-E1-B1", Side: "yes", Action: "buy", Limit: "0.970000", Contracts: 1, At: at}, ExpiresAt: at.Add(time.Minute), ReservedMicros: 972100, FeeBoundMicros: 2100}}}
	terms, err := termsFor(kalshi.PortfolioLongshotDecision{Decision: decision, CloseAt: at.Add(10 * time.Minute)})
	if err != nil || terms.MinPriceMicros != 2 || terms.Plan.InvalidateAtMicros != 1 || !terms.Plan.ExitBy.After(terms.ExpiresAt) || terms.MaxEvidenceAge != 2*time.Minute || terms.MaxQuoteAge != 2*time.Minute {
		t.Fatal(terms, err)
	}
	recipe, err := kalshi.DefaultLongshotRecipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.ShadowKalshi(recipe.Spec(), decision, terms); err != nil {
		t.Fatal(err)
	}
}
