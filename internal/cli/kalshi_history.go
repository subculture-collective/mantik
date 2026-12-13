package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// runKalshiHistoryCheck replays a recipe over settled Kalshi markets and
// prints the stored record. It reads public data only and earns no credit.
func runKalshiHistoryCheck(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("kalshi-history-check", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var databaseURL, journal, recipe, since, until string
	var cash int64
	var pace time.Duration
	fs.StringVar(&databaseURL, "database-url", os.Getenv("DATABASE_URL"), "isolated Mantik PostgreSQL URL")
	fs.StringVar(&journal, "journal", "", "absolute private raw capture directory")
	fs.StringVar(&recipe, "recipe", "", "recipe identity (or label) to check, such as kalshi-longshot-v1")
	fs.StringVar(&since, "since", "", "first close date, YYYY-MM-DD (default five years before --until)")
	fs.StringVar(&until, "until", "", "close dates before this one, YYYY-MM-DD (default now)")
	fs.Int64Var(&cash, "cash", 1000, "opening cash of the replayed sleeve, in dollars")
	fs.DurationVar(&pace, "pace", 300*time.Millisecond, "least time between two Kalshi requests, at least 250ms")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || databaseURL == "" || journal == "" || recipe == "" {
		return errors.New("kalshi-history-check requires database-url, journal, recipe and no positional arguments")
	}
	if pace < 250*time.Millisecond || cash < 1 || cash > 10000 {
		return errors.New("kalshi-history-check needs a pace of at least 250ms and cash from $1 to $10,000")
	}
	opts := kalshi.HistoryCheckOptions{Until: time.Now().UTC(), OpeningCashMicros: cash * 1000000}
	var err error
	if until != "" {
		if opts.Until, err = time.Parse(time.DateOnly, until); err != nil {
			return errors.New("invalid --until date")
		}
	}
	opts.Since = opts.Until.AddDate(-5, 0, 0)
	if since != "" {
		if opts.Since, err = time.Parse(time.DateOnly, since); err != nil {
			return errors.New("invalid --since date")
		}
	}
	r, err := kalshi.HistoryCheckRecipe(recipe)
	if err != nil {
		return err
	}
	store, err := storage.OpenPostgres(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer store.Close()
	client, err := kalshi.OpenClient(journal)
	if err != nil {
		return err
	}
	defer client.Close()
	client.Pace(pace)
	record, err := client.CheckLongshotHistory(ctx, store, r, opts)
	if err != nil {
		return err
	}
	if err := emit(out, record); err != nil {
		return err
	}
	if record.Verdict == "failed" {
		return errors.New("kalshi history check failed: " + record.Reason)
	}
	return nil
}
