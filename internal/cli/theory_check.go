package cli

import (
	"context"
	"errors"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

// theoryCheckPace spaces every request of the history check: 30 a minute,
// because the same key serves the market scan, the quote workers and the
// market view.
const theoryCheckPace = 2 * time.Second

type theoryCheckFlags struct {
	enabled       bool
	journal, cash string
}

type theoryCheckSource struct {
	journal *alpaca.Journal
	client  *alpaca.Client
}

func (s theoryCheckSource) Assets(ctx context.Context) (alpaca.AssetSnapshot, error) {
	return s.journal.ActiveStockAssets(ctx, s.client)
}

func (s theoryCheckSource) Bars(ctx context.Context, symbols []string, start, end time.Time) (alpaca.DailyBars, error) {
	return s.journal.CollectDailyBars(ctx, s.client, symbols, start, end)
}

func (s theoryCheckSource) CorporateActions(ctx context.Context, symbols []string, start, end time.Time) ([]alpaca.CorporateActionSnapshot, error) {
	return s.journal.DailyCorporateActions(ctx, s.client, symbols, start, end)
}

// openTheoryCheck builds the history-check worker when --theory-check is set.
// It reads Alpaca with the market scan's credentials file through a client of
// its own, and keeps the responses in its own journal.
func openTheoryCheck(f theoryCheckFlags, credentials string) (*service.TheoryCheckWorker, *alpaca.Journal, error) {
	if !f.enabled {
		if f.journal != "" || f.cash != "" {
			return nil, nil, errors.New("theory-check-journal and theory-check-cash need --theory-check")
		}
		return nil, nil, nil
	}
	if credentials == "" || f.journal == "" {
		return nil, nil, errors.New("--theory-check requires market-scan-credentials-file and theory-check-journal")
	}
	cash := f.cash
	if cash == "" {
		cash = "1000"
	}
	var creds alpaca.PaperCredentials
	if err := readPaperJSON(credentials, &creds, true); err != nil {
		return nil, nil, err
	}
	client, err := alpaca.NewReadClient(creds, "sip")
	if err != nil {
		return nil, nil, err
	}
	if err := client.PaceRequests(theoryCheckPace); err != nil {
		return nil, nil, err
	}
	// Check the settings before the journal is opened and locked.
	if _, err := service.NewTheoryCheckWorker(theoryCheckSource{client: client}, cash); err != nil {
		return nil, nil, err
	}
	journal, err := alpaca.OpenJournal(f.journal)
	if err != nil {
		return nil, nil, err
	}
	worker, err := service.NewTheoryCheckWorker(theoryCheckSource{client: client, journal: journal}, cash)
	if err != nil {
		_ = journal.Close()
		return nil, nil, err
	}
	return worker, journal, nil
}
