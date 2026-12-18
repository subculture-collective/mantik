package service

import (
	"context"
	"errors"
	"net/http"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial/admit"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
	"git.subcult.tv/subculture-collective/mantik/internal/theorycheck"
	"git.subcult.tv/subculture-collective/mantik/internal/theoryrecord"
)

// ForwardTrialRunListing is how many admission runs GET /v1/forward-trials
// returns, the latest first.
const ForwardTrialRunListing = 30

// ForwardTrialAdmissionStore holds what forward-trial admission reads and
// writes: leads, trials, the trial book, and the generated gate, forward
// declaration and assessment plan.
type ForwardTrialAdmissionStore interface {
	storage.ForwardTrialStore
	storage.TheoryRecordStore
	strategygate.Store
	forward.Store
	DeclareForwardAssessment(context.Context, forward.AssessmentPlan, func() time.Time) (forward.AssessmentPlanRecord, error)
	CappedBook(context.Context, string) (account.CappedState, error)
	StrategyTrials(context.Context, string) ([]strategytrial.Record, error)
}

// AdmitForwardTrials runs one day's forward-trial admission on a trial book
// (research loop step 4). start is the open of the next session, read from
// the calendar whose digest is calendarSHA256. A book admits at most one run
// a New York day: a second call returns the stored run and false.
//
// For each admitted lead it declares a forward-trial gate and records its
// forward_only decision, then declares the forward window and assessment
// plan, all before the window opens, and last records the run with its
// trials. A crash part way leaves unused records that a retry reuses or
// replaces; the trial counts only once its run is recorded.
func AdmitForwardTrials(ctx context.Context, store ForwardTrialAdmissionStore, book string, start time.Time, calendarSHA256 string, clock func() time.Time) (forwardtrial.Run, bool, error) {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	now := clock().UTC()
	id, err := forwardtrial.RunID(book, now)
	if err != nil {
		return forwardtrial.Run{}, false, err
	}
	if r, err := store.ForwardTrialRun(ctx, id); err == nil || !errors.Is(err, storage.ErrForwardTrialRunNotFound) {
		return r, false, err
	}
	if !start.After(now) {
		return forwardtrial.Run{}, false, errors.New("forward trial windows must open after admission")
	}
	state, err := store.CappedBook(ctx, book)
	if err != nil {
		return forwardtrial.Run{}, false, err
	}
	if state.Config.SharedParent != "" || state.Config.FundingMode != account.BalanceFunded || state.Config.Type != account.Cash {
		return forwardtrial.Run{}, false, forwardtrial.ErrBook
	}
	active, err := account.ActiveSleeves(state)
	if err != nil {
		return forwardtrial.Run{}, false, err
	}
	// A promoted trial sizes from the qualified share, not the trials' pool,
	// so it no longer takes one of the running trials' places. Its stocks
	// stay counted: the book's safety worker watches them.
	promoted, err := PromotedSleeves(state)
	if err != nil {
		return forwardtrial.Run{}, false, err
	}
	for sleeve := range promoted {
		delete(active, sleeve)
	}
	leads, err := store.TheoryLeads(ctx)
	if err != nil {
		return forwardtrial.Run{}, false, err
	}
	trials, err := store.ForwardTrials(ctx)
	if err != nil {
		return forwardtrial.Run{}, false, err
	}
	decisions, err := store.LastForwardTrialDecisions(ctx)
	if err != nil {
		return forwardtrial.Run{}, false, err
	}
	last := map[string]forwardtrial.Decision{}
	for _, d := range decisions {
		last[forwardtrial.Key(d.SetID, d.Number)] = d
	}
	repeats, err := leadRepeats(ctx, store, leads, trials)
	if err != nil {
		return forwardtrial.Run{}, false, err
	}
	sel := admit.Select(leads, trials, book, active, last, repeats, now)
	admitted := []forwardtrial.Trial{}
	for _, l := range sel.Admit {
		recs, err := admit.Build(l, book, id, start, now)
		if err != nil {
			return forwardtrial.Run{}, false, err
		}
		if err = declareForwardTrial(ctx, store, recs, clock); err != nil {
			return forwardtrial.Run{}, false, err
		}
		admitted = append(admitted, recs.Trial)
	}
	run := forwardtrial.Run{Schema: forwardtrial.RunSchema, ID: id, BookID: book, At: now, WindowStart: start.UTC(), CalendarSHA256: calendarSHA256,
		Leads: sel.Waiting, Running: sel.Running, Symbols: sel.Symbols, Decisions: sel.Decisions}
	return store.RecordForwardTrialRun(ctx, run, admitted)
}

// leadRepeats says, for each lead not yet admitted, why it repeats an earlier
// theory with the same rule on the same stocks (research loop step 6). Such a
// lead is skipped: its twin failed, or is already a lead or a trial.
func leadRepeats(ctx context.Context, store ForwardTrialAdmissionStore, leads []forwardtrial.Lead, trials []forwardtrial.Trial) (map[string]string, error) {
	admitted := map[string]bool{}
	for _, t := range trials {
		admitted[forwardtrial.Key(t.SetID, t.Number)] = true
	}
	prior := map[string][]theoryrecord.Record{}
	out := map[string]string{}
	for _, l := range leads {
		k := forwardtrial.Key(l.Check.SetID, l.Check.Number)
		rule, err := theorycheck.Rule(l.Theory)
		if admitted[k] || err != nil || len(l.Theory.Symbols) == 0 {
			continue
		}
		records, ok := prior[l.Theory.Symbols[0]]
		if !ok {
			if records, err = theoryrecord.Prior(ctx, store, l.Theory); err != nil {
				return nil, err
			}
			prior[l.Theory.Symbols[0]] = records
		}
		self := theoryrecord.Self(l.Check.SetID, l.Check.Number, l.Theory)
		if first, ok := theoryrecord.FirstBlocking(rule, records, func(r theoryrecord.Record) bool { return theoryrecord.Before(r, self) }); ok {
			out[k] = theoryrecord.RepeatReason(first)
		}
	}
	return out, nil
}

// declareForwardTrial writes a trial's gate, decision, window and plan. Each
// write is retry-safe and refuses a changed record.
func declareForwardTrial(ctx context.Context, store ForwardTrialAdmissionStore, recs admit.Records, clock func() time.Time) error {
	g, err := store.DeclareStrategyGate(ctx, recs.Gate)
	if err != nil {
		return err
	}
	family, err := store.StrategyTrials(ctx, recs.Gate.Family)
	if err != nil {
		return err
	}
	decision, err := admit.GateDecision(recs.Gate, family, g.DeclaredAt)
	if err != nil {
		return err
	}
	if _, err = store.RecordStrategyGate(ctx, decision); err != nil {
		return err
	}
	// The window is declared after its gate's decision, on this machine's
	// clock or the database's, whichever is later.
	at := func() time.Time {
		now := clock().UTC()
		if now.Before(decision.At) {
			return decision.At
		}
		return now
	}
	if _, err = store.DeclareForward(ctx, recs.Declaration, at); err != nil {
		return err
	}
	_, err = store.DeclareForwardAssessment(ctx, recs.Plan, at)
	return err
}

// forwardTrialRoutes reads forward trials and the admission log.
func forwardTrialRoutes(mux *http.ServeMux, store storage.Store) {
	s, ok := store.(storage.ForwardTrialStore)
	if !ok {
		return
	}
	mux.HandleFunc("GET /v1/forward-trials", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "query parameters are not supported"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*5*time.Second)
		defer cancel()
		trials, err := s.ForwardTrials(ctx)
		if err != nil {
			failed(w, err)
			return
		}
		runs, err := s.ForwardTrialRuns(ctx, ForwardTrialRunListing)
		if err != nil {
			failed(w, err)
			return
		}
		decisions, err := s.LastForwardTrialDecisions(ctx)
		if err != nil {
			failed(w, err)
			return
		}
		kalshiTrials := []forwardtrial.KalshiTrial{}
		if k, ok := store.(storage.KalshiForwardTrialStore); ok {
			if kalshiTrials, err = k.KalshiForwardTrials(ctx); err != nil {
				failed(w, err)
				return
			}
		}
		standings, err := KalshiTrialStandings(ctx, store, kalshiTrials)
		if err != nil {
			failed(w, err)
			return
		}
		programme := ForwardProgramme{Rule: forward.ProgrammeRule, Stock: len(trials), Kalshi: len(kalshiTrials), Total: len(trials) + len(kalshiTrials)}
		write(w, 200, ForwardTrialListing{Trials: trials, Runs: runs, Decisions: decisions, Books: ForwardTrialBooks(ctx, store, trials), KalshiTrials: kalshiTrials, KalshiStandings: standings, Programme: programme})
	})
}

// ForwardTrialListing is GET /v1/forward-trials: every stock trial, the
// latest admission runs, each lead's last decision, each trial book's
// sleeves, every Kalshi trial declaration and the programme they share.
type ForwardTrialListing struct {
	Trials       []forwardtrial.Trial        `json:"trials"`
	Runs         []forwardtrial.Run          `json:"runs"`
	Decisions    []forwardtrial.Decision     `json:"decisions"`
	Books        map[string]ForwardTrialBook `json:"books"`
	KalshiTrials []forwardtrial.KalshiTrial  `json:"kalshi_trials"`
	// KalshiStandings holds each concluded Kalshi trial's outcome, its
	// promotion and its promoted sleeve's latest review, by trial ID.
	KalshiStandings map[string]forwardtrial.KalshiStanding `json:"kalshi_standings"`
	Programme       ForwardProgramme                       `json:"programme"`
}

// KalshiTrialStandings reads the Kalshi trials' outcomes, their promoted
// sleeves and the sleeves' latest reviews. A store without Kalshi outcomes
// has none.
func KalshiTrialStandings(ctx context.Context, store any, trials []forwardtrial.KalshiTrial) (map[string]forwardtrial.KalshiStanding, error) {
	k, ok := store.(storage.KalshiTrialOutcomeStore)
	books, hasBooks := store.(storage.KalshiPaperBookStore)
	if !ok || !hasBooks || len(trials) == 0 {
		return map[string]forwardtrial.KalshiStanding{}, nil
	}
	outcomes, err := k.KalshiTrialOutcomes(ctx)
	if err != nil {
		return nil, err
	}
	reviews, err := k.KalshiSleeveReviews(ctx, "")
	if err != nil {
		return nil, err
	}
	// Only a book with a passed trial needs its sleeves read.
	open := map[string]bool{}
	for _, o := range outcomes {
		if o.Status != forwardtrial.KalshiStatusPassed {
			continue
		}
		if _, read := open[o.BookID]; read {
			continue
		}
		open[o.BookID] = true
		log, err := books.KalshiBookLog(ctx, o.BookID)
		if err != nil {
			return nil, err
		}
		for _, s := range log.Sleeves {
			open[o.BookID+"/"+s.ID] = true
		}
	}
	return forwardtrial.KalshiStandings(trials, outcomes, reviews, func(book, sleeve string) bool { return open[book+"/"+sleeve] }), nil
}

// ForwardProgramme is the forward programme now: K counts the stock and
// Kalshi trials together under Rule (owner decision, 2026-12-13), so the
// bar a trial must clear cannot be lowered for either venue.
type ForwardProgramme struct {
	Rule   string `json:"rule"`
	Total  int    `json:"total"`
	Stock  int    `json:"stock"`
	Kalshi int    `json:"kalshi"`
}

// ForwardTrialBook is a trial book's sleeve records, read when asked. A book
// that cannot be read says why instead.
type ForwardTrialBook struct {
	Sleeves map[string]account.SleeveRecord `json:"sleeves"`
	// Standings is each trial sleeve's concluded assessment and promotion.
	Standings   map[string]TrialStanding `json:"standings,omitempty"`
	ObservedAt  time.Time                `json:"observed_at"`
	Unavailable string                   `json:"unavailable,omitempty"`
}

// ForwardTrialBooks reads the sleeve records of every book that has a trial.
func ForwardTrialBooks(ctx context.Context, store any, trials []forwardtrial.Trial) map[string]ForwardTrialBook {
	out := map[string]ForwardTrialBook{}
	books, ok := store.(interface {
		CappedBook(context.Context, string) (account.CappedState, error)
	})
	for _, t := range trials {
		if _, done := out[t.BookID]; done {
			continue
		}
		b := ForwardTrialBook{Sleeves: map[string]account.SleeveRecord{}, ObservedAt: time.Now().UTC()}
		if !ok {
			b.Unavailable = "book_storage_unavailable"
			out[t.BookID] = b
			continue
		}
		state, err := books.CappedBook(ctx, t.BookID)
		if err == nil {
			b.Sleeves, err = account.SleeveRecords(state)
		}
		if err == nil {
			if b.Standings = TrialStandings(state); len(b.Standings) == 0 {
				b.Standings = nil
			}
		}
		if err != nil {
			b.Sleeves, b.Unavailable = map[string]account.SleeveRecord{}, "book_unavailable"
		}
		out[t.BookID] = b
	}
	return out
}
