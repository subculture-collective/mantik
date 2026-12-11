package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/executioncost"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// qual-collect (#168): build one qualification cycle's input from retained
// bars, live quotes and a retained-bars benchmark index, then submit it
// through the normal incubation runner. A cycle whose session has passed
// (or whose quotes are stale) is recorded as missed and never back-filled.
func runQualCollect(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("qual-collect", flag.ContinueOnError)
	fs.SetOutput(errOut)
	dbEnv := fs.String("database-env", "", "environment variable holding the explicit PostgreSQL URL")
	declarationID := fs.String("declaration", "", "forward declaration ID")
	planID := fs.String("plan", "", "forward assessment plan ID")
	strategyInput := fs.String("strategy-input", "", "reviewed IncubationStrategyInput JSON template (library/expression/probe config)")
	credentialsFile := fs.String("credentials-file", "", "mode-0600 Alpaca paper credentials JSON")
	journalDir := fs.String("journal", "", "private collector journal directory (created 0700)")
	accountID := fs.String("account-id", "", "expected Alpaca paper account ID")
	feed := fs.String("feed", "iex", "market data feed for live quotes")
	orderFee := fs.String("order-fee", "1", "fixed fee allowance per order (USD string)")
	benchSymbolFlag := fs.String("benchmark-symbol", "", "benchmark asset (default: first template asset)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *dbEnv == "" || os.Getenv(*dbEnv) == "" || *declarationID == "" || *planID == "" || *strategyInput == "" || *credentialsFile == "" || *journalDir == "" || *accountID == "" {
		return errors.New("qual-collect requires database-env, declaration, plan, strategy-input, credentials-file, journal and account-id")
	}
	if !filepath.IsAbs(*journalDir) {
		return errors.New("qual-collect journal must be an absolute path")
	}
	record := func(status, reason, cycleID string, orders int) {
		_ = service.AppendQualCycleRecord(*journalDir, service.QualCycleRecord{
			At: time.Now().UTC(), Status: status, Reason: reason,
			DeclarationID: *declarationID, PlanID: *planID, CycleID: cycleID, Orders: orders,
		})
	}
	missed := func(reason string) error {
		record("missed", reason, "", 0)
		return fmt.Errorf("qual-collect missed cycle recorded in %s: %s", filepath.Join(*journalDir, "qual-cycles.jsonl"), reason)
	}

	store, err := storage.OpenPostgresWithQualificationEvaluator(ctx, os.Getenv(*dbEnv), service.EvaluateQualificationCollection)
	if err != nil {
		return err
	}
	defer store.Close()
	decl, err := store.ForwardDeclaration(ctx, *declarationID)
	if err != nil {
		return err
	}
	plan, err := store.ForwardAssessmentPlan(ctx, *planID)
	if err != nil {
		return err
	}
	if plan.Plan.DeclarationID != decl.Declaration.ID {
		return errors.New("assessment plan does not belong to the declaration")
	}
	gate, err := store.StrategyGate(ctx, decl.Declaration.GateID)
	if err != nil {
		return err
	}
	var tmpl service.IncubationStrategyInput
	if err = readPaperJSON(*strategyInput, &tmpl, false); err != nil {
		return err
	}
	if tmpl.ForwardDeclarationID == "" {
		tmpl.ForwardDeclarationID = decl.Declaration.ID
	}
	if tmpl.ForwardDeclarationID != decl.Declaration.ID {
		return errors.New("strategy template declaration differs from --declaration")
	}
	compiled, _, err := service.CompileIncubationStrategy(tmpl)
	if err != nil {
		return err
	}
	sid, err := compiled.Spec().ID()
	if err != nil {
		return err
	}
	if sid != decl.Declaration.StrategyID {
		return errors.New("strategy template identity differs from the declaration")
	}
	if len(tmpl.Assets) == 0 {
		return errors.New("strategy template requires assets")
	}
	benchSymbol := *benchSymbolFlag
	if benchSymbol == "" {
		benchSymbol = tmpl.Assets[0]
	}

	var creds alpaca.PaperCredentials
	if err = readPaperJSON(*credentialsFile, &creds, true); err != nil {
		return err
	}
	readClient, err := alpaca.NewReadClient(creds, *feed)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(*journalDir, 0o700); err != nil {
		return err
	}
	journalPath := filepath.Join(*journalDir, "broker")
	brokerJournal, err := alpaca.OpenJournal(journalPath)
	if err != nil {
		return err
	}
	defer brokerJournal.Close()

	decidedAt := time.Now().UTC().Truncate(time.Second)
	sessions, err := brokerJournal.DailyCalendar(ctx, readClient,
		decidedAt.AddDate(0, 0, -3).Format(time.DateOnly), decidedAt.AddDate(0, 0, 3).Format(time.DateOnly))
	if err != nil {
		return missed("calendar_unavailable: " + err.Error())
	}
	calendar := &service.IncubationCalendar{
		From:         decidedAt.AddDate(0, 0, -3).Format(time.DateOnly),
		Through:      decidedAt.AddDate(0, 0, 3).Format(time.DateOnly),
		SourceSHA256: workerplan.Hash(sessions),
		ObservedAt:   decidedAt,
		Sessions:     sessions,
	}
	if !service.QualSessionOpen(calendar, decidedAt) {
		return missed("outside_session")
	}

	bars := map[string][]storage.DailyBar{}
	loadBars := func(asset string) error {
		bb, err := store.DailyBarsAsOf(ctx, asset, decidedAt)
		if err != nil {
			return err
		}
		if len(bb) == 0 {
			// Retained bars are keyed by broker asset ID; resolve the
			// symbol and rebind the copies to the symbol for the input
			// (incubation sources bind bars by symbol).
			uuid, rerr := resolveAssetID(ctx, creds, asset)
			if rerr != nil {
				return missed("retained_bars_missing:" + asset)
			}
			bb, err = store.DailyBarsAsOf(ctx, uuid, decidedAt)
			if err != nil {
				return err
			}
			if len(bb) == 0 {
				return missed("retained_bars_missing:" + asset)
			}
			rebound := make([]storage.DailyBar, len(bb))
			for i, b := range bb {
				b.AssetID = asset
				rebound[i] = b
			}
			bb = rebound
		}
		bars[asset] = bb
		return nil
	}
	for _, asset := range tmpl.Assets {
		if err := loadBars(asset); err != nil {
			return err
		}
	}
	if _, ok := bars[benchSymbol]; !ok {
		if err := loadBars(benchSymbol); err != nil {
			return err
		}
	}

	quotes, err := fetchQualQuotes(ctx, readClient, tmpl.Assets, benchSymbol, decidedAt)
	if err != nil {
		return missed(err.Error())
	}
	executeAt := time.Now().UTC()
	if !executeAt.After(decidedAt) {
		executeAt = decidedAt.Add(time.Second)
	}

	// Benchmark index from retained adjusted bars, scaled by the live quote.
	benchIndex, err := qualBenchmarkIndex(benchSymbol, bars[benchSymbol], quotes[benchSymbol])
	if err != nil {
		return missed("benchmark_index: " + err.Error())
	}

	cost, err := executioncost.FromDeclaration(gate.Declaration.BaseCost, false)
	if err != nil {
		return err
	}
	_, slip, err := cost.Parse()
	if err != nil {
		return err
	}
	limits := map[string]string{}
	fees := map[string]string{}
	for asset, q := range quotes {
		bid, _ := new(big.Rat).SetString(q.Bid)
		ask, _ := new(big.Rat).SetString(q.Ask)
		mid := new(big.Rat).Quo(new(big.Rat).Add(bid, ask), big.NewRat(2, 1))
		price := new(big.Rat).Mul(mid, new(big.Rat).Add(big.NewRat(1, 1), slip))
		limits[asset] = alpaca.StockLimit(price, true).FloatString(4)
		fees[asset] = *orderFee
	}

	input, err := service.AssembleQualificationCycle(plan.Plan.ID, decl.Declaration.Benchmark.StrategyID, tmpl, service.QualCycleData{
		Bars:            bars,
		Actions:         map[string][]marketdata.CorporateAction{},
		Quotes:          quotes,
		Calendar:        calendar,
		BenchmarkSymbol: benchSymbol,
		BenchmarkIndex:  benchIndex,
		Limits:          limits,
		Fees:            fees,
	}, decidedAt, executeAt)
	if err != nil {
		return missed("assemble: " + err.Error())
	}
	req, err := service.IncubationRequestFromInput(input)
	if err != nil {
		return err
	}
	trader, err := alpaca.NewPaperTrader(creds, *accountID, brokerJournal)
	if err != nil {
		return err
	}
	runner := service.IncubationRunner{Store: store, Broker: trader, BookID: decl.Declaration.BookID}
	result, err := runner.Run(ctx, req)
	if err != nil {
		record("failed", err.Error(), req.ID, 0)
		return err
	}
	record("collected", "", req.ID, len(result.Orders))
	_, err = fmt.Fprintf(out, "qual-collect cycle %s collected: %d orders (credit=%v)\n", req.ID, len(result.Orders), result.QualificationCredit)
	return err
}

// fetchQualQuotes fetches latest quotes, retrying once if every quote
// predates the decision clock (quotes must occur after it).
func fetchQualQuotes(ctx context.Context, client *alpaca.Client, assets []string, benchSymbol string, decidedAt time.Time) (map[string]account.IncubationQuote, error) {
	symbols := append(slices.Clone(assets), benchSymbol)
	symbols = slices.Compact(symbols)
	for attempt := 0; attempt < 2; attempt++ {
		resp, err := client.Fetch(ctx, alpaca.Query{Capability: "latest_quotes", Symbols: symbols})
		if err != nil {
			return nil, fmt.Errorf("latest_quotes: %w", err)
		}
		quotes, err := parseQualQuotes(resp.Original, resp.ReceivedAt)
		if err != nil {
			return nil, err
		}
		stale := false
		for _, sym := range symbols {
			q, ok := quotes[sym]
			if !ok || !q.OccurredAt.After(decidedAt) {
				stale = true
			}
		}
		if !stale {
			return quotes, nil
		}
		if attempt == 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(1100 * time.Millisecond):
			}
		}
	}
	return nil, fmt.Errorf("stale_quote")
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

// qualBenchmarkIndex computes the benchmark index from retained adjusted
// bars (total-return series), scaled from the last retained close to the
// live quote mid. Corporate actions are applied by marketdata.Adjust when
// the caller supplies them; the collector currently passes none, so the
// index is price-return based — documented in the runbook.
func qualBenchmarkIndex(symbol string, bars []storage.DailyBar, live account.IncubationQuote) (string, error) {
	if len(bars) == 0 {
		return "", errors.New("no retained bars")
	}
	series, err := marketdata.Adjust(symbol, bars, nil, live.OccurredAt)
	if err != nil {
		return "", err
	}
	if len(series.Bars) == 0 {
		return "", errors.New("no adjusted bars")
	}
	last := series.Bars[len(series.Bars)-1]
	base := last.TotalReturn
	if base == "" {
		base = last.Close
	}
	baseRat, ok := new(big.Rat).SetString(base)
	lastClose, cok := new(big.Rat).SetString(last.Raw.Close)
	bid, bok := new(big.Rat).SetString(live.Bid)
	ask, aok := new(big.Rat).SetString(live.Ask)
	if !ok || !cok || !bok || !aok || lastClose.Sign() <= 0 {
		return "", errors.New("benchmark index inputs invalid")
	}
	mid := new(big.Rat).Quo(new(big.Rat).Add(bid, ask), big.NewRat(2, 1))
	index := new(big.Rat).Mul(baseRat, new(big.Rat).Quo(mid, lastClose))
	return index.FloatString(9), nil
}

// resolveAssetID maps a symbol to its Alpaca asset ID via the paper assets
// endpoint, using the same credentials as the collector.
func resolveAssetID(ctx context.Context, creds alpaca.PaperCredentials, symbol string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://paper-api.alpaca.markets/v2/assets/"+symbol, nil)
	if err != nil {
		return "", err
	}
	if creds.OAuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+creds.OAuthToken)
	} else {
		req.Header.Set("APCA-API-KEY-ID", creds.Key)
		req.Header.Set("APCA-API-SECRET-KEY", creds.Secret)
	}
	resp, err := http.DefaultClient.Do(req)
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
