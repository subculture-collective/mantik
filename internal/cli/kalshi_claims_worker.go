package cli

import (
	"errors"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type kalshiClaimsFlags struct {
	enabled bool
	journal string
}

var (
	_ service.KalshiClaimsSource = (*kalshi.Client)(nil)
	_ service.KalshiClaimsStore  = (*storage.Postgres)(nil)
	_ kalshi.ClaimsHistory       = (*storage.Postgres)(nil)
)

// openKalshiClaims opens the claims worker's journal and client. Kalshi and
// DOL are read without credentials.
func openKalshiClaims(f kalshiClaimsFlags) (*service.KalshiClaimsWorker, *kalshi.Client, error) {
	if !f.enabled {
		if f.journal != "" {
			return nil, nil, errors.New("kalshi-claims-journal needs --kalshi-claims")
		}
		return nil, nil, nil
	}
	if f.journal == "" {
		return nil, nil, errors.New("--kalshi-claims requires kalshi-claims-journal")
	}
	client, err := kalshi.OpenClient(f.journal)
	if err != nil {
		return nil, nil, err
	}
	// Paced like collection: the service's Kalshi workers share one public
	// rate limit, and an unpaced burst beside a collection run gets HTTP 429.
	client.Pace(kalshiCollectPace)
	worker, err := service.NewKalshiClaimsWorker(client)
	if err != nil {
		_ = client.Close()
		return nil, nil, err
	}
	return worker, client, nil
}
