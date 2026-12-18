package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/executioncost"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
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

// trialQuotes retains every fresh quote that arrived after a single decision
// clock. Unavailable symbols are kept separate so one late symbol cannot
// discard unrelated trial sleeves. A trial remains all-or-nothing.
type trialQuotes struct {
	Quotes      map[string]account.IncubationQuote
	Unavailable map[string]string
	After       time.Time
	CheckedAt   time.Time
}

// fetchTrialQuotes retries only symbols still missing a post-decision quote.
// CollectDailyRead retains each provider response, including unusable reads.
// Unlike qualification collection, a late quote is a sleeve-level entry
// failure: it must not prevent an independent trial from being considered.
func fetchTrialQuotes(ctx context.Context, fetch quoteFetch, symbols []string, after time.Time) (trialQuotes, error) {
	pending := slices.Compact(slices.Sorted(slices.Values(symbols)))
	quotes := make(map[string]account.IncubationQuote, len(pending))
	reasons := make(map[string]string, len(pending))
	for attempt := range qualQuoteAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return trialQuotes{}, ctx.Err()
			case <-time.After(time.Second):
			}
		}
		page, _, err := latestPartialQuotes(ctx, fetch, pending)
		if err != nil {
			return trialQuotes{}, err
		}
		checkedAt := time.Now().UTC()
		next := pending[:0]
		for _, symbol := range pending {
			quote, ok := page[symbol]
			reason := "missing_quote"
			if ok {
				reason = trialQuoteAvailabilityReason(quote, after, checkedAt)
			}
			if reason == "" {
				quotes[symbol] = quote
				delete(reasons, symbol)
				continue
			}
			reasons[symbol] = reason
			next = append(next, symbol)
		}
		pending = next
		if len(pending) == 0 {
			return trialQuotes{Quotes: quotes, After: after, CheckedAt: checkedAt}, nil
		}
	}
	unavailable := make(map[string]string, len(pending))
	for _, symbol := range pending {
		unavailable[symbol] = reasons[symbol]
	}
	return trialQuotes{Quotes: quotes, Unavailable: unavailable, After: after, CheckedAt: time.Now().UTC()}, nil
}

func trialQuoteAvailabilityReason(q account.IncubationQuote, after, checkedAt time.Time) string {
	if q.OccurredAt.IsZero() || !q.OccurredAt.After(after) {
		return "stale_quote"
	}
	bid, bidOK := new(big.Rat).SetString(q.Bid)
	ask, askOK := new(big.Rat).SetString(q.Ask)
	bidSize, bidSizeOK := new(big.Rat).SetString(q.BidQuantity)
	askSize, askSizeOK := new(big.Rat).SetString(q.AskQuantity)
	if !bidOK || !askOK || !bidSizeOK || !askSizeOK {
		return "invalid_quote"
	}
	if bid.Sign() <= 0 || ask.Sign() <= 0 || bidSize.Sign() <= 0 || askSize.Sign() <= 0 {
		return "nonpositive_quote"
	}
	if ask.Cmp(bid) < 0 {
		return "crossed_quote"
	}
	if account.ValidateIncubationQuote(q, after, checkedAt) != nil {
		return "invalid_quote"
	}
	return ""
}

func trialQuoteReason(t forwardtrial.Trial, quotes trialQuotes, benchmark string) string {
	if reason := quotes.Unavailable[benchmark]; reason != "" {
		return benchmark + "_" + reason
	}
	if q, ok := quotes.Quotes[benchmark]; !ok || trialQuoteAvailabilityReason(q, quotes.After, quotes.CheckedAt) != "" {
		return benchmark + "_unavailable"
	}
	for _, symbol := range t.Symbols {
		if reason := quotes.Unavailable[symbol]; reason != "" {
			return symbol + "_" + reason
		}
		if q, ok := quotes.Quotes[symbol]; !ok || trialQuoteAvailabilityReason(q, quotes.After, quotes.CheckedAt) != "" {
			return symbol + "_unavailable"
		}
	}
	return ""
}

func trialsWithQuotes(trials []forwardtrial.Trial, quotes trialQuotes, benchmark string) ([]forwardtrial.Trial, map[string]string) {
	eligible := make([]forwardtrial.Trial, 0, len(trials))
	unavailable := map[string]string{}
	for _, t := range trials {
		if reason := trialQuoteReason(t, quotes, benchmark); reason != "" {
			unavailable[t.ID] = reason
			continue
		}
		eligible = append(eligible, t)
	}
	return eligible, unavailable
}

func unavailableActiveTrial(trials []forwardtrial.Trial, unavailable map[string]string, active map[string]bool) bool {
	for _, t := range trials {
		if active[t.SleeveID] && unavailable[t.ID] != "" {
			return true
		}
	}
	return false
}

func trialQuotesFor(trials []forwardtrial.Trial, quotes map[string]account.IncubationQuote, benchmark string) map[string]account.IncubationQuote {
	out := map[string]account.IncubationQuote{benchmark: quotes[benchmark]}
	for _, t := range trials {
		for _, symbol := range t.Symbols {
			out[symbol] = quotes[symbol]
		}
	}
	return out
}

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
	cycleID, trials, err := collectTrialCycle(ctx, c, &rec)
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

// collectTrialCycle assesses the book's trials whose outcome deadline has
// passed, then stages one cycle and waits until the book retains it. It
// returns the cycle ID once staged and the IDs of the trials in it, and notes
// each assessment and review in rec.
func collectTrialCycle(ctx context.Context, c trialCollectConfig, rec *service.TrialCycleRecord) (string, []string, error) {
	// A promoted sleeve's grant is rechecked against its original evidence
	// whenever the book retains a plan for it.
	store, err := storage.OpenPostgresWithQualificationEvaluator(ctx, c.databaseURL, service.EvaluateQualificationCollection)
	if err != nil {
		return "", nil, err
	}
	defer store.Close()
	// The trial book is small: at most eight sleeves trading daily.
	state, err := store.CappedBook(ctx, c.book)
	if err != nil {
		return "", nil, err
	}
	if state.Config.SharedParent != "" || state.Config.FundingMode != account.BalanceFunded {
		return "", nil, errors.New("trial-collect needs a book funded from its account balance")
	}
	all, err := store.ForwardTrials(ctx)
	if err != nil {
		return "", nil, err
	}
	now := time.Now().UTC()
	// Assessment is code: each trial past its outcome deadline is assessed
	// once its evidence is complete, and a pass promotes its sleeve.
	outcomes, err := store.ForwardTrialOutcomes(ctx)
	if err != nil {
		return "", nil, err
	}
	if due := service.DueTrialAssessments(all, outcomes, c.book, now); len(due) > 0 {
		rec.Assessed = map[string]string{}
		for _, t := range due {
			a, err := store.AssessForward(ctx, t.PlanID, nil)
			if err != nil {
				rec.Assessed[t.ID] = "error: " + err.Error()
				continue
			}
			rec.Assessed[t.ID] = a.Status + ": " + a.Reason
		}
		if state, err = store.CappedBook(ctx, c.book); err != nil {
			return "", nil, err
		}
	}
	held, err := account.ActiveSleeves(state)
	if err != nil {
		return "", nil, err
	}
	active := maps.Clone(held)
	promoted, err := service.PromotedSleeves(state)
	if err != nil {
		return "", nil, err
	}
	for sleeve := range promoted {
		active[sleeve] = true
	}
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
	// The trials' benchmark is holding SPY. Its index is SPY's price over
	// its adjusted close on the last session before the book opened, so
	// every cycle of every window shares one base and only ratios matter.
	benchmark, err := admit.Benchmark()
	if err != nil {
		return "", ids, err
	}
	benchFrom := from
	if before := state.Config.OpenedAt.AddDate(0, 0, -10); before.Before(benchFrom) {
		benchFrom = before
	}
	benchBars, err := qualBars(ctx, store, creds, fetchBars, admit.BenchmarkAsset, benchFrom, now)
	if err != nil {
		return "", ids, qualMissed("benchmark_index: " + err.Error())
	}
	if benchBars, err = service.QualBaseBars(benchBars, state.Config.OpenedAt); err != nil {
		return "", ids, qualMissed("benchmark_index: " + err.Error())
	}
	if last := qualLastClosed(calendar, now); benchBars[len(benchBars)-1].Date < last {
		return "", ids, qualMissed("benchmark_index: " + admit.BenchmarkAsset + " has no bar for " + last)
	}
	if base := benchBars[0].Date; since[admit.BenchmarkAsset] == "" || base < since[admit.BenchmarkAsset] {
		since[admit.BenchmarkAsset] = base
	}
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

	readQuotes := func(symbols []string, after time.Time) (trialQuotes, error) {
		return fetchTrialQuotes(ctx, func(ctx context.Context, q alpaca.Query) (alpaca.Response, error) {
			return reads.CollectDailyRead(ctx, readClient, q)
		}, symbols, after)
	}
	// The overseer reviews each promoted sleeve before the decision clock,
	// so a demotion or cut applies to this cycle.
	risk := map[string]string{}
	var reviewed []forwardtrial.Trial
	for _, t := range trials {
		if q, ok := promoted[t.SleeveID]; ok {
			risk[t.SleeveID] = service.TrialRisk(q)
			reviewed = append(reviewed, t)
		}
	}
	if len(reviewed) > 0 {
		rec.Reviewed = reviewTrialSleeves(ctx, store, c, state, reviewed, promoted, readQuotes, benchBars, actions[admit.BenchmarkAsset])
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
	quoteRead, err := readQuotes(withSymbol(symbols, admit.BenchmarkAsset), decidedAt)
	if err != nil {
		return "", ids, qualMissed(err.Error())
	}
	cycleTrials := trials
	selected, unavailable := trialsWithQuotes(cycleTrials, quoteRead, admit.BenchmarkAsset)
	if len(unavailable) > 0 {
		rec.Unavailable = unavailable
	}
	// A selected cycle cannot omit a sleeve with live exposure: the allocator
	// would otherwise size new entries without a current mark. Protection is
	// intentionally independent and continues through the safety worker.
	if unavailableActiveTrial(cycleTrials, unavailable, held) {
		return "", nil, qualMissed("active_quote_unavailable")
	}
	trials = selected
	ids = ids[:0]
	for _, t := range trials {
		ids = append(ids, t.ID)
	}
	if len(trials) == 0 {
		return "", ids, qualMissed("quotes_unavailable")
	}
	symbols = service.TrialSymbols(trials)
	quotes := trialQuotesFor(trials, quoteRead.Quotes, admit.BenchmarkAsset)
	executeAt := time.Now().UTC()
	index, err := service.QualStockIndex(admit.BenchmarkAsset, benchBars, actions[admit.BenchmarkAsset], quotes[admit.BenchmarkAsset], decidedAt)
	if err != nil {
		return "", ids, qualMissed("benchmark_index: " + err.Error())
	}
	observation, err := service.NewBenchmarkObservation(benchmark.StrategyID, index, admit.BenchmarkAsset+" quote midpoint over its adjusted close before the book opened", quotes[admit.BenchmarkAsset].OccurredAt, executeAt)
	if err != nil {
		return "", ids, qualMissed("benchmark_index: " + err.Error())
	}
	if !slices.Contains(symbols, admit.BenchmarkAsset) {
		delete(quotes, admit.BenchmarkAsset)
	}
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
		Benchmark: &observation, Risk: risk,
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

func withSymbol(symbols []string, symbol string) []string {
	if slices.Contains(symbols, symbol) {
		return symbols
	}
	return append(slices.Clone(symbols), symbol)
}

// reviewTrialSleeves runs one daily review of each promoted trial sleeve. It
// freezes a sleeve's comparison on its first review, and skips a sleeve
// already reviewed this New York day. A failed review costs that sleeve's
// review, not the cycle; it returns each sleeve's result.
func reviewTrialSleeves(ctx context.Context, store *storage.Postgres, c trialCollectConfig, state account.CappedState, trials []forwardtrial.Trial, grants map[string]*forward.Assessment, readQuotes func([]string, time.Time) (trialQuotes, error), benchBars []storage.DailyBar, benchActions []marketdata.CorporateAction) map[string]string {
	out := map[string]string{}
	today := service.NewYorkDay(time.Now())
	var due []forwardtrial.Trial
	for _, t := range trials {
		if !service.SizedQualified(state, t.SleeveID) {
			out[t.SleeveID] = "waiting for its first qualified cycle"
			continue
		}
		if !service.ReviewDeclared(state, t.SleeveID) {
			d := service.TrialReviewDeclaration(t, *grants[t.SleeveID])
			next, err := store.ApplyCappedBook(ctx, c.book, state.Version, account.BookCommand{ID: "review-declare-" + d.ID, Kind: "review_declare", At: time.Now().UTC(), ReviewDeclaration: &d})
			if err != nil {
				out[t.SleeveID] = "declare: " + err.Error()
				continue
			}
			state = next
		}
		if last := service.LastReview(state, t.SleeveID); last != nil && service.NewYorkDay(last.Input.At) == today {
			out[t.SleeveID] = "already reviewed today"
			continue
		}
		due = append(due, t)
	}
	if len(due) == 0 {
		return out
	}
	symbols := []string{admit.BenchmarkAsset}
	for _, t := range due {
		for _, s := range t.Symbols {
			symbols = withSymbol(symbols, s)
		}
	}
	quoteRead, err := readQuotes(symbols, time.Now().UTC())
	if err != nil {
		for _, t := range due {
			out[t.SleeveID] = "quotes: " + err.Error()
		}
		return out
	}
	if err = os.MkdirAll(filepath.Join(c.journal, "reviews"), 0o700); err != nil {
		for _, t := range due {
			out[t.SleeveID] = err.Error()
		}
		return out
	}
	reviews := service.StrategyReviewService{Store: store}
	for _, t := range due {
		if reason := trialQuoteReason(t, quoteRead, admit.BenchmarkAsset); reason != "" {
			out[t.SleeveID] = "quotes unavailable: " + reason
			continue
		}
		at := time.Now().UTC()
		own := map[string]account.IncubationQuote{admit.BenchmarkAsset: quoteRead.Quotes[admit.BenchmarkAsset]}
		for _, s := range t.Symbols {
			own[s] = quoteRead.Quotes[s]
		}
		in, raw, err := service.TrialReview(t.SleeveID, admit.BenchmarkAsset, own, benchBars, benchActions, service.LastReview(state, t.SleeveID), at)
		if err == nil {
			err = os.WriteFile(filepath.Join(c.journal, "reviews", in.Mark.SourceSHA256+".json"), raw, 0o600)
		}
		if err != nil {
			out[t.SleeveID] = err.Error()
			continue
		}
		r, err := reviews.Review(ctx, c.book, service.TrialReviewID(t.SleeveID, at), in)
		if err != nil {
			out[t.SleeveID] = err.Error()
			continue
		}
		out[t.SleeveID] = r.Action + ": " + strings.Join(r.Reasons, ", ")
	}
	return out
}
