// Command gatecheck records honest base-library gate decisions on retained real
// SPY prices. Historical availability/membership in this accounting fixture is
// synthetic: every decision fails those checks and grants no incubation budget.
package main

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
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/library"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
)

func run() (err error) {
	input := flag.String("input", "", "retained spycheck normalized input")
	expected := flag.String("sha256", "", "reviewed normalized input SHA-256")
	database := flag.String("database-env", "MANTIK_GATECHECK_DATABASE_URL", "fresh disposable PostgreSQL URL environment variable")
	prefix := flag.String("prefix", "", "unique experiment identity")
	flag.Parse()
	if *input == "" || *prefix == "" || os.Getenv(*database) == "" || len(*expected) != 64 || flag.NArg() != 0 {
		return errors.New("gatecheck requires input, sha256, prefix and disposable database environment")
	}
	f, e := os.Open(*input)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	raw, e := io.ReadAll(io.LimitReader(f, (32<<20)+1))
	if e != nil {
		return e
	}
	h := sha256.Sum256(raw)
	digest := hex.EncodeToString(h[:])
	if len(raw) > 32<<20 || digest != *expected {
		return errors.New("gatecheck input hash/size differs")
	}
	var in struct {
		AssetID  string                       `json:"asset_id"`
		AsOf     time.Time                    `json:"as_of"`
		Raw      []storage.DailyBar           `json:"raw"`
		Actions  []marketdata.CorporateAction `json:"actions"`
		Calendar []string                     `json:"calendar"`
	}
	if e = json.Unmarshal(raw, &in); e != nil {
		return e
	}
	series, e := marketdata.Adjust(in.AssetID, in.Raw, in.Actions, in.AsOf)
	if e != nil {
		return e
	}
	if len(series.Bars) < 520 {
		return errors.New("gatecheck needs 520 complete retained sessions")
	}
	// Keep observed input clocks in the original hashed file. This separate replay
	// fixture explicitly assigns synthetic historical clocks, never qualification.
	bars := append([]marketdata.AdjustedBar(nil), series.Bars[len(series.Bars)-520:]...)
	dates := []string{}
	for i := range bars {
		day, e := time.Parse(time.DateOnly, bars[i].Date)
		if e != nil {
			return e
		}
		known := day.Add(21 * time.Hour)
		bars[i].Raw.PublishedAt, bars[i].Raw.ObservedAt, bars[i].Raw.AvailableAt = known, known, known
		dates = append(dates, bars[i].Date)
	}
	cash, spy, e := backtest.GateReferences(bars, "retained-SPY-adjusted-close", digest, nil)
	if e != nil {
		return e
	}
	start, e := time.Parse(time.DateOnly, dates[0])
	if e != nil {
		return e
	}
	// The input carries no retained provider pages, so action coverage is
	// computed as incomplete rather than asserted.
	_, actionCoverage, e := backtest.GateActions(dates, map[string][]string{in.AssetID: {"SPY"}}, nil, in.AsOf)
	if e != nil {
		return e
	}
	src := backtest.GateSource{Series: map[string][]marketdata.AdjustedBar{in.AssetID: bars}, Symbols: map[string]string{in.AssetID: "SPY"}, Members: []string{in.AssetID}, Reference: start.Add(-time.Hour)}
	ctx := context.Background()
	store, e := storage.OpenPostgres(ctx, os.Getenv(*database))
	if e != nil {
		return e
	}
	defer store.Close()
	reports := []strategygate.Record{}
	families := map[string][]strategytrial.Record{}
	for _, kind := range []string{library.Trend, library.Momentum, library.Reversal, library.LowVol} {
		d := strategygate.Declaration{EngineVersion: engine.Version, Account: "cash", ID: *prefix + "-" + kind, Family: "base-" + kind, ExperimentID: *prefix + "-" + kind, BaseCandidate: "base", Balance: "2000", Policy: "backtest-gate-v1", Benchmark: "spy", Calendar: dates, Train: 300, Test: 100, Purge: 5, Embargo: 5, Cash: cash, SPY: spy, DataSHA256: digest, Coverage: actionCoverage.Complete, Availability: false}
		d.Assets = []string{in.AssetID}
		d.SettlementCalendar = "us-equity-t1-v1"
		d.BaseCost = []byte(`{"version":"base-v1","fee_bps":"1","slippage_bps":"5"}`)
		d.StressCost = []byte(`{"version":"stress-v1","fee_bps":"2","slippage_bps":"10"}`)
		cs := []backtest.Candidate{}
		for i, gross := range []float64{.7, .63, .77} {
			cfg := library.Default(kind)
			cfg.Gross = gross
			name := "base"
			if i > 0 {
				name = fmt.Sprintf("neighbour%d", i)
			}
			plan := backtest.TradeabilityPlan{Account: account.Cash, Requirements: []backtest.TradeRequirement{{Asset: in.AssetID, Quantity: "1", Price: bars[0].Close, Fee: "1"}}, FixedReserve: "0", MaximumCents: 100000000, MarksAt: time.Now().UTC()}
			c, variant, e := backtest.GateCandidate(name, func() (strategy.Strategy, error) { return library.New(cfg) }, plan)
			if e != nil {
				return e
			}
			if i == 0 {
				d.Spec = variant.Spec
				if d.StrategyID, e = c.Spec.ID(); e != nil {
					return e
				}
			}
			cs = append(cs, c)
			d.Candidates = append(d.Candidates, variant)
		}
		if _, e = backtest.DeclareGate(ctx, store, d); e != nil {
			return e
		}
		_, runErr := backtest.RunGateTrials(ctx, store, d, src, nil, cs, "historical_market_unqualified")
		if runErr != nil {
			fmt.Fprintln(os.Stderr, "retained experiment has failed attempts for", kind)
		}
		r, e := backtest.EvaluateGate(ctx, store, d.ID)
		if e != nil {
			return e
		}
		reports = append(reports, r)
		records, e := store.StrategyTrials(ctx, d.Family)
		if e != nil {
			return e
		}
		familyHash, e := strategygate.Hash(records)
		if e != nil {
			return e
		}
		if familyHash != r.Decision.FamilySHA256 {
			return errors.New("exported trial evidence differs from gate snapshot")
		}
		families[d.Family] = records
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		InputSHA256, Boundary string
		Reports               []strategygate.Record
		Families              map[string][]strategytrial.Record
	}{digest, "real retained SPY prices; synthetic historical clocks and one-ETF membership; no coverage/availability qualification", reports, families})
}
func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
