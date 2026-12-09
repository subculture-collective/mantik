package socialwatch

import (
	"regexp"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

var venueStatusPattern = regexp.MustCompile(`^[a-z_]{1,32}$`)

// FollowClientOrderID derives the deterministic venue client order ID for
// one execution intent, so placement recovery (lookup before any re-POST)
// and replay agree on the identity.
func FollowClientOrderID(intentID string) string {
	return "follow-" + workerplan.Digest([]byte(intentID))[:32]
}

// FollowPlacementCommand records one venue placement outcome for a retained
// execution intent. The venue response facts travel with the command
// because the journal owner cannot see the broker; replay verifies the
// intent chain, the derived client order ID and the intent's terms.
type FollowPlacementCommand struct {
	ID            string    `json:"id"`
	ReceiverID    string    `json:"receiver_id"`
	IntentID      string    `json:"intent_id"`
	IntentSHA256  string    `json:"intent_sha256"`
	ClientOrderID string    `json:"client_order_id"`
	VenueOrderID  string    `json:"venue_order_id"`
	VenueStatus   string    `json:"venue_status"`
	PlacedAt      time.Time `json:"placed_at"`
}

func (c FollowPlacementCommand) Validate() error {
	if !paperaccount.ID.MatchString(c.ID) || !receiverPattern.MatchString(c.ReceiverID) || !paperaccount.ID.MatchString(c.IntentID) || !pin.MatchString(c.IntentSHA256) || FollowClientOrderID(c.IntentID) != c.ClientOrderID || c.VenueOrderID == "" || len(c.VenueOrderID) > 128 || !venueStatusPattern.MatchString(c.VenueStatus) || c.PlacedAt.IsZero() {
		return ErrInvalid
	}
	return nil
}

// FollowPlacement is one retained placement record. Exactly one placement
// exists per execution intent. It is not a fill: fills reconcile through
// the capped book's sync path.
type FollowPlacement struct {
	Schema              string    `json:"schema"`
	ID                  string    `json:"id"`
	ReceiverID          string    `json:"receiver_id"`
	IntentID            string    `json:"intent_id"`
	IntentSHA256        string    `json:"intent_sha256"`
	AdmissionID         string    `json:"admission_id"`
	CaptureID           string    `json:"capture_id"`
	BookID              string    `json:"book_id"`
	ClientOrderID       string    `json:"client_order_id"`
	VenueOrderID        string    `json:"venue_order_id"`
	VenueStatus         string    `json:"venue_status"`
	Symbol              string    `json:"symbol"`
	Side                string    `json:"side"`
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

const followPlacementSourceMethod = "owned-current-copy-follow-placement-v1"

type FollowPlacementSelection struct {
	Schema                   string                 `json:"schema"`
	Command                  FollowPlacementCommand `json:"command"`
	RecordedAt               time.Time              `json:"recorded_at"`
	Placement                FollowPlacement        `json:"placement"`
	FollowPlacementDuplicate bool                   `json:"follow_placement_duplicate"`
	SHA256                   string                 `json:"sha256"`
}

func (p *projection) placementForIntent(c FollowPlacementCommand, at time.Time, method string) (FollowPlacementSelection, error) {
	if method != followPlacementSourceMethod {
		return FollowPlacementSelection{}, ErrInvalid
	}
	var intent *FollowExecutionIntent
	for _, candidate := range p.followExecutionIntents {
		cand := candidate
		if cand.ID == c.IntentID {
			intent = &cand
			break
		}
	}
	if intent == nil || intent.SHA256 != c.IntentSHA256 || intent.ReceiverID != c.ReceiverID {
		return FollowPlacementSelection{}, ErrConflict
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
		return FollowPlacementSelection{}, ErrConflict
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
		return FollowPlacementSelection{}, ErrConflict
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
		return FollowPlacementSelection{}, ErrConflict
	}
	watch, ok := p.policies[acceptance.WatchID]
	if !ok || watch.SHA256 != acceptance.PolicySHA256 || watch.Command.Policy.Behavior != "bounded_paper_follow" {
		return FollowPlacementSelection{}, ErrConflict
	}
	head, ok := p.sources[sourceKey(proposal.Source)]
	if !ok || head.Command.ID != proposal.CaptureID {
		return FollowPlacementSelection{}, ErrConflict
	}
	key := workerplan.Hash(struct{ Method, ReceiverID, IntentID string }{followPlacementSourceMethod, c.ReceiverID, c.IntentID})
	placement, duplicate := p.followPlacements[key]
	if !duplicate {
		placement = FollowPlacement{
			Schema: "mantik-owned-copy-follow-placement-v1", ID: "copy-follow-placement-" + key,
			ReceiverID: c.ReceiverID, IntentID: intent.ID, IntentSHA256: intent.SHA256,
			AdmissionID: admission.ID, CaptureID: intent.CaptureID, BookID: intent.BookID, ClientOrderID: c.ClientOrderID,
			VenueOrderID: c.VenueOrderID, VenueStatus: c.VenueStatus, Symbol: intent.Symbol, Side: intent.Side,
			Quantity: intent.Quantity, LimitPriceCents: intent.LimitPriceCents, PlacedAt: c.PlacedAt, RecordedAt: at,
			Status: "placed_pending_fill", Authority: "service_owned_recorded_copy_follow_placement_only",
		}
		placement.SHA256 = workerplan.Hash(placement)
		p.followPlacements[key] = placement
	}
	result := FollowPlacementSelection{Schema: "mantik-owned-copy-follow-placement-selection-v1", Command: c, RecordedAt: at, Placement: clone(placement), FollowPlacementDuplicate: duplicate}
	result.SHA256 = workerplan.Hash(result)
	return result, nil
}

func validateFollowPlacementSource(j Journal, e Entry) error {
	if e.FollowPlacementMethod == "" {
		if e.FollowPlacement != nil {
			return ErrInvalid
		}
		return nil
	}
	if e.FollowPlacementMethod != followPlacementSourceMethod || e.FollowPlacement == nil {
		return ErrInvalid
	}
	view, err := inspectApplicability(j, e.FollowPlacement.Placement.CaptureID, e.At, e.SHA256)
	if err != nil || view.Status != "copy_source_mapping_and_admission_unavailable" {
		return ErrConflict
	}
	return nil
}
