package routing

import (
	"fmt"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// Retained posts open more cases than operators may, and must neither stop
// nor use up the room for the operator's own cases.
func TestSocialResearchDoesNotUseOperatorCases(t *testing.T) {
	s, at := NewState(), time.Date(2025, 1, 6, 15, 0, 0, 0, time.UTC)
	for n := range 130 {
		sha := workerplan.Digest([]byte(fmt.Sprint(n)))
		i := domain.RoutingInput{Kind: "event", Source: OwnedSocialResearchSource, Symbol: "TEST", EvidenceClass: "recorded_social_unqualified", OccurredAt: at, ReceivedAt: at, EventName: "social_research_requested", Provenance: &domain.InputProvenance{RecordKey: "social-" + sha, Revision: 1, RawRef: "social-recording:post", SHA256: sha, AvailableAt: at, SourceSymbol: "TEST", MappingVersion: "social-asserted-symbol-v1", AccessRef: "owner-retained-unverified-social-assertion", Quality: "usable"}}
		i.ID = MarketInputID(i)
		next, _, _, err := DispatchSocialResearch(s, i, sha, 60)
		if err != nil {
			t.Fatal(n, err)
		}
		s = next
	}
	for n := range 129 {
		d := domain.TriggerDefinition{ID: "operator-trigger", Owner: "operator", CaseKey: fmt.Sprint("case-", n), Behavior: "research"}
		if _, ok := routeCase(s, d, at, "input"); ok != (n < 128) {
			t.Fatal(n, ok)
		}
	}
}
