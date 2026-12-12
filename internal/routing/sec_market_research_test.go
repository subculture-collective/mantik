package routing

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func secMarketInput(n int, at time.Time) (domain.RoutingInput, string) {
	sha := workerplan.Digest([]byte(fmt.Sprint("signal-", n)))
	i := domain.RoutingInput{Kind: "event", Source: OwnedSECMarketSource, Symbol: "EXC", EvidenceClass: "recorded_market_unqualified", OccurredAt: at.Add(-time.Hour), ReceivedAt: at, EventName: "sec_insider_purchase",
		Provenance: &domain.InputProvenance{RecordKey: fmt.Sprint("sec-market-", n), Revision: 1, RawRef: "sec-filing:0000999999-26-000001", SHA256: sha, AvailableAt: at, SourceSymbol: "EXC", MappingVersion: "sec-edgar-form4-market-v1", AccessRef: "sec-edgar-public-filing", Quality: "usable"}}
	i.ID = MarketInputID(i)
	return i, sha
}

// Insider filings open research cases of their own, never decisions or
// actions, and use up neither the operator's triggers nor its cases.
func TestSECMarketResearchOpensOnlyResearchCases(t *testing.T) {
	s, at := NewState(), time.Date(2026, 12, 10, 21, 0, 0, 0, time.UTC)
	for n := range 130 {
		i, sha := secMarketInput(n, at)
		next, d, receipt, err := DispatchSECMarketResearch(s, i, sha)
		if err != nil {
			t.Fatal(n, err)
		}
		if d.Behavior != "research" || d.Owner != OwnedSECMarketSource || receipt.Matches[0].Transition != "opened" {
			t.Fatal(d, receipt)
		}
		s = next
	}
	for _, c := range s.Cases {
		if c.Behavior != "research" || c.Owner != OwnedSECMarketSource || c.SourceDecisionID != "" {
			t.Fatal(c)
		}
	}
	for n := range 129 {
		d := domain.TriggerDefinition{ID: "operator-trigger", Owner: "operator", CaseKey: fmt.Sprint("case-", n), Behavior: "research"}
		if _, ok := routeCase(s, d, at, "input"); ok != (n < 128) {
			t.Fatal(n, ok)
		}
	}
	// Other evidence, another event or a filing older than a day opens nothing.
	i, sha := secMarketInput(999, at)
	for name, change := range map[string]func(*domain.RoutingInput){
		"evidence": func(i *domain.RoutingInput) { i.EvidenceClass = "recorded_copy_unqualified" },
		"event":    func(i *domain.RoutingInput) { i.EventName = "social_research_requested" },
		"source":   func(i *domain.RoutingInput) { i.Source = OwnedSocialResearchSource },
	} {
		bad := i
		change(&bad)
		bad.ID = MarketInputID(bad)
		if _, _, _, err := DispatchSECMarketResearch(s, bad, sha); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	old, sha := secMarketInput(1000, at)
	old.OccurredAt = at.Add(-25 * time.Hour)
	old.ID = MarketInputID(old)
	if _, _, _, err := DispatchSECMarketResearch(s, old, sha); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

// An operator cannot register a trigger under the intake's owner, source or
// identity.
func TestOperatorCannotUseSECMarketIdentity(t *testing.T) {
	at := time.Date(2026, 12, 10, 21, 0, 0, 0, time.UTC)
	base := domain.TriggerDefinition{ID: "mine", Owner: "operator", CaseKey: "mine", Behavior: "research", Condition: domain.Condition{Kind: "event", EventName: "sec_insider_purchase"}, ValidFrom: at, ValidUntil: at.Add(time.Hour), RepeatPolicy: "once",
		Requirements: domain.SourceRequirements{Source: "operator-feed", Symbol: "EXC", EvidenceClass: "recorded_market_unqualified", MaxAgeSeconds: 60}}
	if err := ValidateOperatorDefinition(base); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*domain.TriggerDefinition){
		"owner":  func(d *domain.TriggerDefinition) { d.Owner = OwnedSECMarketSource },
		"source": func(d *domain.TriggerDefinition) { d.Requirements.Source = OwnedSECMarketSource },
		"id":     func(d *domain.TriggerDefinition) { d.ID = "sec-market-owned-x" },
	} {
		d := base
		change(&d)
		if ValidateOperatorDefinition(d) == nil {
			t.Error(name)
		}
	}
}
