package forwardtrial

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
)

// Kalshi trial assessment and promotion (#413). After a Kalshi trial's
// outcome deadline, its trial sleeve's settled events are assessed under
// prospective-kalshi-event-v1. A pass opens a promoted sleeve running the
// same recipe in the qualified share of the same Kalshi paper book, and the
// overseer reviews each promoted sleeve once a New York day. All of it is
// code over the paper book's record: no model takes part.
const (
	// KalshiOutcomeSchema and KalshiReviewSchema name the stored records.
	KalshiOutcomeSchema = "mantik-kalshi-forward-outcome-v1"
	KalshiReviewSchema  = "mantik-kalshi-sleeve-review-v1"
	// KalshiReviewRule names the overseer's rules for promoted Kalshi sleeves.
	KalshiReviewRule = "kalshi-promoted-review-v1"
	// KalshiLevel is the family-wise level the programme's K divides: the
	// gate's 5%, as stock trials use.
	KalshiLevel = 0.05
	// KalshiMaxMissedSessions is how many of the window's sessions may pass
	// without a cycle that saved the book before the trial is an outage
	// (aborted_operational), not a result: 5% of 126.
	KalshiMaxMissedSessions = 6
	// KalshiPromotedShare is the most of the book a promoted sleeve may hold:
	// the owner's 20% (#407).
	KalshiPromotedShare = 0.20
	// KalshiReviewBudget is a promoted sleeve's loss budget, as a fraction of
	// its peak balance. The overseer cuts it at the budget, demotes it at 1.5
	// times and retires it at twice, the trial's 30% drawdown ceiling.
	KalshiReviewBudget = 0.15
	// KalshiReviewMinEvents is how many events must settle in a promoted
	// sleeve before its mean return can demote it.
	KalshiReviewMinEvents = 20
)

// Kalshi outcome reasons. Each is a fixed code.
const (
	KalshiReasonPassed           = "passed"
	KalshiReasonMissedCycles     = "too_few_cycled_sessions"
	KalshiReasonNoSleeve         = "trial_sleeve_missing"
	KalshiReasonTooFew           = "too_few_forward_trades"
	KalshiReasonMeanNotPositive  = "mean_not_positive"
	KalshiReasonBelowCritical    = "t_below_critical"
	KalshiReasonDrawdown         = "drawdown_over_ceiling"
	KalshiStatusPassed           = "passed"
	KalshiStatusFailed           = "failed"
	KalshiStatusAbortedOperation = "aborted_operational"
)

// Kalshi review actions. A cut halves the sleeve's caps; a demote or a retire
// stops its new intents, and what it holds settles. Retirement is terminal,
// and so is a demotion: only a new trial can promote a recipe again.
const (
	KalshiReviewHold   = "hold"
	KalshiReviewCut    = "cut"
	KalshiReviewDemote = "demote"
	KalshiReviewRetire = "retire"
)

// KalshiPromotedSleeveID names the promoted sleeve of a recipe identity.
func KalshiPromotedSleeveID(identity string) string {
	return "promoted-" + identity[:min(16, len(identity))]
}

// KalshiEventReturn is one settled Kalshi event in which the sleeve had a
// fill: its net result after fees over the most the sleeve had at risk in it.
type KalshiEventReturn struct {
	Event        string    `json:"event"`
	SettledAt    time.Time `json:"settled_at"`
	Markets      int       `json:"markets"`
	Fills        int       `json:"fills"`
	NetMicros    int64     `json:"net_micros"`
	FeeMicros    int64     `json:"fee_micros"`
	AtRiskMicros int64     `json:"at_risk_micros"`
	Return       float64   `json:"return"`
}

// KalshiBrier holds the diagnostics: Brier scores of the market's implied
// probability at the sleeve's first fill in each settled market, and of the
// sleeve's own forecast where its intent carried one. They are reported
// beside the result and decide nothing.
type KalshiBrier struct {
	Markets         int      `json:"markets"`
	Market          *float64 `json:"market,omitempty"`
	ForecastMarkets int      `json:"forecast_markets"`
	Forecast        *float64 `json:"forecast,omitempty"`
	// MarketOnForecast is the market's score on the forecast markets only,
	// so the two can be compared.
	MarketOnForecast *float64 `json:"market_on_forecast,omitempty"`
}

// KalshiAssessment is the evidence of one Kalshi trial's assessment.
type KalshiAssessment struct {
	Policy          string  `json:"policy"`
	Events          int     `json:"events"`
	MinimumEvents   int     `json:"minimum_events"`
	UnsettledEvents int     `json:"unsettled_events"`
	Mean            float64 `json:"mean"`
	SD              float64 `json:"sd"`
	T               float64 `json:"t"`
	CriticalT       float64 `json:"critical_t"`
	Level           float64 `json:"level"`
	ProgrammeRule   string  `json:"programme_rule"`
	// Programme lists every trial ID, stock and Kalshi, counted in K.
	Programme       []string            `json:"programme"`
	ProgrammeTotal  int                 `json:"programme_total"`
	MaximumDrawdown float64             `json:"maximum_drawdown"`
	DrawdownCeiling float64             `json:"drawdown_ceiling"`
	NetMicros       int64               `json:"net_micros"`
	FeeMicros       int64               `json:"fee_micros"`
	WindowSessions  int                 `json:"window_sessions"`
	CycledSessions  int                 `json:"cycled_sessions"`
	Brier           KalshiBrier         `json:"brier"`
	Returns         []KalshiEventReturn `json:"returns"`
}

// KalshiOutcome is a Kalshi trial's concluded assessment: passed, failed or
// aborted_operational, with the reason and the whole evidence. It is written
// once and never changes. A pass is forward evidence on paper, not proof
// that the recipe makes money.
type KalshiOutcome struct {
	Schema         string           `json:"schema"`
	TrialID        string           `json:"trial_id"`
	Venue          string           `json:"venue"`
	BookID         string           `json:"book_id"`
	SleeveID       string           `json:"sleeve_id"`
	RecipeIdentity string           `json:"recipe_identity"`
	RecipeLabel    string           `json:"recipe_label"`
	Status         string           `json:"status"`
	Reason         string           `json:"reason"`
	At             time.Time        `json:"at"`
	Assessment     KalshiAssessment `json:"assessment"`
}

// Validate checks that an outcome is a concluded assessment of a Kalshi trial.
func (o KalshiOutcome) Validate() error {
	a := o.Assessment
	id, sleeve := KalshiIDs(o.RecipeIdentity)
	if o.Schema != KalshiOutcomeSchema || o.Venue != VenueKalshi || !hex64(o.RecipeIdentity) || o.TrialID != id || o.SleeveID != sleeve || o.BookID == "" || len(o.BookID) > 128 ||
		o.RecipeLabel == "" || len(o.RecipeLabel) > 128 || !validTime(o.At) || a.Policy != KalshiEventPolicy ||
		!slices.Contains([]string{KalshiStatusPassed, KalshiStatusFailed, KalshiStatusAbortedOperation}, o.Status) || (o.Status == KalshiStatusPassed) != (o.Reason == KalshiReasonPassed) ||
		o.Reason == "" || len(o.Reason) > 64 || a.Events != len(a.Returns) || a.Events > 100000 || len(a.Programme) != a.ProgrammeTotal || !slices.Contains(a.Programme, o.TrialID) {
		return ErrInvalid
	}
	for _, f := range []float64{a.Mean, a.SD, a.T, a.CriticalT, a.Level, a.MaximumDrawdown, a.DrawdownCeiling} {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return ErrInvalid
		}
	}
	return nil
}

// KalshiCycledSessions counts the NYSE sessions in a trial's window whose
// New York date had a cycle that saved the book. days are New York dates.
func KalshiCycledSessions(t KalshiTrial, days []string) (window, cycled int) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	have := map[string]bool{}
	for _, d := range days {
		have[d] = true
	}
	// The window's sessions are those after its start's New York date, as
	// KalshiWindow counts them.
	start := t.WindowStart.In(zone)
	day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
	for {
		end := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, zone)
		if !end.Before(t.WindowEnd) {
			return window, cycled
		}
		if exchangecalendar.Session(day) {
			window++
			if have[day.Format(time.DateOnly)] {
				cycled++
			}
		}
		day = day.AddDate(0, 0, 1)
	}
}

// AssessKalshiTrial concludes a Kalshi trial at at from its settled event
// returns (in the window, in any order), the events still unsettled, the
// Brier diagnostics, the programme's trial IDs and the New York dates with a
// cycle. sleeveOpen says whether the trial sleeve exists in its book.
//
// Rules, in order: more than KalshiMaxMissedSessions sessions without a
// cycle, or no sleeve, is aborted_operational; fewer than the declared
// minimum of events fails too_few_forward_trades; then the mean must be
// above zero, the one-sided t at least the critical value at KalshiLevel/K,
// and the drawdown of the sleeve's balance within the declared ceiling.
func AssessKalshiTrial(t KalshiTrial, events []KalshiEventReturn, unsettled int, brier KalshiBrier, programme []string, cycleDays []string, sleeveOpen bool, at time.Time) (KalshiOutcome, error) {
	events = slices.Clone(events)
	slices.SortStableFunc(events, func(a, b KalshiEventReturn) int {
		return cmp.Or(a.SettledAt.Compare(b.SettledAt), strings.Compare(a.Event, b.Event))
	})
	programme = slices.Clone(programme)
	slices.Sort(programme)
	programme = slices.Compact(programme)
	k := max(1, len(programme))
	a := KalshiAssessment{Policy: KalshiEventPolicy, Events: len(events), MinimumEvents: t.MinimumEvents, UnsettledEvents: unsettled, Level: KalshiLevel / float64(k),
		CriticalT: forward.CriticalTAt(KalshiLevel, k), ProgrammeRule: forward.ProgrammeRule, Programme: programme, ProgrammeTotal: len(programme),
		DrawdownCeiling: t.MaximumDrawdown, Brier: brier, Returns: events}
	if a.Returns == nil {
		a.Returns = []KalshiEventReturn{}
	}
	a.WindowSessions, a.CycledSessions = KalshiCycledSessions(t, cycleDays)
	returns := make([]float64, len(events))
	for i, e := range events {
		returns[i] = e.Return
		a.NetMicros += e.NetMicros
		a.FeeMicros += e.FeeMicros
	}
	a.Mean, a.SD, a.T = meanSDT(returns)
	a.MaximumDrawdown = balanceDrawdown(t.BudgetMicros, events)
	o := KalshiOutcome{Schema: KalshiOutcomeSchema, TrialID: t.ID, Venue: VenueKalshi, BookID: t.BookID, SleeveID: t.SleeveID, RecipeIdentity: t.RecipeIdentity, RecipeLabel: t.RecipeLabel,
		Status: KalshiStatusFailed, At: at.UTC(), Assessment: a}
	switch {
	case a.WindowSessions-a.CycledSessions > KalshiMaxMissedSessions:
		o.Status, o.Reason = KalshiStatusAbortedOperation, KalshiReasonMissedCycles
	case !sleeveOpen:
		o.Status, o.Reason = KalshiStatusAbortedOperation, KalshiReasonNoSleeve
	case a.Events < t.MinimumEvents:
		o.Reason = KalshiReasonTooFew
	case !(a.Mean > 0):
		o.Reason = KalshiReasonMeanNotPositive
	case a.T < a.CriticalT:
		o.Reason = KalshiReasonBelowCritical
	case a.MaximumDrawdown > t.MaximumDrawdown:
		o.Reason = KalshiReasonDrawdown
	default:
		o.Status, o.Reason = KalshiStatusPassed, KalshiReasonPassed
	}
	return o, o.Validate()
}

// meanSDT is the sample mean, sample standard deviation and one-sided t of
// returns. With fewer than two returns or no spread there is no t (0).
func meanSDT(xs []float64) (mean, sd, t float64) {
	if len(xs) == 0 {
		return 0, 0, 0
	}
	for _, x := range xs {
		mean += x
	}
	mean /= float64(len(xs))
	if len(xs) < 2 {
		return mean, 0, 0
	}
	ss := 0.0
	for _, x := range xs {
		ss += (x - mean) * (x - mean)
	}
	sd = math.Sqrt(ss / float64(len(xs)-1))
	if sd > 0 {
		t = mean / (sd / math.Sqrt(float64(len(xs))))
	}
	return mean, sd, t
}

// balanceDrawdown is the largest fall of a sleeve's balance from its peak,
// as a fraction of the peak, with each event's net result applied when it
// settled. events are in settlement order.
func balanceDrawdown(start int64, events []KalshiEventReturn) float64 {
	balance, peak, dd := float64(start), float64(start), 0.0
	for _, e := range events {
		balance += float64(e.NetMicros)
		peak = max(peak, balance)
		if peak > 0 {
			dd = max(dd, (peak-balance)/peak)
		}
	}
	return dd
}

// KalshiReview is one daily overseer review of a promoted Kalshi sleeve. It
// is written once a New York day and never changes.
type KalshiReview struct {
	Schema   string    `json:"schema"`
	ID       string    `json:"id"`
	Rule     string    `json:"rule"`
	BookID   string    `json:"book_id"`
	SleeveID string    `json:"sleeve_id"`
	TrialID  string    `json:"trial_id"`
	Day      string    `json:"day"`
	At       time.Time `json:"at"`
	Action   string    `json:"action"`
	// Scale multiplies the recipe's caps in the sleeve: 1 until a cut, 0.5
	// after one, 0 once demoted or retired. It never rises.
	Scale         float64  `json:"scale"`
	Reasons       []string `json:"reasons"`
	CapitalMicros int64    `json:"capital_micros"`
	Events        int      `json:"events"`
	NetMicros     int64    `json:"net_micros"`
	Mean          float64  `json:"mean"`
	Drawdown      float64  `json:"drawdown"`
}

// KalshiReviewID names a sleeve's review on a New York date.
func KalshiReviewID(sleeve, day string) string {
	return "kreview-" + sleeve + "-" + strings.ReplaceAll(day, "-", "")
}

// Validate checks a review's shape.
func (r KalshiReview) Validate() error {
	day, err := time.Parse(time.DateOnly, r.Day)
	if r.Schema != KalshiReviewSchema || r.Rule != KalshiReviewRule || err != nil || day.Format(time.DateOnly) != r.Day || r.ID != KalshiReviewID(r.SleeveID, r.Day) ||
		r.BookID == "" || len(r.BookID) > 128 || !strings.HasPrefix(r.SleeveID, "promoted-") || !strings.HasPrefix(r.TrialID, "kft-") || !validTime(r.At) ||
		!slices.Contains([]string{KalshiReviewHold, KalshiReviewCut, KalshiReviewDemote, KalshiReviewRetire}, r.Action) ||
		!(r.Scale >= 0 && r.Scale <= 1) || len(r.Reasons) == 0 || r.CapitalMicros <= 0 || math.IsNaN(r.Mean) || math.IsInf(r.Mean, 0) || !(r.Drawdown >= 0 && r.Drawdown <= 1) {
		return ErrInvalid
	}
	return nil
}

// ReviewKalshiSleeve reviews a promoted sleeve on the New York date day from
// the events settled in it since it opened, and its previous review, if any.
// Rules, in order: a retirement stays; a drawdown of twice the budget
// retires; a demotion stays; 1.5 times the budget demotes; at least
// KalshiReviewMinEvents events with a mean below zero demotes; the budget
// cuts the caps to half; otherwise it holds at its scale.
func ReviewKalshiSleeve(book, sleeve, trial string, capital int64, events []KalshiEventReturn, previous *KalshiReview, day string, at time.Time) (KalshiReview, error) {
	events = slices.Clone(events)
	slices.SortStableFunc(events, func(a, b KalshiEventReturn) int {
		return cmp.Or(a.SettledAt.Compare(b.SettledAt), strings.Compare(a.Event, b.Event))
	})
	r := KalshiReview{Schema: KalshiReviewSchema, ID: KalshiReviewID(sleeve, day), Rule: KalshiReviewRule, BookID: book, SleeveID: sleeve, TrialID: trial, Day: day, At: at.UTC(),
		CapitalMicros: capital, Events: len(events), Scale: 1}
	returns := make([]float64, len(events))
	balance, peak := float64(capital), float64(capital)
	for i, e := range events {
		returns[i] = e.Return
		r.NetMicros += e.NetMicros
		balance += float64(e.NetMicros)
		peak = max(peak, balance)
	}
	if peak > 0 {
		r.Drawdown = min(1, max(0, (peak-balance)/peak))
	}
	r.Mean, _, _ = meanSDT(returns)
	if previous != nil {
		r.Scale = previous.Scale
	}
	act := func(action string, scale float64, reason string) (KalshiReview, error) {
		r.Action, r.Scale, r.Reasons = action, min(r.Scale, scale), []string{reason}
		return r, r.Validate()
	}
	switch {
	case previous != nil && previous.Action == KalshiReviewRetire:
		return act(KalshiReviewRetire, 0, "retirement_is_terminal")
	case r.Drawdown >= 2*KalshiReviewBudget:
		return act(KalshiReviewRetire, 0, "drawdown_twice_budget")
	case previous != nil && previous.Action == KalshiReviewDemote:
		return act(KalshiReviewDemote, 0, "demotion_is_terminal")
	case r.Drawdown >= 1.5*KalshiReviewBudget:
		return act(KalshiReviewDemote, 0, "drawdown_quarantine")
	case len(events) >= KalshiReviewMinEvents && r.Mean < 0:
		return act(KalshiReviewDemote, 0, "negative_mean_since_promotion")
	case r.Drawdown >= KalshiReviewBudget:
		return act(KalshiReviewCut, 0.5, "drawdown_budget")
	}
	return act(KalshiReviewHold, r.Scale, "no_threshold_crossed")
}

// KalshiStanding is a Kalshi trial's outcome and what came of it.
// Promotion is "promoted" while a pass stands, "waiting" while the book has
// no unallocated balance for the promoted sleeve, "demoted" or "retired"
// once a review withdrew it, and empty when the trial did not pass.
type KalshiStanding struct {
	Outcome        *KalshiOutcome `json:"outcome,omitempty"`
	PromotedSleeve string         `json:"promoted_sleeve,omitempty"`
	Promotion      string         `json:"promotion,omitempty"`
	Review         *KalshiReview  `json:"review,omitempty"`
}

// KalshiStandings joins each trial with its outcome, its promoted sleeve
// (open says which sleeves exist in their books) and the sleeve's latest
// review. reviews may be in any order.
func KalshiStandings(trials []KalshiTrial, outcomes []KalshiOutcome, reviews []KalshiReview, open func(book, sleeve string) bool) map[string]KalshiStanding {
	byTrial := map[string]KalshiOutcome{}
	for _, o := range outcomes {
		byTrial[o.TrialID] = o
	}
	latest := map[string]KalshiReview{}
	for _, r := range reviews {
		if old, ok := latest[r.BookID+"/"+r.SleeveID]; !ok || r.Day > old.Day {
			latest[r.BookID+"/"+r.SleeveID] = r
		}
	}
	out := map[string]KalshiStanding{}
	for _, t := range trials {
		o, ok := byTrial[t.ID]
		if !ok {
			continue
		}
		s := KalshiStanding{Outcome: &o}
		if o.Status == KalshiStatusPassed {
			s.PromotedSleeve, s.Promotion = KalshiPromotedSleeveID(t.RecipeIdentity), "waiting"
			if open(t.BookID, s.PromotedSleeve) {
				s.Promotion = "promoted"
			}
			if r, ok := latest[t.BookID+"/"+s.PromotedSleeve]; ok {
				s.Review = &r
				switch r.Action {
				case KalshiReviewDemote:
					s.Promotion = "demoted"
				case KalshiReviewRetire:
					s.Promotion = "retired"
				}
			}
		}
		out[t.ID] = s
	}
	return out
}

// String is a one-line summary, for logs.
func (o KalshiOutcome) String() string {
	return fmt.Sprintf("%s %s (%s): %d events, t %.3f against %.3f", o.TrialID, o.Status, o.Reason, o.Assessment.Events, o.Assessment.T, o.Assessment.CriticalT)
}
