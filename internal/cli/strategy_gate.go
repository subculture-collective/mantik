package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

func gateFlags(name string, errOut io.Writer) (*flag.FlagSet, *string, *string) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(errOut)
	db := fs.String("database-env", "", "required environment variable holding the explicit PostgreSQL URL")
	id := fs.String("id", "", "immutable gate or book identifier")
	return fs, db, id
}

func runStrategyGate(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs, db, id := gateFlags("strategy-gate", errOut)
	action := fs.String("action", "show", "declare, walk-forward, evaluate or show")
	input := fs.String("input", "", "predeclared experiment JSON for declare or walk-forward")
	barsDB := fs.String("bars-database-env", "", "walk-forward only: environment variable holding the retained backfill PostgreSQL URL (default: database-env)")
	actionsJournal := fs.String("actions-journal", "", "walk-forward only: existing Alpaca journal holding the retained corporate-action pages")
	if e := fs.Parse(args); e != nil {
		if errors.Is(e, flag.ErrHelp) {
			return nil
		}
		return e
	}
	if fs.NArg() != 0 || os.Getenv(*db) == "" || *barsDB != "" && (*action != "walk-forward" || os.Getenv(*barsDB) == "") || (*actionsJournal != "") != (*action == "walk-forward") {
		return errors.New("strategy-gate requires an explicit database environment and flags only")
	}
	s, e := storage.OpenPostgres(ctx, os.Getenv(*db))
	if e != nil {
		return e
	}
	defer s.Close()
	var r strategygate.Record
	switch *action {
	case "walk-forward":
		var g backtest.WalkForwardGate
		if e = readGateJSON(*input, &g, 4<<20); e != nil {
			return e
		}
		if *id != "" && *id != g.ID {
			return errors.New("gate ID differs from input")
		}
		var bars gateData = s
		if *barsDB != "" {
			b, e := storage.OpenPostgres(ctx, os.Getenv(*barsDB))
			if e != nil {
				return e
			}
			defer b.Close()
			bars = b
		}
		journal, e := alpaca.OpenExistingJournal(*actionsJournal)
		if e != nil {
			return e
		}
		defer func() { _ = journal.Close() }()
		pages, e := journal.CorporateActionSnapshots(g.AsOf)
		if e != nil {
			return e
		}
		report, runErr := gateWalkForward(ctx, s, bars, pages, g)
		if report.Gate.Declaration.ID == "" {
			return runErr
		}
		return errors.Join(emit(out, report), runErr)
	case "declare":
		var d strategygate.Declaration
		if e = readGateJSON(*input, &d, 2<<20); e != nil {
			return e
		}
		if *id != "" && *id != d.ID {
			return errors.New("gate ID differs from input")
		}
		// A v3 benchmark and cash series are built from retained bars and
		// rates, never typed in, so only a programme run may declare one.
		if d.Policy == strategygate.PolicyV3 {
			return errors.New("backtest-gate-v3 gates are declared only by programme --action run")
		}
		r, e = backtest.DeclareGate(ctx, s, d)
	case "evaluate":
		r, e = backtest.EvaluateGate(ctx, s, *id)
	case "show":
		r, e = s.StrategyGate(ctx, *id)
	default:
		return errors.New("unknown strategy-gate action")
	}
	if e != nil {
		return e
	}
	return emit(out, r)
}

// walkForwardReport shows the declared gate, the computed source review and
// every attempt. It is not a decision; run --action evaluate afterwards.
type walkForwardReport struct {
	Gate     strategygate.Record
	Evidence backtest.GateEvidence
	Runs     int
	Failed   []string
}

// gateData is the retained backfill store: daily bars, Tiingo rows, cash
// rates and RTDSM vintages.
type gateData interface {
	marketdata.BarReader
	CashRatesAsOf(context.Context, string, time.Time) ([]storage.CashRate, error)
	TiingoDailyAsOf(context.Context, string, time.Time) ([]storage.TiingoDaily, error)
	backtest.RTDSMReader
}

// gateBars reads one asset's retained bars at asOf from the source the
// publication rule names: Tiingo rows for marketdata.TiingoEODDaily2015NY,
// Alpaca bars otherwise. Tiingo rows are returned too, for their actions.
func gateBars(ctx context.Context, bars gateData, rule, asset string, asOf time.Time) ([]storage.DailyBar, []storage.TiingoDaily, error) {
	if rule != marketdata.TiingoEODDaily2015NY {
		b, e := bars.DailyBarsAsOf(ctx, asset, asOf)
		return b, nil, e
	}
	rows, e := bars.TiingoDailyAsOf(ctx, asset, asOf)
	return marketdata.TiingoBars(rows), rows, e
}

// gateWalkForward reads the retained bars, corporate-action pages and cash
// rates as of the declared clock, refuses unless computed coverage,
// availability and the benchmark self-check pass, then declares the gate and
// registers every walk-forward attempt. It refuses an experiment that already
// has registered attempts, because a rerun would add starts to the family. It
// also refuses backtest-gate-v3: a hand-typed K and family would let a failed
// hypothesis be tested again at an easier level.
func gateWalkForward(ctx context.Context, store backtest.GateStore, bars gateData, pages []alpacarecord.CorporateActionSnapshot, g backtest.WalkForwardGate) (walkForwardReport, error) {
	if g.Policy == strategygate.PolicyV3 {
		return walkForwardReport{}, errors.New("backtest-gate-v3 gates run only from the programme registry: use programme --action run")
	}
	return gateWalkForwardClaimed(ctx, store, bars, pages, g, nil)
}

// gateWalkForwardClaimed is gateWalkForward with a claim that runs after the
// computed source review and rerun checks pass and before the gate is
// declared. A claim error stops the run with nothing declared.
func gateWalkForwardClaimed(ctx context.Context, store backtest.GateStore, bars gateData, pages []alpacarecord.CorporateActionSnapshot, g backtest.WalkForwardGate, claim func() error) (walkForwardReport, error) {
	var out walkForwardReport
	retained := map[string][]storage.DailyBar{}
	tiingo := map[string][]storage.TiingoDaily{}
	for _, asset := range g.GateAssets() {
		b, rows, e := gateBars(ctx, bars, g.PublicationRule, asset, g.AsOf)
		if e != nil {
			return out, e
		}
		retained[asset], tiingo[asset] = b, rows
	}
	rates := []storage.CashRate{}
	if g.CashSeries != "" {
		var e error
		if rates, e = bars.CashRatesAsOf(ctx, g.CashSeries, g.AsOf); e != nil {
			return out, e
		}
	}
	p, e := backtest.PrepareWalkForwardGate(ctx, g, retained, pages, rates, tiingo, bars)
	if e != nil {
		return out, e
	}
	if old, e := store.StrategyGate(ctx, g.ID); e == nil && old.Decision != nil {
		return out, errors.New("gate already has a decision")
	} else if e != nil && !errors.Is(e, strategygate.ErrNotFound) {
		return out, e
	}
	family, e := store.StrategyTrials(ctx, g.Family)
	if e != nil {
		return out, e
	}
	for _, t := range family {
		if strings.HasPrefix(t.Start.ID, g.ExperimentID+"-") {
			return out, errors.New("experiment already has registered attempts; evaluate it instead of rerunning")
		}
	}
	if claim != nil {
		if e = claim(); e != nil {
			return out, e
		}
	}
	if out.Gate, e = backtest.DeclareGate(ctx, store, p.Declaration); e != nil {
		return out, e
	}
	out.Evidence = p.Evidence
	x, runErr := backtest.RunGateTrials(ctx, store, p.Declaration, p.Source, &p.Cash, p.Candidates, "historical_market_unqualified")
	out.Runs = len(x.Runs)
	out.Failed = []string{}
	for _, r := range x.Runs {
		if r.Error != "" {
			out.Failed = append(out.Failed, r.TrialID)
		}
	}
	return out, runErr
}

func readGateJSON(path string, v any, limit int64) (err error) {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	info, e := f.Stat()
	if e != nil {
		return e
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return errors.New("input must be a bounded regular JSON file")
	}
	d := json.NewDecoder(io.LimitReader(f, limit+1))
	d.DisallowUnknownFields()
	if e = d.Decode(v); e != nil {
		return e
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}

func runCappedRisk(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs, db, id := gateFlags("capped-risk", errOut)
	action := fs.String("action", "show", "show or protective observe; owner controls require authenticated book")
	command := fs.String("command-id", "", "immutable protective observation ID (observe only)")
	_ = fs.String("strategy-id", "", "legacy flag; owner strategy controls now require book")
	clock := fs.String("at", "", "RFC3339 observation/control clock")
	marksFile := fs.String("marks", "", "reviewed current mark JSON, symbol to price")
	if e := fs.Parse(args); e != nil {
		if errors.Is(e, flag.ErrHelp) {
			return nil
		}
		return e
	}
	if *action != "show" && *action != "observe" {
		return errors.New("capped-risk refuses direct-database owner controls; use book with the configured owner MANTIK_API_TOKEN, explicit version and confirmation")
	}
	at, e := time.Parse(time.RFC3339, *clock)
	if e != nil || *id == "" || fs.NArg() != 0 || os.Getenv(*db) == "" {
		return errors.New("capped-risk requires id, at and explicit database environment")
	}
	s, e := storage.OpenPostgres(ctx, os.Getenv(*db))
	if e != nil {
		return e
	}
	defer s.Close()
	state, e := s.CappedBook(ctx, *id)
	if e != nil {
		return e
	}
	marks := map[string]string{}
	if *marksFile != "" {
		if e = readGateJSON(*marksFile, &marks, 1<<20); e != nil {
			return e
		}
	}
	if _, e = account.SnapshotCapped(state, marks, at); e != nil {
		return e
	}

	if *action == "observe" {
		if *command == "" {
			return errors.New("protective observation requires command-id")
		}
		state, e = s.ApplyCappedBook(ctx, *id, state.Version, account.BookCommand{ID: *command, Kind: "risk_observe", At: at, Marks: marks})
		if e != nil {
			return e
		}
	}
	snap, e := account.SnapshotCapped(state, marks, at)
	if e != nil {
		return e
	}
	return emit(out, snap)
}
