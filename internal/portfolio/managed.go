package portfolio

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
)

// CapitalMode identifies the source of managed portfolio equity. It never
// changes a Budget or grants capacity to place an order.
type CapitalMode string

const (
	CapitalBroker    CapitalMode = "broker"
	CapitalSimulated CapitalMode = "simulated"
	CapitalCapped    CapitalMode = "capped"
)

// CapitalPolicy selects one deterministic managed-capital calculation.
// StartingMicros is required for simulated capital. CapMicros is required for
// capped broker capital. MaxAge bounds the broker observation used by modes
// that need one.
type CapitalPolicy struct {
	Mode                      CapitalMode
	StartingMicros, CapMicros int64
	MaxAge                    time.Duration
}

// AttributableResult is a realized result reconciled against the owner book. Deposits,
// withdrawals, marks, and unreviewed activity are deliberately absent.
type AttributableResult struct {
	ID        string
	ClosedAt  time.Time
	NetMicros int64
	Reviewed  bool
}

// CapitalEvidence is the point-in-time evidence needed to calculate managed
// capital. Source identifies the retained account or result evidence used in
// a replay; it is copied unchanged to ManagedCapital.
type CapitalEvidence struct {
	AccountID, Currency, Source string
	AsOf                        time.Time
	BrokerEquityMicros          int64
	Results                     []AttributableResult
}

// ManagedCapital is a replayable result. It intentionally contains no spend
// limits. Callers must still reconcile it with the separately authorized
// Budget and venue statements before funding an entry.
type ManagedCapital struct {
	Mode, Source string
	EquityMicros int64
	AsOf         time.Time
	ResultCount  int
}

// EvaluateCapital returns only capital supported by fresh, unambiguous
// evidence. A simulated account compounds reviewed attributable results from
// its declared starting capital. A capped account cannot exceed either the
// cap or reported broker equity.
func EvaluateCapital(policy CapitalPolicy, evidence CapitalEvidence, at time.Time) (ManagedCapital, error) {
	at = at.UTC()
	if !validTime(at) || !paperaccount.ID.MatchString(evidence.AccountID) || evidence.Currency != "USD" || evidence.Source == "" ||
		!validTime(evidence.AsOf.UTC()) || evidence.AsOf.UTC().After(at) {
		return ManagedCapital{}, errors.New("invalid managed capital evidence")
	}
	result := ManagedCapital{Mode: string(policy.Mode), Source: evidence.Source, AsOf: evidence.AsOf.UTC()}
	switch policy.Mode {
	case CapitalBroker, CapitalCapped:
		if policy.StartingMicros != 0 || policy.Mode == CapitalBroker && policy.CapMicros != 0 || policy.MaxAge <= 0 || evidence.AsOf.UTC().Before(at.Add(-policy.MaxAge)) || evidence.BrokerEquityMicros <= 0 {
			return ManagedCapital{}, errors.New("missing or stale broker capital evidence")
		}
		result.EquityMicros = evidence.BrokerEquityMicros
		if policy.Mode == CapitalCapped {
			if policy.CapMicros <= 0 {
				return ManagedCapital{}, errors.New("invalid managed capital cap")
			}
			result.EquityMicros = min(result.EquityMicros, policy.CapMicros)
		}
	case CapitalSimulated:
		if policy.StartingMicros <= 0 || policy.CapMicros != 0 || evidence.BrokerEquityMicros < 0 {
			return ManagedCapital{}, errors.New("invalid simulated capital policy")
		}
		result.EquityMicros = policy.StartingMicros
		results := slices.Clone(evidence.Results)
		slices.SortFunc(results, func(a, b AttributableResult) int {
			if n := a.ClosedAt.Compare(b.ClosedAt); n != 0 {
				return n
			}
			return cmp.Compare(a.ID, b.ID)
		})
		seen := make(map[string]bool, len(results))
		for _, item := range results {
			closed := item.ClosedAt.UTC()
			if !paperaccount.ID.MatchString(item.ID) || seen[item.ID] || !item.Reviewed || !validTime(closed) || closed.After(evidence.AsOf.UTC()) {
				return ManagedCapital{}, errors.New("invalid attributable capital result")
			}
			seen[item.ID] = true
			if item.NetMicros > 0 && result.EquityMicros > math.MaxInt64-item.NetMicros ||
				item.NetMicros < 0 && result.EquityMicros < math.MinInt64-item.NetMicros {
				return ManagedCapital{}, errors.New("managed capital overflow")
			}
			result.EquityMicros += item.NetMicros
			if result.EquityMicros <= 0 {
				return ManagedCapital{}, errors.New("managed capital exhausted")
			}
			result.ResultCount++
		}
	default:
		return ManagedCapital{}, errors.New("unknown managed capital mode")
	}
	return result, nil
}
