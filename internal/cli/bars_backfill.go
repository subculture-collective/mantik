package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func runBarsBackfill(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("bars-backfill", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var source, database, journal, credentials, tokenFile, assetsPath, startText, endText, actionsRef string
	fs.StringVar(&source, "source", "alpaca", "alpaca (SIP bars from 2016) or tiingo (end-of-day rows from 2006)")
	fs.StringVar(&database, "database-url", "", "explicit isolated PostgreSQL URL (required)")
	fs.StringVar(&journal, "journal", "", "alpaca: dedicated absolute private history journal")
	fs.StringVar(&credentials, "credentials-file", "", "alpaca: mode-0600 key/secret or oauth_token JSON")
	fs.StringVar(&tokenFile, "token-file", "", "tiingo: mode-0600 file holding the API token")
	fs.StringVar(&assetsPath, "assets", "", "JSON array of reviewed symbol/asset_id bindings")
	fs.StringVar(&startText, "start", "2016-01-01", "inclusive UTC date")
	fs.StringVar(&endText, "end", "", "fixed exclusive UTC date (required)")
	fs.StringVar(&actionsRef, "actions-access-ref", "", "also retain corporate-action pages in the journal, attributed to this access reference (at most 10 assets)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if source == "tiingo" {
		if fs.NArg() != 0 || database == "" || tokenFile == "" || assetsPath == "" || journal != "" || credentials != "" || actionsRef != "" {
			return errors.New("bars-backfill --source tiingo requires database-url, token-file, assets and end, and takes no journal, credentials-file or actions-access-ref")
		}
		return tiingoBackfill(ctx, database, tokenFile, assetsPath, startText, endText, out)
	}
	if source != "alpaca" || fs.NArg() != 0 || database == "" || journal == "" || credentials == "" || assetsPath == "" || tokenFile != "" {
		return errors.New("bars-backfill requires database-url, journal, credentials-file, assets and end")
	}
	start, e1 := time.Parse(time.DateOnly, startText)
	end, e2 := time.Parse(time.DateOnly, endText)
	if e1 != nil || e2 != nil {
		return errors.New("backfill dates must be YYYY-MM-DD")
	}
	var assets []marketdata.BackfillAsset
	if err := readPaperJSON(assetsPath, &assets, false); err != nil {
		return err
	}
	if err := marketdata.ValidateBackfill(assets, start, end); err != nil {
		return err
	}
	symbols := make([]string, len(assets))
	for n, a := range assets {
		symbols[n] = a.Symbol
	}
	if actionsRef != "" && len(symbols) > 10 {
		return errors.New("corporate-action backfill takes at most 10 assets")
	}
	var creds alpaca.PaperCredentials
	if err := readPaperJSON(credentials, &creds, true); err != nil {
		return err
	}
	client, err := alpaca.NewReadClient(creds, "sip")
	if err != nil {
		return err
	}
	j, err := alpaca.OpenJournal(journal)
	if err != nil {
		return err
	}
	defer func() { _ = j.Close() }()
	store, err := storage.OpenPostgres(ctx, database)
	if err != nil {
		return err
	}
	defer store.Close()
	if err := marketdata.BackfillDaily(ctx, store, func(ctx context.Context, symbol string, start, end time.Time) (alpaca.DailyBars, error) {
		return j.BackfillDailyBars(ctx, client, symbol, start, end)
	}, assets, start, end, out); err != nil || actionsRef == "" {
		return err
	}
	slices.Sort(symbols)
	return j.BackfillCorporateActions(ctx, client, symbols, actionsRef, start, end, out)
}

// tiingoBackfill retains Tiingo end-of-day rows. The token is read from its
// private file only after the job is validated and is never printed.
func tiingoBackfill(ctx context.Context, database, tokenFile, assetsPath, startText, endText string, out io.Writer) error {
	start, e1 := time.Parse(time.DateOnly, startText)
	end, e2 := time.Parse(time.DateOnly, endText)
	if e1 != nil || e2 != nil {
		return errors.New("backfill dates must be YYYY-MM-DD")
	}
	var assets []marketdata.BackfillAsset
	if err := readPaperJSON(assetsPath, &assets, false); err != nil {
		return err
	}
	if err := marketdata.ValidateTiingoBackfill(assets, start, end); err != nil {
		return err
	}
	token, err := marketdata.ReadTiingoToken(tokenFile)
	if err != nil {
		return err
	}
	store, err := storage.OpenPostgres(ctx, database)
	if err != nil {
		return err
	}
	defer store.Close()
	return marketdata.BackfillTiingo(ctx, store, marketdata.Tiingo{Token: token}.Daily, assets, start, end, out)
}
