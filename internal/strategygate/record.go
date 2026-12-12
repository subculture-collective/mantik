// Package strategygate defines immutable backtest declarations and their recorded
// decisions. A decision grants at most paper incubation, never qualification.
package strategygate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"regexp"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
)

var (
	ErrInvalid   = errors.New("invalid strategy gate record")
	ErrConflict  = errors.New("strategy gate record conflicts")
	ErrNotFound  = errors.New("strategy gate not found")
	strategyHash = regexp.MustCompile(`^strategy-[a-f0-9]{64}$`)
	digest       = regexp.MustCompile(`^[a-f0-9]{64}$`)
	ruleID       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	bound        = regexp.MustCompile(`^(0|[1-9][0-9]{0,2})(\.[0-9]{1,12})?$`)
)

// Variant freezes one named strategy version before running the experiment.
type Variant struct {
	Name    string
	Spec    json.RawMessage
	Minimum json.RawMessage
}

// Reference is a retained, dated benchmark declaration.
type Reference struct {
	Name, DataSHA256 string
	Returns          []ReferenceReturn
}

// ReferenceReturn is one decimal daily benchmark return.
type ReferenceReturn struct{ Date, Return string }

// Declaration freezes the family, calendar, recipe neighbours, current capital
// and benchmark inputs before any attempt starts. Coverage and Availability are
// trusted source-review assertions, not attestations inferred from a hash.
// The walk-forward CLI computes both instead and records its PublicationRule.
type Declaration struct {
	SettlementCalendar                                                                       string
	EngineVersion, Account                                                                   string
	BaseCost, StressCost                                                                     json.RawMessage
	Unlevered                                                                                bool
	Assets                                                                                   []string
	ID, Family, ExperimentID, StrategyID, BaseCandidate, Balance, Policy, Benchmark, Minimum string
	Spec                                                                                     json.RawMessage
	Candidates                                                                               []Variant
	Calendar                                                                                 []string
	Train, Test, Purge, Embargo                                                              int
	Cash, SPY                                                                                Reference
	DataSHA256                                                                               string
	// PublicationRule names the reviewed availability rule that derived the
	// bars' clocks, when one was applied. Empty keeps older hashes unchanged.
	PublicationRule        string `json:",omitempty"`
	Coverage, Availability bool
	// DailyReturnBound, when set, fails any trial with a one-day return whose
	// magnitude exceeds it. Measurement, when set, is the computed action
	// coverage and benchmark self-check. Both are empty on older declarations,
	// which keep their original bytes and decisions.
	DailyReturnBound string       `json:",omitempty"`
	Measurement      *Measurement `json:",omitempty"`
	// Pooled holds the backtest-gate-v3 inputs and is nil under v1 and v2.
	// Under v3, Benchmark is "declared" and SPY holds the declared
	// benchmark's total returns, named by Pooled.Benchmark.Name.
	Pooled *PooledAlpha `json:",omitempty"`
	// Shorting economics (#262, Epic L #256/#257): declared borrow rates per
	// asset, financing rate on debit balances, and the gross leverage
	// ceiling. Empty keeps older declarations byte-identical and runs with
	// no borrow/financing accrual beyond the account rules.
	BorrowRates      map[string]string `json:",omitempty"`
	FinancingRate    string            `json:",omitempty"`
	MaxGrossLeverage string            `json:",omitempty"`
}

// PooledAlpha is the backtest-gate-v3 declaration (#158): fixed rules scored
// on one pooled record of every session after Warmup, as total return over
// the dated cash rate, by one one-sided Newey-West t-test on the intercept of
// a regression on the declared benchmark, at 0.05/K.
type PooledAlpha struct {
	// Warmup is the number of calendar sessions read as history only. Runs
	// start at Calendar[Warmup] and score every session from there on.
	Warmup int `json:"warmup"`
	// Lag is the Newey-West lag in sessions.
	Lag int `json:"lag"`
	// K is the programme's hypothesis budget; the test's level is 0.05/K.
	K         int                  `json:"k"`
	Benchmark BenchmarkDeclaration `json:"benchmark"`
	Power     Power                `json:"power"`
}

// BenchmarkDeclaration fixes the benchmark before any data is read: fixed
// weights over retained assets, reset to those weights on the declared
// cadence, as total return. One component with weight 1 is a single-asset
// benchmark. Nothing changes it after the declaration.
type BenchmarkDeclaration struct {
	Name       string      `json:"name"`
	Components []Component `json:"components"`
	// Rebalance is "monthly" (reset at the close before the first session
	// of each calendar month) or "none" (buy and hold from the first session).
	Rebalance string `json:"rebalance"`
}

// Component is one benchmark asset and its fixed weight, as decimal text.
type Component struct {
	Asset  string `json:"asset"`
	Weight string `json:"weight"`
}

// Power records, before any trial runs, the chance the test passes at true
// appraisal ratios (annual alpha over annual residual volatility) of 0.3 and
// 1.0, under the normal approximation:
//
//	power(AR) = Φ(AR·√(Sessions/252) − z(1 − Level))
//
// Values are decimal text at four places.
type Power struct {
	Sessions     int    `json:"sessions"`
	Level        string `json:"level"`
	CriticalT    string `json:"critical_t"`
	Appraisal0_3 string `json:"appraisal_0_3"`
	Appraisal1_0 string `json:"appraisal_1_0"`
}

// Measurement is the computed source review that a walk-forward gate records
// before declaring. A gate whose measurement fails is refused, not declared.
// Under backtest-gate-v3 Benchmark is unused and Components holds one
// self-check per declared benchmark component.
type Measurement struct {
	Actions    ActionCoverage      `json:"actions"`
	Benchmark  BenchmarkTracking   `json:"benchmark"`
	Components []BenchmarkTracking `json:"components,omitempty"`
	// Macro names, per declared RTDSM series, the vintages the runs could
	// read and the retained workbook responses they came from. It is empty
	// when no candidate reads a macro series, so earlier measurements keep
	// their bytes.
	Macro []MacroVintages `json:"macro,omitempty"`
}

// MacroVintages is one RTDSM series' vintages as a gate read them: every
// vintage known at a decision clock from the first decision session to the
// last, under Rule, from the retained workbooks named by their SHA-256.
type MacroVintages struct {
	Series    string   `json:"series"`
	Rule      string   `json:"rule"`
	From      string   `json:"from"`
	To        string   `json:"to"`
	Vintages  int      `json:"vintages"`
	Responses []string `json:"responses"`
}

// ActionCoverage reports, per gate asset, the splits and cash dividends taken
// from retained provider responses. Complete requires every asset's calendar
// to be covered by complete retained pages and no refused action.
//
// Source names where the actions came from when it is not the retained Alpaca
// corporate-action pages; it is empty for those, so earlier measurements keep
// their bytes.
type ActionCoverage struct {
	Rule     string        `json:"rule"`
	Source   string        `json:"source,omitempty"`
	Complete bool          `json:"complete"`
	Assets   []AssetAction `json:"assets"`
}

// AssetAction is one asset's action review. Duplicates counts repeated
// provider records collapsed into one action. Uncovered lists the first
// calendar sessions that no complete retained page covers. RuleClocks counts
// actions whose knowledge clock came from the rule instead of their receipt.
// PayLag and Assumed are set only when a cash dividend without a pay date was
// given one by the pay-lag rule; they are empty otherwise, so earlier
// measurements keep their bytes.
type AssetAction struct {
	Asset      string           `json:"asset"`
	Symbols    []string         `json:"symbols"`
	Pages      int              `json:"pages"`
	Splits     int              `json:"splits"`
	Dividends  int              `json:"dividends"`
	Duplicates int              `json:"duplicates"`
	RuleClocks int              `json:"rule_clocks"`
	Uncovered  []string         `json:"uncovered"`
	Excluded   []ExcludedAction `json:"excluded"`
	Refused    []ExcludedAction `json:"refused"`
	PayLag     *PayLag          `json:"pay_lag,omitempty"`
	Assumed    []AssumedPayDate `json:"assumed_pay_date,omitempty"`
}

// PayLag is the asset's median ex-date to pay-date lag in exchange sessions,
// taken from Records cash dividends that list both dates.
type PayLag struct {
	Rule     string `json:"rule"`
	Sessions int    `json:"sessions"`
	Records  int    `json:"records"`
}

// AssumedPayDate is a cash dividend listed without a pay date that the
// pay-lag rule paid on PayDate. It is an assumption, not a provider fact.
type AssumedPayDate struct {
	SourceID string `json:"source_id"`
	ExDate   string `json:"ex_date"`
	PayDate  string `json:"pay_date"`
}

// ExcludedAction names a provider record that was not applied and why.
type ExcludedAction struct {
	SourceID string `json:"source_id"`
	Kind     string `json:"kind"`
	ExDate   string `json:"ex_date"`
	Reason   string `json:"reason"`
}

// BenchmarkTracking compares a buy-and-hold engine run of the benchmark asset
// with the declared benchmark reference over the sessions after the first
// close with a position. The gap may not exceed the run's cost as a share of
// its starting equity plus Slack, which covers dividends that the engine pays
// as cash on the pay date while the reference reinvests them. DividendWait is
// set only when the gap exceeds that: the share of it that those unpaid
// dividends explain, which is then left out of the comparison.
type BenchmarkTracking struct {
	Asset           string `json:"asset"`
	From            string `json:"from"`
	To              string `json:"to"`
	RunGrowth       string `json:"run_growth"`
	ReferenceGrowth string `json:"reference_growth"`
	Gap             string `json:"gap"`
	CostShare       string `json:"cost_share"`
	Slack           string `json:"slack"`
	DividendWait    string `json:"dividend_wait,omitempty"`
	Passed          bool   `json:"passed"`
}

// Validate checks bounded declaration shape. The backtest evaluator also checks
// strategy identities and the exact registry experiments before deciding.
// validateShortingTerms checks the declared shorting economics (#262):
// borrow rates name declared assets with non-negative decimal rates,
// financing rate is a non-negative decimal, leverage ceiling is positive
// and above 1.0 only on margin books. Empty terms are valid (legacy).
func validateShortingTerms(d Declaration) error {
	assets := map[string]bool{}
	for _, a := range d.Assets {
		assets[a] = true
	}
	for asset, rateText := range d.BorrowRates {
		rate, ok := new(big.Rat).SetString(rateText)
		if !assets[asset] || !ok || !bound.MatchString(rateText) || rate.Sign() < 0 {
			return ErrInvalid
		}
	}
	if d.FinancingRate != "" {
		rate, ok := new(big.Rat).SetString(d.FinancingRate)
		if !ok || !bound.MatchString(d.FinancingRate) || rate.Sign() < 0 {
			return ErrInvalid
		}
	}
	if d.MaxGrossLeverage != "" {
		ceiling, ok := new(big.Rat).SetString(d.MaxGrossLeverage)
		if !ok || !bound.MatchString(d.MaxGrossLeverage) || ceiling.Sign() <= 0 {
			return ErrInvalid
		}
		if d.Account != "margin" && ceiling.Cmp(big.NewRat(1, 1)) > 0 {
			return ErrInvalid
		}
	}
	return nil
}

func (d Declaration) Validate() error {
	if !strategytrial.ValidID(d.ID) || !strategytrial.ValidFamily(d.Family) || !strategyHash.MatchString(d.StrategyID) || !json.Valid(d.Spec) || len(d.Spec) > 64<<10 || !digest.MatchString(d.DataSHA256) || len(d.Candidates) > 32 || len(d.Calendar) > 20000 || !ValidPolicy(d.Policy) || (d.Policy == PolicyV3) != (d.Pooled != nil) || (d.Policy == PolicyV3) != (d.Benchmark == "declared") || (d.Policy != PolicyV3 && d.Benchmark != "cash" && d.Benchmark != "spy") || d.PublicationRule != "" && !ruleID.MatchString(d.PublicationRule) {
		return ErrInvalid
	}
	if d.DailyReturnBound != "" {
		b, ok := new(big.Rat).SetString(d.DailyReturnBound)
		if !ok || !bound.MatchString(d.DailyReturnBound) || b.Sign() <= 0 {
			return ErrInvalid
		}
	}
	if err := validateShortingTerms(d); err != nil {
		return err
	}
	raw, e := json.Marshal(d)
	if e != nil || len(raw) > 2<<20 {
		return ErrInvalid
	}
	return nil
}

// Hash binds a retained record to the exact predeclared evidence and rules.
func Hash(v any) (string, error) {
	raw, e := json.Marshal(v)
	if e != nil {
		return "", e
	}
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:]), nil
}

// Check retains each failed, passed or explicitly skipped check and its reason.
type Check struct {
	Code, Reason    string
	Passed, Skipped bool
}

// Metric preserves both values and explicit unavailability in a gate report.
type Metric struct {
	Value  *float64
	Reason string
}

// Diagnostic records the actual statistics behind a fold's checks. Under
// backtest-gate-v3 it records one pooled run, or with Period one calendar
// year of the base run, which is reported and never checked.
type Diagnostic struct {
	TrialID                         string
	DSR, PBO, CashExcess, SPYExcess Metric
	Alpha                           *Alpha `json:",omitempty"`
}

// Alpha is a regression of a run's excess returns on the benchmark's excess
// returns. AlphaPerSession and Beta are the OLS estimates; T is the intercept
// over its Newey-West standard error; AnnualAlpha is 252 times the intercept.
type Alpha struct {
	Period          string `json:",omitempty"`
	Sessions        int
	AlphaPerSession *float64 `json:",omitempty"`
	AnnualAlpha     *float64 `json:",omitempty"`
	Beta            *float64 `json:",omitempty"`
	T               *float64 `json:",omitempty"`
	Reason          string   `json:",omitempty"`
}

// Decision names an immutable policy and complete registry snapshot. A later
// family start invalidates using an old decision for a new incubation entry.
type Decision struct {
	ID, StrategyID, DeclarationSHA256, FamilySHA256, Policy string
	EvidenceClass                                           string
	Status, Stage, Minimum                                  string
	SearchTotal                                             int64
	Checks                                                  []Check
	Diagnostics                                             []Diagnostic
	At                                                      time.Time
}

// Gate policies. v1 deflates the Sharpe ratio by every registry start in the
// family; v2 by the number of distinct strategy configurations started, since
// folds, cost-stress and train runs of one configuration are not extra
// selections (#148). v3 (#158) replaces per-fold statistics with one pooled
// alpha test against a declared benchmark. All register and report every
// start.
const (
	PolicyV1 = "backtest-gate-v1"
	PolicyV2 = "backtest-gate-v2"
	PolicyV3 = "backtest-gate-v3"
)

// PolicyForwardTrial admits a model-proposed theory that the history check
// made a lead (research loop step 4). It runs no backtest and earns no
// historical credit (owner decision 9): its only admissible status is
// forward_only, so the theory trades as a forward trial at the forward-only
// cap. Admission code records it; the backtest evaluator refuses it.
const PolicyForwardTrial = "forward-trial-v1"

// ValidPolicy reports whether a declaration names a known gate policy.
func ValidPolicy(p string) bool {
	return p == PolicyV1 || p == PolicyV2 || p == PolicyV3 || p == PolicyForwardTrial
}

// AdmitsIncubation excludes synthetic and legacy unclassified decisions from
// new exposure. Forward-only models have no historical performance admission.
// Operational probes are admitted to exercise the paper lifecycle only; they
// make no performance claim and can never be bound to forward qualification.
func (d Decision) AdmitsIncubation() bool {
	return d.Stage == "incubation" && (d.Status == "passed" && d.EvidenceClass == "historical_market_unqualified" || d.Status == "forward_only" && d.EvidenceClass == "forward_only" || d.Status == "probe" && d.EvidenceClass == "operational_probe")
}

// AdmissionStatus is the only non-failed decision status a spec may receive:
// forward_only for model-driven specs, probe for operational probes, and
// passed for every other strategy.
func AdmissionStatus(modelDriven, probe bool) string {
	switch {
	case modelDriven:
		return "forward_only"
	case probe:
		return "probe"
	}
	return "passed"
}

// AdmissionStatusFor is AdmissionStatus under a declaration's policy. A
// forward-trial gate admits only a fixed rule, and only as forward_only; it
// has no admissible status for a model-driven or probe spec. Every other
// policy keeps AdmissionStatus unchanged.
func AdmissionStatusFor(policy string, modelDriven, probe bool) string {
	if policy == PolicyForwardTrial {
		if modelDriven || probe {
			return ""
		}
		return "forward_only"
	}
	return AdmissionStatus(modelDriven, probe)
}

// Validate checks internal status/check consistency, not external provenance.
func (d Decision) Validate() error {
	if !strategytrial.ValidID(d.ID) || !strategyHash.MatchString(d.StrategyID) || !digest.MatchString(d.DeclarationSHA256) || !digest.MatchString(d.FamilySHA256) || !ValidPolicy(d.Policy) || d.At.IsZero() || len(d.Checks) == 0 || len(d.Checks) > 20000 || d.SearchTotal < 0 {
		return ErrInvalid
	}
	fail := false
	for _, c := range d.Checks {
		if c.Code == "" || c.Reason == "" || c.Passed && c.Skipped {
			return ErrInvalid
		}
		if !c.Passed && !c.Skipped {
			fail = true
		}
	}
	switch d.Status {
	case "failed":
		if !fail || d.Stage != "idea" {
			return ErrInvalid
		}
	case "passed", "forward_only", "probe":
		if fail || !d.AdmitsIncubation() {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}

// Record pairs the stored declaration clock with its optional final decision.
type Record struct {
	Declaration Declaration
	DeclaredAt  time.Time
	Decision    *Decision
}

// Store keeps declarations and final decisions append-only and retry-safe.
type Store interface {
	DeclareStrategyGate(context.Context, Declaration) (Record, error)
	RecordStrategyGate(context.Context, Decision) (Record, error)
	StrategyGate(context.Context, string) (Record, error)
}
