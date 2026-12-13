package cli

import (
	"errors"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

// kalshiCollectPace is the least time between two collection requests, well
// inside Kalshi's public rate limit.
const kalshiCollectPace = 250 * time.Millisecond

type kalshiCollectFlags struct {
	enabled  bool
	series   string
	journal  string
	interval time.Duration
}

// openKalshiCollect opens the collection worker's journal and client. Kalshi
// is read without credentials.
func openKalshiCollect(f kalshiCollectFlags) (*service.KalshiCollectWorker, *kalshi.Client, error) {
	if !f.enabled {
		if f.journal != "" || f.series != strings.Join(service.DefaultKalshiCollectSeries, ",") || f.interval != service.DefaultKalshiCollectInterval {
			return nil, nil, errors.New("kalshi-journal, kalshi-series and kalshi-collect-interval need --kalshi-collect")
		}
		return nil, nil, nil
	}
	if f.journal == "" {
		return nil, nil, errors.New("--kalshi-collect requires kalshi-journal")
	}
	var series []string
	for _, s := range strings.Split(f.series, ",") {
		s = strings.TrimSpace(s)
		if !kalshi.ValidTicker(s) || slices.Contains(series, s) {
			return nil, nil, errors.New("kalshi-series needs distinct, valid series tickers")
		}
		series = append(series, s)
	}
	client, err := kalshi.OpenClient(f.journal)
	if err != nil {
		return nil, nil, err
	}
	client.Pace(kalshiCollectPace)
	worker, err := service.NewKalshiCollectWorker(client, series, f.interval)
	if err != nil {
		_ = client.Close()
		return nil, nil, err
	}
	return worker, client, nil
}
