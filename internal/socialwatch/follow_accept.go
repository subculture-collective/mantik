package socialwatch

import (
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// A follow acceptance records the owner's acceptance of exactly one
// canonical follow proposal after rechecking, at acceptance time, that the
// source capture is still the current accepted head under the same watch
// pin. It is not paper admission: this owner has no account, allocator or
// execution issuer, and every authority flag stays false. A later admission
// step must recheck applicability and account exposure again.
type FollowAcceptance struct {
	Schema                    string    `json:"schema"`
	ID                        string    `json:"id"`
	ReceiverID                string    `json:"receiver_id"`
	ProposalID                string    `json:"proposal_id"`
	ProposalSHA256            string    `json:"proposal_sha256"`
	WatchID                   string    `json:"watch_id"`
	PolicySHA256              string    `json:"policy_sha256"`
	CaptureID                 string    `json:"capture_id"`
	ClaimGroupSHA256          string    `json:"claim_group_sha256"`
	Symbol                    string    `json:"symbol"`
	Side                      string    `json:"side"`
	ProposedNotionalCents     int64     `json:"proposed_notional_cents"`
	MaxExposureCents          int64     `json:"max_exposure_cents"`
	StopDistanceBPS           int64     `json:"stop_distance_bps"`
	MaxHoldingSeconds         int64     `json:"max_holding_seconds"`
	AcceptedAt                time.Time `json:"accepted_at"`
	Status                    string    `json:"status"`
	Authority                 string    `json:"authority"`
	DispatchAvailable         bool      `json:"dispatch_available"`
	IndependentEvidenceCredit bool      `json:"independent_evidence_credit"`
	AdmissionAvailable        bool      `json:"admission_available"`
	ExecutionAvailable        bool      `json:"execution_available"`
	QualificationCredit       bool      `json:"qualification_credit"`
	SHA256                    string    `json:"sha256"`
}

const followAcceptanceSourceMethod = "owned-current-copy-follow-acceptance-v1"

// FollowAcceptCommand selects one canonical follow proposal by ID and hash.
// All acceptance facts are derived by the owner from the retained proposal.
type FollowAcceptCommand struct {
	ID             string `json:"id"`
	ReceiverID     string `json:"receiver_id"`
	ProposalID     string `json:"proposal_id"`
	ProposalSHA256 string `json:"proposal_sha256"`
}

func (c FollowAcceptCommand) Validate() error {
	if !paperaccount.ID.MatchString(c.ID) || !receiverPattern.MatchString(c.ReceiverID) || !paperaccount.ID.MatchString(c.ProposalID) || !pin.MatchString(c.ProposalSHA256) {
		return ErrInvalid
	}
	return nil
}

type FollowAcceptanceSelection struct {
	Schema                    string              `json:"schema"`
	Command                   FollowAcceptCommand `json:"command"`
	AcceptedAt                time.Time           `json:"accepted_at"`
	Acceptance                FollowAcceptance    `json:"acceptance"`
	FollowAcceptanceDuplicate bool                `json:"follow_acceptance_duplicate"`
	SHA256                    string              `json:"sha256"`
}

func validateFollowAcceptanceSource(j Journal, e Entry) error {
	if e.FollowAcceptanceMethod == "" {
		if e.FollowAccept != nil {
			return ErrInvalid
		}
		return nil
	}
	if e.FollowAcceptanceMethod != followAcceptanceSourceMethod || e.FollowAccept == nil {
		return ErrInvalid
	}
	view, err := inspectApplicability(j, e.FollowAccept.Acceptance.CaptureID, e.At, e.SHA256)
	if err != nil || view.Status != "copy_source_mapping_and_admission_unavailable" {
		return ErrConflict
	}
	return nil
}

func (p *projection) acceptFollow(c FollowAcceptCommand, at time.Time, method string) (FollowAcceptanceSelection, error) {
	if method != followAcceptanceSourceMethod {
		return FollowAcceptanceSelection{}, ErrInvalid
	}
	var proposal *FollowProposal
	for _, candidate := range p.follow {
		cand := candidate
		if cand.ID == c.ProposalID {
			proposal = &cand
			break
		}
	}
	if proposal == nil || proposal.SHA256 != c.ProposalSHA256 || proposal.ReceiverID != c.ReceiverID {
		return FollowAcceptanceSelection{}, ErrConflict
	}
	capture, ok := p.captures[proposal.CaptureID]
	if !ok || proposal.OriginalSHA256 != capture.Command.OriginalSHA256 || proposal.SourceSemanticSHA256 != capture.SourceSemanticSHA256 {
		return FollowAcceptanceSelection{}, ErrConflict
	}
	watch, ok := p.policies[proposal.WatchID]
	if !ok || watch.SHA256 != proposal.PolicySHA256 || watch.Command.Policy.Behavior != "bounded_paper_follow" {
		return FollowAcceptanceSelection{}, ErrConflict
	}
	head, ok := p.sources[sourceKey(proposal.Source)]
	if !ok || head.Command.ID != proposal.CaptureID {
		return FollowAcceptanceSelection{}, ErrConflict
	}
	key := workerplan.Hash(struct{ Method, ReceiverID, ProposalID string }{followAcceptanceSourceMethod, c.ReceiverID, c.ProposalID})
	acceptance, duplicate := p.followAccepted[key]
	if !duplicate {
		acceptance = FollowAcceptance{
			Schema:                "mantik-owned-copy-follow-acceptance-v1",
			ID:                    "copy-follow-accept-" + key,
			ReceiverID:            c.ReceiverID,
			ProposalID:            proposal.ID,
			ProposalSHA256:        proposal.SHA256,
			WatchID:               proposal.WatchID,
			PolicySHA256:          proposal.PolicySHA256,
			CaptureID:             proposal.CaptureID,
			ClaimGroupSHA256:      proposal.ClaimGroupSHA256,
			Symbol:                proposal.Symbol,
			Side:                  proposal.Side,
			ProposedNotionalCents: proposal.ProposedNotionalCents,
			MaxExposureCents:      proposal.MaxExposureCents,
			StopDistanceBPS:       proposal.StopDistanceBPS,
			MaxHoldingSeconds:     proposal.MaxHoldingSeconds,
			AcceptedAt:            at,
			Status:                "owner_accepted_pending_paper_admission",
			Authority:             "service_owned_recorded_copy_follow_acceptance_only",
		}
		acceptance.SHA256 = workerplan.Hash(acceptance)
		p.followAccepted[key] = acceptance
	}
	result := FollowAcceptanceSelection{Schema: "mantik-owned-copy-follow-acceptance-selection-v1", Command: c, AcceptedAt: at, Acceptance: clone(acceptance), FollowAcceptanceDuplicate: duplicate}
	result.SHA256 = workerplan.Hash(result)
	return result, nil
}
