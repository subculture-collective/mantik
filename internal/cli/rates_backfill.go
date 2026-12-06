package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// runRatesBackfill fetches the Federal Reserve Board's H.15 release file with
// one GET and retains the exact response and every rate of one series in it.
// No credential is read or sent. FRED's DTB3 is no longer fetched (#198);
// retained DTB3 rows stay readable.
func runRatesBackfill(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("rates-backfill", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var database, series string
	fs.StringVar(&database, "database-url", "", "explicit isolated PostgreSQL URL (required)")
	fs.StringVar(&series, "series", marketdata.H15TB3, "Board H.15 series with a reviewed availability rule")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || database == "" {
		return errors.New("rates-backfill requires database-url")
	}
	if series == "DTB3" {
		return errors.New("rates-backfill no longer fetches FRED's DTB3 (#198); use the Board's " + marketdata.H15TB3)
	}
	if _, ok := marketdata.BoardSeries[series]; !ok {
		return errors.New("rates-backfill series has no reviewed availability rule")
	}
	store, err := storage.OpenPostgres(ctx, database)
	if err != nil {
		return err
	}
	defer store.Close()
	receipt, err := marketdata.RetainBoard(ctx, store, marketdata.Board{}, series)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(receipt)
}
