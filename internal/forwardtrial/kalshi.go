package forwardtrial

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
)

// Kalshi forward trials (#410). A Kalshi recipe version is trialled as a
// trial sleeve in a Kalshi paper book. Its declaration is the trial record,
// written before the sleeve opens, so it precedes the sleeve's first intent.
// Kalshi trials join the stock trials' programme: K counts both.
const (
	// KalshiTrialSchema names the stored Kalshi trial declaration.
	KalshiTrialSchema = "mantik-kalshi-forward-trial-v1"
	// VenueStock and VenueKalshi name where a trial trades.
	VenueStock  = "stock"
	VenueKalshi = "kalshi"
	// KalshiEventPolicy is the owner's assessment policy for Kalshi trials
	// (kalshi.ProspectiveKalshiEventPolicy).
	KalshiEventPolicy = "prospective-kalshi-event-v1"
	// KalshiMaxRunning is how many Kalshi trials may run at once, and
	// KalshiBudgetMicros each trial's paper budget: the owner's decision of
	// 2026-12-13 ($1,000 a trial, at most 8 at once, on a $10,000 book).
	KalshiMaxRunning   = 8
	KalshiBudgetMicros = int64(1000 * 1_000_000)
	// KalshiSettlementGrace is how long after its window a trial's outcome
	// waits, so markets that closed in the window can settle.
	KalshiSettlementGrace = 14 * 24 * time.Hour
	// KalshiMinimumEvents and KalshiWindowSessions are the approved
	// evaluation's floor and ceiling.
	KalshiMinimumEvents  = 60
	KalshiWindowSessions = 126
)

// Kalshi admission skip reasons. Each is a fixed sentence.
const (
	ReasonKalshiTrialled = "this recipe version already has a forward trial"
	ReasonKalshiFull     = "8 Kalshi trials are running"
	ReasonKalshiNoLead   = "its history check has no lead: it has not passed the filter"
	ReasonKalshiDropped  = "its latest history check dropped it"
	ReasonKalshiNoBudget = "the paper book's unallocated balance is below a trial's $1,000"
	// ReasonKalshiUncalibrated skips a recipe that quotes only from a
	// calibrated forecast until it could quote (#423).
	ReasonKalshiUncalibrated = "its forecast model has too few settled markets in any calibration bucket it may quote in"
	// ReasonKalshiMarketBetter skips a recipe that quotes from a forecast the
	// market's price still beats.
	ReasonKalshiMarketBetter = "its forecast model has not beaten the market's price over enough settled days"
	ReasonKalshiAdmitted     = "admitted on its declaration"
	ReasonKalshiHistoryOK    = "admitted: its latest history check passed the filter"
)

// KalshiTrial is a Kalshi recipe version's forward-trial declaration: recipe
// identity, markets in scope, budget, window and minimum events. It is
// recorded before its sleeve opens and never changes. HistoryCheckID names
// the passed check that made the recipe a lead; a recipe the history check
// cannot run has none.
type KalshiTrial struct {
	Schema         string          `json:"schema"`
	ID             string          `json:"id"`
	Venue          string          `json:"venue"`
	BookID         string          `json:"book_id"`
	SleeveID       string          `json:"sleeve_id"`
	RecipeIdentity string          `json:"recipe_identity"`
	RecipeLabel    string          `json:"recipe_label"`
	Recipe         json.RawMessage `json:"recipe"`
	Series         []string        `json:"series"`
	BudgetMicros   int64           `json:"budget_micros"`
	Policy         string          `json:"policy"`
	MinimumEvents  int             `json:"minimum_events"`
	WindowSessions int             `json:"window_sessions"`
	// MaximumDrawdown is the recipe's declared drawdown ceiling.
	MaximumDrawdown    float64   `json:"maximum_drawdown"`
	HistoryCheckID     string    `json:"history_check_id,omitempty"`
	HistoryCheckSHA256 string    `json:"history_check_sha256,omitempty"`
	WindowStart        time.Time `json:"window_start"`
	WindowEnd          time.Time `json:"window_end"`
	OutcomeDeadline    time.Time `json:"outcome_deadline"`
	DeclaredAt         time.Time `json:"declared_at"`
}

// KalshiIDs names a recipe identity's trial and sleeve.
func KalshiIDs(identity string) (trial, sleeve string) {
	h := identity[:min(16, len(identity))]
	return "kft-" + h, "trial-" + h
}

// KalshiWindow is the window of a trial declared at start: it ends at the New
// York midnight after the sessions-th NYSE session that begins after start's
// New York date, and its outcome waits KalshiSettlementGrace more.
func KalshiWindow(start time.Time, sessions int) (end, deadline time.Time) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	local := start.In(zone)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	for n := 0; n < sessions; {
		day = day.AddDate(0, 0, 1)
		if exchangecalendar.Session(day) {
			n++
		}
	}
	next := day.AddDate(0, 0, 1)
	end = time.Date(next.Year(), next.Month(), next.Day(), 0, 0, 0, 0, zone).UTC()
	return end, end.Add(KalshiSettlementGrace)
}

// Running reports whether the trial still takes one of the running places at at.
func (t KalshiTrial) Running(at time.Time) bool { return at.Before(t.OutcomeDeadline) }

func hex64(s string) bool { return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == "" }

// Validate checks the declaration's shape and that its names follow from its
// recipe identity.
func (t KalshiTrial) Validate() error {
	id, sleeve := KalshiIDs(t.RecipeIdentity)
	end, deadline := KalshiWindow(t.WindowStart, t.WindowSessions)
	if t.Schema != KalshiTrialSchema || t.Venue != VenueKalshi || !hex64(t.RecipeIdentity) || t.ID != id || t.SleeveID != sleeve || t.BookID == "" || len(t.BookID) > 128 ||
		t.RecipeLabel == "" || len(t.RecipeLabel) > 128 || !json.Valid(t.Recipe) || len(t.Recipe) > 32768 ||
		len(t.Series) == 0 || len(t.Series) > 100 || !slices.IsSorted(t.Series) || len(slices.Compact(slices.Clone(t.Series))) != len(t.Series) ||
		t.BudgetMicros <= 0 || t.BudgetMicros > KalshiBudgetMicros || t.Policy != KalshiEventPolicy || t.MinimumEvents < KalshiMinimumEvents || t.MinimumEvents > 10000 ||
		t.WindowSessions < 1 || t.WindowSessions > KalshiWindowSessions || !(t.MaximumDrawdown > 0 && t.MaximumDrawdown <= .30) ||
		(t.HistoryCheckID == "") != (t.HistoryCheckSHA256 == "") || t.HistoryCheckSHA256 != "" && !hex64(t.HistoryCheckSHA256) ||
		!validTime(t.DeclaredAt) || t.WindowStart.Before(t.DeclaredAt) || !t.WindowEnd.Equal(end) || !t.OutcomeDeadline.Equal(deadline) {
		return ErrInvalid
	}
	for _, s := range t.Series {
		if s == "" || len(s) > 64 {
			return ErrInvalid
		}
	}
	return nil
}

// KalshiDecision is one admission's verdict on one recipe version.
type KalshiDecision struct {
	RecipeIdentity string `json:"recipe_identity"`
	RecipeLabel    string `json:"recipe_label"`
	Status         string `json:"status"`
	Reason         string `json:"reason"`
	TrialID        string `json:"trial_id,omitempty"`
	HistoryCheckID string `json:"history_check_id,omitempty"`
}

// KalshiRun is what one Kalshi admission did on one paper book: every
// recipe's decision, the trials now running and the programme's K after it.
type KalshiRun struct {
	Venue     string           `json:"venue"`
	BookID    string           `json:"book_id"`
	At        time.Time        `json:"at"`
	Running   int              `json:"running"`
	Programme int              `json:"programme_total"`
	Decisions []KalshiDecision `json:"decisions"`
	// Reopened lists trials whose sleeve a retry opened after an
	// interrupted admission recorded the declaration but not the sleeve.
	Reopened []string `json:"reopened,omitempty"`
}
