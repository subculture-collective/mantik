package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/executioncost"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial/admit"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// trialCollectConfig is one trial-collect invocation.
type trialCollectConfig struct {
	databaseURL, book, credentials, journal, stage, feed, orderFee string
}

// trialIdle is a run with no trial in its window. Nothing was missed.
type trialIdle struct{}

func (trialIdle) Error() string { return "no forward trial is running" }

// trial-collect (research loop step 4): build one cycle for every running
// forward trial on a trial book, each trial its own sleeve, and stage it for
// the book's running supervisor. Like qual-collect it never trades itself,
// and every attempt leaves one journal record.
func runTrialCollect(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("trial-collect", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var c trialCollectConfig
	dbEnv := fs.String("database-env", "", "environment variable holding the explicit PostgreSQL URL")
	fs.StringVar(&c.book, "book", "", "trial book ID")
	fs.StringVar(&c.credentials, "credentials-file", "", "mode-0600 Alpaca paper credentials JSON for the trial account")
	fs.StringVar(&c.journal, "journal", "", "private collector journal directory (created 0700)")
	fs.StringVar(&c.stage, "stage", "", "cycle file the trial book's running supervisor reads as its --input")
	fs.StringVar(&c.feed, "feed", "iex", "market data feed for live quotes")
	fs.StringVar(&c.orderFee, "order-fee", "1", "fixed fee allowance per order (USD string)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	c.databaseURL = os.Getenv(*dbEnv)
	if fs.NArg() != 0 || c.databaseURL == "" || c.book == "" || c.credentials == "" || c.journal == "" || c.stage == "" {
		return errors.New("trial-collect requires database-env, book, credentials-file, journal and stage")
	}
	if !filepath.IsAbs(c.journal) || !filepath.IsAbs(c.stage) {
		return errors.New("trial-collect journal and stage must be absolute paths")
	}
	rec := service.TrialCycleRecord{Status: "collected", BookID: c.book}
	cycleID, trials, err := collectTrialCycle(ctx, c)
	rec.At, rec.CycleID, rec.Trials = time.Now().UTC(), cycleID, trials
	if err != nil {
		rec.Status, rec.Reason = "failed", err.Error()
		if missed := qualMissed(""); errors.As(err, &missed) {
			rec.Status, rec.Reason = "missed", string(missed)
		}
		if errors.As(err, &trialIdle{}) {
			rec.Status = "idle"
		}
	}
	if e := service.AppendTrialCycleRecord(c.journal, rec); e != nil {
		return errors.Join(err, e)
	}
	if rec.Status == "idle" {
		_, err = fmt.Fprintf(out, "trial-collect did nothing: %s\n", rec.Reason)
		return err
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "trial-collect cycle %s collected for %d trials\n", cycleID, len(trials))
	return err
}

// collectTrialCycle stages one cycle and waits until the book retains it. It
// returns the cycle ID once staged and the IDs of the trials in it.
func collectTrialCycle(ctx context.Context, c trialCollectConfig) (string, []string, error) {
	store, err := storage.OpenPostgres(ctx, c.databaseURL)
	if err != nil {
		return "", nil, err
	}
	defer store.Close()
	// The trial book is small: at most eight sleeves trading daily.
	state, err := store.CappedBook(ctx, c.book)
	if err != nil {
		return "", nil, err
	}
	if state.Config.FundingMode != account.BalanceFunded {
		return "", nil, errors.New("trial-collect needs a book funded from its account balance")
	}
	active, err := account.ActiveSleeves(state)
	if err != nil {
		return "", nil, err
	}
	all, err := store.ForwardTrials(ctx)
	if err != nil {
		return "", nil, err
	}
	now := time.Now().UTC()
	trials := service.TrialsInCycle(all, c.book, active, now)
	ids := make([]string, 0, len(trials))
	for _, t := range trials {
		ids = append(ids, t.ID)
	}
	if len(trials) == 0 {
		return "", nil, trialIdle{}
	}
	warmup := 1
	for _, t := range trials {
		spec, err := service.TrialSpec(t)
		if err != nil {
			return "", ids, err
		}
		warmup = max(warmup, spec.Warmup)
	}

	var creds alpaca.PaperCredentials
	if err = readPaperJSON(c.credentials, &creds, true); err != nil {
		return "", ids, err
	}
	readClient, err := alpaca.NewReadClient(creds, c.feed)
	if err != nil {
		return "", ids, err
	}
	// Recent trades on the consolidated tape are paid data; whole past days are not.
	barClient, err := alpaca.NewReadClient(creds, "sip")
	if err != nil {
		return "", ids, err
	}
	balances, err := alpaca.NewPaperAccountReader(creds, state.Config.BrokerAccountID)
	if err != nil {
		return "", ids, err
	}
	if err = os.MkdirAll(filepath.Join(c.journal, "balances"), 0o700); err != nil {
		return "", ids, err
	}
	reads, err := alpaca.OpenJournal(filepath.Join(c.journal, "broker"))
	if err != nil {
		return "", ids, err
	}
	defer reads.Close()

	calendar, err := qualCalendar(ctx, reads, readClient, now, warmup)
	if err != nil {
		return "", ids, qualMissed("calendar_unavailable: " + err.Error())
	}
	if !service.QualSessionOpen(calendar, now) {
		return "", ids, qualMissed("outside_session")
	}
	fetchBars := func(ctx context.Context, symbol string, start, end time.Time) (alpaca.DailyBars, error) {
		return reads.CollectDailyBars(ctx, barClient, []string{symbol}, start, end)
	}
	from, err := time.Parse(time.DateOnly, calendar.From)
	if err != nil {
		return "", ids, err
	}
	symbols := service.TrialSymbols(trials)
	bars, since := map[string][]storage.DailyBar{}, map[string]string{}
	for _, symbol := range symbols {
		all, err := qualBars(ctx, store, creds, fetchBars, symbol, from, now)
		if err != nil {
			return "", ids, err
		}
		// The book keeps every cycle's input, and is read whole.
		bars[symbol] = all[max(0, len(all)-warmup-5):]
		since[symbol] = bars[symbol][0].Date
	}
	// The trials' benchmark is holding SPY. Keeping its daily bars here lets
	// a later assessment read the benchmark over each window; a failure does
	// not cost the cycle.
	_, _ = qualBars(ctx, store, creds, fetchBars, admit.BenchmarkAsset, from, now)
	actions, err := qualActions(ctx, reads, readClient, since, now)
	if err != nil {
		return "", ids, qualMissed("corporate_actions: " + err.Error())
	}
	slippage := new(big.Rat)
	for _, t := range trials {
		gate, err := store.StrategyGate(ctx, t.GateID)
		if err != nil {
			return "", ids, err
		}
		cost, err := executioncost.FromDeclaration(gate.Declaration.BaseCost, true)
		if err != nil {
			return "", ids, err
		}
		_, s, err := cost.Parse()
		if err != nil {
			return "", ids, err
		}
		if s.Cmp(slippage) > 0 {
			slippage = s
		}
	}

	// The balance is the last read the decision uses. Its original response
	// is kept beside the journal; the book records its digest.
	observed := time.Now().UTC()
	equity, raw, err := balances.AccountEquity(ctx)
	if err != nil {
		return "", ids, qualMissed("account_balance: " + err.Error())
	}
	received := time.Now().UTC()
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if err = os.WriteFile(filepath.Join(c.journal, "balances", digest+".json"), raw, 0o600); err != nil {
		return "", ids, err
	}
	reading, err := allocation.NewAccountBalance(state.Config.BrokerAccountID, equity, digest, observed, received)
	if err != nil {
		return "", ids, err
	}

	// The decision clock starts after every read the decision may use. Every
	// quote must be newer than it, and the order must follow within a minute.
	decidedAt := time.Now().UTC()
	quotes, err := fetchQualQuotes(ctx, func(ctx context.Context, q alpaca.Query) (alpaca.Response, error) {
		return reads.CollectDailyRead(ctx, readClient, q)
	}, symbols, decidedAt)
	if err != nil {
		return "", ids, qualMissed(err.Error())
	}
	executeAt := time.Now().UTC()
	limits, sellLimits, err := service.QualOrderLimits(quotes, slippage)
	if err != nil {
		return "", ids, qualMissed(err.Error())
	}
	fees := map[string]string{}
	for symbol := range quotes {
		fees[symbol] = c.orderFee
	}
	cycleActions := map[string][]marketdata.CorporateAction{}
	for _, symbol := range symbols {
		cycleActions[symbol] = actions[symbol]
	}
	input, err := service.AssembleTrialCycle(c.book, trials, service.TrialCycleData{
		Bars: bars, Actions: cycleActions, Quotes: quotes, Calendar: calendar, Limits: limits, SellLimits: sellLimits, Fees: fees, Balance: &reading,
	}, decidedAt, executeAt)
	if err != nil {
		return "", ids, qualMissed("assemble: " + err.Error())
	}
	if _, err = service.IncubationRequestFromInput(input); err != nil {
		return "", ids, err
	}
	if err = replaceJSON(c.stage, input); err != nil {
		return "", ids, err
	}
	// The runner refuses a cycle a minute after its execution clock.
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	return input.ID, ids, waitBookCycle(ctx, store, c.book, input.ID, "incubation_plan", 2*time.Second)
}
