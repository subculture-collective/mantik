package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// KalshiTrialAdmissionStore holds what Kalshi forward-trial admission reads
// and writes: the Kalshi trials and history checks, the stock trials that
// share the programme, and the paper book.
type KalshiTrialAdmissionStore interface {
	storage.KalshiForwardTrialStore
	ForwardTrials(context.Context) ([]forwardtrial.Trial, error)
	kalshi.PaperBookStore
}

// AdmitKalshiForwardTrials admits Kalshi recipe versions to forward trials
// on one paper book (#410). It considers every recipe the cycle can run, in
// label order, and skips, with the reason, a recipe version that already has
// a trial, a recipe the history check can run whose latest concluded check
// is not a pass, any recipe once 8 Kalshi trials are running, and any recipe
// when the book cannot fund another $1,000 trial. A recipe that quotes only
// from a calibrated forecast is skipped until some bucket it may quote in
// holds the settled outcomes it needs (#423) and the forecast has beaten the
// market's price (kalshi.ForecastBeatsMarket), so its trial window does not
// open, and count towards K, while it cannot trade. A recipe the history
// check cannot run is admitted on its declaration alone.
//
// For each admitted recipe it records the declaration first and then opens
// the trial sleeve, so the declaration precedes the sleeve's first intent. A
// retry after a crash between the two opens the missing sleeve.
func AdmitKalshiForwardTrials(ctx context.Context, store KalshiTrialAdmissionStore, forecasts kalshi.PairedHistory, book string, recipes *kalshi.RecipeRegistry, clock func() time.Time) (forwardtrial.KalshiRun, error) {
	if recipes == nil {
		return forwardtrial.KalshiRun{}, errors.New("Kalshi trial admission needs a recipe registry")
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	now := clock().UTC()
	paper, err := kalshi.OpenPaperBook(ctx, store, book)
	if err != nil {
		return forwardtrial.KalshiRun{}, err
	}
	trials, err := store.KalshiForwardTrials(ctx)
	if err != nil {
		return forwardtrial.KalshiRun{}, err
	}
	run := forwardtrial.KalshiRun{Venue: forwardtrial.VenueKalshi, BookID: book, At: now, Decisions: []forwardtrial.KalshiDecision{}}
	open := map[string]bool{}
	for _, s := range paper.Sleeves() {
		open[s.ID] = true
	}
	trialled := map[string]bool{}
	for _, t := range trials {
		trialled[t.RecipeIdentity] = true
		if t.Running(now) {
			run.Running++
		}
		if t.BookID == book && !open[t.SleeveID] {
			if err = paper.OpenRecipeSleeve(t.SleeveID, storage.KalshiSleeveTrial, t.RecipeIdentity, t.BudgetMicros, now); err != nil {
				return forwardtrial.KalshiRun{}, err
			}
			run.Reopened = append(run.Reopened, t.ID)
		}
	}
	for _, label := range recipes.Labels() {
		recipe, identity, _ := recipes.LookupLabel(label)
		d := forwardtrial.KalshiDecision{RecipeIdentity: identity, RecipeLabel: label, Status: forwardtrial.Skipped}
		var check *storage.KalshiHistoryCheck
		switch {
		case trialled[identity]:
			d.Reason = forwardtrial.ReasonKalshiTrialled
		default:
			if check, d.Reason, err = kalshiLead(ctx, store, identity); err != nil {
				return forwardtrial.KalshiRun{}, err
			}
			if c, ok := recipe.(kalshi.CalibratedRecipe); ok && d.Reason == "" {
				if forecasts == nil {
					return forwardtrial.KalshiRun{}, errors.New("Kalshi trial admission needs the forecast history to admit " + label)
				}
				ready, err := kalshi.CalibrationReady(ctx, forecasts, c.CalibrationNeed(), now)
				if err != nil {
					return forwardtrial.KalshiRun{}, err
				}
				beats := false
				if ready {
					if beats, err = kalshi.ForecastBeatsMarket(ctx, forecasts, c.CalibrationNeed().ModelVersion, now); err != nil {
						return forwardtrial.KalshiRun{}, err
					}
				}
				switch {
				case !ready:
					d.Reason = forwardtrial.ReasonKalshiUncalibrated
				case !beats:
					d.Reason = forwardtrial.ReasonKalshiMarketBetter
				}
			}
			if d.Reason == "" && run.Running >= forwardtrial.KalshiMaxRunning {
				d.Reason = forwardtrial.ReasonKalshiFull
			}
			if d.Reason == "" && paper.Report().UnallocatedMicros < forwardtrial.KalshiBudgetMicros {
				d.Reason = forwardtrial.ReasonKalshiNoBudget
			}
		}
		if d.Reason != "" {
			run.Decisions = append(run.Decisions, d)
			continue
		}
		t, err := kalshiDeclaration(book, recipe.Spec(), identity, check, now)
		if err != nil {
			return forwardtrial.KalshiRun{}, err
		}
		if _, _, err = store.RecordKalshiForwardTrial(ctx, t); err != nil {
			return forwardtrial.KalshiRun{}, err
		}
		if err = paper.OpenRecipeSleeve(t.SleeveID, storage.KalshiSleeveTrial, identity, t.BudgetMicros, now); err != nil {
			return forwardtrial.KalshiRun{}, err
		}
		trialled[identity] = true
		run.Running++
		d.Status, d.TrialID, d.Reason = forwardtrial.Admitted, t.ID, forwardtrial.ReasonKalshiAdmitted
		if check != nil {
			d.HistoryCheckID, d.Reason = check.ID, forwardtrial.ReasonKalshiHistoryOK
		}
		run.Decisions = append(run.Decisions, d)
	}
	if err = paper.Save(ctx, store); err != nil {
		return forwardtrial.KalshiRun{}, err
	}
	if run.Programme, err = ProgrammeTotal(ctx, store); err != nil {
		return forwardtrial.KalshiRun{}, err
	}
	return run, nil
}

// kalshiLead says whether a recipe may be admitted on its history. A recipe
// the history check cannot run needs no lead. One it can run needs its
// latest concluded check (a run that failed concludes nothing) to have
// passed the filter; that check is returned.
func kalshiLead(ctx context.Context, store storage.KalshiForwardTrialStore, identity string) (*storage.KalshiHistoryCheck, string, error) {
	if _, err := kalshi.HistoryCheckRecipe(identity); err != nil {
		return nil, "", nil
	}
	checks, err := store.KalshiHistoryChecksFor(ctx, identity)
	if err != nil {
		return nil, "", err
	}
	for i := len(checks) - 1; i >= 0; i-- {
		switch checks[i].Verdict {
		case "passed_filter":
			return &checks[i], "", nil
		case "dropped":
			return nil, forwardtrial.ReasonKalshiDropped, nil
		}
	}
	return nil, forwardtrial.ReasonKalshiNoLead, nil
}

// kalshiDeclaration builds a recipe version's trial declaration from its
// spec: markets in scope, the owner's $1,000 budget, and the window and
// minimum events its evaluation declares. The window starts when it is
// declared.
func kalshiDeclaration(book string, spec kalshi.RecipeSpec, identity string, check *storage.KalshiHistoryCheck, now time.Time) (forwardtrial.KalshiTrial, error) {
	raw, err := json.Marshal(spec)
	if err != nil {
		return forwardtrial.KalshiTrial{}, err
	}
	id, sleeve := forwardtrial.KalshiIDs(identity)
	e := spec.Evaluation
	end, deadline := forwardtrial.KalshiWindow(now, e.WindowSessions)
	t := forwardtrial.KalshiTrial{Schema: forwardtrial.KalshiTrialSchema, ID: id, Venue: forwardtrial.VenueKalshi, BookID: book, SleeveID: sleeve,
		RecipeIdentity: identity, RecipeLabel: spec.Label(), Recipe: raw, Series: slices.Clone(spec.Scope.Series), BudgetMicros: forwardtrial.KalshiBudgetMicros,
		Policy: e.Policy, MinimumEvents: e.MinimumEvents, WindowSessions: e.WindowSessions, MaximumDrawdown: e.MaximumDrawdown,
		WindowStart: now, WindowEnd: end, OutcomeDeadline: deadline, DeclaredAt: now}
	if check != nil {
		t.HistoryCheckID, t.HistoryCheckSHA256 = check.ID, check.SHA256
	}
	return t, t.Validate()
}

// ProgrammeTotal is the forward programme's K now: every stock and Kalshi
// trial recorded (rule forward-trials-recorded-at-assessment-v1).
func ProgrammeTotal(ctx context.Context, store interface {
	ForwardTrials(context.Context) ([]forwardtrial.Trial, error)
	KalshiForwardTrials(context.Context) ([]forwardtrial.KalshiTrial, error)
}) (int, error) {
	stock, err := store.ForwardTrials(ctx)
	if err != nil {
		return 0, err
	}
	k, err := store.KalshiForwardTrials(ctx)
	return len(stock) + len(k), err
}
