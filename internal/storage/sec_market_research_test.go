package storage

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/routing"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func secMarketCommand(n int, at time.Time) domain.SECMarketResearchCommand {
	acc := fmt.Sprintf("0000999999-26-%06d", n)
	return domain.SECMarketResearchCommand{SignalID: SECMarketSignalID(acc), Accession: acc, IssuerCIK: "0000777777", Symbol: "EXC",
		Question: "A director bought $125K of EXC on the open market. What in the other evidence explains the purchase?", PurchaseCents: 125_000_00,
		AcceptedAt: at.Add(-time.Hour), RetainedAt: at.Add(-time.Minute), DocumentSHA256: workerplan.Digest([]byte(acc))}
}

func TestMemorySECMarketResearch(t *testing.T) { secMarketContract(t, NewMemory()) }
func TestPostgresContractsSECMarketResearch(t *testing.T) {
	secMarketContract(t, timerPostgres(t, "secmarket"))
}

func secMarketContract(t *testing.T, s interface {
	SECMarketResearchStore
	RoutingStore
	Snapshot(context.Context) (domain.Snapshot, error)
}) {
	ctx := context.Background()
	at := time.Now().UTC()
	now := func() time.Time { return at }
	empty, err := s.SECMarketResearch(ctx)
	if err != nil || len(empty.Records) != 0 || empty.Capacity != MaxSECMarketDispatches {
		t.Fatal(empty, err)
	}
	c := secMarketCommand(1, at)
	first, err := s.OpenSECMarketResearch(ctx, c, now)
	r := first.Record
	if err != nil || first.Duplicate || r.CaseID == "" || r.AdmissionAvailable || r.ExecutionAvailable || r.QualificationCredit || r.Authority != "service_owned_public_filing_research_case_only" {
		t.Fatal(first, err)
	}
	retry, err := s.OpenSECMarketResearch(ctx, c, func() time.Time { panic("retry sampled clock") })
	if err != nil || !retry.Duplicate || retry.Record.SHA256 != r.SHA256 {
		t.Fatal(retry, err)
	}
	changed := c
	changed.PurchaseCents++
	if _, err := s.OpenSECMarketResearch(ctx, changed, now); !errors.Is(err, routing.ErrConflict) {
		t.Fatal(err)
	}
	bad := secMarketCommand(2, at)
	bad.SignalID = SECMarketSignalID("0000999999-26-999999")
	if _, err := s.OpenSECMarketResearch(ctx, bad, now); !errors.Is(err, routing.ErrInvalid) {
		t.Fatal(err)
	}
	// The case is an ordinary research case: it shows in the routing state
	// and research closes it as its owner.
	snap, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, k := range snap.State.Routing.Cases {
		if k.ID == r.CaseID {
			found = k.Owner == routing.OwnedSECMarketSource && k.Behavior == "research" && k.Status == "open"
		}
	}
	if !found {
		t.Fatal(snap.State.Routing.Cases)
	}
	if err := s.CloseRoutingCase(ctx, r.CaseID, routing.OwnedSECMarketSource, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	all, err := s.SECMarketResearch(ctx)
	if err != nil || len(all.Records) != 1 || all.Records[0].SHA256 != r.SHA256 {
		t.Fatal(all, err)
	}
	// Nobody can route an input as the intake.
	i := domain.RoutingInput{ID: "x", Kind: "event", Source: routing.OwnedSECMarketSource, Symbol: "EXC", EvidenceClass: "recorded_market_unqualified", OccurredAt: at, ReceivedAt: at, EventName: "sec_insider_purchase"}
	if _, err := s.RouteInput(ctx, i); !errors.Is(err, routing.ErrInvalid) {
		t.Fatal(err)
	}
}

func TestSECMarketResearchIsBoundedAndTamperEvident(t *testing.T) {
	m := NewMemory()
	ctx := t.Context()
	at := time.Now().UTC()
	now := func() time.Time { return at }
	for n := range MaxSECMarketDispatches {
		if _, err := m.OpenSECMarketResearch(ctx, secMarketCommand(n, at), now); err != nil {
			t.Fatal(n, err)
		}
	}
	if _, err := m.OpenSECMarketResearch(ctx, secMarketCommand(MaxSECMarketDispatches, at), now); !errors.Is(err, ErrSECMarketCapacity) {
		t.Fatal(err)
	}
	// A retry of a retained signal still answers when the room is full.
	if r, err := m.OpenSECMarketResearch(ctx, secMarketCommand(0, at), now); err != nil || !r.Duplicate {
		t.Fatal(r, err)
	}
	// Dropping a receipt would hide a case it opened.
	m.state.Routing.SECMarketDispatches = m.state.Routing.SECMarketDispatches[1:]
	if _, err := m.SECMarketResearch(ctx); !errors.Is(err, routing.ErrInvalid) {
		t.Fatal(err)
	}
}
