package cli

import (
	"errors"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

type kalshiWeatherFlags struct {
	enabled bool
	journal string
}

// openKalshiWeather opens the weather worker's journal and client. Kalshi,
// NOAA and Open-Meteo are read without credentials.
func openKalshiWeather(f kalshiWeatherFlags) (*service.KalshiWeatherWorker, *kalshi.Client, error) {
	if !f.enabled {
		if f.journal != "" {
			return nil, nil, errors.New("kalshi-weather-journal needs --kalshi-weather")
		}
		return nil, nil, nil
	}
	if f.journal == "" {
		return nil, nil, errors.New("--kalshi-weather requires kalshi-weather-journal")
	}
	client, err := kalshi.OpenClient(f.journal)
	if err != nil {
		return nil, nil, err
	}
	// Paced like collection: the service's Kalshi workers share one public
	// rate limit, and an unpaced burst beside a collection run gets HTTP 429.
	client.Pace(kalshiCollectPace)
	worker, err := service.NewKalshiWeatherWorker(client)
	if err != nil {
		_ = client.Close()
		return nil, nil, err
	}
	return worker, client, nil
}
