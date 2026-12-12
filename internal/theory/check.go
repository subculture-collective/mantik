package theory

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/executioncost"
)

// CheckSchema names a stored history check (research loop step 3).
const CheckSchema = "mantik-theory-check-v1"

// Check outcomes. A lead passed the check's filter and nothing more; a
// dropped theory failed it; a failed check could not run.
const (
	Lead   = "lead"
	Failed = "failed"
)

const (
	// MaxCheckAttempts is how many times a theory is checked when the check
	// itself fails. A lead or a drop ends it.
	MaxCheckAttempts = 3
	// MaxCheckBytes bounds one stored check.
	MaxCheckBytes = 256 << 10
)

// Check is the stored record of one history check of one kept theory. It is
// a filter, not evidence: nothing in it counts toward qualification, and it
// cannot place an order, size a position or start a trial.
type Check struct {
	Schema  string `json:"schema"`
	SetID   string `json:"set_id"`
	Number  int    `json:"number"`
	Attempt int    `json:"attempt"`
	// Symbol is the investigated stock, StrategyID and Name the theory's.
	Symbol     string `json:"symbol"`
	StrategyID string `json:"strategy_id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	// Reason says why a theory was dropped or a check failed, or what a
	// lead passed.
	Reason string `json:"reason"`
	// Score is a lead's deflated Sharpe ratio, the probability that its
	// base Sharpe beats the best expected from as many tries with no skill.
	// Step 4 ranks leads by it.
	Score *float64 `json:"score,omitempty"`
	// Repeats, on a dropped check, names the earlier theory with the same
	// rule on the same stocks that made this one a repeat. Such a check reads
	// and runs nothing.
	Repeats *Ref `json:"repeats,omitempty"`
	// DataDrop, on a dropped check, says the check dropped the theory for
	// its data, not its rule: a stock is not a listed, tradable US stock,
	// the stocks have too little history, or one has a corporate action the
	// check cannot adjust for. That is no verdict on the rule, so a later
	// theory with the same rule on the same stocks is checked again.
	DataDrop  bool          `json:"data_drop,omitempty"`
	Inputs    CheckInputs   `json:"inputs"`
	Results   *CheckResults `json:"results,omitempty"`
	StartedAt time.Time     `json:"started_at"`
	CheckedAt time.Time     `json:"checked_at"`
}

// CheckAsset is one stock the theory trades: the Alpaca asset its bars are
// stored under and the stored bars the check read.
type CheckAsset struct {
	Symbol  string `json:"symbol"`
	AssetID string `json:"asset_id,omitempty"`
	First   string `json:"first,omitempty"`
	Last    string `json:"last,omitempty"`
	Bars    int    `json:"bars"`
}

// CheckInputs are what the check ran on.
type CheckInputs struct {
	Assets []CheckAsset `json:"assets"`
	// HistoryFrom is the first session every stock has a bar. From is the
	// first decision, Warmup sessions later; To is the last session.
	HistoryFrom string `json:"history_from,omitempty"`
	From        string `json:"from,omitempty"`
	To          string `json:"to,omitempty"`
	Sessions    int    `json:"sessions,omitempty"`
	Warmup      int    `json:"warmup"`
	Cash        string `json:"cash"`
	Account     string `json:"account"`
	// Unlevered runs clip buys to settled cash after costs and stop on a
	// short target.
	Unlevered  bool                `json:"unlevered"`
	BaseCost   executioncost.Model `json:"base_cost"`
	StressCost executioncost.Model `json:"stress_cost"`
	// BarRule says which bar revision the check read and when it assumed
	// each bar was known; ActionRule does the same for splits and dividends.
	BarRule    string `json:"bar_rule"`
	ActionRule string `json:"action_rule"`
	Splits     int    `json:"splits"`
	Dividends  int    `json:"dividends"`
	// Cutoff is the proposing model's published training cutoff. Without
	// one, every result counts as before the cutoff and CutoffNote says so.
	Cutoff        *Cutoff  `json:"cutoff,omitempty"`
	CutoffNote    string   `json:"cutoff_note"`
	DataSHA256    string   `json:"data_sha256,omitempty"`
	EngineVersion string   `json:"engine_version"`
	Family        string   `json:"family"`
	Trials        []string `json:"trials"`
	// Requests counts the provider responses the check read; the bar counts
	// say what it added to the daily bar store.
	Requests      int `json:"requests"`
	BarsInserted  int `json:"bars_inserted"`
	BarsCorrected int `json:"bars_corrected"`
}

// Run is one engine run: the theory at base or stress cost, or a neighbour.
type Run struct {
	Role       string `json:"role"`
	Change     string `json:"change,omitempty"`
	TrialID    string `json:"trial_id,omitempty"`
	StrategyID string `json:"strategy_id,omitempty"`
	// Skipped says why a neighbour did not run.
	Skipped     string `json:"skipped,omitempty"`
	SlippageBps string `json:"slippage_bps,omitempty"`
	Sessions    int    `json:"sessions,omitempty"`
	// NetReturn is the time-weighted return after costs.
	NetReturn string `json:"net_return,omitempty"`
	// Sharpe is per session, not annualized.
	Sharpe       *float64 `json:"sharpe,omitempty"`
	MaxDrawdown  string   `json:"max_drawdown,omitempty"`
	Fills        int      `json:"fills"`
	Refusals     int      `json:"refusals"`
	Turnover     string   `json:"turnover,omitempty"`
	CostPaid     string   `json:"cost_paid,omitempty"`
	AverageGross string   `json:"average_gross,omitempty"`
	CashDays     int      `json:"cash_days"`
}

// Year is the base run's return in one calendar year.
type Year struct {
	Year      int    `json:"year"`
	Sessions  int    `json:"sessions"`
	NetReturn string `json:"net_return"`
}

// Period is the base run's daily returns over part of the window. The
// moments are per session; Unavailable says why they are missing.
type Period struct {
	From        string   `json:"from,omitempty"`
	To          string   `json:"to,omitempty"`
	Sessions    int      `json:"sessions"`
	NetReturn   string   `json:"net_return,omitempty"`
	Sharpe      *float64 `json:"sharpe,omitempty"`
	Skewness    *float64 `json:"skewness,omitempty"`
	Kurtosis    *float64 `json:"kurtosis,omitempty"`
	Unavailable string   `json:"unavailable,omitempty"`
}

// Deflated is the base Sharpe discounted for every theory checked so far.
// Theories is n, the distinct theories whose base run started; TrialSharpeSD
// is the spread of base Sharpes it assumes.
type Deflated struct {
	Value         *float64 `json:"value,omitempty"`
	Unavailable   string   `json:"unavailable,omitempty"`
	Theories      int64    `json:"theories"`
	TrialSharpeSD float64  `json:"trial_sharpe_sd"`
	Observations  int      `json:"observations"`
}

// CheckResults are the runs and the base run's scores.
type CheckResults struct {
	Base       Run    `json:"base"`
	Stress     Run    `json:"stress"`
	Neighbours []Run  `json:"neighbours"`
	Years      []Year `json:"years"`
	Whole      Period `json:"whole"`
	// BeforeCutoff holds sessions on or before the cutoff, AfterCutoff the
	// rest.
	BeforeCutoff Period   `json:"before_cutoff"`
	AfterCutoff  Period   `json:"after_cutoff"`
	Deflated     Deflated `json:"deflated"`
}

// Validate checks a check before it is stored or after it is read.
func (c Check) Validate() error {
	fail := func(what string) error { return fmt.Errorf("%w: theory check %s", ErrInvalid, what) }
	switch {
	case c.Schema != CheckSchema || !idPattern.MatchString(c.SetID) || c.Number < 1 || c.Number > MaxProposals || c.Attempt < 1 || c.Attempt > MaxCheckAttempts:
		return fail("header")
	case !symbolPattern.MatchString(c.Symbol) || c.StrategyID == "" || !slices.Contains([]string{Lead, Dropped, Failed}, c.Status) || !Text(c.Reason, 1, 600):
		return fail("outcome")
	case c.StartedAt.IsZero() || c.CheckedAt.Before(c.StartedAt) || c.Inputs.Assets == nil || c.Inputs.Trials == nil || c.Inputs.CutoffNote == "":
		return fail("inputs")
	case c.Status == Lead && c.Results == nil, c.Status != Lead && c.Score != nil:
		return fail("score")
	case c.Score != nil && (math.IsNaN(*c.Score) || *c.Score < 0 || *c.Score > 1):
		return fail("score")
	case !c.Repeats.valid(), c.Repeats != nil && (c.Status != Dropped || c.Results != nil || len(c.Inputs.Trials) > 0 || c.Repeats.SetID == c.SetID && c.Repeats.Number == c.Number):
		return fail("repeat")
	case c.DataDrop && (c.Status != Dropped || c.Repeats != nil):
		return fail("data drop")
	}
	if raw, err := json.Marshal(c); err != nil || len(raw) > MaxCheckBytes {
		return fmt.Errorf("%w: a theory check is at most %d bytes", ErrInvalid, MaxCheckBytes)
	}
	return nil
}

// BaseStarted reports whether the check started its base run, which counts
// the theory in the deflated Sharpe's n.
func (c Check) BaseStarted() bool { return len(c.Inputs.Trials) > 0 }

// BaseSharpe is the per-session Sharpe of a completed base run.
func (c Check) BaseSharpe() (float64, bool) {
	if c.Results == nil || c.Results.Base.Sharpe == nil {
		return 0, false
	}
	return *c.Results.Base.Sharpe, true
}

// CheckTally is what the deflated Sharpe reads from earlier checks.
type CheckTally struct {
	SetID  string   `json:"set_id"`
	Number int      `json:"number"`
	Sharpe *float64 `json:"sharpe,omitempty"`
}
