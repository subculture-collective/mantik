package marketdata

import (
	"context"
	"errors"
	"math/big"
	"slices"
	"time"
)

// Delisting is one retained exchange-removal fact for an asset (#261): the
// security left its listing venue. LeaveDate is the last exchange-traded
// session (the Form 25 effective date / final bar date as retained);
// KnownAt is when the removal fact became available (EDGAR acceptance or a
// reviewed publication rule) — a gate may apply the terminal return only
// at/after KnownAt, never before. No gate applies it yet, so gate preparation
// refuses an asset that leaves before the last session.
type Delisting struct {
	AssetID   string    `json:"asset_id"`
	CIK       string    `json:"cik,omitempty"`
	LeaveDate string    `json:"leave_date"`
	KnownAt   time.Time `json:"known_at"`
	SourceID  string    `json:"source_id"`
	// TerminalReturn is the observed return from the last close to the
	// final consideration (decimal fraction, e.g. "-0.55"). Empty means
	// unavailable: coverage reports it, never invents it.
	TerminalReturn string `json:"terminal_return,omitempty"`
	// ReturnBasis names how the return was established: cash, stock,
	// cash_stock, zero_recovery, or unavailable.
	ReturnBasis string `json:"return_basis"`
}

// Validate checks one delisting fact's identity and causal clocks.
func (d Delisting) Validate() error {
	if d.AssetID == "" || d.SourceID == "" || d.KnownAt.IsZero() {
		return errors.New("delisting needs an asset, source and known-at clock")
	}
	if _, err := time.Parse(time.DateOnly, d.LeaveDate); err != nil {
		return errors.New("delisting leave date is invalid")
	}
	switch d.ReturnBasis {
	case "cash", "stock", "cash_stock", "zero_recovery":
		if d.TerminalReturn == "" {
			return errors.New("observed delisting basis needs a terminal return")
		}
		r, ok := new(big.Rat).SetString(d.TerminalReturn)
		if !ok || r.Cmp(big.NewRat(-1, 1)) < 0 {
			return errors.New("delisting terminal return is invalid")
		}
	case "unavailable":
		if d.TerminalReturn != "" {
			return errors.New("unavailable delisting return must be empty")
		}
	default:
		return errors.New("unknown delisting return basis")
	}
	return nil
}

// DelistingsKnownAt returns the retained delisting facts known at `at`.
func DelistingsKnownAt(events []Delisting, at time.Time) []Delisting {
	out := []Delisting{}
	for _, e := range events {
		if !e.KnownAt.After(at) {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b Delisting) int {
		if a.AssetID != b.AssetID {
			if a.AssetID < b.AssetID {
				return -1
			}
			return 1
		}
		if a.LeaveDate != b.LeaveDate {
			if a.LeaveDate < b.LeaveDate {
				return -1
			}
			return 1
		}
		return 0
	})
	return out
}

// DelistingSetSource adapts a retained delisting set to the strategy
// delisting-source shape without importing the strategy package.
type DelistingSetSource struct {
	Delistings []Delisting
}

// DelistingsAt returns the set's delistings known at `at`.
func (s DelistingSetSource) DelistingsAt(_ context.Context, at time.Time) ([]Delisting, error) {
	return DelistingsKnownAt(s.Delistings, at), nil
}
