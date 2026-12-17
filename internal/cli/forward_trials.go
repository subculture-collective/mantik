package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial/admit"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// runForwardTrials admits history-check leads to forward trials on a trial
// book, or Kalshi recipe versions to trial sleeves on a Kalshi paper book
// (--venue kalshi), or lists the trials and the admission log.
func runForwardTrials(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("forward-trials", flag.ContinueOnError)
	fs.SetOutput(errOut)
	action := fs.String("action", "show", "admit or show")
	dbEnv := fs.String("database-env", "", "environment variable holding the explicit PostgreSQL URL")
	book := fs.String("book", "", "trial book ID (admit)")
	credentials := fs.String("credentials-file", "", "mode-0600 Alpaca paper credentials JSON for the trial account (admit)")
	journal := fs.String("journal", "", "private admission journal directory, created 0700 (admit)")
	safety := fs.String("safety-config", "", "trial supervisor's safety policy, rewritten only when the book's symbols change (admit)")
	quotes := fs.String("quotes-file", "", "quotes file the trial safety-quotes reader writes, named in the safety policy (admit)")
	fee := fs.String("order-fee", "1", "fixed fee allowance per order in the safety policy (USD string, admit)")
	venue := fs.String("venue", forwardtrial.VenueStock, "stock (history-check leads on a trial book) or kalshi (recipe versions on a Kalshi paper book) (admit)")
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
	if *venue != forwardtrial.VenueStock && *venue != forwardtrial.VenueKalshi {
		return errors.New("forward-trials venue is stock or kalshi")
	}
	if *action == "admit" && *venue == forwardtrial.VenueKalshi {
		if *book == "" || *credentials != "" || *journal != "" || *safety != "" || *quotes != "" {
			return errors.New("forward-trials admit --venue kalshi requires book, a Kalshi paper book, and takes no Alpaca credentials, journal or safety files")
		}
	} else if *action == "admit" {
		if *book == "" || *credentials == "" || *journal == "" || !filepath.IsAbs(*journal) {
			return errors.New("forward-trials admit requires book, credentials-file and an absolute journal")
		}
		if (*safety == "") != (*quotes == "") || *safety != "" && (!filepath.IsAbs(*safety) || !filepath.IsAbs(*quotes)) {
			return errors.New("forward-trials admit takes both an absolute safety-config and quotes-file, or neither")
		}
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
		kalshiTrials, err := store.KalshiForwardTrials(ctx)
		if err != nil {
			return err
		}
		standings, err := service.KalshiTrialStandings(ctx, store, kalshiTrials)
		if err != nil {
			return err
		}
		programme := service.ForwardProgramme{Rule: forward.ProgrammeRule, Stock: len(trials), Kalshi: len(kalshiTrials), Total: len(trials) + len(kalshiTrials)}
		return json.NewEncoder(out).Encode(map[string]any{"books": service.ForwardTrialBooks(ctx, store, trials), "trials": trials, "runs": runs, "decisions": decisions, "kalshi_trials": kalshiTrials, "kalshi_standings": standings, "programme": programme})
	case "admit":
		if *venue == forwardtrial.VenueKalshi {
			recipes, err := kalshi.DefaultRecipeRegistry()
			if err != nil {
				return err
			}
			run, err := service.AdmitKalshiForwardTrials(ctx, store, store, *book, recipes, nil)
			if err != nil {
				return err
			}
			return emit(out, run)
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
		if *safety != "" {
			changed, err := writeTrialSafety(*safety, *quotes, *fee, run.Symbols)
			if err != nil {
				return err
			}
			if changed {
				if _, err = fmt.Fprintf(out, "forward-trials safety policy now covers %d symbols; restart the trial supervisor and safety quotes\n", len(run.Symbols)); err != nil {
					return err
				}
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

// writeTrialSafety writes the trial supervisor's safety policy for the book's
// symbols. The safety worker reads its symbols once at start and must cover
// every symbol the book has ordered, so the policy lists every symbol of
// every trial ever admitted to the book. It is rewritten only when that set
// changes, which is the only time the supervisor needs a restart.
func writeTrialSafety(path, quotes, fee string, symbols []string) (bool, error) {
	if len(symbols) == 0 {
		return false, nil
	}
	policy := incubationSafetyInput{QuotesFile: quotes, Symbols: slices.Clone(symbols), Fees: map[string]string{},
		MaximumHoldingSeconds: admit.SafetyHoldingSeconds, IntervalSeconds: 60}
	for _, s := range symbols {
		policy.Fees[s] = fee
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		return false, err
	}
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, raw) {
		return false, nil
	}
	return true, replaceJSON(path, policy)
}
