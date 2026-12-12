package cli

import (
	"context"
	"errors"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

// marketScanPace spaces the scan's bar requests: about 100 a minute, half the
// free plan's 200, because the same key also serves the quote workers and the
// market view.
const marketScanPace = 600 * time.Millisecond

type marketScanFlags struct {
	enabled                  bool
	credentials, journal, at string
	// shared is set when the history check reads the credentials file
	// without the scan.
	shared bool
}

type marketScanSource struct {
	journal *alpaca.Journal
	client  *alpaca.Client
}

func (s marketScanSource) Assets(ctx context.Context) (alpaca.AssetSnapshot, error) {
	return s.journal.ActiveStockAssets(ctx, s.client)
}

func (s marketScanSource) ShareActions(ctx context.Context, start, end string) ([]alpaca.ShareAction, int, error) {
	return s.journal.ShareActions(ctx, s.client, start, end)
}

func (s marketScanSource) Distributions(ctx context.Context, start, end string) ([]alpaca.Distribution, int, error) {
	return s.journal.Distributions(ctx, s.client, start, end)
}

func (s marketScanSource) Bars(ctx context.Context, symbols []string, start, end time.Time) (alpaca.DailyBars, error) {
	return s.journal.CollectDailyBars(ctx, s.client, symbols, start, end)
}

// openMarketScan builds the scan worker when --market-scan is set. Its journal
// must not be another worker's: a journal is locked by the process using it.
func openMarketScan(f marketScanFlags) (*service.MarketScanWorker, *alpaca.Journal, error) {
	if !f.enabled {
		if f.journal != "" || f.credentials != "" && !f.shared {
			return nil, nil, errors.New("market-scan-journal needs --market-scan, and market-scan-credentials-file needs --market-scan or --theory-check")
		}
		return nil, nil, nil
	}
	if f.credentials == "" || f.journal == "" {
		return nil, nil, errors.New("--market-scan requires market-scan-credentials-file and market-scan-journal")
	}
	clock, err := time.Parse("15:04", f.at)
	if err != nil {
		return nil, nil, errors.New("market-scan-at must be HH:MM New York time")
	}
	at := time.Duration(clock.Hour())*time.Hour + time.Duration(clock.Minute())*time.Minute
	var creds alpaca.PaperCredentials
	if err := readPaperJSON(f.credentials, &creds, true); err != nil {
		return nil, nil, err
	}
	client, err := alpaca.NewReadClient(creds, "sip")
	if err != nil {
		return nil, nil, err
	}
	if err := client.PaceBars(marketScanPace); err != nil {
		return nil, nil, err
	}
	// Check the settings before the journal is opened and locked.
	if _, err := service.NewMarketScanWorker(marketScanSource{client: client}, at, marketscan.DefaultConfig()); err != nil {
		return nil, nil, err
	}
	journal, err := alpaca.OpenJournal(f.journal)
	if err != nil {
		return nil, nil, err
	}
	worker, err := service.NewMarketScanWorker(marketScanSource{client: client, journal: journal}, at, marketscan.DefaultConfig())
	if err != nil {
		_ = journal.Close()
		return nil, nil, err
	}
	return worker, journal, nil
}
