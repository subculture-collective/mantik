package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// alpacaBarsFrom is where retained Alpaca bars, and so the Alpaca
// cross-check, begin.
const alpacaBarsFrom = "2016-01-01"

// coverageAsset is one asset's per-source coverage. Its cross-checks carry
// every disagreement with both values, so the full report is private.
type coverageAsset struct {
	Symbol  string                   `json:"symbol"`
	AssetID string                   `json:"asset_id"`
	Tiingo  tiingoCoverage           `json:"tiingo"`
	Actions strategygate.AssetAction `json:"actions"`
	DoltHub marketdata.CrossCheck    `json:"dolthub"`
	Alpaca  marketdata.CrossCheck    `json:"alpaca"`
}

// tiingoCoverage counts one asset's Tiingo rows against the calendar.
type tiingoCoverage struct {
	Rows         int    `json:"rows"`
	First        string `json:"first"`
	Last         string `json:"last"`
	Missing      int    `json:"missing_sessions"`
	OffCalendar  int    `json:"off_calendar_rows"`
	SingleSource int    `json:"single_source_rows"`
	Corrections  int    `json:"corrections"`
	Dividends    int    `json:"dividends"`
	Splits       int    `json:"splits"`
}

// coverageReport is the per-source coverage of the Tiingo backfill.
type coverageReport struct {
	PublicationRule   string          `json:"publication_rule"`
	CrossCheck        string          `json:"cross_check"`
	CloseTolerance    string          `json:"close_tolerance"`
	DividendTolerance string          `json:"dividend_tolerance"`
	PayDateRule       string          `json:"pay_date_rule"`
	AsOf              time.Time       `json:"as_of"`
	Sessions          int             `json:"sessions"`
	First             string          `json:"first"`
	Last              string          `json:"last"`
	SingleSourceUntil string          `json:"single_source_before"`
	ActionsComplete   bool            `json:"actions_complete"`
	Assets            []coverageAsset `json:"assets"`
}

// runBarsCoverage reports, per source, how retained Tiingo rows cover the
// declared calendar and how they agree with DoltHub (from 2011) and retained
// Alpaca bars and actions (from 2016). It runs no strategy, gate or backtest
// and computes no return. Standard output carries counts and dates only; the
// report file, which holds every disagreement with its values, must be new and
// is written mode 0600.
func runBarsCoverage(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("bars-coverage", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var database, assetsPath, calendarPath, asOfText, journalPath, doltDir, reportPath string
	fs.StringVar(&database, "database-url", "", "explicit isolated PostgreSQL URL holding the Tiingo rows and Alpaca bars (required)")
	fs.StringVar(&assetsPath, "assets", "", "JSON array of reviewed symbol/asset_id bindings")
	fs.StringVar(&calendarPath, "calendar", "", "JSON array of declared exchange session dates")
	fs.StringVar(&asOfText, "as-of", "", "RFC3339 read clock")
	fs.StringVar(&journalPath, "actions-journal", "", "existing Alpaca journal holding the retained corporate-action pages")
	fs.StringVar(&doltDir, "dolthub-dir", "", "private directory of retained DoltHub responses; missing ones are fetched")
	fs.StringVar(&reportPath, "report", "", "new private file for the full report")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	asOf, err := time.Parse(time.RFC3339, asOfText)
	if fs.NArg() != 0 || database == "" || assetsPath == "" || calendarPath == "" || err != nil || journalPath == "" || doltDir == "" || reportPath == "" {
		return errors.New("bars-coverage requires database-url, assets, calendar, as-of, actions-journal, dolthub-dir and report")
	}
	if info, err := os.Stat(doltDir); err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return errors.New("dolthub-dir must be an existing private directory (mode 0700)")
	}
	if _, err := os.Lstat(reportPath); !errors.Is(err, os.ErrNotExist) {
		return errors.New("report must be a new file")
	}
	var assets []marketdata.BackfillAsset
	if err := readPaperJSON(assetsPath, &assets, false); err != nil {
		return err
	}
	var calendar []string
	if err := readGateJSON(calendarPath, &calendar, 1<<20); err != nil {
		return err
	}
	journal, err := alpaca.OpenExistingJournal(journalPath)
	if err != nil {
		return err
	}
	defer func() { _ = journal.Close() }()
	pages, err := journal.CorporateActionSnapshots(asOf)
	if err != nil {
		return err
	}
	store, err := storage.OpenPostgres(ctx, database)
	if err != nil {
		return err
	}
	defer store.Close()
	dolt := doltHubCache{dir: doltDir, client: marketdata.DoltHub{}}
	report, err := barsCoverage(ctx, store, dolt.query, assets, calendar, pages, asOf)
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(report, "", " ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(reportPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(append(raw, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return emit(out, coverageSummary(report))
}

// doltQuery returns the exact response to one named DoltHub query.
type doltQuery func(ctx context.Context, name, sql string) ([]byte, error)

// coverageStore is what the coverage report reads.
type coverageStore interface {
	marketdata.BarReader
	TiingoDailyAsOf(context.Context, string, time.Time) ([]storage.TiingoDaily, error)
}

func barsCoverage(ctx context.Context, store coverageStore, dolt doltQuery, assets []marketdata.BackfillAsset, calendar []string, pages []alpacarecord.CorporateActionSnapshot, asOf time.Time) (coverageReport, error) {
	report := coverageReport{PublicationRule: marketdata.TiingoEODDaily2015NY, CrossCheck: marketdata.TiingoCrossCheck, CloseTolerance: marketdata.CloseTolerance, DividendTolerance: marketdata.DividendTolerance,
		PayDateRule: backtest.PayDateRuleMedianLag, AsOf: asOf.UTC(), Sessions: len(calendar), SingleSourceUntil: storage.TiingoSecondSourceFrom, Assets: []coverageAsset{}}
	if len(calendar) == 0 || len(assets) == 0 {
		return report, errors.New("coverage requires a calendar and assets")
	}
	report.First, report.Last = calendar[0], calendar[len(calendar)-1]
	sessions := map[string]bool{}
	for _, d := range calendar {
		sessions[d] = true
	}
	rows, symbols := map[string][]storage.TiingoDaily{}, map[string][]string{}
	for _, a := range assets {
		r, err := store.TiingoDailyAsOf(ctx, a.AssetID, asOf)
		if err != nil {
			return report, err
		}
		rows[a.AssetID], symbols[a.AssetID] = r, []string{a.Symbol}
	}
	_, actions, err := backtest.TiingoGateActions(calendar, rows, symbols, pages, asOf)
	if err != nil {
		return report, err
	}
	report.ActionsComplete = actions.Complete
	alpacaCalendar := []string{}
	for _, d := range calendar {
		if d >= alpacaBarsFrom {
			alpacaCalendar = append(alpacaCalendar, d)
		}
	}
	var alpacaActions map[string][]marketdata.CorporateAction
	if len(alpacaCalendar) > 0 {
		if alpacaActions, _, err = backtest.GateActions(alpacaCalendar, symbols, pages, asOf); err != nil {
			return report, err
		}
	}
	doltFrom := max(report.First, storage.TiingoSecondSourceFrom)
	doltCloses := map[string]map[string]string{}
	if doltFrom <= report.Last {
		tickers := []string{}
		for _, a := range assets {
			if !marketdata.ValidDoltHubSymbol(a.Symbol) {
				return report, errors.New("invalid DoltHub symbol")
			}
			tickers = append(tickers, a.Symbol)
		}
		slices.Sort(tickers)
		// Every weekday, not only calendar sessions, so a DoltHub row on a
		// day the market was closed is found too.
		weekdays := []string{}
		start, _ := time.Parse(time.DateOnly, doltFrom)
		for d := start; d.Format(time.DateOnly) <= report.Last; d = d.AddDate(0, 0, 1) {
			if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
				weekdays = append(weekdays, d.Format(time.DateOnly))
			}
		}
		for chunk := range slices.Chunk(weekdays, 20) {
			body, err := dolt(ctx, "close-"+chunk[0]+"-"+chunk[len(chunk)-1], marketdata.DoltHubCloseQuery(tickers, chunk))
			if err != nil {
				return report, err
			}
			got, err := marketdata.ParseDoltHubCloses(body)
			if err != nil {
				return report, err
			}
			for s, closes := range got {
				if doltCloses[s] == nil {
					doltCloses[s] = map[string]string{}
				}
				for d, c := range closes {
					doltCloses[s][d] = c
				}
			}
		}
	}
	for _, a := range assets {
		entry := coverageAsset{Symbol: a.Symbol, AssetID: a.AssetID}
		for _, x := range actions.Assets {
			if x.Asset == a.AssetID {
				entry.Actions = x
			}
		}
		t := &entry.Tiingo
		have := map[string]bool{}
		for _, r := range rows[a.AssetID] {
			if r.Date < report.First || r.Date > report.Last {
				continue
			}
			have[r.Date] = true
			t.Rows++
			if t.First == "" {
				t.First = r.Date
			}
			t.Last = r.Date
			if !sessions[r.Date] {
				t.OffCalendar++
			}
			if r.SingleSource {
				t.SingleSource++
			}
			if r.Revision > 1 {
				t.Corrections++
			}
			if r.DivCash != "0" {
				t.Dividends++
			}
			if r.SplitFactor != "1" {
				t.Splits++
			}
		}
		for _, d := range calendar {
			if !have[d] {
				t.Missing++
			}
		}
		if doltFrom <= report.Last {
			closes := doltCloses[a.Symbol]
			body, err := dolt(ctx, "dividend-"+a.Symbol+"-"+doltFrom+"-"+report.Last, marketdata.DoltHubDividendQuery(a.Symbol, doltFrom, report.Last))
			if err != nil {
				return report, err
			}
			dividends, err := marketdata.ParseDoltHub(body, "ex_date", "amount")
			if err != nil {
				return report, err
			}
			if entry.DoltHub, err = marketdata.CompareTiingo("dolthub", calendar, doltFrom, report.Last, rows[a.AssetID], closes, dividends); err != nil {
				return report, err
			}
		}
		if len(alpacaCalendar) > 0 {
			bars, err := store.DailyBarsAsOf(ctx, a.AssetID, asOf)
			if err != nil {
				return report, err
			}
			closes, dividends := map[string]string{}, map[string]string{}
			for _, b := range bars {
				closes[b.Date] = b.Close
			}
			for _, x := range alpacaActions[a.AssetID] {
				if x.Kind == "cash_dividend" {
					// Two records on one ex-date would collapse here; the
					// action review lists both by source ID.
					dividends[x.ExDate] = x.Amount
				}
			}
			if entry.Alpaca, err = marketdata.CompareTiingo("alpaca", calendar, alpacaCalendar[0], report.Last, rows[a.AssetID], closes, dividends); err != nil {
				return report, err
			}
		}
		report.Assets = append(report.Assets, entry)
	}
	return report, nil
}

// coverageSummary drops every value from the report: disagreements become
// counts, and the action review keeps its counts and pay lag.
func coverageSummary(r coverageReport) any {
	type check struct {
		From, To                                                        string
		Sessions, Compared, Equal, Within, Over                         int
		MissingSecond, MissingTiingo, SecondOffCalendar                 int
		TiingoDividends, SecondDividends, Matched, AmountOver           int
		TiingoOnlyDividends, SecondOnlyDividends, DisagreementsRetained int
	}
	summarize := func(c marketdata.CrossCheck) check {
		return check{c.From, c.To, c.Sessions, c.Compared, c.Equal, c.WithinTolerance, c.OverTolerance, c.MissingSecond, c.MissingTiingo, c.SecondOffCalendar,
			c.TiingoDividends, c.SecondDividends, c.DividendsMatched, c.DividendAmountOver, c.TiingoOnlyDividends, c.SecondOnlyDividends, c.DisagreementCount()}
	}
	type actions struct {
		Dividends, Splits, Uncovered, Refused, Excluded, Assumed, RuleClocks int
		PayLag                                                               *strategygate.PayLag
	}
	type asset struct {
		Symbol  string
		Tiingo  tiingoCoverage
		Actions actions
		DoltHub check
		Alpaca  check
	}
	out := struct {
		PublicationRule, CrossCheck, CloseTolerance, DividendTolerance, PayDateRule string
		AsOf                                                                        time.Time
		Sessions                                                                    int
		First, Last, SingleSourceBefore                                             string
		ActionsComplete                                                             bool
		Assets                                                                      []asset
	}{r.PublicationRule, r.CrossCheck, r.CloseTolerance, r.DividendTolerance, r.PayDateRule, r.AsOf, r.Sessions, r.First, r.Last, r.SingleSourceUntil, r.ActionsComplete, nil}
	for _, a := range r.Assets {
		x := a.Actions
		out.Assets = append(out.Assets, asset{a.Symbol, a.Tiingo, actions{x.Dividends, x.Splits, len(x.Uncovered), len(x.Refused), len(x.Excluded), len(x.Assumed), x.RuleClocks, x.PayLag}, summarize(a.DoltHub), summarize(a.Alpaca)})
	}
	return out
}

// doltHubCache keeps each DoltHub response as a private file and fetches a
// query only when its file is missing. A receipt beside it records the query,
// receipt time and SHA-256.
type doltHubCache struct {
	dir     string
	client  marketdata.DoltHub
	fetched int
}

func (c *doltHubCache) query(ctx context.Context, name, sql string) ([]byte, error) {
	path := filepath.Join(c.dir, name+".json")
	if body, err := os.ReadFile(path); err == nil {
		if _, err := marketdata.ParseDoltHub(body, "", ""); err != nil {
			return nil, fmt.Errorf("retained DoltHub response %s: %w", name, err)
		}
		return body, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if c.fetched > 0 {
		// The public API publishes no limit; stay polite.
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	c.fetched++
	var body []byte
	var err error
	// The API sometimes stops a query at its deadline; try three times.
	for attempt := range 3 {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(5 * time.Second):
			}
		}
		if body, err = c.client.Query(ctx, sql); err == nil {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("DoltHub %s: %w", name, err)
	}
	sum := sha256.Sum256(body)
	receipt, _ := json.Marshal(map[string]any{"query": sql, "received_at": time.Now().UTC(), "sha256": hex.EncodeToString(sum[:])})
	for _, f := range []struct {
		path string
		data []byte
	}{{path, body}, {filepath.Join(c.dir, name+".receipt.json"), receipt}} {
		w, err := os.OpenFile(f.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		if _, err = w.Write(f.data); err != nil {
			_ = w.Close()
			return nil, err
		}
		if err = w.Close(); err != nil {
			return nil, err
		}
	}
	return body, nil
}
