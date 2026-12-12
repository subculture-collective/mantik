package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// runForwardTrials admits history-check leads to forward trials on a trial
// book, or lists the trials and the admission log.
func runForwardTrials(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("forward-trials", flag.ContinueOnError)
	fs.SetOutput(errOut)
	action := fs.String("action", "show", "admit or show")
	dbEnv := fs.String("database-env", "", "environment variable holding the explicit PostgreSQL URL")
	book := fs.String("book", "", "trial book ID (admit)")
	credentials := fs.String("credentials-file", "", "mode-0600 Alpaca paper credentials JSON for the trial account (admit)")
	journal := fs.String("journal", "", "private admission journal directory, created 0700 (admit)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	url := os.Getenv(*dbEnv)
	if fs.NArg() != 0 || url == "" {
		return errors.New("forward-trials requires database-env")
	}
	store, err := storage.OpenPostgres(ctx, url)
	if err != nil {
		return err
	}
	defer store.Close()
	switch *action {
	case "show":
		trials, err := store.ForwardTrials(ctx)
		if err != nil {
			return err
		}
		runs, err := store.ForwardTrialRuns(ctx, service.ForwardTrialRunListing)
		if err != nil {
			return err
		}
		decisions, err := store.LastForwardTrialDecisions(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(map[string]any{"trials": trials, "runs": runs, "decisions": decisions})
	case "admit":
		if *book == "" || *credentials == "" || *journal == "" || !filepath.IsAbs(*journal) {
			return errors.New("forward-trials admit requires book, credentials-file and an absolute journal")
		}
		start, digest, err := nextSessionOpen(ctx, *credentials, *journal, time.Now().UTC())
		if err != nil {
			return err
		}
		run, created, err := service.AdmitForwardTrials(ctx, store, *book, start, digest, nil)
		if err != nil {
			return err
		}
		admitted := 0
		for _, d := range run.Decisions {
			if d.Status == forwardtrial.Admitted {
				admitted++
			}
		}
		if !created {
			_, err = fmt.Fprintf(out, "forward-trials run %s was already recorded\n", run.ID)
			return err
		}
		_, err = fmt.Fprintf(out, "forward-trials run %s admitted %d; %d running on %d symbols; windows open %s\n", run.ID, admitted, run.Running, len(run.Symbols), run.WindowStart.Format(time.RFC3339))
		return err
	}
	return errors.New("forward-trials action is admit or show")
}

// nextSessionOpen reads the market calendar through the journal and returns
// the open of the first session after now, with the digest of the sessions read.
func nextSessionOpen(ctx context.Context, credentials, journal string, now time.Time) (time.Time, string, error) {
	var creds alpaca.PaperCredentials
	if err := readPaperJSON(credentials, &creds, true); err != nil {
		return time.Time{}, "", err
	}
	client, err := alpaca.NewReadClient(creds, "iex")
	if err != nil {
		return time.Time{}, "", err
	}
	if err = os.MkdirAll(journal, 0o700); err != nil {
		return time.Time{}, "", err
	}
	reads, err := alpaca.OpenJournal(filepath.Join(journal, "broker"))
	if err != nil {
		return time.Time{}, "", err
	}
	defer reads.Close()
	sessions, err := reads.DailyCalendar(ctx, client, now.AddDate(0, 0, -1).Format(time.DateOnly), now.AddDate(0, 0, 14).Format(time.DateOnly))
	if err != nil {
		return time.Time{}, "", err
	}
	for _, s := range sessions {
		if s.OpenAt.After(now) {
			return s.OpenAt.UTC(), workerplan.Hash(sessions), nil
		}
	}
	return time.Time{}, "", errors.New("the calendar lists no session in the next two weeks")
}
