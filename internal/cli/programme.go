package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/programme"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// programmeStore holds the gate, its trials and the programme's runs.
type programmeStore interface {
	backtest.GateStore
	storage.ProgrammeRunStore
}

// programmeView is the registry with its budget, its fixed header digest and,
// when a database is given, the runs recorded so far.
type programmeView struct {
	Registry programme.Registry     `json:"registry"`
	Header   string                 `json:"header_sha256"`
	Entries  map[string]string      `json:"entry_sha256"`
	Budget   programme.Budget       `json:"budget"`
	Runs     []storage.ProgrammeRun `json:"runs,omitempty"`
	Entry    *programme.Hypothesis  `json:"entry,omitempty"`
}

// programmeReport is one registered hypothesis's single run.
type programmeReport struct {
	Programme       string                 `json:"programme"`
	RegistryVersion int                    `json:"registry_version"`
	Hypothesis      string                 `json:"hypothesis"`
	EntrySHA256     string                 `json:"entry_sha256"`
	Run             storage.ProgrammeRun   `json:"run"`
	WalkForward     walkForwardReport      `json:"walk_forward"`
	Decision        *strategygate.Decision `json:"decision,omitempty"`
}

func runProgramme(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("programme", flag.ContinueOnError)
	fs.SetOutput(errOut)
	action := fs.String("action", "show", "show or run")
	prog := fs.String("programme", "k8-2026-12", "registered programme ("+strings.Join(programme.Programmes, ", ")+")")
	hypothesis := fs.String("hypothesis", "", "show only: one registered hypothesis")
	input := fs.String("input", "", "run only: run input JSON naming the hypothesis, window, read clock, asset IDs, balance and minimum plans")
	db := fs.String("database-env", "", "environment variable holding the explicit PostgreSQL URL (optional for show)")
	barsDB := fs.String("bars-database-env", "", "run only: environment variable holding the retained backfill PostgreSQL URL (default: database-env)")
	actionsJournal := fs.String("actions-journal", "", "run only: existing Alpaca journal holding the retained corporate-action pages")
	if e := fs.Parse(args); e != nil {
		if errors.Is(e, flag.ErrHelp) {
			return nil
		}
		return e
	}
	reg, e := programme.LoadProgramme(*prog)
	if e != nil {
		return e
	}
	run := *action == "run"
	if fs.NArg() != 0 || *action != "show" && !run || *db != "" && os.Getenv(*db) == "" || run && (*db == "" || *input == "" || *actionsJournal == "" || *hypothesis != "") || !run && (*input != "" || *barsDB != "" || *actionsJournal != "") || *barsDB != "" && os.Getenv(*barsDB) == "" {
		return errors.New("programme show takes an optional hypothesis and database; programme run requires input, an actions journal and an explicit database environment")
	}
	if !run {
		var s storage.ProgrammeRunStore
		if *db != "" {
			p, e := storage.OpenPostgres(ctx, os.Getenv(*db))
			if e != nil {
				return e
			}
			defer p.Close()
			s = p
		}
		v, e := showProgramme(ctx, s, reg, *hypothesis)
		if e != nil {
			return e
		}
		return emit(out, v)
	}
	var in programme.RunInput
	if e = readGateJSON(*input, &in, 1<<20); e != nil {
		return e
	}
	s, e := storage.OpenPostgres(ctx, os.Getenv(*db))
	if e != nil {
		return e
	}
	defer s.Close()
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
	pages, e := journal.CorporateActionSnapshots(in.AsOf)
	if e != nil {
		return e
	}
	report, runErr := programmeRun(ctx, s, bars, pages, reg, in)
	if report.Run.ClaimedAt.IsZero() {
		return runErr
	}
	return errors.Join(emit(out, report), runErr)
}

func showProgramme(ctx context.Context, s storage.ProgrammeRunStore, reg programme.Registry, hypothesis string) (programmeView, error) {
	v := programmeView{Registry: reg, Header: reg.Header(), Entries: map[string]string{}}
	for _, h := range reg.Hypotheses {
		v.Entries[h.Name] = h.Digest()
	}
	ran := []string{}
	if s != nil {
		runs, e := s.ProgrammeRuns(ctx, reg.Programme)
		if e != nil {
			return v, e
		}
		v.Runs = runs
		for _, r := range runs {
			ran = append(ran, r.Hypothesis)
		}
	}
	v.Budget = reg.Budget(ran)
	if hypothesis != "" {
		h, e := reg.Hypothesis(hypothesis)
		if e != nil {
			return v, e
		}
		v.Entry = &h
		v.Registry.Hypotheses = nil
	}
	return v, nil
}

// programmeRun turns a registered hypothesis into its gate, runs it once and
// records the result. It refuses before reading any bar when the hypothesis
// is spent, already ran or may not use historical data. The run is claimed
// after the computed source review passes and before the gate is declared;
// from then on the hypothesis has spent its slot, and a failed run or
// evaluation is recorded as an error outcome rather than retried.
func programmeRun(ctx context.Context, store programmeStore, bars gateData, pages []alpacarecord.CorporateActionSnapshot, reg programme.Registry, in programme.RunInput) (programmeReport, error) {
	out := programmeReport{Programme: reg.Programme, RegistryVersion: reg.Version, Hypothesis: in.Hypothesis}
	h, e := reg.Hypothesis(in.Hypothesis)
	if e != nil {
		return out, e
	}
	out.EntrySHA256 = h.Digest()
	if h.Gate == nil {
		return out, programme.HistoricalTest(h, programme.Window{})
	}
	w, e := h.Gate.Window(in.Window)
	if e != nil {
		return out, e
	}
	if e = programme.HistoricalTest(h, w); e != nil {
		return out, e
	}
	runs, e := store.ProgrammeRuns(ctx, reg.Programme)
	if e != nil {
		return out, e
	}
	for _, r := range runs {
		if r.Hypothesis == h.Name {
			return out, storage.ErrProgrammeRunExists
		}
	}
	retained := map[string][]storage.DailyBar{}
	for _, s := range h.Symbols() {
		id := in.AssetIDs[s]
		if id == "" {
			return out, errors.New("run input must map every registered symbol to a retained asset ID")
		}
		if retained[id], _, e = gateBars(ctx, bars, in.PublicationRule, id, in.AsOf); e != nil {
			return out, e
		}
	}
	g, e := programme.WalkForward(reg, h, in, retained)
	if e != nil {
		return out, e
	}
	claim := func() error {
		var e error
		out.Run, e = store.ClaimProgrammeRun(ctx, storage.ProgrammeRun{Programme: reg.Programme, Hypothesis: h.Name, RegistryVersion: reg.Version, EntrySHA256: out.EntrySHA256, Window: w.Name, GateID: g.ID, ClaimedAt: time.Now().UTC()})
		return e
	}
	var runErr error
	out.WalkForward, runErr = gateWalkForwardClaimed(ctx, store, bars, pages, g, claim)
	if out.Run.ClaimedAt.IsZero() {
		return out, runErr
	}
	outcome := storage.ProgrammeOutcome{Status: "error"}
	if runErr == nil {
		var r strategygate.Record
		if r, runErr = backtest.EvaluateGate(ctx, store, g.ID); runErr == nil {
			out.Decision = r.Decision
			outcome.Status = r.Decision.Status
		}
	}
	if runErr != nil {
		outcome.Error = runErr.Error()
		if len(outcome.Error) > 4096 {
			outcome.Error = outcome.Error[:4096]
		}
	}
	outcome.FinishedAt = time.Now().UTC()
	finished, e := store.FinishProgrammeRun(ctx, reg.Programme, h.Name, outcome)
	if e == nil {
		out.Run = finished
	}
	return out, errors.Join(runErr, e)
}
