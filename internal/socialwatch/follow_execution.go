package socialwatch

import (
	"math/big"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// FollowExecutionPreview is the canonical execution-derivation shape shared
// by the service endpoint and retained execution intents. Its hash binds
// every fact below; the journal reconstructs it field-for-field.
type FollowExecutionPreview struct {
	Schema                string    `json:"schema"`
	AdmissionID           string    `json:"admission_id"`
	AdmissionSHA256       string    `json:"admission_sha256"`
	AcceptanceID          string    `json:"acceptance_id"`
	BookID                string    `json:"book_id"`
	AdmissionBookVersion  int64     `json:"admission_book_version"`
	CurrentBookVersion    int64     `json:"current_book_version"`
	Symbol                string    `json:"symbol"`
	Side                  string    `json:"side"`
	MarkPrice             string    `json:"mark_price,omitempty"`
	Quantity              string    `json:"quantity,omitempty"`
	LimitPriceCents       *int64    `json:"limit_price_cents,omitempty"`
	StopPriceCents        *int64    `json:"stop_price_cents,omitempty"`
	ProposedNotionalCents int64     `json:"proposed_notional_cents"`
	StopDistanceBPS       int64     `json:"stop_distance_bps"`
	MaxHoldingSeconds     int64     `json:"max_holding_seconds"`
	EvaluatedAt           time.Time `json:"evaluated_at"`
	ReadyForExecution     bool      `json:"ready_for_execution"`
	Reasons               []string  `json:"reasons"`
	AdmissionAvailable    bool      `json:"admission_available"`
	ExecutionAvailable    bool      `json:"execution_available"`
	QualificationCredit   bool      `json:"qualification_credit"`
	SHA256                string    `json:"sha256"`
}

func executionCeilRat(r *big.Rat) *big.Int {
	q, rem := new(big.Int).QuoRem(r.Num(), r.Denom(), new(big.Int))
	if rem.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	return q
}

func executionFloorRat(r *big.Rat) *big.Int {
	q, rem := new(big.Int).QuoRem(r.Num(), r.Denom(), new(big.Int))
	if rem.Sign() < 0 {
		q.Sub(q, big.NewInt(1))
	}
	return q
}

func executionTrunc9(r *big.Rat) string {
	floor := executionFloorRat(new(big.Rat).Mul(r, big.NewRat(1000000000, 1)))
	whole := new(big.Int).Quo(floor, big.NewInt(1000000000))
	frac := new(big.Int).Sub(floor, new(big.Int).Mul(whole, big.NewInt(1000000000)))
	return whole.String() + "." + strings.Repeat("0", 9-len(frac.String())) + frac.String()
}

// DeriveExecutionTerms computes quantity, limit and stop from a mark price.
// Quantity is sized from the limit price so limit cost never exceeds the
// proposed notional; buy limits are 5 bps through the mark rounded up to
// the cent, sell limits 5 bps through rounded down (never less conservative
// than the mark). Buy stops sit stopBPS below the mark, rounded up to the
// cent. It returns a single blocking reason instead of terms on failure.
func DeriveExecutionTerms(side, markPrice string, proposedNotionalCents, stopBPS int64) (quantity string, limitCents int64, stopCents *int64, reason string) {
	mark, ok := new(big.Rat).SetString(markPrice)
	if !ok || mark.Sign() <= 0 {
		return "", 0, nil, "mark_missing_or_invalid"
	}
	slippage := big.NewRat(5, 10000)
	var limitDollars *big.Rat
	switch side {
	case "buy":
		limitDollars = new(big.Rat).Mul(mark, new(big.Rat).Add(big.NewRat(1, 1), slippage))
	case "sell":
		limitDollars = new(big.Rat).Mul(mark, new(big.Rat).Sub(big.NewRat(1, 1), slippage))
	default:
		return "", 0, nil, "unsupported_side"
	}
	limitCentsRat := new(big.Rat).Mul(limitDollars, big.NewRat(100, 1))
	var limitBig *big.Int
	if side == "buy" {
		limitBig = executionCeilRat(limitCentsRat)
	} else {
		limitBig = executionFloorRat(limitCentsRat)
	}
	if !limitBig.IsInt64() || limitBig.Sign() < 1 {
		return "", 0, nil, "limit_below_cent"
	}
	limitCents = limitBig.Int64()
	quantity = executionTrunc9(new(big.Rat).SetFrac(big.NewInt(proposedNotionalCents), limitBig))
	if quantity == "0.000000000" {
		return "", 0, nil, "quantity_below_precision"
	}
	if side == "buy" {
		stopDollars := new(big.Rat).Mul(mark, new(big.Rat).Sub(big.NewRat(1, 1), big.NewRat(stopBPS, 10000)))
		stopBig := executionCeilRat(new(big.Rat).Mul(stopDollars, big.NewRat(100, 1)))
		if !stopBig.IsInt64() || stopBig.Sign() < 1 {
			return "", 0, nil, "stop_below_cent"
		}
		v := stopBig.Int64()
		stopCents = &v
	}
	return quantity, limitCents, stopCents, ""
}

// FollowExecutionIntentCommand records one ready execution derivation
// against one admitted admission. Preview facts travel with the command
// because the journal owner cannot see the capped book; replay
// reconstructs the execution preview and verifies its hash pin plus the
// derived terms instead of trusting the facts.
type FollowExecutionIntentCommand struct {
	ID                     string    `json:"id"`
	ReceiverID             string    `json:"receiver_id"`
	AdmissionID            string    `json:"admission_id"`
	AdmissionSHA256        string    `json:"admission_sha256"`
	ExecutionPreviewSHA256 string    `json:"execution_preview_sha256"`
	BookID                 string    `json:"book_id"`
	BookVersion            int64     `json:"book_version"`
	Symbol                 string    `json:"symbol"`
	Side                   string    `json:"side"`
	MarkPrice              string    `json:"mark_price,omitempty"`
	Quantity               string    `json:"quantity"`
	LimitPriceCents        int64     `json:"limit_price_cents"`
	StopPriceCents         *int64    `json:"stop_price_cents,omitempty"`
	EvaluatedAt            time.Time `json:"evaluated_at"`
}

func (c FollowExecutionIntentCommand) Validate() error {
	if !paperaccount.ID.MatchString(c.ID) || !receiverPattern.MatchString(c.ReceiverID) || !paperaccount.ID.MatchString(c.AdmissionID) || !pin.MatchString(c.AdmissionSHA256) || !pin.MatchString(c.ExecutionPreviewSHA256) || !paperaccount.ID.MatchString(c.BookID) || c.BookVersion < 0 || !symbolPattern.MatchString(c.Symbol) || (c.Side != "buy" && c.Side != "sell") || c.MarkPrice == "" || c.Quantity == "" || c.LimitPriceCents < 1 || c.EvaluatedAt.IsZero() {
		return ErrInvalid
	}
	q, ok := new(big.Rat).SetString(c.Quantity)
	if !ok || q.Sign() <= 0 {
		return ErrInvalid
	}
	return nil
}

// FollowExecutionIntent is one retained intent to place the derived order.
// Status is execution_intent_pending_placement; placement itself remains a
// later step behind the paper execution path, which must recheck
// applicability and exposure at order time.
type FollowExecutionIntent struct {
	Schema                 string    `json:"schema"`
	ID                     string    `json:"id"`
	ReceiverID             string    `json:"receiver_id"`
	AdmissionID            string    `json:"admission_id"`
	AdmissionSHA256        string    `json:"admission_sha256"`
	AcceptanceID           string    `json:"acceptance_id"`
	ProposalID             string    `json:"proposal_id"`
	CaptureID              string    `json:"capture_id"`
	ExecutionPreviewSHA256 string    `json:"execution_preview_sha256"`
	BookID                 string    `json:"book_id"`
	BookVersion            int64     `json:"book_version"`
	Symbol                 string    `json:"symbol"`
	Side                   string    `json:"side"`
	MarkPrice              string    `json:"mark_price,omitempty"`
	Quantity               string    `json:"quantity"`
	LimitPriceCents        int64     `json:"limit_price_cents"`
	StopPriceCents         *int64    `json:"stop_price_cents,omitempty"`
	ProposedNotionalCents  int64     `json:"proposed_notional_cents"`
	StopDistanceBPS        int64     `json:"stop_distance_bps"`
	MaxHoldingSeconds      int64     `json:"max_holding_seconds"`
	EvaluatedAt            time.Time `json:"evaluated_at"`
	RecordedAt             time.Time `json:"recorded_at"`
	Status                 string    `json:"status"`
	Authority              string    `json:"authority"`
	AdmissionAvailable     bool      `json:"admission_available"`
	ExecutionAvailable     bool      `json:"execution_available"`
	QualificationCredit    bool      `json:"qualification_credit"`
	SHA256                 string    `json:"sha256"`
}

const followExecutionIntentSourceMethod = "owned-current-copy-follow-execution-intent-v1"

type FollowExecutionIntentSelection struct {
	Schema                         string                       `json:"schema"`
	Command                        FollowExecutionIntentCommand `json:"command"`
	RecordedAt                     time.Time                    `json:"recorded_at"`
	Intent                         FollowExecutionIntent        `json:"intent"`
	FollowExecutionIntentDuplicate bool                         `json:"follow_execution_intent_duplicate"`
	SHA256                         string                       `json:"sha256"`
}

func sameInt64Ptr(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (p *projection) intentForAdmission(c FollowExecutionIntentCommand, at time.Time, method string) (FollowExecutionIntentSelection, error) {
	if method != followExecutionIntentSourceMethod {
		return FollowExecutionIntentSelection{}, ErrInvalid
	}
	var admission *FollowAdmission
	for _, candidate := range p.followAdmissions {
		cand := candidate
		if cand.ID == c.AdmissionID {
			admission = &cand
			break
		}
	}
	if admission == nil || admission.SHA256 != c.AdmissionSHA256 || admission.ReceiverID != c.ReceiverID || admission.Status != "admitted_pending_execution" {
		return FollowExecutionIntentSelection{}, ErrConflict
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
		return FollowExecutionIntentSelection{}, ErrConflict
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
		return FollowExecutionIntentSelection{}, ErrConflict
	}
	watch, ok := p.policies[acceptance.WatchID]
	if !ok || watch.SHA256 != acceptance.PolicySHA256 || watch.Command.Policy.Behavior != "bounded_paper_follow" {
		return FollowExecutionIntentSelection{}, ErrConflict
	}
	head, ok := p.sources[sourceKey(proposal.Source)]
	if !ok || head.Command.ID != proposal.CaptureID {
		return FollowExecutionIntentSelection{}, ErrConflict
	}
	if c.BookID != admission.BookID || c.BookVersion != admission.BookVersion || c.Symbol != admission.Symbol || c.Side != admission.Side {
		return FollowExecutionIntentSelection{}, ErrConflict
	}
	quantity, limitCents, stopCents, reason := DeriveExecutionTerms(c.Side, c.MarkPrice, acceptance.ProposedNotionalCents, acceptance.StopDistanceBPS)
	if reason != "" || quantity != c.Quantity || limitCents != c.LimitPriceCents || !sameInt64Ptr(stopCents, c.StopPriceCents) {
		return FollowExecutionIntentSelection{}, ErrConflict
	}
	reconstructed := FollowExecutionPreview{
		Schema: "mantik-copy-follow-execution-preview-v1", AdmissionID: admission.ID, AdmissionSHA256: admission.SHA256,
		AcceptanceID: acceptance.ID, BookID: admission.BookID, AdmissionBookVersion: admission.BookVersion,
		CurrentBookVersion: c.BookVersion, Symbol: c.Symbol, Side: c.Side, MarkPrice: c.MarkPrice,
		Quantity: quantity, LimitPriceCents: &limitCents, StopPriceCents: stopCents,
		ProposedNotionalCents: acceptance.ProposedNotionalCents, StopDistanceBPS: acceptance.StopDistanceBPS,
		MaxHoldingSeconds: acceptance.MaxHoldingSeconds, EvaluatedAt: c.EvaluatedAt, ReadyForExecution: true, Reasons: []string{},
	}
	if workerplan.Hash(reconstructed) != c.ExecutionPreviewSHA256 {
		return FollowExecutionIntentSelection{}, ErrConflict
	}
	key := workerplan.Hash(struct{ Method, ReceiverID, AdmissionID, PreviewSHA256 string }{followExecutionIntentSourceMethod, c.ReceiverID, c.AdmissionID, c.ExecutionPreviewSHA256})
	intent, duplicate := p.followExecutionIntents[key]
	if !duplicate {
		intent = FollowExecutionIntent{
			Schema: "mantik-owned-copy-follow-execution-intent-v1", ID: "copy-follow-execution-" + key,
			ReceiverID: c.ReceiverID, AdmissionID: admission.ID, AdmissionSHA256: admission.SHA256,
			AcceptanceID: acceptance.ID, ProposalID: proposal.ID, CaptureID: proposal.CaptureID,
			ExecutionPreviewSHA256: c.ExecutionPreviewSHA256, BookID: c.BookID, BookVersion: c.BookVersion,
			Symbol: c.Symbol, Side: c.Side, MarkPrice: c.MarkPrice, Quantity: quantity,
			LimitPriceCents: limitCents, StopPriceCents: stopCents,
			ProposedNotionalCents: acceptance.ProposedNotionalCents, StopDistanceBPS: acceptance.StopDistanceBPS,
			MaxHoldingSeconds: acceptance.MaxHoldingSeconds, EvaluatedAt: c.EvaluatedAt, RecordedAt: at,
			Status: "execution_intent_pending_placement", Authority: "service_owned_recorded_copy_follow_execution_intent_only",
		}
		intent.SHA256 = workerplan.Hash(intent)
		p.followExecutionIntents[key] = intent
	}
	result := FollowExecutionIntentSelection{Schema: "mantik-owned-copy-follow-execution-intent-selection-v1", Command: c, RecordedAt: at, Intent: clone(intent), FollowExecutionIntentDuplicate: duplicate}
	result.SHA256 = workerplan.Hash(result)
	return result, nil
}

func validateFollowExecutionIntentSource(j Journal, e Entry) error {
	if e.FollowExecutionIntentMethod == "" {
		if e.FollowExecutionIntent != nil {
			return ErrInvalid
		}
		return nil
	}
	if e.FollowExecutionIntentMethod != followExecutionIntentSourceMethod || e.FollowExecutionIntent == nil {
		return ErrInvalid
	}
	view, err := inspectApplicability(j, e.FollowExecutionIntent.Intent.CaptureID, e.At, e.SHA256)
	if err != nil || view.Status != "copy_source_mapping_and_admission_unavailable" {
		return ErrConflict
	}
	return nil
}
