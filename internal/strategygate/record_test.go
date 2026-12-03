package strategygate

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
)

// Declarations, decisions and trial outcomes retained before #156 must hash
// as they did, so v1 and v2 decisions replay unchanged: the fields #156 added
// are left out of the JSON while empty.
func TestFieldsAddedLaterKeepRetainedHashes(t *testing.T) {
	declaration, err := json.Marshal(Declaration{ID: "gate", Policy: PolicyV2, Coverage: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"ActionCoverage", "ExcludedActions", "MaxDailyReturn"} {
		if bytes.Contains(declaration, []byte(`"`+field+`"`)) {
			t.Fatalf("empty %s changes older declaration hashes: %s", field, declaration)
		}
	}
	diagnostic, err := json.Marshal(Diagnostic{TrialID: "gate-f0-base-test"})
	if err != nil || bytes.Contains(diagnostic, []byte(`"Run"`)) {
		t.Fatalf("empty run diagnostics change older decision hashes: %s %v", diagnostic, err)
	}
	outcome, err := json.Marshal(strategytrial.Outcome{Status: "completed", FinishedAt: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)})
	if err != nil || string(outcome) != `{"status":"completed","finished_at":"2026-12-02T00:00:00Z"}` {
		t.Fatalf("an outcome without diagnostics changed shape: %s %v", outcome, err)
	}
}
