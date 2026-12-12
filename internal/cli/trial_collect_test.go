package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Every attempt leaves a record, including one that fails before a cycle.
func TestTrialCollectJournalsEveryFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TRIAL_TEST_DATABASE", "postgres://127.0.0.1:1/none?connect_timeout=1")
	journal := filepath.Join(dir, "journal")
	args := []string{"--database-env", "TRIAL_TEST_DATABASE", "--book", "trial-book", "--credentials-file", "c.json", "--journal", journal, "--stage", filepath.Join(dir, "cycle.json")}
	if err := runTrialCollect(context.Background(), args, io.Discard, io.Discard); err == nil {
		t.Fatal("unreachable database accepted")
	}
	raw, err := os.ReadFile(filepath.Join(journal, "trial-cycles.jsonl"))
	if err != nil || strings.Count(string(raw), "\n") != 1 || !strings.Contains(string(raw), `"status":"failed"`) || !strings.Contains(string(raw), `"book_id":"trial-book"`) {
		t.Fatal("failure not journaled", string(raw), err)
	}
	if err = runTrialCollect(context.Background(), append(args[:len(args)-1], "cycle.json"), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatal("relative stage accepted", err)
	}
}

// The trial supervisor restarts when its policy changes, so admission
// rewrites it only when the book's symbols change.
func TestTrialSafetyPolicyChangesOnlyWithTheSymbols(t *testing.T) {
	dir := t.TempDir()
	path, quotes := filepath.Join(dir, "safety.json"), filepath.Join(dir, "quotes.json")
	if changed, err := writeTrialSafety(path, quotes, "1", nil); err != nil || changed {
		t.Fatal("a policy was written for a book with no trials", changed, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("empty policy file", err)
	}
	if changed, err := writeTrialSafety(path, quotes, "1", []string{"GCI", "LEE"}); err != nil || !changed {
		t.Fatal(changed, err)
	}
	var policy incubationSafetyInput
	if err := readPaperJSON(path, &policy, true); err != nil {
		t.Fatal("the supervisor could not read the policy", err)
	}
	if policy.QuotesFile != quotes || !slices.Equal(policy.Symbols, []string{"GCI", "LEE"}) || policy.Fees["LEE"] != "1" || policy.MaximumHoldingSeconds != 189*86400 || policy.IntervalSeconds != 60 {
		t.Fatal(policy)
	}
	before, _ := os.Stat(path)
	if changed, err := writeTrialSafety(path, quotes, "1", []string{"GCI", "LEE"}); err != nil || changed {
		t.Fatal("an unchanged policy was rewritten", changed, err)
	}
	if after, _ := os.Stat(path); !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("an unchanged policy file was touched")
	}
	if changed, err := writeTrialSafety(path, quotes, "1", []string{"ABC", "GCI", "LEE"}); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if err := readPaperJSON(path, &policy, true); err != nil || len(policy.Symbols) != 3 {
		t.Fatal(policy, err)
	}
}

func TestForwardTrialsAdmitNeedsBothSafetyPaths(t *testing.T) {
	t.Setenv("TRIAL_TEST_DATABASE", "postgres://127.0.0.1:1/none?connect_timeout=1")
	dir := t.TempDir()
	base := []string{"--action", "admit", "--database-env", "TRIAL_TEST_DATABASE", "--book", "trial-book", "--credentials-file", "c.json", "--journal", dir}
	for _, extra := range [][]string{
		{"--safety-config", filepath.Join(dir, "safety.json")},
		{"--safety-config", "safety.json", "--quotes-file", filepath.Join(dir, "quotes.json")},
	} {
		if err := runForwardTrials(context.Background(), append(slices.Clone(base), extra...), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "safety-config") {
			t.Fatal("bad safety paths accepted", extra, err)
		}
	}
}
