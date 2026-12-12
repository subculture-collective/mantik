package domain

import "time"

type Condition struct {
	Kind         string      `json:"kind"`
	EventName    string      `json:"event_name,omitempty"`
	StateKey     string      `json:"state_key,omitempty"`
	StateValue   string      `json:"state_value,omitempty"`
	Comparison   string      `json:"comparison,omitempty"`
	PriceCents   int64       `json:"price_cents,omitempty"`
	All          []Condition `json:"all,omitempty"`
	DueAt        time.Time   `json:"due_at,omitzero"`
	AfterSeconds int64       `json:"after_seconds,omitempty"`
}

type SourceRequirements struct {
	Source        string `json:"source"`
	Symbol        string `json:"symbol"`
	EvidenceClass string `json:"evidence_class"`
	MaxAgeSeconds int64  `json:"max_age_seconds"`
}

type TriggerDefinition struct {
	ID                       string             `json:"id"`
	Owner                    string             `json:"owner"`
	CaseKey                  string             `json:"case_key"`
	Behavior                 string             `json:"behavior"`
	Condition                Condition          `json:"condition"`
	ValidFrom                time.Time          `json:"valid_from"`
	ValidUntil               time.Time          `json:"valid_until"`
	RepeatPolicy             string             `json:"repeat_policy"`
	CombinationWindowSeconds int64              `json:"combination_window_seconds,omitempty"`
	Requirements             SourceRequirements `json:"requirements"`
	SourceDecisionID         string             `json:"source_decision_id,omitempty"`
	SubjectCaseID            string             `json:"subject_case_id,omitempty"`
}

// InputProvenance refers to privately retained source bytes; routing never fetches RawRef.
// Availability and quality remain distinct from occurrence and receipt.
type InputProvenance struct {
	RecordKey      string    `json:"record_key"`
	Revision       int       `json:"revision"`
	RawRef         string    `json:"raw_ref"`
	SHA256         string    `json:"sha256"`
	AvailableAt    time.Time `json:"available_at"`
	SourceSymbol   string    `json:"source_symbol"`
	MappingVersion string    `json:"mapping_version"`
	AccessRef      string    `json:"access_ref"`
	Quality        string    `json:"quality"`
	Reason         string    `json:"reason,omitempty"`
}

type RoutingInput struct {
	Provenance    *InputProvenance `json:"provenance,omitempty"`
	ID            string           `json:"id"`
	Kind          string           `json:"kind"`
	Source        string           `json:"source"`
	Symbol        string           `json:"symbol"`
	EvidenceClass string           `json:"evidence_class"`
	OccurredAt    time.Time        `json:"occurred_at"`
	ReceivedAt    time.Time        `json:"received_at"`
	PriceCents    int64            `json:"price_cents,omitempty"`
	EventName     string           `json:"event_name,omitempty"`
	StateKey      string           `json:"state_key,omitempty"`
	StateValue    string           `json:"state_value,omitempty"`
}

type ConditionFact struct {
	Satisfied      bool      `json:"satisfied"`
	InputRef       string    `json:"input_ref,omitempty"`
	At             time.Time `json:"at"`
	LastOccurredAt time.Time `json:"last_occurred_at"`
	LastReceivedAt time.Time `json:"last_received_at"`
	LastPrice      int64     `json:"last_price,omitempty"`
	LastState      string    `json:"last_state,omitempty"`
}

type TriggerRuntime struct {
	Status string                   `json:"status"`
	Fired  bool                     `json:"fired"`
	Facts  map[string]ConditionFact `json:"facts"`
}

type RoutingCase struct {
	ID               string    `json:"id"`
	Owner            string    `json:"owner"`
	CaseKey          string    `json:"case_key"`
	Behavior         string    `json:"behavior"`
	Generation       int       `json:"generation"`
	Status           string    `json:"status"`
	OpenedAt         time.Time `json:"opened_at"`
	UpdatedAt        time.Time `json:"updated_at"`
	SourceDecisionID string    `json:"source_decision_id,omitempty"`
	SubjectCaseID    string    `json:"subject_case_id,omitempty"`
	MatchCount       int64     `json:"match_count"`
	LastInputRef     string    `json:"last_input_ref"`
	LastDefinitionID string    `json:"last_definition_id"`
}

type RoutingMatch struct {
	DefinitionID string `json:"definition_id"`
	CaseID       string `json:"case_id"`
	Transition   string `json:"transition"`
}

type RoutingReceipt struct {
	InputID             string         `json:"input_id"`
	Duplicate           bool           `json:"duplicate"`
	Matches             []RoutingMatch `json:"matches"`
	ExpiredDefinitions  []string       `json:"expired_definitions"`
	RejectedDefinitions []string       `json:"rejected_definitions"`
}

type RetainedRoutingInput struct {
	Input   RoutingInput   `json:"input"`
	Receipt RoutingReceipt `json:"receipt"`
}

type RoutingState struct {
	SocialDispatches    []SocialResearchDispatch        `json:"social_dispatches,omitempty"`
	SECMarketDispatches []SECMarketResearchDispatch     `json:"sec_market_dispatches,omitempty"`
	SECMarketArchive    *SECMarketArchiveMark           `json:"sec_market_archive,omitempty"`
	InputContract       string                          `json:"input_contract"`
	Definitions         []TriggerDefinition             `json:"definitions"`
	Runtime             map[string]TriggerRuntime       `json:"runtime"`
	Cases               []RoutingCase                   `json:"cases"`
	Inputs              map[string]RetainedRoutingInput `json:"inputs"`
	Timers              *TimerState                     `json:"timers"`
}

// Social dispatch selects an owner-retained assertion, never supplied content,
// a provider attestation, a decision or a financial instruction.
type SocialResearchDispatchCommand struct {
	ReceiverID    string `json:"receiver_id"`
	RequestID     string `json:"request_id"`
	RequestSHA256 string `json:"request_sha256"`
}
type SocialResearchDispatchLink struct {
	Symbol       string `json:"symbol"`
	DefinitionID string `json:"definition_id"`
	InputID      string `json:"input_id"`
	CaseID       string `json:"case_id"`
}
type SocialResearchDispatch struct {
	Schema                    string                        `json:"schema"`
	Command                   SocialResearchDispatchCommand `json:"command"`
	At                        time.Time                     `json:"at"`
	SocialHeadSHA256          string                        `json:"social_head_sha256"`
	Links                     []SocialResearchDispatchLink  `json:"links"`
	Authority                 string                        `json:"authority"`
	ProviderAccessVerified    bool                          `json:"provider_access_verified"`
	IndependentEvidenceCredit bool                          `json:"independent_evidence_credit"`
	AdmissionAvailable        bool                          `json:"admission_available"`
	ExecutionAvailable        bool                          `json:"execution_available"`
	QualificationCredit       bool                          `json:"qualification_credit"`
	SHA256                    string                        `json:"sha256"`
}

// SECMarketResearchCommand opens research on one retained SEC insider
// filing that the market-wide intake found worth a look. It carries no
// provider attestation, decision or financial instruction.
type SECMarketResearchCommand struct {
	SignalID       string    `json:"signal_id"`
	Accession      string    `json:"accession"`
	IssuerCIK      string    `json:"issuer_cik"`
	Symbol         string    `json:"symbol"`
	Question       string    `json:"question"`
	PurchaseCents  int64     `json:"purchase_cents"`
	AcceptedAt     time.Time `json:"accepted_at"`
	RetainedAt     time.Time `json:"retained_at"`
	DocumentSHA256 string    `json:"document_sha256"`
}

// SECMarketResearchDispatch is the retained receipt of one case the
// market-wide SEC intake opened.
type SECMarketResearchDispatch struct {
	Schema              string                   `json:"schema"`
	Command             SECMarketResearchCommand `json:"command"`
	At                  time.Time                `json:"at"`
	DefinitionID        string                   `json:"definition_id"`
	InputID             string                   `json:"input_id"`
	CaseID              string                   `json:"case_id"`
	Authority           string                   `json:"authority"`
	AdmissionAvailable  bool                     `json:"admission_available"`
	ExecutionAvailable  bool                     `json:"execution_available"`
	QualificationCredit bool                     `json:"qualification_credit"`
	SHA256              string                   `json:"sha256"`
}

// SECMarketArchiveMark names the head of the archive that finished SEC
// insider-filing cases moved to: how many it holds and the hash of the last.
// The working state pins the head, so a removed or changed row is noticed.
type SECMarketArchiveMark struct {
	Count      int64  `json:"count"`
	HeadSHA256 string `json:"head_sha256"`
}

// ResearchSnapshot binds retained research inputs to a logical storage receiver.
type ResearchSnapshot struct {
	ID     string                          `json:"id"`
	Inputs map[string]RetainedRoutingInput `json:"inputs"`
}
