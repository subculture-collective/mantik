package theorycheck

import (
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

func TestRuleIgnoresNameAndStockOrder(t *testing.T) {
	at := time.Date(2026, 12, 12, 5, 0, 0, 0, time.UTC)
	renamed := strings.Replace(reversal, "lee_reversal", "lee_bounce", 1)
	s, err := Build(submission(proposal(reversal, "LEE", "GCI"), proposal(renamed, "GCI", "LEE"), proposal(reversal, "LEE")), at)
	if err != nil {
		t.Fatal(err)
	}
	first, renamedCopy, oneStock := s.Theories[0], s.Theories[1], s.Theories[2]
	if first.Status != theory.Kept {
		t.Fatalf("first: %+v", first)
	}
	// The renamed copy compiles to another strategy ID but the same rule, so
	// the set drops it.
	if renamedCopy.Status != theory.Dropped || renamedCopy.Dropped != "it is the same strategy as theory 1" {
		t.Fatalf("renamed copy: %+v", renamedCopy)
	}
	a, err := Rule(first)
	if err != nil || !strings.HasPrefix(a, "rule-") {
		t.Fatal(a, err)
	}
	copyRule, err := Rule(theory.Theory{Spec: []byte(renamed), Symbols: []string{"GCI", "LEE"}})
	if err != nil || copyRule != a {
		t.Fatalf("a renamed copy on the same stocks in another order has rule %s, not %s (%v)", copyRule, a, err)
	}
	// The same spec on other stocks is another rule; it is the same strategy
	// ID, so the set drops it as before.
	if oneStock.Status != theory.Dropped {
		t.Fatalf("same strategy on one stock: %+v", oneStock)
	}
	single, err := Rule(theory.Theory{Spec: []byte(reversal), Symbols: []string{"LEE"}})
	if err != nil || single == a {
		t.Fatalf("one stock: %s %v", single, err)
	}
	if _, err := Rule(theory.Theory{Spec: []byte(unknown), Symbols: []string{"LEE"}}); err == nil {
		t.Fatal("a spec that does not compile has a rule")
	}
	if _, err := Rule(theory.Theory{Spec: []byte(reversal)}); err == nil {
		t.Fatal("a theory without stocks has a rule")
	}
}
