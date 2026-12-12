package socialwatch

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

const anyStockDID = "did:plc:z6rujpf4u56jfie7aqic2nfg"

func anyStockPolicy() PolicyCommand {
	return PolicyCommand{ID: "create-any", ReceiverID: testOwner, Policy: Policy{ID: "watch-any", Provider: "bluesky", AccountID: anyStockDID, Symbols: []string{}, AnyStock: true, Behavior: "research", MaxObservationDelaySeconds: 3600, Enabled: true}}
}

func TestAnyStockPolicyValidatesAndRoundTrips(t *testing.T) {
	c := anyStockPolicy()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(c.Policy)
	if !strings.Contains(string(raw), `"symbols":[],"any_stock":true`) {
		t.Fatalf("%s", raw)
	}
	var back Policy
	if err := workerplan.ReadBoundedShape(raw, &back, 1<<10); err != nil || back.Validate() != nil || !back.AnyStock || back.Symbols == nil || len(back.Symbols) != 0 {
		t.Fatal(back, err)
	}
	for name, change := range map[string]func(*Policy){
		"with symbols":        func(p *Policy) { p.Symbols = []string{"AAPL"} },
		"without a list":      func(p *Policy) { p.Symbols = nil },
		"not bluesky":         func(p *Policy) { p.Provider, p.AccountID = "recorded", "account-a" },
		"for decision review": func(p *Policy) { p.Behavior = "decision_review" },
		"for a rule":          func(p *Policy) { p.Behavior, p.RuleID = "configured_rule", "rule-v1" },
		"for copy-follow": func(p *Policy) {
			p.Behavior, p.Follow = "bounded_paper_follow", &FollowBounds{MaxOrderNotionalCents: 100, MaxExposureCents: 100, StopDistanceBPS: 100, MaxHoldingSeconds: 60}
		},
	} {
		c := anyStockPolicy()
		change(&c.Policy)
		if c.Validate() == nil {
			t.Error("accepted any stock", name)
		}
	}
	fixed := anyStockPolicy()
	fixed.Policy.AnyStock = false
	if fixed.Validate() == nil {
		t.Error("accepted a fixed list without symbols")
	}
}

// Policies written before any_stock existed keep their exact bytes, so their
// record and entry digests replay unchanged.
func TestOldPolicyBytesAreUnchanged(t *testing.T) {
	old := `{"id":"watch-a","provider":"bluesky","account_id":"` + anyStockDID + `","symbols":["AAPL","NVDA"],"behavior":"research","rule_id":"","max_observation_delay_seconds":86400,"enabled":true}`
	var p Policy
	if err := workerplan.ReadBoundedShape([]byte(old), &p, 1<<10); err != nil || p.AnyStock {
		t.Fatal(p, err)
	}
	if raw, _ := json.Marshal(p); string(raw) != old {
		t.Fatalf("bytes changed:\n%s\n%s", raw, old)
	}
	at := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	j, _ := New(testOwner)
	c := PolicyCommand{ID: "create-a", ReceiverID: testOwner, Policy: p}
	j, r, err := Append(j, Command{Policy: &c}, func() time.Time { return at })
	if err != nil {
		t.Fatal(err)
	}
	if want := workerplan.Hash(PolicyRecord{Command: c, Version: 1, RegisteredAt: at}); r.Entry.Policy.SHA256 != want {
		t.Fatal(r.Entry.Policy.SHA256, want)
	}
	raw, _ := json.Marshal(j)
	if strings.Contains(string(raw), "any_stock") {
		t.Fatalf("%s", raw)
	}
}

func TestAnyStockWatchMatchesAnyNamedStock(t *testing.T) {
	at := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	j, _ := New(testOwner)
	pc := anyStockPolicy()
	j, r, err := Append(j, Command{Policy: &pc}, func() time.Time { return at })
	if err != nil {
		t.Fatal(err)
	}
	policy := r.Entry.Policy
	post := func(id, text string, symbols []string) Original {
		return Original{Schema: "mantik-social-recording-v1", Source: SourceRef{Provider: "bluesky", AccountID: anyStockDID, PostID: "at://" + anyStockDID + "/app.bsky.feed.post/" + id}, Revision: 1, Kind: "post", OccurredAt: at, ObservedAt: at, Text: text, Symbols: symbols}
	}
	capture := func(id string, o Original) CaptureRecord {
		t.Helper()
		c := testCapture(id, "watch-any", policy.SHA256, o)
		c.RequestResearch = len(o.Symbols) > 0
		next, r, err := Append(j, Command{Capture: &c}, func() time.Time { return at })
		if err != nil {
			t.Fatal(err)
		}
		j = next
		return *r.Entry.Capture
	}
	named := capture("csco", post("csco", "$NVDA $CSCO", []string{"CSCO", "NVDA"}))
	if named.PolicyStatus != "dispatch_unbound" || named.ResearchRequest == nil || named.ResearchRequest.Status != "pending_research" || named.ExecutionAvailable || named.AdmissionAvailable {
		t.Fatal(named)
	}
	none := capture("none", post("none", "nothing named", []string{}))
	if none.PolicyStatus != "instrument_not_watched_or_unresolved" || none.ResearchRequest != nil {
		t.Fatal(none)
	}
	catalog, err := Read(j)
	if err != nil || len(catalog.ResearchRequests) != 1 || len(catalog.Watches) != 1 || !catalog.Watches[0].Policy.Command.Policy.AnyStock {
		t.Fatal(catalog, err)
	}
	// The stored journal replays to the same head.
	raw, _ := json.Marshal(j)
	var back Journal
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if again, err := Read(back); err != nil || again.HeadSHA256 != catalog.HeadSHA256 {
		t.Fatal(err)
	}
}
