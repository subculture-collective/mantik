package portfolio

import (
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
)

// Terms freeze one approved gross commitment, including the fee allowance.
// OrderID must be the client ID the native book will own.
type Terms struct {
	Venue                                   Venue
	OrderID, ApprovalSHA256, SnapshotSHA256 string
	SnapshotAt, ExpiresAt                   time.Time
	AmountMicros                            int64
}

// ReservationCommand is idempotent by ID. Only reserve supplies Terms.
// Dispatch records possible submission BEFORE any venue side effect.
type ReservationCommand struct {
	ID, OpportunityID, Kind string
	ExpectedVersion         int64
	Terms                   Terms
}

// Record is one immutable journal event. At is sampled inside the writer lock.
type Record struct {
	PortfolioID, PolicyVersion, BindingSHA256 string
	At                                        time.Time
	Command                                   ReservationCommand
}

// Reservation holds the original terms even after the order passes to the
// native book. Terminal opportunities cannot be reused.
type Reservation struct {
	Terms
	Status       string
	DispatchedAt time.Time
}

// Reservations is a detached projection. Version is the next append offset.
type Reservations struct {
	Version       int64
	ByOpportunity map[string]Reservation
	events        map[string]Record
	orders        map[string]bool
	approvals     map[string]bool
	Last          time.Time
}

// ErrReservation identifies stale, conflicting or invalid claim transitions.
var ErrReservation = errors.New("invalid or conflicting portfolio reservation")

func digest(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && strings.ToLower(s) == s
}

// ReplayReservations rejects gaps, duplicate records and policy changes.
func ReplayReservations(id, policy, binding string, rows []Record) (Reservations, error) {
	j := Reservations{
		ByOpportunity: map[string]Reservation{}, events: map[string]Record{},
		orders: map[string]bool{}, approvals: map[string]bool{},
	}
	if !paperaccount.ID.MatchString(id) || !paperaccount.ID.MatchString(policy) || !digest(binding) {
		return Reservations{}, ErrReservation
	}
	for _, r := range rows {
		if r.PortfolioID != id || r.PolicyVersion != policy || r.BindingSHA256 != binding || j.Advance(r) != nil {
			return Reservations{}, ErrReservation
		}
	}
	return j, nil
}

// Retry retrieves a previous command for equality checks before validating the current
// clock, snapshot or version. An old receipt is never permission to resubmit.
func (j Reservations) Retry(id string) (Record, bool) {
	r, ok := j.events[id]
	return r, ok
}

// Advance applies a single new record to this detached replay.
func (j *Reservations) Advance(r Record) error {
	c, at := r.Command, r.At
	if !validTime(at) || at.Before(j.Last) || c.ExpectedVersion != j.Version || !paperaccount.ID.MatchString(c.ID) ||
		c.OpportunityID == "" || strings.TrimSpace(c.OpportunityID) != c.OpportunityID || len(c.OpportunityID) > 256 || j.events == nil {
		return ErrReservation
	}
	if _, seen := j.events[c.ID]; seen {
		return ErrReservation
	}
	v, exists := j.ByOpportunity[c.OpportunityID]
	if c.Kind == "reserve" {
		t := c.Terms
		if exists || j.orders[t.OrderID] || j.approvals[t.ApprovalSHA256] ||
			!paperaccount.ID.MatchString(t.OrderID) || !digest(t.ApprovalSHA256) || !digest(t.SnapshotSHA256) ||
			t.AmountMicros <= 0 || t.Venue != Stocks && t.Venue != Kalshi || !validTime(t.SnapshotAt) || t.SnapshotAt.After(at) || !validTime(t.ExpiresAt) || !t.ExpiresAt.After(at) {
			return ErrReservation
		}
		v = Reservation{Terms: t, Status: "reserved"}
		j.orders[t.OrderID] = true
		j.approvals[t.ApprovalSHA256] = true
	} else {
		if !exists || v.Status != "reserved" || c.Terms != (Terms{}) {
			return ErrReservation
		}
		switch c.Kind {
		case "dispatch":
			if !at.Before(v.ExpiresAt) {
				return ErrReservation
			}
			v.Status, v.DispatchedAt = "dispatched", at
		case "cancel":
			v.Status = "cancelled"
		case "expire":
			if at.Before(v.ExpiresAt) {
				return ErrReservation
			}
			v.Status = "expired"
		default:
			return ErrReservation
		}
	}
	j.ByOpportunity[c.OpportunityID] = v
	j.events[c.ID] = r
	j.Version++
	j.Last = at
	return nil
}
