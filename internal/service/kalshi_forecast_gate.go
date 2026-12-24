package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
)

// KalshiStopForecast stops a sleeve whose recipe quotes from a forecast that
// has not beaten the market's price. It quotes again once the forecast has.
const KalshiStopForecast = "forecast_not_beating_market"

// gateKalshiForecasts stops every sleeve that quotes from a forecast model the
// market's price still beats (kalshi.ForecastBeatsMarket). It applies to
// rehearsal, trial and promoted sleeves. A stop already set stands. When the
// comparison fails the sleeve stops too, and the error is returned.
func gateKalshiForecasts(ctx context.Context, history kalshi.PairedHistory, recipes *kalshi.RecipeRegistry, book *kalshi.PaperBook, controls map[string]kalshi.SleeveControl, now time.Time) error {
	beats := map[string]bool{}
	var problems []error
	for _, s := range book.Sleeves() {
		recipe, _ := recipes.Lookup(s.Recipe)
		c, ok := recipe.(kalshi.CalibratedRecipe)
		if !ok || controls[s.ID].Stop != "" {
			continue
		}
		version := c.CalibrationNeed().ModelVersion
		won, known := beats[version]
		if !known {
			var err error
			if won, err = kalshi.ForecastBeatsMarket(ctx, history, version, now); err != nil {
				problems = append(problems, fmt.Errorf("compare %s with the market: %w", version, err))
			}
			beats[version] = won
		}
		if !won {
			controls[s.ID] = kalshi.SleeveControl{Stop: KalshiStopForecast}
		}
	}
	return errors.Join(problems...)
}
