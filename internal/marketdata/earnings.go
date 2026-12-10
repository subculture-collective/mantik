package marketdata

import (
	"context"
	"slices"
	"time"
)

// EarningDate is one scheduled earnings date for an asset, with the clock
// at which that scheduled date became known (KnownAt). A strategy may use
// the date only at decision times at or after KnownAt; the date itself is
// the session the earnings are scheduled for, which may be after the
// decision time (that is the point of a scheduled-date input).
type EarningDate struct {
	AssetID  string    `json:"asset_id"`
	Date     string    `json:"date"`
	KnownAt  time.Time `json:"known_at"`
	SourceID string    `json:"source_id"`
}

// EarningsKnownAt returns the asset's earning dates known at `at`, in date
// order. The retained set is operator-supplied (gate input data facts, like
// the calendar); filtering here is the point-in-time rule.
func EarningsKnownAt(dates []EarningDate, assetID string, at time.Time) []EarningDate {
	out := []EarningDate{}
	for _, d := range dates {
		if d.AssetID == assetID && !d.KnownAt.After(at) {
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(a, b EarningDate) int {
		if a.Date != b.Date {
			if a.Date < b.Date {
				return -1
			}
			return 1
		}
		if a.SourceID != b.SourceID {
			if a.SourceID < b.SourceID {
				return -1
			}
			return 1
		}
		return 0
	})
	return out
}

// EarningsSetSource adapts a retained set to the strategy EarningsSource
// shape without importing the strategy package.
type EarningsSetSource struct {
	Dates []EarningDate
}

// EarningsDates returns the set's dates for one asset known at `at`.
func (s EarningsSetSource) EarningsDates(_ context.Context, assetID string, at time.Time) ([]EarningDate, error) {
	return EarningsKnownAt(s.Dates, assetID, at), nil
}
