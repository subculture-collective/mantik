package socialwatch

import (
	"math/big"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// FollowExitClientOrderID derives the deterministic venue client order ID
// for the (single) exit of one placement.
func FollowExitClientOrderID(placementID string) string {
	return "followexit-" + workerplan.Digest([]byte("exit\x00" + placementID))[:27]
}

// FollowExitCommand records one exit placement outcome. Trigger facts
// (deadline, stop, mark) travel with the command; replay re-derives the
// sell limit from the mark and rechecks the trigger arithmetic.
type FollowExitCommand struct {
	ID              string    `json:"id"`
	ReceiverID      string    `json:"receiver_id"`
	PlacementID     string    `json:"placement_id"`
	PlacementSHA256 string    `json:"placement_sha256"`
	ClientOrderID   string    `json:"client_order_id"`
	VenueOrderID    string    `json:"venue_order_id"`
	VenueStatus     string    `json:"venue_status"`
	Reason          string    `json:"reason"`
	MarkPrice       string    `json:"mark_price"`
	DeadlineAt      time.Time `json:"deadline_at"`
	StopPriceCents  *int64    `json:"stop_price_cents,omitempty"`
	Quantity        string    `json:"quantity"`
	LimitPriceCents int64     `json:"limit_price_cents"`
	PlacedAt        time.Time `json:"placed_at"`
}

func (c FollowExitCommand) Validate() error {
	if !paperaccount.ID.MatchString(c.ID) || !receiverPattern.MatchString(c.ReceiverID) || !paperaccount.ID.MatchString(c.PlacementID) || !pin.MatchString(c.PlacementSHA256) || FollowExitClientOrderID(c.PlacementID) != c.ClientOrderID || c.VenueOrderID == "" || len(c.VenueOrderID) > 128 || !venueStatusPattern.MatchString(c.VenueStatus) || (c.Reason != "holding_deadline" && c.Reason != "stop_triggered") || c.MarkPrice == "" || c.DeadlineAt.IsZero() || c.Quantity == "" || c.LimitPriceCents < 1 || c.PlacedAt.IsZero() {
		return ErrInvalid
	}
	q, ok := new(big.Rat).SetString(c.Quantity)
	if !ok || q.Sign() <= 0 {
		return ErrInvalid
	}
	mark, ok := new(big.Rat).SetString(c.MarkPrice)
	if !ok || mark.Sign() <= 0 {
		return ErrInvalid
	}
	switch c.Reason {
	case "holding_deadline":
		if c.PlacedAt.Before(c.DeadlineAt) {
			return ErrInvalid
		}
	case "stop_triggered":
		if c.StopPriceCents == nil {
			return ErrInvalid
		}
		stop := new(big.Rat).SetFrac(big.NewInt(*c.StopPriceCents), big.NewInt(100))
		if mark.Cmp(stop) > 0 {
			return ErrInvalid
		}
	}
	return nil
}

// FollowExit is one retained exit placement: a reduce-only sell closing the
// remaining filled quantity of its placement. One exit exists per placement
// in this version.
type FollowExit struct {
	Schema              string    `json:"schema"`
	ID                  string    `json:"id"`
	ReceiverID          string    `json:"receiver_id"`
	PlacementID         string    `json:"placement_id"`
	PlacementSHA256     string    `json:"placement_sha256"`
	IntentID            string    `json:"intent_id"`
	AdmissionID         string    `json:"admission_id"`
	CaptureID           string    `json:"capture_id"`
	BookID              string    `json:"book_id"`
	ClientOrderID       string    `json:"client_order_id"`
	VenueOrderID        string    `json:"venue_order_id"`
	VenueStatus         string    `json:"venue_status"`
	Reason              string    `json:"reason"`
	MarkPrice           string    `json:"mark_price"`
	DeadlineAt          time.Time `json:"deadline_at"`
	StopPriceCents      *int64    `json:"stop_price_cents,omitempty"`
	Symbol              string    `json:"symbol"`
	Quantity            string    `json:"quantity"`
	LimitPriceCents     int64     `json:"limit_price_cents"`
	PlacedAt            time.Time `json:"placed_at"`
	RecordedAt          time.Time `json:"recorded_at"`
	Status              string    `json:"status"`
	Authority           string    `json:"authority"`
	AdmissionAvailable  bool      `json:"admission_available"`
	ExecutionAvailable  bool      `json:"execution_available"`
	QualificationCredit bool      `json:"qualification_credit"`
	SHA256              string    `json:"sha256"`
}

const followExitSourceMethod = "owned-current-copy-follow-exit-v1"

type FollowExitSelection struct {
	Schema              string            `json:"schema"`
	Command             FollowExitCommand `json:"command"`
	RecordedAt          time.Time         `json:"recorded_at"`
	Exit                FollowExit        `json:"exit"`
	FollowExitDuplicate bool              `json:"follow_exit_duplicate"`
	SHA256              string            `json:"sha256"`
}

func (p *projection) exitForPlacement(c FollowExitCommand, at time.Time, method string) (FollowExitSelection, error) {
	if method != followExitSourceMethod {
		return FollowExitSelection{}, ErrInvalid
	}
	var placement *FollowPlacement
	for _, candidate := range p.followPlacements {
		cand := candidate
		if cand.ID == c.PlacementID {
			placement = &cand
			break
		}
	}
	if placement == nil || placement.SHA256 != c.PlacementSHA256 || placement.ReceiverID != c.ReceiverID {
		return FollowExitSelection{}, ErrConflict
	}
	var intent *FollowExecutionIntent
	for _, candidate := range p.followExecutionIntents {
		cand := candidate
		if cand.ID == placement.IntentID {
			intent = &cand
			break
		}
	}
	if intent == nil || intent.SHA256 != placement.IntentSHA256 || intent.Side != "buy" {
		return FollowExitSelection{}, ErrConflict
	}
	var admission *FollowAdmission
	for _, candidate := range p.followAdmissions {
		cand := candidate
		if cand.ID == intent.AdmissionID {
			admission = &cand
			break
		}
	}
	if admission == nil || admission.SHA256 != intent.AdmissionSHA256 {
		return FollowExitSelection{}, ErrConflict
	}
	var acceptance *FollowAcceptance
	for _, candidate := range p.followAccepted {
		cand := candidate
		if cand.ID == admission.AcceptanceID {
			acceptance = &cand
			break
		}
	}
	if acceptance == nil || acceptance.SHA256 != admission.AcceptanceSHA256 {
		return FollowExitSelection{}, ErrConflict
	}
	var proposal *FollowProposal
	for _, candidate := range p.follow {
		cand := candidate
		if cand.ID == acceptance.ProposalID {
			proposal = &cand
			break
		}
	}
	if proposal == nil || proposal.SHA256 != acceptance.ProposalSHA256 {
		return FollowExitSelection{}, ErrConflict
	}
	watch, ok := p.policies[acceptance.WatchID]
	if !ok || watch.SHA256 != acceptance.PolicySHA256 || watch.Command.Policy.Behavior != "bounded_paper_follow" {
		return FollowExitSelection{}, ErrConflict
	}
	head, ok := p.sources[sourceKey(proposal.Source)]
	if !ok || head.Command.ID != proposal.CaptureID {
		return FollowExitSelection{}, ErrConflict
	}
	deadline := placement.PlacedAt.Add(time.Duration(intent.MaxHoldingSeconds) * time.Second)
	if !c.DeadlineAt.Equal(deadline) || !sameInt64Ptr(c.StopPriceCents, intent.StopPriceCents) {
		return FollowExitSelection{}, ErrConflict
	}
	qty, ok := new(big.Rat).SetString(c.Quantity)
	intentQty, qok := new(big.Rat).SetString(intent.Quantity)
	if !ok || !qok || qty.Sign() <= 0 || qty.Cmp(intentQty) > 0 {
		return FollowExitSelection{}, ErrConflict
	}
	_, limitCents, _, reason := DeriveExecutionTerms("sell", c.MarkPrice, intent.ProposedNotionalCents, intent.StopDistanceBPS)
	if reason != "" || limitCents != c.LimitPriceCents {
		return FollowExitSelection{}, ErrConflict
	}
	key := workerplan.Hash(struct{ Method, ReceiverID, PlacementID string }{followExitSourceMethod, c.ReceiverID, c.PlacementID})
	exit, duplicate := p.followExits[key]
	if !duplicate {
		exit = FollowExit{
			Schema: "mantik-owned-copy-follow-exit-v1", ID: "copy-follow-exit-" + key,
			ReceiverID: c.ReceiverID, PlacementID: placement.ID, PlacementSHA256: placement.SHA256,
			IntentID: intent.ID, AdmissionID: intent.AdmissionID, CaptureID: intent.CaptureID,
			BookID: intent.BookID, ClientOrderID: c.ClientOrderID, VenueOrderID: c.VenueOrderID, VenueStatus: c.VenueStatus,
			Reason: c.Reason, MarkPrice: c.MarkPrice, DeadlineAt: c.DeadlineAt, StopPriceCents: c.StopPriceCents,
			Symbol: intent.Symbol, Quantity: c.Quantity, LimitPriceCents: c.LimitPriceCents,
			PlacedAt: c.PlacedAt, RecordedAt: at, Status: "exit_placed_pending_fill",
			Authority: "service_owned_recorded_copy_follow_exit_only",
		}
		exit.SHA256 = workerplan.Hash(exit)
		p.followExits[key] = exit
	}
	result := FollowExitSelection{Schema: "mantik-owned-copy-follow-exit-selection-v1", Command: c, RecordedAt: at, Exit: clone(exit), FollowExitDuplicate: duplicate}
	result.SHA256 = workerplan.Hash(result)
	return result, nil
}

func validateFollowExitSource(j Journal, e Entry) error {
	if e.FollowExitMethod == "" {
		if e.FollowExit != nil {
			return ErrInvalid
		}
		return nil
	}
	if e.FollowExitMethod != followExitSourceMethod || e.FollowExit == nil {
		return ErrInvalid
	}
	// An exit legitimately happens after the watch's observation-delay bound
	// (the holding deadline is later still), so freshness is not required:
	// the source must only still be the current accepted head — not
	// superseded by an edit or deleted — at exit time.
	view, err := inspectApplicability(j, e.FollowExit.Exit.CaptureID, e.At, e.SHA256)
	if err != nil || view.Current == nil || view.Current.CaptureID != e.FollowExit.Exit.CaptureID {
		return ErrConflict
	}
	return nil
}
