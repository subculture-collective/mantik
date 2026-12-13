package cli

import (
	"errors"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

type kalshiCycleFlags struct {
	enabled  bool
	book     string
	interval time.Duration
}

// openKalshiCycle builds the cycle worker. It reads stored records and the
// paper book only, so it needs no journal, client or credentials.
func openKalshiCycle(f kalshiCycleFlags) (*service.KalshiCycleWorker, error) {
	if !f.enabled {
		if f.book != "" || f.interval != service.DefaultKalshiCycleInterval {
			return nil, errors.New("kalshi-cycle-book and kalshi-cycle-interval need --kalshi-cycle")
		}
		return nil, nil
	}
	if f.book == "" {
		return nil, errors.New("--kalshi-cycle requires kalshi-cycle-book")
	}
	recipes, err := kalshi.DefaultRecipeRegistry()
	if err != nil {
		return nil, err
	}
	return service.NewKalshiCycleWorker(f.book, f.interval, recipes)
}
