package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// runRatesBackfill fetches one FRED series range with a keyless GET and
// retains the exact response and its rates. No credential is read or sent.
func runRatesBackfill(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("rates-backfill", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var database, series, start, end string
	fs.StringVar(&database, "database-url", "", "explicit isolated PostgreSQL URL (required)")
	fs.StringVar(&series, "series", "DTB3", "FRED series with a reviewed availability rule")
	fs.StringVar(&start, "start", "2015-12-01", "inclusive observation date")
	fs.StringVar(&end, "end", "", "inclusive observation date (required)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || database == "" || end == "" {
		return errors.New("rates-backfill requires database-url and end")
	}
	if _, ok := marketdata.FREDSeries[series]; !ok {
		return errors.New("rates-backfill series has no reviewed availability rule")
	}
	if day, err := time.Parse(time.DateOnly, end); err != nil || !day.Before(time.Now().UTC()) {
		return errors.New("rates-backfill end must be a past YYYY-MM-DD date")
	}
	store, err := storage.OpenPostgres(ctx, database)
	if err != nil {
		return err
	}
	defer store.Close()
	receipt, err := marketdata.RetainFRED(ctx, store, marketdata.FRED{}, series, start, end)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(receipt)
}
