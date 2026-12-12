package storage

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/routing"
	"git.subcult.tv/subculture-collective/mantik/internal/secfilings"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
	"github.com/jackc/pgx/v5"
)

// MaxSECMarketDispatches bounds the retained receipts, and so the triggers,
// routing inputs and research cases, that market-wide SEC filings create.
const MaxSECMarketDispatches = 256

var ErrSECMarketCapacity = errors.New("sec market research capacity reached")

var secMarketSignal = regexp.MustCompile(`^sec-market-[a-f0-9]{32}$`)
var secMarketSymbol = regexp.MustCompile(`^[A-Z][A-Z0-9.-]{0,9}$`)
var secMarketAccession = regexp.MustCompile(`^\d{10}-\d{2}-\d{6}$`)

type SECMarketResearchReceipt struct {
	Record    domain.SECMarketResearchDispatch `json:"record"`
	Duplicate bool                             `json:"duplicate"`
}

type SECMarketResearchCatalog struct {
	Capacity int                                `json:"capacity"`
	Records  []domain.SECMarketResearchDispatch `json:"records"`
}

// SECMarketResearchStore opens research-only cases for market-wide SEC
// insider filings. It grants no follow, admission or execution authority.
type SECMarketResearchStore interface {
	OpenSECMarketResearch(context.Context, domain.SECMarketResearchCommand, func() time.Time) (SECMarketResearchReceipt, error)
	SECMarketResearch(context.Context) (SECMarketResearchCatalog, error)
}

// SECMarketSignalID names the one signal a filing can raise.
func SECMarketSignalID(accession string) string {
	return "sec-market-" + workerplan.Digest([]byte(accession))[:32]
}

func validSECMarketCommand(c domain.SECMarketResearchCommand) bool {
	q := c.Question
	return secMarketSignal.MatchString(c.SignalID) && c.SignalID == SECMarketSignalID(c.Accession) &&
		secMarketAccession.MatchString(c.Accession) && secfilings.ValidCIK(c.IssuerCIK) && secMarketSymbol.MatchString(c.Symbol) &&
		q != "" && len(q) <= 300 && strings.TrimSpace(q) == q && !strings.ContainsFunc(q, unicode.IsControl) &&
		c.PurchaseCents > 0 && declarationTime(c.AcceptedAt) && declarationTime(c.RetainedAt) && decisionPin.MatchString(c.DocumentSHA256)
}

// constructSECMarket routes one signal into a new research case. The input
// occurred when EDGAR accepted the filing; clock skew between EDGAR and this
// host is clamped so the routing input stays causal.
func constructSECMarket(c domain.SECMarketResearchCommand, at time.Time, state *domain.RoutingState) (*domain.RoutingState, domain.SECMarketResearchDispatch, error) {
	at = at.UTC()
	occurred := c.AcceptedAt.UTC()
	if occurred.After(at) {
		occurred = at
	}
	available := c.RetainedAt.UTC()
	if available.Before(occurred) {
		available = occurred
	}
	if available.After(at) {
		available = at
	}
	i := domain.RoutingInput{Kind: "event", Source: routing.OwnedSECMarketSource, Symbol: c.Symbol, EvidenceClass: "recorded_market_unqualified",
		OccurredAt: occurred, ReceivedAt: at, EventName: "sec_insider_purchase",
		Provenance: &domain.InputProvenance{RecordKey: c.SignalID, Revision: 1, RawRef: "sec-filing:" + c.Accession, SHA256: c.DocumentSHA256,
			AvailableAt: available, SourceSymbol: c.Symbol, MappingVersion: "sec-edgar-form4-market-v1", AccessRef: "sec-edgar-public-filing", Quality: "usable"}}
	i.ID = routing.MarketInputID(i)
	next, d, receipt, err := routing.DispatchSECMarketResearch(state, i, workerplan.Hash(c))
	if err != nil {
		return state, domain.SECMarketResearchDispatch{}, err
	}
	r := domain.SECMarketResearchDispatch{Schema: "mantik-sec-market-research-dispatch-v1", Command: c, At: at, DefinitionID: d.ID, InputID: i.ID,
		CaseID: receipt.Matches[0].CaseID, Authority: "service_owned_public_filing_research_case_only"}
	r.SHA256 = workerplan.Hash(r)
	return next, r, nil
}

// secMarketCatalog replays every receipt and requires each to own exactly
// the input, trigger and case it names, and no other.
func secMarketCatalog(state *domain.RoutingState) (SECMarketResearchCatalog, error) {
	out := SECMarketResearchCatalog{Capacity: MaxSECMarketDispatches, Records: []domain.SECMarketResearchDispatch{}}
	if state == nil {
		return out, nil
	}
	if len(state.SECMarketDispatches) > MaxSECMarketDispatches {
		return out, routing.ErrInvalid
	}
	seen := map[string]bool{}
	inputs, definitions, cases := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var last time.Time
	for _, r := range state.SECMarketDispatches {
		if !validSECMarketCommand(r.Command) || seen[r.Command.SignalID] || r.At.Before(last) {
			return out, routing.ErrInvalid
		}
		_, expected, err := constructSECMarket(r.Command, r.At, routing.NewState())
		if err != nil || !reflect.DeepEqual(expected, r) {
			return out, routing.ErrInvalid
		}
		if i, ok := state.Inputs[r.InputID]; !ok || i.Input.Source != routing.OwnedSECMarketSource {
			return out, routing.ErrInvalid
		}
		found := 0
		for _, d := range state.Definitions {
			if d.ID == r.DefinitionID && d.Owner == routing.OwnedSECMarketSource {
				found++
			}
		}
		for _, c := range state.Cases {
			if c.ID == r.CaseID && c.Owner == routing.OwnedSECMarketSource && c.Behavior == "research" {
				found++
			}
		}
		if found != 2 {
			return out, routing.ErrInvalid
		}
		seen[r.Command.SignalID], last = true, r.At
		inputs[r.InputID], definitions[r.DefinitionID], cases[r.CaseID] = true, true, true
		out.Records = append(out.Records, clone(r))
	}
	// Removing only a receipt must not hide work it already opened.
	for id, i := range state.Inputs {
		if i.Input.Source == routing.OwnedSECMarketSource && !inputs[id] {
			return out, routing.ErrInvalid
		}
	}
	for _, d := range state.Definitions {
		if (d.Owner == routing.OwnedSECMarketSource || d.Requirements.Source == routing.OwnedSECMarketSource) && !definitions[d.ID] {
			return out, routing.ErrInvalid
		}
	}
	for _, c := range state.Cases {
		if c.Owner == routing.OwnedSECMarketSource && !cases[c.ID] {
			return out, routing.ErrInvalid
		}
	}
	return out, nil
}

func appendSECMarket(state *domain.RoutingState, c domain.SECMarketResearchCommand, now func() time.Time) (*domain.RoutingState, SECMarketResearchReceipt, error) {
	cat, err := secMarketCatalog(state)
	if err != nil {
		return state, SECMarketResearchReceipt{}, err
	}
	if !validSECMarketCommand(c) {
		return state, SECMarketResearchReceipt{}, routing.ErrInvalid
	}
	for _, r := range cat.Records {
		if r.Command.SignalID == c.SignalID {
			if !reflect.DeepEqual(r.Command, normalizeSECMarket(c)) {
				return state, SECMarketResearchReceipt{}, routing.ErrConflict
			}
			return state, SECMarketResearchReceipt{Record: r, Duplicate: true}, nil
		}
	}
	if len(cat.Records) >= MaxSECMarketDispatches {
		return state, SECMarketResearchReceipt{}, ErrSECMarketCapacity
	}
	at := now().UTC()
	if !declarationTime(at) || len(cat.Records) > 0 && at.Before(cat.Records[len(cat.Records)-1].At) {
		return state, SECMarketResearchReceipt{}, routing.ErrConflict
	}
	next, record, err := constructSECMarket(normalizeSECMarket(c), at, state)
	if err != nil {
		return state, SECMarketResearchReceipt{}, err
	}
	next.SECMarketDispatches = append(next.SECMarketDispatches, record)
	if _, err = secMarketCatalog(next); err != nil {
		return state, SECMarketResearchReceipt{}, err
	}
	return next, SECMarketResearchReceipt{Record: record}, nil
}

func normalizeSECMarket(c domain.SECMarketResearchCommand) domain.SECMarketResearchCommand {
	c.AcceptedAt, c.RetainedAt = c.AcceptedAt.UTC(), c.RetainedAt.UTC()
	return c
}

func (m *Memory) OpenSECMarketResearch(ctx context.Context, c domain.SECMarketResearchCommand, now func() time.Time) (SECMarketResearchReceipt, error) {
	if err := ctx.Err(); err != nil {
		return SECMarketResearchReceipt{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next, receipt, err := appendSECMarket(m.state.Routing, c, now)
	if err != nil {
		return SECMarketResearchReceipt{}, err
	}
	if !receipt.Duplicate {
		m.state.Routing = next
	}
	return clone(receipt), nil
}

func (m *Memory) SECMarketResearch(ctx context.Context) (SECMarketResearchCatalog, error) {
	if err := ctx.Err(); err != nil {
		return SECMarketResearchCatalog{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return secMarketCatalog(m.state.Routing)
}

func (p *Postgres) OpenSECMarketResearch(ctx context.Context, c domain.SECMarketResearchCommand, now func() time.Time) (SECMarketResearchReceipt, error) {
	value, err := p.routingMutation(ctx, func(s *domain.RoutingState) (*domain.RoutingState, any, error) {
		next, receipt, err := appendSECMarket(s, c, now)
		if err != nil || receipt.Duplicate {
			return s, receipt, err
		}
		return next, receipt, nil
	})
	if err != nil {
		return SECMarketResearchReceipt{}, err
	}
	return value.(SECMarketResearchReceipt), nil
}

func (p *Postgres) SECMarketResearch(ctx context.Context) (SECMarketResearchCatalog, error) {
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return SECMarketResearchCatalog{}, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var raw []byte
	if err := tx.QueryRow(ctx, "SELECT payload FROM mantik_state WHERE id='demo'").Scan(&raw); err != nil {
		return SECMarketResearchCatalog{}, err
	}
	var state domain.State
	if err := json.Unmarshal(raw, &state); err != nil {
		return SECMarketResearchCatalog{}, err
	}
	return secMarketCatalog(state.Routing)
}

var _ SECMarketResearchStore = (*Memory)(nil)
var _ SECMarketResearchStore = (*Postgres)(nil)
