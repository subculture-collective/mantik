package admit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
)

// Window and plan rules. A trial's window opens at the next session and is
// long enough for 126 sessions under the policy v2 timing rules. A position is
// held as long as the rule says until the window ends: the exit is due, and
// entry closes, ExitLeadSeconds before it. The outcome deadline follows
// OutcomeTailDays later, so an exit that could not fill by then still can.
const (
	WindowDays      = 189
	OutcomeTailDays = 14
	// SafetyHoldingSeconds is the trial book's holding limit in its safety
	// policy, a backstop to each window's own end: no trial position can be
	// held longer than its whole window.
	SafetyHoldingSeconds = WindowDays * 24 * 60 * 60
	// PurgeSeconds is the plan's purge and embargo. The forward-only policy
	// reads no holdout, so they only meet the plan's validation.
	PurgeSeconds            = forward.MaxSeconds
	ExitLeadSeconds         = 5 * 24 * 60 * 60
	ExpectedGapSeconds      = 4 * 24 * 60 * 60
	MinIndependentDecisions = 2
	MaximumDrawdown         = "0.3"
	ReplayTolerance         = "0.01"
	AlphaBasisPoints        = 500
	// BenchmarkAsset is the documented benchmark: a trial is compared with
	// holding SPY over the same window, whatever stocks it trades.
	BenchmarkAsset = "SPY"
	// SettlementCalendar is the cash book's T+1 equity calendar.
	SettlementCalendar = "us-equity-t1-v1"
)

// Benchmark is the hold-SPY benchmark every trial declares.
func Benchmark() (forward.Benchmark, error) {
	s := strategy.Spec{Name: "hold", Version: "1", Params: map[string]string{"asset": BenchmarkAsset}, Data: []string{strategy.KindDailyBars}}
	id, err := s.ID()
	return forward.Benchmark{StrategyID: id, Spec: s}, err
}

// Records are everything admission writes for one lead, in order: the gate
// declaration, then its decision, the forward declaration, the assessment
// plan and last the trial.
type Records struct {
	Gate        strategygate.Declaration
	Declaration forward.Declaration
	Plan        forward.AssessmentPlan
	Trial       forwardtrial.Trial
}

// Build generates a lead's records for book, for a window opening at start.
// at is the admission clock; start must follow it.
func Build(l forwardtrial.Lead, book, run string, start, at time.Time) (Records, error) {
	def, meta, err := compile(l.Theory)
	if err != nil || l.Check.Status != "lead" || l.Check.SetID == "" || l.Check.StrategyID != l.Theory.StrategyID || l.Check.Number != l.Theory.Number || !start.After(at) {
		return Records{}, forwardtrial.ErrInvalid
	}
	ids := forwardtrial.TrialIDs(l.Check.SetID, l.Check.Number, start)
	specRaw, err := json.Marshal(meta)
	if err != nil {
		return Records{}, err
	}
	checkRaw, err := json.Marshal(l.Check)
	if err != nil {
		return Records{}, err
	}
	digest := sha256.Sum256(checkRaw)
	base, err := json.Marshal(l.Check.Inputs.BaseCost)
	if err != nil {
		return Records{}, err
	}
	stress, err := json.Marshal(l.Check.Inputs.StressCost)
	if err != nil {
		return Records{}, err
	}
	assets := slices.Clone(l.Theory.Symbols)
	slices.Sort(assets)
	gate := strategygate.Declaration{
		SettlementCalendar: SettlementCalendar, EngineVersion: l.Check.Inputs.EngineVersion, Account: "cash",
		BaseCost: base, StressCost: stress, Unlevered: true, Assets: assets,
		ID: ids.Gate, Family: ids.Family, ExperimentID: ids.Trial, StrategyID: l.Theory.StrategyID, Balance: l.Check.Inputs.Cash,
		Policy: strategygate.PolicyForwardTrial, Benchmark: "spy", Minimum: "0", Spec: specRaw, Candidates: []strategygate.Variant{}, Calendar: []string{},
		DataSHA256: hex.EncodeToString(digest[:]),
	}
	if err = gate.Validate(); err != nil {
		return Records{}, err
	}
	bench, err := Benchmark()
	if err != nil {
		return Records{}, err
	}
	end := start.AddDate(0, 0, WindowDays)
	decl := forward.Declaration{
		ID: ids.Declaration, Family: ids.Family, GateID: ids.Gate, BookID: book, SleeveID: ids.Sleeve, StrategyID: l.Theory.StrategyID, Spec: meta, Benchmark: bench,
		WindowStart: start.UTC(), WindowEnd: end.UTC(), OutcomeDeadline: end.AddDate(0, 0, OutcomeTailDays).UTC(),
		HoldToWindowEnd: true, EligibilityTTLSeconds: int64(end.Sub(start) / time.Second),
		MinSessions: forward.AssessmentPolicyV2Sessions, MinIndependentDecisions: MinIndependentDecisions, MinimumNetExcess: "0", MaximumDrawdown: MaximumDrawdown, MaxSearchTrials: 1,
		ExitLeadSeconds: ExitLeadSeconds, ExpectedMaxCycleGapSeconds: ExpectedGapSeconds,
	}
	if err = decl.Validate(); err != nil {
		return Records{}, err
	}
	purge := time.Duration(PurgeSeconds) * time.Second
	plan := forward.AssessmentPlan{
		ID: ids.Plan, DeclarationID: ids.Declaration, Policy: forward.AssessmentPolicyForwardOnly,
		TrainEnd: decl.WindowStart, HoldoutStart: decl.WindowStart.Add(2 * purge), PurgeSeconds: PurgeSeconds, EmbargoSeconds: PurgeSeconds,
		AlphaBasisPoints: AlphaBasisPoints, ReplayTolerance: ReplayTolerance,
	}
	if err = plan.Validate(decl, at); err != nil {
		return Records{}, err
	}
	definition, err := json.Marshal(def)
	if err != nil {
		return Records{}, err
	}
	trial := forwardtrial.Trial{
		Schema: forwardtrial.TrialSchema, ID: ids.Trial, RunID: run, BookID: book, SetID: l.Check.SetID, Number: l.Check.Number, Attempt: l.Check.Attempt,
		Symbol: l.Check.Symbol, StrategyID: l.Theory.StrategyID, Name: l.Theory.Name, Symbols: slices.Clone(l.Theory.Symbols), Definition: definition, Score: l.Check.Score,
		Family: ids.Family, SleeveID: ids.Sleeve, GateID: ids.Gate, DeclarationID: ids.Declaration, PlanID: ids.Plan,
		WindowStart: decl.WindowStart, WindowEnd: decl.WindowEnd, OutcomeDeadline: decl.OutcomeDeadline, AdmittedAt: at.UTC(),
	}
	if err = trial.Validate(); err != nil {
		return Records{}, err
	}
	return Records{Gate: gate, Declaration: decl, Plan: plan, Trial: trial}, nil
}

// GateDecision is the forward-trial gate's only decision: forward_only, with
// no historical credit. family is the gate family's registry, which admission
// keeps empty. at is the gate's declaration clock, so a retry decides the same.
func GateDecision(g strategygate.Declaration, family []strategytrial.Record, at time.Time) (strategygate.Decision, error) {
	if g.Policy != strategygate.PolicyForwardTrial {
		return strategygate.Decision{}, forwardtrial.ErrInvalid
	}
	declaration, err := strategygate.Hash(g)
	if err != nil {
		return strategygate.Decision{}, err
	}
	if family == nil {
		family = []strategytrial.Record{}
	}
	familyHash, err := strategygate.Hash(family)
	if err != nil {
		return strategygate.Decision{}, err
	}
	d := strategygate.Decision{
		ID: g.ID, StrategyID: g.StrategyID, DeclarationSHA256: declaration, FamilySHA256: familyHash, Policy: g.Policy,
		EvidenceClass: "forward_only", Status: "forward_only", Stage: "incubation", Minimum: g.Minimum, SearchTotal: int64(len(family)),
		Checks: []strategygate.Check{
			{Code: "backtest_gate", Skipped: true, Reason: "model_proposed_theory_earns_no_historical_credit"},
			{Code: "theory_check", Passed: true, Reason: "history_check_lead"},
		},
		Diagnostics: []strategygate.Diagnostic{}, At: at.UTC(),
	}
	return d, d.Validate()
}
