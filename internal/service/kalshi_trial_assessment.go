package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// Kalshi trial oversight (#413). Before each cycle the Kalshi cycle worker
// assesses its book's trials that are due, promotes a pass, reviews each
// promoted sleeve once a New York day and turns the results into the
// cycle's sleeve controls. It reads the paper book and stored records only
// and calls no model, so it runs whenever the cycle does.
const (
	// KalshiStopWindowEnded stops a trial sleeve's new intents once its
	// window ends; what it holds settles in the grace before its outcome.
	KalshiStopWindowEnded = "trial_window_ended"
	// KalshiStopDemoted and KalshiStopRetired stop a promoted sleeve a
	// review demoted or retired.
	KalshiStopDemoted = "demoted"
	KalshiStopRetired = "retired"
)

// KalshiOversightStore is what oversight reads and writes besides the book.
type KalshiOversightStore interface {
	storage.KalshiForwardTrialStore
	storage.KalshiTrialOutcomeStore
	ForwardTrials(context.Context) ([]forwardtrial.Trial, error)
	KalshiMarketsAsOf(context.Context, time.Time) ([]storage.KalshiMarket, error)
}

// KalshiOversight is what oversight did on one book before a cycle.
type KalshiOversight struct {
	// Concluded are the outcomes recorded now.
	Concluded []forwardtrial.KalshiOutcome `json:"concluded"`
	// Promoted are the promoted sleeves opened now.
	Promoted []string `json:"promoted"`
	// Waiting are passed trials whose promoted sleeve waits for the book to
	// have a trial's $1,000 unallocated.
	Waiting []string `json:"waiting"`
	// Reviews are the reviews recorded now.
	Reviews []forwardtrial.KalshiReview `json:"reviews"`
	// Controls are the cycle's sleeve controls.
	Controls map[string]kalshi.SleeveControl `json:"controls"`
}

// OverseeKalshiBook assesses, promotes and reviews on one paper book at now,
// in that order, and returns the sleeve controls for the cycle. Changes to
// the book (a promoted sleeve opened) are pending; the caller saves it.
//
//   - A trial whose outcome deadline has passed and that has no outcome is
//     assessed under prospective-kalshi-event-v1 from its sleeve's events in
//     the window, and the outcome is recorded once.
//   - A passed trial's promoted sleeve opens with the same recipe and the
//     qualified share: 20% of the book's paper balance, or what is left
//     unallocated when that is less, but at least a trial's $1,000. A retry
//     after a crash opens a missing promoted sleeve.
//   - Each promoted sleeve is reviewed on the first cycle of each New York
//     day. A cut scales its caps; a demotion or retirement stops it.
//   - A trial sleeve stops once its window ends.
//
// A failure in one step is returned joined; the controls computed so far
// still apply, so the cycle runs.
func OverseeKalshiBook(ctx context.Context, store KalshiOversightStore, book *kalshi.PaperBook, now time.Time) (KalshiOversight, error) {
	out := KalshiOversight{Concluded: []forwardtrial.KalshiOutcome{}, Promoted: []string{}, Waiting: []string{}, Reviews: []forwardtrial.KalshiReview{}, Controls: map[string]kalshi.SleeveControl{}}
	all, err := store.KalshiForwardTrials(ctx)
	if err != nil {
		return out, fmt.Errorf("Kalshi trials: %w", err)
	}
	var trials []forwardtrial.KalshiTrial
	for _, t := range all {
		if t.BookID == book.ID() {
			trials = append(trials, t)
			if !now.Before(t.WindowEnd) {
				out.Controls[t.SleeveID] = kalshi.SleeveControl{Stop: KalshiStopWindowEnded}
			}
		}
	}
	if len(trials) == 0 {
		return out, nil
	}
	outcomes, err := store.KalshiTrialOutcomes(ctx)
	if err != nil {
		return out, fmt.Errorf("Kalshi outcomes: %w", err)
	}
	concluded := map[string]forwardtrial.KalshiOutcome{}
	for _, o := range outcomes {
		concluded[o.TrialID] = o
	}
	sleeves := map[string]kalshi.PaperSleeve{}
	for _, s := range book.Sleeves() {
		sleeves[s.ID] = s
	}
	var eventOf func(string) string
	events := func() (func(string) string, error) {
		if eventOf == nil {
			markets, err := store.KalshiMarketsAsOf(ctx, now)
			if err != nil {
				return nil, fmt.Errorf("markets: %w", err)
			}
			eventOf = kalshi.MarketEvents(markets)
		}
		return eventOf, nil
	}
	var problems []error
	for _, t := range trials {
		if _, done := concluded[t.ID]; done || now.Before(t.OutcomeDeadline) {
			continue
		}
		o, err := assessKalshiTrial(ctx, store, book, t, sleeves, all, events, now)
		if err != nil {
			problems = append(problems, fmt.Errorf("assess %s: %w", t.ID, err))
			continue
		}
		stored, created, err := store.RecordKalshiTrialOutcome(ctx, o)
		if err != nil {
			problems = append(problems, fmt.Errorf("record %s: %w", t.ID, err))
			continue
		}
		concluded[t.ID] = stored
		if created {
			out.Concluded = append(out.Concluded, stored)
		}
	}
	reviews, err := store.KalshiSleeveReviews(ctx, book.ID())
	if err != nil {
		return out, errors.Join(append(problems, fmt.Errorf("Kalshi reviews: %w", err))...)
	}
	latest := map[string]forwardtrial.KalshiReview{}
	for _, r := range reviews {
		latest[r.SleeveID] = r // reviews come by date
	}
	day := NewYorkDay(now)
	for _, t := range trials {
		o, ok := concluded[t.ID]
		if !ok || o.Status != forwardtrial.KalshiStatusPassed {
			continue
		}
		id := forwardtrial.KalshiPromotedSleeveID(t.RecipeIdentity)
		s, open := sleeves[id]
		if !open {
			capital := min(int64(float64(book.InitialMicros())*forwardtrial.KalshiPromotedShare), book.Report().UnallocatedMicros)
			if capital < forwardtrial.KalshiBudgetMicros {
				out.Waiting = append(out.Waiting, t.ID)
				continue
			}
			if err := book.OpenRecipeSleeve(id, storage.KalshiSleevePromoted, t.RecipeIdentity, capital, now); err != nil {
				problems = append(problems, fmt.Errorf("promote %s: %w", t.ID, err))
				continue
			}
			s = kalshi.PaperSleeve{ID: id, Label: storage.KalshiSleevePromoted, Recipe: t.RecipeIdentity, CapitalMicros: capital}
			sleeves[id] = s
			out.Promoted = append(out.Promoted, id)
		}
		r, reviewed := latest[id]
		if !reviewed || r.Day != day {
			var previous *forwardtrial.KalshiReview
			if reviewed {
				previous = &r
			}
			next, err := reviewKalshiSleeve(book, t, s, previous, events, day, now)
			if err == nil {
				next, reviewed, err = store.RecordKalshiSleeveReview(ctx, next)
				if reviewed {
					out.Reviews = append(out.Reviews, next)
				}
				r, reviewed = next, true
			}
			if err != nil {
				problems = append(problems, fmt.Errorf("review %s: %w", id, err))
			}
		}
		if reviewed {
			switch r.Action {
			case forwardtrial.KalshiReviewRetire:
				out.Controls[id] = kalshi.SleeveControl{Stop: KalshiStopRetired}
			case forwardtrial.KalshiReviewDemote:
				out.Controls[id] = kalshi.SleeveControl{Stop: KalshiStopDemoted}
			default:
				if r.Scale < 1 {
					out.Controls[id] = kalshi.SleeveControl{Scale: r.Scale}
				}
			}
		}
	}
	return out, errors.Join(problems...)
}

// assessKalshiTrial assesses one due trial from its sleeve's record.
func assessKalshiTrial(ctx context.Context, store KalshiOversightStore, book *kalshi.PaperBook, t forwardtrial.KalshiTrial, sleeves map[string]kalshi.PaperSleeve, kalshiTrials []forwardtrial.KalshiTrial, events func() (func(string) string, error), now time.Time) (forwardtrial.KalshiOutcome, error) {
	stock, err := store.ForwardTrials(ctx)
	if err != nil {
		return forwardtrial.KalshiOutcome{}, err
	}
	programme := make([]string, 0, len(stock)+len(kalshiTrials))
	for _, s := range stock {
		programme = append(programme, s.ID)
	}
	for _, k := range kalshiTrials {
		programme = append(programme, k.ID)
	}
	days, err := store.KalshiCycleDays(ctx, t.BookID)
	if err != nil {
		return forwardtrial.KalshiOutcome{}, err
	}
	var returns []forwardtrial.KalshiEventReturn
	var unsettled int
	var brier forwardtrial.KalshiBrier
	_, open := sleeves[t.SleeveID]
	if open {
		eventOf, err := events()
		if err != nil {
			return forwardtrial.KalshiOutcome{}, err
		}
		if returns, unsettled, brier, err = book.SleeveEvents(t.SleeveID, eventOf, t.WindowStart, t.WindowEnd); err != nil {
			return forwardtrial.KalshiOutcome{}, err
		}
	}
	return forwardtrial.AssessKalshiTrial(t, returns, unsettled, brier, programme, days, open, now)
}

// reviewKalshiSleeve reviews one promoted sleeve from every event settled in
// it since it opened.
func reviewKalshiSleeve(book *kalshi.PaperBook, t forwardtrial.KalshiTrial, s kalshi.PaperSleeve, previous *forwardtrial.KalshiReview, events func() (func(string) string, error), day string, now time.Time) (forwardtrial.KalshiReview, error) {
	eventOf, err := events()
	if err != nil {
		return forwardtrial.KalshiReview{}, err
	}
	returns, _, _, err := book.SleeveEvents(s.ID, eventOf, time.Time{}, now)
	if err != nil {
		return forwardtrial.KalshiReview{}, err
	}
	return forwardtrial.ReviewKalshiSleeve(book.ID(), s.ID, t.ID, s.CapitalMicros, returns, previous, day, now)
}
