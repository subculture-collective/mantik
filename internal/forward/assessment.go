package forward

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"math/big"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
)

const AssessmentPolicy = "prospective-purged-day-sign-v1"

// AssessmentPolicyV2 is the daily-alpha policy (#167): daily marked sleeve
// returns against an exposure-matched benchmark over a 126-session window,
// combined with the gate's backtest alpha t. v1 assessments replay unchanged.
const AssessmentPolicyV2 = "prospective-daily-alpha-v2"

// AssessmentPolicyForwardOnly is the forward-only policy a forward trial is
// declared under (research loop step 4): its forward record alone, with no
// gate alpha, judged at a level divided by the trials admitted in the same
// programme. It uses the v2 window rules. Step 5 builds its scoring; until
// then an assessment under it is unavailable.
const AssessmentPolicyForwardOnly = "prospective-forward-only-v1"

// AssessmentPolicyV2Sessions is the fixed v2 window length in sessions.
const AssessmentPolicyV2Sessions = 126

// assessmentPolicyV2Span is the shortest time from a window's start to its
// outcome deadline that always holds 126 sessions: 27 weeks have 135 weekdays,
// at most nine of them exchange holidays.
const assessmentPolicyV2Span = 189 * 24 * time.Hour

// PendingSearchTotal marks a storage-observed unavailable family count on a
// protective collection. It is not a finite N and cannot earn assessment credit.
const PendingSearchTotal int64 = -1

// AssessmentPlan supplements v1 without rewriting its canonical bytes. All
// selection, cost, benchmark and sample minima remain pinned by Declaration.
type AssessmentPlan struct {
	ID, DeclarationID, Policy    string
	TrainEnd, HoldoutStart       time.Time
	PurgeSeconds, EmbargoSeconds int64
	AlphaBasisPoints             int64
	// ReplayTolerance is the v2 paper-vs-replay consistency tolerance as a
	// decimal fraction of episode capital. Empty for v1 plans.
	ReplayTolerance string `json:",omitempty"`
}

func (p AssessmentPlan) Validate(d Declaration, at time.Time) error {
	if !strategytrial.ValidID(p.ID) || len(p.ID) > 64 || p.DeclarationID != d.ID || p.Policy != AssessmentPolicy && p.Policy != AssessmentPolicyV2 && p.Policy != AssessmentPolicyForwardOnly || !at.Before(d.WindowStart) || p.TrainEnd.Before(d.WindowStart) || !p.HoldoutStart.Before(d.WindowEnd) || p.PurgeSeconds < d.MaxHoldingSeconds || p.EmbargoSeconds < d.MaxHoldingSeconds || p.PurgeSeconds > MaxSeconds || p.EmbargoSeconds > MaxSeconds || p.HoldoutStart.Before(p.TrainEnd.Add(time.Duration(p.PurgeSeconds+p.EmbargoSeconds)*time.Second)) || p.AlphaBasisPoints < 1 || p.AlphaBasisPoints > 1000 {
		return ErrInvalid
	}
	if p.Policy == AssessmentPolicyV2 || p.Policy == AssessmentPolicyForwardOnly {
		// A declaration that cannot pass under v2 is refused up front: it
		// must declare a replay tolerance, and cycles must be able to run on
		// 126 sessions. They may run until the outcome deadline, so the
		// window itself only has to cover most of that span. See #167.
		tol, ok := new(big.Rat).SetString(p.ReplayTolerance)
		if !ok || tol.Sign() < 0 || d.MinSessions != AssessmentPolicyV2Sessions || d.MinIndependentDecisions > AssessmentPolicyV2Sessions || d.WindowEnd.Sub(d.WindowStart) < 168*24*time.Hour || d.OutcomeDeadline.Sub(d.WindowStart) < assessmentPolicyV2Span {
			return ErrInvalid
		}
	} else if p.ReplayTolerance != "" {
		return ErrInvalid
	}
	return nil
}

// AssessmentPlanRecord retains the original clock and complete declaration hash.
type AssessmentPlanRecord struct {
	Plan                      AssessmentPlan
	DeclaredAt                time.Time
	DeclarationSHA256, SHA256 string
}

// BenchmarkObservation is an observed total-return index, including cash yield
// or SPY distributions. Raw retains the original collector statement; its digest
// and original knowledge clocks are never replaced by an assessment timestamp.
// This is source input, not a return or qualification assertion.
type BenchmarkObservation struct {
	StrategyID                         string `json:"strategy_id"`
	Index, EvidenceClass, SourceSHA256 string
	ObservedAt, ReceivedAt             time.Time
	Raw                                []byte
}

func (b BenchmarkObservation) Validate(at time.Time) error {
	var source struct {
		StrategyID, Index, EvidenceClass string
		ObservedAt, ReceivedAt           time.Time
	}
	if json.Unmarshal(b.Raw, &source) != nil || source.StrategyID != b.StrategyID || source.Index != b.Index || source.EvidenceClass != b.EvidenceClass || !source.ObservedAt.Equal(b.ObservedAt) || !source.ReceivedAt.Equal(b.ReceivedAt) {
		return ErrInvalid
	}
	n, ok := new(big.Rat).SetString(b.Index)
	if len(b.Index) > 40 || !decimal.MatchString(b.Index) || !ok || n.Sign() <= 0 || b.EvidenceClass != "prospective_market_unqualified" || b.ObservedAt.IsZero() || b.ReceivedAt.Before(b.ObservedAt) || b.ReceivedAt.After(at) || at.Sub(b.ObservedAt) > time.Minute || len(b.Raw) == 0 || len(b.Raw) > 64<<10 || !json.Valid(b.Raw) || SourceDigest(b.Raw) != b.SourceSHA256 {
		return ErrInvalid
	}
	return nil
}

// Collection identifies new execution under an already retained assessment
// plan. Incubation plans cannot gain this field through an assessment or retry.
type Collection struct {
	// SearchTotal is stamped by the fenced collector, never accepted from an input manifest.
	SearchTotal     *int64          `json:",omitempty"`
	Input           json.RawMessage `json:",omitempty"`
	PlanID          string
	DecisionSources []json.RawMessage `json:",omitempty"`
	Benchmark       BenchmarkObservation
}

// Assessment retains exact inputs, integer sign-test evidence and reasons.
// Empty metrics mean unavailable; successful statistics alone grant no credit.
type Assessment struct {
	PlanID, DeclarationID, StrategyID, SleeveID, Policy                  string
	At                                                                   time.Time
	Status, Reason                                                       string
	PlanSHA256, WindowSHA256, SourceSHA256, JournalSHA256, FamilySHA256  string
	JournalVersion                                                       int64
	SearchStarts                                                         []strategytrial.Start
	SearchTotal                                                          int64
	Sessions, IndependentDecisions, PositiveDays                         int
	PValue, AdjustedPValue, NetExcess, MaximumDrawdown, Fees, CashEffect string
	NetReturn, BenchmarkReturn, ModelFees                                string
	FillSHA256                                                           []string
	QualificationCredit                                                  bool
	SHA256                                                               string
	// v2-only evidence (empty for v1 assessments, preserving their bytes).
	ExcludedDays int    `json:",omitempty"`
	AlphaT       string `json:",omitempty"`
	CombinedT    string `json:",omitempty"`
	CriticalT    string `json:",omitempty"`
}

type AssessmentStore interface {
	DeclareForwardAssessment(context.Context, AssessmentPlan, func() time.Time) (AssessmentPlanRecord, error)
	ForwardAssessmentPlan(context.Context, string) (AssessmentPlanRecord, error)
	AssessForward(context.Context, string, func() time.Time) (Assessment, error)
}

// SourceDigest hashes original source bytes without JSON normalization.
func SourceDigest(raw []byte) string { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }

// CriticalT is the one-sided normal critical value at 0.05/k, matching the
// gate's pooled-alpha level. Implemented here (Acklam's approximation) so
// the storage assessor need not import the backtest package.
func CriticalT(k int) float64 {
	if k < 1 {
		k = 1
	}
	return invNormalCDF(1 - 0.05/float64(k))
}

func invNormalCDF(p float64) float64 {
	if p <= 0 {
		return -8
	}
	if p >= 1 {
		return 8
	}
	a := []float64{-3.969683028665376e+01, 2.209460984245205e+02, -2.759285984469534e+02, 1.383577518672690e+02, -3.066479806614716e+01, 2.506628277459239e+00}
	b := []float64{-5.447609879822406e+01, 1.615858368580409e+02, -1.556989798598866e+02, 6.680131188771972e+01, -1.328068155288572e+01}
	c := []float64{-7.784894002430293e-03, -3.223964580411365e-01, -2.400758277161838e+00, -2.549732539343734e+00, 4.374664141464968e+00, 2.938163982698783e+00}
	d := []float64{7.784695709041462e-03, 3.224671290700398e-01, 2.445134137142996e+00, 3.754408661907416e+00}
	plow, phigh := 0.02425, 1-0.02425
	var q, r float64
	if p < plow {
		q = math.Sqrt(-2 * math.Log(p))
		return (((((c[0]*q+c[1])*q+c[2])*q+c[3])*q+c[4])*q + c[5]) / ((((d[0]*q+d[1])*q+d[2])*q+d[3])*q + 1)
	}
	if p <= phigh {
		q = p - 0.5
		r = q * q
		return (((((a[0]*r+a[1])*r+a[2])*r+a[3])*r+a[4])*r + a[5]) * q / (((((b[0]*r+b[1])*r+b[2])*r+b[3])*r+b[4])*r + 1)
	}
	q = math.Sqrt(-2 * math.Log(1-p))
	return -(((((c[0]*q+c[1])*q+c[2])*q+c[3])*q+c[4])*q + c[5]) / ((((d[0]*q+d[1])*q+d[2])*q+d[3])*q + 1)
}
