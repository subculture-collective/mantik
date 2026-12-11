package socialwatch

import (
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// FollowAdmissionPreview is the canonical exposure-evaluation shape shared
// by the service preview endpoint and retained admission records. Its hash
// binds every fact below; the journal reconstructs it field-for-field to
// verify the pin on replay.
type FollowAdmissionPreview struct {
	Schema                  string    `json:"schema"`
	AcceptanceID            string    `json:"acceptance_id"`
	AcceptanceSHA256        string    `json:"acceptance_sha256"`
	ProposalID              string    `json:"proposal_id"`
	BookID                  string    `json:"book_id"`
	BookVersion             int64     `json:"book_version"`
	Symbol                  string    `json:"symbol"`
	Side                    string    `json:"side"`
	MarkPrice               string    `json:"mark_price,omitempty"`
	EvaluatedAt             time.Time `json:"evaluated_at"`
	CurrentExposureCents    *int64    `json:"current_exposure_cents,omitempty"`
	PendingBuyExposureCents *int64    `json:"pending_buy_exposure_cents,omitempty"`
	ProposedNotionalCents   int64     `json:"proposed_notional_cents"`
	ProjectedExposureCents  *int64    `json:"projected_exposure_cents,omitempty"`
	MaxExposureCents        int64     `json:"max_exposure_cents"`
	WithinBounds            bool      `json:"within_bounds"`
	Reasons                 []string  `json:"reasons"`
	AdmissionAvailable      bool      `json:"admission_available"`
	ExecutionAvailable      bool      `json:"execution_available"`
	QualificationCredit     bool      `json:"qualification_credit"`
	SHA256                  string    `json:"sha256"`
}

var followAdmissionReasons = map[string]bool{
	"book_not_admitting": true, "book_not_dedicated_to_follow": true, "exposure_overflow": true, "insufficient_long_position": true,
	"mark_missing_or_invalid": true, "pending_exposure_unavailable": true, "position_unavailable": true,
	"projected_exposure_exceeds_max": true, "snapshot_unavailable": true, "unsupported_side": true,
}

// FollowAdmissionCommand records one exposure preview outcome against one
// acceptance. The preview facts travel with the command because the journal
// owner cannot see the capped book; replay reconstructs the preview and
// verifies its hash pin, the acceptance/proposal bounds, and the
// within-bounds arithmetic instead of trusting the facts.
type FollowAdmissionCommand struct {
	ID                      string    `json:"id"`
	ReceiverID              string    `json:"receiver_id"`
	AcceptanceID            string    `json:"acceptance_id"`
	AcceptanceSHA256        string    `json:"acceptance_sha256"`
	PreviewSHA256           string    `json:"preview_sha256"`
	BookID                  string    `json:"book_id"`
	BookVersion             int64     `json:"book_version"`
	Symbol                  string    `json:"symbol"`
	Side                    string    `json:"side"`
	MarkPrice               string    `json:"mark_price,omitempty"`
	EvaluatedAt             time.Time `json:"evaluated_at"`
	CurrentExposureCents    *int64    `json:"current_exposure_cents,omitempty"`
	PendingBuyExposureCents *int64    `json:"pending_buy_exposure_cents,omitempty"`
	ProposedNotionalCents   int64     `json:"proposed_notional_cents"`
	ProjectedExposureCents  *int64    `json:"projected_exposure_cents,omitempty"`
	MaxExposureCents        int64     `json:"max_exposure_cents"`
	WithinBounds            bool      `json:"within_bounds"`
	Reasons                 []string  `json:"reasons"`
}

func (c FollowAdmissionCommand) Validate() error {
	if !paperaccount.ID.MatchString(c.ID) || !receiverPattern.MatchString(c.ReceiverID) || !paperaccount.ID.MatchString(c.AcceptanceID) || !pin.MatchString(c.AcceptanceSHA256) || !pin.MatchString(c.PreviewSHA256) || !paperaccount.ID.MatchString(c.BookID) || c.BookVersion < 0 || !symbolPattern.MatchString(c.Symbol) || (c.Side != "buy" && c.Side != "sell") || c.ProposedNotionalCents <= 0 || c.MaxExposureCents <= 0 || c.EvaluatedAt.IsZero() || c.Reasons == nil || len(c.Reasons) > 16 {
		return ErrInvalid
	}
	previous := ""
	for _, reason := range c.Reasons {
		if !followAdmissionReasons[reason] || reason <= previous {
			return ErrInvalid
		}
		previous = reason
	}
	return nil
}

// FollowAdmission is one retained admission evaluation. Status is
// admitted_pending_execution only when the pinned preview was within
// bounds; otherwise not_admitted with the preview's reasons retained as
// audit evidence. Every authority flag remains false: paper admission and
// execution are separate later steps that must recheck the book.
type FollowAdmission struct {
	Schema                 string    `json:"schema"`
	ID                     string    `json:"id"`
	ReceiverID             string    `json:"receiver_id"`
	AcceptanceID           string    `json:"acceptance_id"`
	AcceptanceSHA256       string    `json:"acceptance_sha256"`
	ProposalID             string    `json:"proposal_id"`
	CaptureID              string    `json:"capture_id"`
	PreviewSHA256          string    `json:"preview_sha256"`
	BookID                 string    `json:"book_id"`
	BookVersion            int64     `json:"book_version"`
	Symbol                 string    `json:"symbol"`
	Side                   string    `json:"side"`
	ProposedNotionalCents  int64     `json:"proposed_notional_cents"`
	ProjectedExposureCents *int64    `json:"projected_exposure_cents,omitempty"`
	MaxExposureCents       int64     `json:"max_exposure_cents"`
	WithinBounds           bool      `json:"within_bounds"`
	Reasons                []string  `json:"reasons"`
	EvaluatedAt            time.Time `json:"evaluated_at"`
	RecordedAt             time.Time `json:"recorded_at"`
	Status                 string    `json:"status"`
	Authority              string    `json:"authority"`
	AdmissionAvailable     bool      `json:"admission_available"`
	ExecutionAvailable     bool      `json:"execution_available"`
	QualificationCredit    bool      `json:"qualification_credit"`
	SHA256                 string    `json:"sha256"`
}

const followAdmissionSourceMethod = "owned-current-copy-follow-admission-v1"

type FollowAdmissionSelection struct {
	Schema                   string                 `json:"schema"`
	Command                  FollowAdmissionCommand `json:"command"`
	RecordedAt               time.Time              `json:"recorded_at"`
	Admission                FollowAdmission        `json:"admission"`
	FollowAdmissionDuplicate bool                   `json:"follow_admission_duplicate"`
	SHA256                   string                 `json:"sha256"`
}

func (p *projection) admissionForAcceptance(c FollowAdmissionCommand, at time.Time, method string) (FollowAdmissionSelection, error) {
	if method != followAdmissionSourceMethod {
		return FollowAdmissionSelection{}, ErrInvalid
	}
	var acceptance *FollowAcceptance
	for _, candidate := range p.followAccepted {
		cand := candidate
		if cand.ID == c.AcceptanceID {
			acceptance = &cand
			break
		}
	}
	if acceptance == nil || acceptance.SHA256 != c.AcceptanceSHA256 || acceptance.ReceiverID != c.ReceiverID {
		return FollowAdmissionSelection{}, ErrConflict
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
		return FollowAdmissionSelection{}, ErrConflict
	}
	watch, ok := p.policies[acceptance.WatchID]
	if !ok || watch.SHA256 != acceptance.PolicySHA256 || watch.Command.Policy.Behavior != "bounded_paper_follow" {
		return FollowAdmissionSelection{}, ErrConflict
	}
	head, ok := p.sources[sourceKey(proposal.Source)]
	if !ok || head.Command.ID != proposal.CaptureID {
		return FollowAdmissionSelection{}, ErrConflict
	}
	if c.Symbol != acceptance.Symbol || c.Side != acceptance.Side || c.ProposedNotionalCents != acceptance.ProposedNotionalCents || c.MaxExposureCents != acceptance.MaxExposureCents {
		return FollowAdmissionSelection{}, ErrConflict
	}
	reconstructed := FollowAdmissionPreview{
		Schema: "mantik-copy-follow-admission-preview-v1", AcceptanceID: acceptance.ID, AcceptanceSHA256: acceptance.SHA256,
		ProposalID: proposal.ID, BookID: c.BookID, BookVersion: c.BookVersion, Symbol: c.Symbol, Side: c.Side,
		MarkPrice: c.MarkPrice, EvaluatedAt: c.EvaluatedAt, CurrentExposureCents: c.CurrentExposureCents,
		PendingBuyExposureCents: c.PendingBuyExposureCents, ProposedNotionalCents: c.ProposedNotionalCents,
		ProjectedExposureCents: c.ProjectedExposureCents, MaxExposureCents: c.MaxExposureCents,
		WithinBounds: c.WithinBounds, Reasons: slices.Clone(c.Reasons),
	}
	if workerplan.Hash(reconstructed) != c.PreviewSHA256 {
		return FollowAdmissionSelection{}, ErrConflict
	}
	if c.WithinBounds {
		if c.ProjectedExposureCents == nil || *c.ProjectedExposureCents > c.MaxExposureCents || len(c.Reasons) != 0 {
			return FollowAdmissionSelection{}, ErrConflict
		}
	} else if len(c.Reasons) == 0 {
		return FollowAdmissionSelection{}, ErrConflict
	}
	key := workerplan.Hash(struct{ Method, ReceiverID, AcceptanceID, PreviewSHA256 string }{followAdmissionSourceMethod, c.ReceiverID, c.AcceptanceID, c.PreviewSHA256})
	admission, duplicate := p.followAdmissions[key]
	if !duplicate {
		status := "not_admitted"
		if c.WithinBounds {
			status = "admitted_pending_execution"
		}
		admission = FollowAdmission{
			Schema: "mantik-owned-copy-follow-admission-v1", ID: "copy-follow-admission-" + key,
			ReceiverID: c.ReceiverID, AcceptanceID: acceptance.ID, AcceptanceSHA256: acceptance.SHA256,
			ProposalID: proposal.ID, CaptureID: proposal.CaptureID, PreviewSHA256: c.PreviewSHA256,
			BookID: c.BookID, BookVersion: c.BookVersion, Symbol: c.Symbol, Side: c.Side,
			ProposedNotionalCents: c.ProposedNotionalCents, ProjectedExposureCents: c.ProjectedExposureCents,
			MaxExposureCents: c.MaxExposureCents, WithinBounds: c.WithinBounds, Reasons: slices.Clone(c.Reasons),
			EvaluatedAt: c.EvaluatedAt, RecordedAt: at, Status: status,
			Authority: "service_owned_recorded_copy_follow_admission_only",
		}
		admission.SHA256 = workerplan.Hash(admission)
		p.followAdmissions[key] = admission
	}
	result := FollowAdmissionSelection{Schema: "mantik-owned-copy-follow-admission-selection-v1", Command: c, RecordedAt: at, Admission: clone(admission), FollowAdmissionDuplicate: duplicate}
	result.SHA256 = workerplan.Hash(result)
	return result, nil
}

func validateFollowAdmissionSource(j Journal, e Entry) error {
	if e.FollowAdmissionMethod == "" {
		if e.FollowAdmission != nil {
			return ErrInvalid
		}
		return nil
	}
	if e.FollowAdmissionMethod != followAdmissionSourceMethod || e.FollowAdmission == nil {
		return ErrInvalid
	}
	view, err := inspectApplicability(j, e.FollowAdmission.Admission.CaptureID, e.At, e.SHA256)
	if err != nil || view.Status != "copy_source_mapping_and_admission_unavailable" {
		return ErrConflict
	}
	return nil
}
