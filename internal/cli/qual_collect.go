package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/corporatecoverage"
	"git.subcult.tv/subculture-collective/mantik/internal/executioncost"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// qualCollectConfig is one qual-collect invocation.
type qualCollectConfig struct {
	databaseURL, declaration, plan, strategyInput, credentials, journal, stage, feed, orderFee string
}

// qualMissed is a cycle that could not be collected in its session. It is never
// back-filled.
type qualMissed string

func (m qualMissed) Error() string { return "missed cycle: " + string(m) }

// qual-collect (#168): build one qualification cycle's input from retained bars
// and rates, corporate actions and live quotes, and stage it for the book's
// running supervisor. Only a process with the safety worker may add risk, so
// this command never trades itself. Every attempt leaves one journal record.
func runQualCollect(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("qual-collect", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var c qualCollectConfig
	dbEnv := fs.String("database-env", "", "environment variable holding the explicit PostgreSQL URL")
	fs.StringVar(&c.declaration, "declaration", "", "forward declaration ID")
	fs.StringVar(&c.plan, "plan", "", "forward assessment plan ID")
	fs.StringVar(&c.strategyInput, "strategy-input", "", "reviewed IncubationStrategyInput JSON template")
	fs.StringVar(&c.credentials, "credentials-file", "", "mode-0600 Alpaca paper credentials JSON")
	fs.StringVar(&c.journal, "journal", "", "private collector journal directory (created 0700)")
	fs.StringVar(&c.stage, "stage", "", "cycle file the book's running supervisor reads as its --input")
	fs.StringVar(&c.feed, "feed", "iex", "market data feed for live quotes")
	fs.StringVar(&c.orderFee, "order-fee", "1", "fixed fee allowance per order (USD string)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	c.databaseURL = os.Getenv(*dbEnv)
	if fs.NArg() != 0 || c.databaseURL == "" || c.declaration == "" || c.plan == "" || c.strategyInput == "" || c.credentials == "" || c.journal == "" || c.stage == "" {
		return errors.New("qual-collect requires database-env, declaration, plan, strategy-input, credentials-file, journal and stage")
	}
	if !filepath.IsAbs(c.journal) || !filepath.IsAbs(c.stage) {
		return errors.New("qual-collect journal and stage must be absolute paths")
	}
	rec := service.QualCycleRecord{Status: "collected", DeclarationID: c.declaration, PlanID: c.plan}
	cycleID, err := collectQualCycle(ctx, c)
	rec.At, rec.CycleID = time.Now().UTC(), cycleID
	if err != nil {
		rec.Status, rec.Reason = "failed", err.Error()
		if missed := qualMissed(""); errors.As(err, &missed) {
			rec.Status, rec.Reason = "missed", string(missed)
		}
	}
	if e := service.AppendQualCycleRecord(c.journal, rec); e != nil {
		return errors.Join(err, e)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "qual-collect cycle %s collected\n", cycleID)
	return err
}

// collectQualCycle stages one cycle and waits until the book retains it. The
// cycle ID is empty until the cycle has been staged.
func collectQualCycle(ctx context.Context, c qualCollectConfig) (string, error) {
	store, err := storage.OpenPostgres(ctx, c.databaseURL)
	if err != nil {
		return "", err
	}
	defer store.Close()
	decl, err := store.ForwardDeclaration(ctx, c.declaration)
	if err != nil {
		return "", err
	}
	plan, err := store.ForwardAssessmentPlan(ctx, c.plan)
	if err != nil {
		return "", err
	}
	if plan.Plan.DeclarationID != decl.Declaration.ID {
		return "", errors.New("assessment plan does not belong to the declaration")
	}
	benchmark, err := service.QualBenchmark(decl.Declaration.Benchmark.Spec)
	if err != nil {
		return "", err
	}
	gate, err := store.StrategyGate(ctx, decl.Declaration.GateID)
	if err != nil {
		return "", err
	}
	tmpl, spec, err := qualTemplate(c.strategyInput, decl.Declaration)
	if err != nil {
		return "", err
	}

	var creds alpaca.PaperCredentials
	if err = readPaperJSON(c.credentials, &creds, true); err != nil {
		return "", err
	}
	readClient, err := alpaca.NewReadClient(creds, c.feed)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(c.journal, 0o700); err != nil {
		return "", err
	}
	reads, err := alpaca.OpenJournal(filepath.Join(c.journal, "broker"))
	if err != nil {
		return "", err
	}
	defer reads.Close()

	now := time.Now().UTC()
	calendar, err := qualCalendar(ctx, reads, readClient, now, spec.Warmup)
	if err != nil {
		return "", qualMissed("calendar_unavailable: " + err.Error())
	}
	if !service.QualSessionOpen(calendar, now) {
		return "", qualMissed("outside_session")
	}

	// A probe ignores prices, so only other strategies need splits and dividends.
	// Each symbol needs the ones since its first bar.
	bars, since := map[string][]storage.DailyBar{}, map[string]string{}
	for _, asset := range tmpl.Assets {
		all, err := qualBars(ctx, store, creds, asset, now)
		if err != nil {
			return "", err
		}
		// The book keeps every cycle's input, and is read whole.
		bars[asset] = all[max(0, len(all)-spec.Warmup-5):]
		if !spec.Probe {
			since[asset] = bars[asset][0].Date
		}
	}
	var benchBars []storage.DailyBar
	if benchmark != "" {
		if benchBars, err = qualBars(ctx, store, creds, benchmark, now); err != nil {
			return "", err
		}
		if benchBars, err = service.QualBaseBars(benchBars, decl.Declaration.WindowStart); err != nil {
			return "", qualMissed("benchmark_index: " + err.Error())
		}
		if last := qualLastClosed(calendar, now); benchBars[len(benchBars)-1].Date < last {
			return "", qualMissed("benchmark_index: " + benchmark + " has no bar for " + last)
		}
		if base := benchBars[0].Date; since[benchmark] == "" || base < since[benchmark] {
			since[benchmark] = base
		}
	}
	actions, err := qualActions(ctx, reads, readClient, since, now)
	if err != nil {
		return "", qualMissed("corporate_actions: " + err.Error())
	}
	var index, source string
	if benchmark == "" {
		rates, _, err := marketdata.ReadCashRates(ctx, store, marketdata.H15TB3, now)
		if err != nil {
			return "", qualMissed("benchmark_index: " + err.Error())
		}
		if index, err = service.QualCashIndex(rates, decl.Declaration.WindowStart, now); err != nil {
			return "", qualMissed("benchmark_index: " + err.Error())
		}
		source = marketdata.H15TB3 + " bill yield compounded daily since the window start"
	}
	cost, err := executioncost.FromDeclaration(gate.Declaration.BaseCost, false)
	if err != nil {
		return "", err
	}
	_, slippage, err := cost.Parse()
	if err != nil {
		return "", err
	}

	// The slow reads are done. The decision clock starts here, after every read
	// the decision may use. Every quote must be newer than it, and the order must
	// follow within a minute.
	decidedAt := time.Now().UTC()
	symbols := slices.Clone(tmpl.Assets)
	if benchmark != "" {
		symbols = append(symbols, benchmark)
	}
	quotes, err := fetchQualQuotes(ctx, readClient, symbols, decidedAt)
	if err != nil {
		return "", qualMissed(err.Error())
	}
	executeAt := time.Now().UTC()
	benchmarkAt := executeAt
	if benchmark != "" {
		if index, err = service.QualStockIndex(benchmark, benchBars, actions[benchmark], quotes[benchmark], decidedAt); err != nil {
			return "", qualMissed("benchmark_index: " + err.Error())
		}
		benchmarkAt, source = quotes[benchmark].OccurredAt, benchmark+" quote midpoint over its adjusted close before the window start"
		if !slices.Contains(tmpl.Assets, benchmark) {
			delete(quotes, benchmark)
		}
	}
	limits, sellLimits, err := service.QualOrderLimits(quotes, slippage)
	if err != nil {
		return "", qualMissed(err.Error())
	}
	var cycleActions map[string][]marketdata.CorporateAction
	if !spec.Probe {
		cycleActions = map[string][]marketdata.CorporateAction{}
		for _, asset := range tmpl.Assets {
			cycleActions[asset] = actions[asset]
		}
	}
	fees := map[string]string{}
	for asset := range quotes {
		fees[asset] = c.orderFee
	}
	input, err := service.AssembleQualificationCycle(plan.Plan.ID, decl.Declaration.Benchmark.StrategyID, tmpl, service.QualCycleData{
		Bars: bars, Actions: cycleActions, Quotes: quotes, Calendar: calendar, Limits: limits, SellLimits: sellLimits, Fees: fees,
		BenchmarkIndex: index, BenchmarkAt: benchmarkAt, BenchmarkSource: source,
	}, decidedAt, executeAt)
	if err != nil {
		return "", qualMissed("assemble: " + err.Error())
	}
	if _, err = service.IncubationRequestFromInput(input); err != nil {
		return "", err
	}
	if err = stageQualCycle(c.stage, input); err != nil {
		return "", err
	}
	// The runner refuses a cycle a minute after its execution clock.
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	return input.ID, waitQualCycle(ctx, store, decl.Declaration.BookID, input.ID, 2*time.Second)
}

// qualTemplate reads the reviewed strategy template and binds it to the window.
func qualTemplate(path string, d forward.Declaration) (service.IncubationStrategyInput, strategy.Spec, error) {
	var tmpl service.IncubationStrategyInput
	if err := readPaperJSON(path, &tmpl, false); err != nil {
		return tmpl, strategy.Spec{}, err
	}
	if tmpl.ForwardDeclarationID == "" {
		tmpl.ForwardDeclarationID = d.ID
	}
	if tmpl.ForwardDeclarationID != d.ID {
		return tmpl, strategy.Spec{}, errors.New("strategy template declaration differs from --declaration")
	}
	compiled, assets, err := service.CompileIncubationStrategy(tmpl)
	if err != nil {
		return tmpl, strategy.Spec{}, err
	}
	spec := compiled.Spec()
	sid, err := spec.ID()
	if err != nil {
		return tmpl, strategy.Spec{}, err
	}
	if sid != d.StrategyID {
		return tmpl, strategy.Spec{}, errors.New("strategy template identity differs from the declaration")
	}
	// Without its data a strategy cannot decide, and the cycle becomes a hold.
	for _, kind := range spec.Data {
		if kind != strategy.KindDailyBars {
			return tmpl, strategy.Spec{}, fmt.Errorf("collector reads daily bars only: the strategy also needs %s", kind)
		}
	}
	tmpl.Assets = assets
	return tmpl, spec, nil
}

// qualCalendar reads the exchange calendar from before the strategy's warm-up
// to a few days ahead, at most 31 dates a request. Two calendar days for each
// warm-up session, and ten more, outlast any weekend or holiday.
func qualCalendar(ctx context.Context, reads *alpaca.Journal, client *alpaca.Client, now time.Time, warmup int) (*service.IncubationCalendar, error) {
	from, through := now.AddDate(0, 0, -10-2*warmup), now.AddDate(0, 0, 3)
	cal := &service.IncubationCalendar{From: from.Format(time.DateOnly), Through: through.Format(time.DateOnly), ObservedAt: now}
	for start := from; !start.After(through); start = start.AddDate(0, 0, 31) {
		end := start.AddDate(0, 0, 30)
		if end.After(through) {
			end = through
		}
		sessions, err := reads.DailyCalendar(ctx, client, start.Format(time.DateOnly), end.Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		cal.Sessions = append(cal.Sessions, sessions...)
	}
	cal.SourceSHA256 = workerplan.Hash(cal.Sessions)
	return cal, nil
}

// qualLastClosed is the date of the last session that has closed by at.
func qualLastClosed(cal *service.IncubationCalendar, at time.Time) string {
	last := ""
	for _, s := range cal.Sessions {
		if !s.CloseAt.After(at) {
			last = s.Date
		}
	}
	return last
}

// qualActions reads each symbol's splits and cash dividends since its date.
// Alpaca lists a dividend under its pay date, which can follow the ex-date by
// months, so the read runs past today.
func qualActions(ctx context.Context, reads *alpaca.Journal, client *alpaca.Client, since map[string]string, now time.Time) (map[string][]marketdata.CorporateAction, error) {
	out := map[string][]marketdata.CorporateAction{}
	if len(since) == 0 {
		return out, nil
	}
	start, err := time.Parse(time.DateOnly, slices.Min(slices.Collect(maps.Values(since))))
	if err != nil {
		return nil, err
	}
	pages, err := reads.DailyCorporateActions(ctx, client, slices.Collect(maps.Keys(since)), start, now.AddDate(0, 0, corporatecoverage.MaxProcessLagDays))
	if err != nil {
		return nil, err
	}
	for symbol, first := range since {
		if out[symbol], err = service.QualActions(pages, symbol, first, now); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// qualBars reads an asset's retained bars, bound to its symbol as incubation
// sources require. Backfilled bars are keyed by Alpaca's asset ID.
func qualBars(ctx context.Context, store *storage.Postgres, creds alpaca.PaperCredentials, symbol string, at time.Time) ([]storage.DailyBar, error) {
	bars, err := store.DailyBarsAsOf(ctx, symbol, at)
	if err != nil || len(bars) > 0 {
		return bars, err
	}
	id, err := resolveAssetID(ctx, creds, symbol)
	if err != nil {
		return nil, qualMissed("retained_bars_missing: " + err.Error())
	}
	if bars, err = store.DailyBarsAsOf(ctx, id, at); err != nil {
		return nil, err
	}
	if len(bars) == 0 {
		return nil, qualMissed("retained_bars_missing: " + symbol)
	}
	bars = slices.Clone(bars)
	for i := range bars {
		bars[i].AssetID = symbol
	}
	return bars, nil
}

// stageQualCycle replaces the supervisor's input file in one step, so it never
// reads half a cycle.
func stageQualCycle(path string, input service.IncubationInput) error {
	raw, err := json.Marshal(input)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".qual-cycle-*")
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// waitQualCycle returns once the book retains the cycle as qualification
// evidence, which only its supervisor can do.
func waitQualCycle(ctx context.Context, store storage.CappedBookStore, book, cycleID string, every time.Duration) error {
	for {
		state, err := store.CappedBook(ctx, book)
		if err != nil && ctx.Err() == nil {
			return err
		}
		if slices.ContainsFunc(state.Events, func(e account.BookCommand) bool {
			return e.ID == cycleID && e.Kind == "qualification_plan"
		}) {
			return nil
		}
		select {
		case <-ctx.Done():
			return qualMissed("supervisor_did_not_collect")
		case <-time.After(every):
		}
	}
}

// qualQuoteAttempts bounds the wait, at one read a second, for a quote newer
// than the decision. The whole cycle must still execute within a minute.
const qualQuoteAttempts = 16

// fetchQualQuotes reads the latest quotes until every one is newer than the
// decision clock.
func fetchQualQuotes(ctx context.Context, client *alpaca.Client, assets []string, decidedAt time.Time) (map[string]account.IncubationQuote, error) {
	symbols := slices.Clone(assets)
	slices.Sort(symbols)
	symbols = slices.Compact(symbols)
	for attempt := range qualQuoteAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Second):
			}
		}
		quotes := map[string]account.IncubationQuote{}
		for batch := range slices.Chunk(symbols, 10) {
			resp, err := client.Fetch(ctx, alpaca.Query{Capability: "latest_quotes", Symbols: batch})
			if err != nil {
				return nil, fmt.Errorf("latest_quotes: %w", err)
			}
			page, err := parseQualQuotes(resp.Original, resp.ReceivedAt)
			if err != nil {
				return nil, err
			}
			maps.Copy(quotes, page)
		}
		if !slices.ContainsFunc(symbols, func(symbol string) bool { return !quotes[symbol].OccurredAt.After(decidedAt) }) {
			return quotes, nil
		}
	}
	return nil, errors.New("stale_quote")
}

func parseQualQuotes(original string, receivedAt time.Time) (map[string]account.IncubationQuote, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(original)))
	dec.UseNumber()
	var page struct {
		Quotes map[string]struct {
			T  string      `json:"t"`
			AP json.Number `json:"ap"`
			AS json.Number `json:"as"`
			BP json.Number `json:"bp"`
			BS json.Number `json:"bs"`
		} `json:"quotes"`
	}
	if err := dec.Decode(&page); err != nil {
		return nil, fmt.Errorf("parse latest_quotes: %w", err)
	}
	out := map[string]account.IncubationQuote{}
	hash := forward.SourceDigest([]byte(original))
	for symbol, q := range page.Quotes {
		occurred, err := time.Parse(time.RFC3339Nano, q.T)
		if err != nil {
			return nil, fmt.Errorf("quote %s timestamp: %w", symbol, err)
		}
		out[symbol] = account.IncubationQuote{
			Symbol: symbol, Bid: q.BP.String(), Ask: q.AP.String(),
			BidQuantity: q.BS.String(), AskQuantity: q.AS.String(),
			SourceSHA256: hash, EvidenceClass: "prospective_market_unqualified",
			OccurredAt: occurred, ReceivedAt: receivedAt,
		}
	}
	return out, nil
}

// resolveAssetID maps a symbol to its Alpaca asset ID via the paper assets
// endpoint, using the same credentials as the collector.
func resolveAssetID(ctx context.Context, creds alpaca.PaperCredentials, symbol string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://paper-api.alpaca.markets/v2/assets/"+url.PathEscape(symbol), nil)
	if err != nil {
		return "", err
	}
	if creds.OAuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+creds.OAuthToken)
	} else {
		req.Header.Set("APCA-API-KEY-ID", creds.Key)
		req.Header.Set("APCA-API-SECRET-KEY", creds.Secret)
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("asset lookup %s: %s", symbol, resp.Status)
	}
	var asset struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&asset); err != nil {
		return "", err
	}
	if asset.ID == "" {
		return "", fmt.Errorf("asset lookup %s: empty id", symbol)
	}
	return asset.ID, nil
}
