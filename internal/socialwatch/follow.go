package socialwatch

import (
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// A follow proposal derives bounded paper-follow intent from one retained
// copy capture under a bounded_paper_follow watch. Sizing comes only from
// the watch's independent FollowBounds — never from the source quantity —
// and the proposal is pending owner admission: this owner has no account,
// allocator or execution issuer, so nothing here admits, dispatches or
// places an order.
type FollowProposal struct {
	Schema                    string    `json:"schema"`
	ID                        string    `json:"id"`
	ReceiverID                string    `json:"receiver_id"`
	WatchID                   string    `json:"watch_id"`
	PolicySHA256              string    `json:"policy_sha256"`
	CaptureID                 string    `json:"capture_id"`
	OriginalSHA256            string    `json:"original_sha256"`
	SourceSemanticSHA256      string    `json:"source_semantic_sha256"`
	ClaimGroupSHA256          string    `json:"claim_group_sha256"`
	Source                    SourceRef `json:"source"`
	Root                      SourceRef `json:"root"`
	Symbol                    string    `json:"symbol"`
	Side                      string    `json:"side"`
	SourceKind                string    `json:"source_kind"`
	SourceState               string    `json:"source_state"`
	SourceQuantityUnits       int64     `json:"source_quantity_units"`
	SourceQuantityUsed        bool      `json:"source_quantity_used_for_sizing"`
	ProposedNotionalCents     int64     `json:"proposed_notional_cents"`
	MaxExposureCents          int64     `json:"max_exposure_cents"`
	StopDistanceBPS           int64     `json:"stop_distance_bps"`
	MaxHoldingSeconds         int64     `json:"max_holding_seconds"`
	RequestedAt               time.Time `json:"requested_at"`
	EvidenceClass             string    `json:"evidence_class"`
	Status                    string    `json:"status"`
	Authority                 string    `json:"authority"`
	DispatchAvailable         bool      `json:"dispatch_available"`
	IndependentEvidenceCredit bool      `json:"independent_evidence_credit"`
	AdmissionAvailable        bool      `json:"admission_available"`
	ExecutionAvailable        bool      `json:"execution_available"`
	QualificationCredit       bool      `json:"qualification_credit"`
	SHA256                    string    `json:"sha256"`
}

const followProposalSourceMethod = "owned-current-copy-follow-proposal-v1"

// FollowCommand selects one immutable retained copy capture by ID and hash,
// exactly like ResearchCommand. All proposal facts are derived by the owner.
type FollowCommand struct {
	ID            string `json:"id"`
	ReceiverID    string `json:"receiver_id"`
	CaptureID     string `json:"capture_id"`
	CaptureSHA256 string `json:"capture_sha256"`
}

func (c FollowCommand) Validate() error {
	if !paperaccount.ID.MatchString(c.ID) || !receiverPattern.MatchString(c.ReceiverID) || !paperaccount.ID.MatchString(c.CaptureID) || !pin.MatchString(c.CaptureSHA256) {
		return ErrInvalid
	}
	return nil
}

type FollowSelection struct {
	Schema                  string         `json:"schema"`
	Command                 FollowCommand  `json:"command"`
	RequestedAt             time.Time      `json:"requested_at"`
	Proposal                FollowProposal `json:"proposal"`
	FollowProposalDuplicate bool           `json:"follow_proposal_duplicate"`
	SHA256                  string         `json:"sha256"`
}

func validateFollowProposalSource(j Journal, e Entry) error {
	if e.FollowProposalMethod == "" {
		if e.Follow != nil {
			return ErrInvalid
		}
		return nil
	}
	if e.FollowProposalMethod != followProposalSourceMethod || e.Follow == nil {
		return ErrInvalid
	}
	for _, id := range []string{e.Follow.Command.CaptureID, e.Follow.Proposal.CaptureID} {
		view, err := inspectApplicability(j, id, e.At, e.SHA256)
		if err != nil || view.Status != "copy_source_mapping_and_admission_unavailable" {
			return ErrConflict
		}
	}
	return nil
}

func (p *projection) proposalForCopy(r CaptureRecord, at time.Time) (FollowProposal, bool, error) {
	c, o := r.Command, r.Source
	watch, ok := p.policies[c.WatchID]
	if !ok || watch.SHA256 != c.PolicySHA256 || watch.Command.Policy.Behavior != "bounded_paper_follow" || watch.Command.Policy.Follow == nil || !watch.Command.Policy.Follow.validate() || !r.SourceAccepted || r.PolicyStatus != "copy_source_mapping_and_admission_unavailable" || o.Schema != CopyRecordingSchema || o.Activity == nil || r.Copy == nil {
		return FollowProposal{}, false, ErrConflict
	}
	a := o.Activity
	eligible := (a.Kind == "claimed_trade" && a.State == "declared") || (a.Kind == "observed_fill" && a.State == "reported")
	if !eligible || (a.Side != "buy" && a.Side != "sell") {
		return FollowProposal{}, false, ErrConflict
	}
	bounds := *watch.Command.Policy.Follow
	key := workerplan.Hash(struct{ Method, ReceiverID, EvidenceClass, ClaimGroupSHA256 string }{followProposalSourceMethod, c.ReceiverID, c.EvidenceClass, r.ClaimGroupSHA256})
	proposal, duplicate := p.follow[key]
	if !duplicate {
		proposal = FollowProposal{
			Schema:                "mantik-owned-copy-follow-proposal-v1",
			ID:                    "copy-follow-" + key,
			ReceiverID:            c.ReceiverID,
			WatchID:               c.WatchID,
			PolicySHA256:          c.PolicySHA256,
			CaptureID:             c.ID,
			OriginalSHA256:        c.OriginalSHA256,
			SourceSemanticSHA256:  r.SourceSemanticSHA256,
			ClaimGroupSHA256:      r.ClaimGroupSHA256,
			Source:                o.Source,
			Root:                  r.Root,
			Symbol:                a.Symbol,
			Side:                  a.Side,
			SourceKind:            a.Kind,
			SourceState:           a.State,
			SourceQuantityUnits:   a.QuantityUnits,
			SourceQuantityUsed:    false,
			ProposedNotionalCents: bounds.MaxOrderNotionalCents,
			MaxExposureCents:      bounds.MaxExposureCents,
			StopDistanceBPS:       bounds.StopDistanceBPS,
			MaxHoldingSeconds:     bounds.MaxHoldingSeconds,
			RequestedAt:           at,
			EvidenceClass:         c.EvidenceClass,
			Status:                "pending_owner_admission",
			Authority:             "service_owned_recorded_copy_follow_proposal_only",
		}
		proposal.SHA256 = workerplan.Hash(proposal)
		p.follow[key] = proposal
	}
	return clone(proposal), duplicate, nil
}

func (p *projection) selectFollow(c FollowCommand, at time.Time, method string) (FollowSelection, error) {
	if method != followProposalSourceMethod {
		return FollowSelection{}, ErrInvalid
	}
	source, ok := p.captures[c.CaptureID]
	if !ok {
		return FollowSelection{}, ErrNotFound
	}
	if source.SHA256 != c.CaptureSHA256 || source.Command.ReceiverID != c.ReceiverID {
		return FollowSelection{}, ErrConflict
	}
	proposal, duplicate, err := p.proposalForCopy(source, at)
	if err != nil {
		return FollowSelection{}, err
	}
	result := FollowSelection{Schema: "mantik-owned-copy-follow-selection-v1", Command: c, RequestedAt: at, Proposal: proposal, FollowProposalDuplicate: duplicate}
	result.SHA256 = workerplan.Hash(result)
	return result, nil
}
