package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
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

func TestTrialsWithQuotesSkipsOnlyTheIncompleteTrial(t *testing.T) {
	after := time.Date(2026, time.December, 18, 16, 0, 0, 0, time.UTC)
	quote := func(symbol string) account.IncubationQuote {
		return account.IncubationQuote{
			Symbol: symbol, Bid: "10", Ask: "10.01", BidQuantity: "100", AskQuantity: "100",
			SourceSHA256: strings.Repeat("a", 64), EvidenceClass: "prospective_market_unqualified",
			OccurredAt: after.Add(time.Second), ReceivedAt: after.Add(2 * time.Second),
		}
	}
	trials := []forwardtrial.Trial{
		{ID: "complete", Symbols: []string{"AAA"}},
		{ID: "dependent", Symbols: []string{"BBB", "CCC"}},
	}
	quotes := trialQuotes{
		Quotes:      map[string]account.IncubationQuote{"SPY": quote("SPY"), "AAA": quote("AAA"), "CCC": quote("CCC")},
		Unavailable: map[string]string{"BBB": "stale_quote"}, After: after, CheckedAt: after.Add(2 * time.Second),
	}
	eligible, unavailable := trialsWithQuotes(trials, quotes, "SPY")
	if len(eligible) != 1 || eligible[0].ID != "complete" || unavailable["dependent"] != "BBB_stale_quote" {
		t.Fatalf("eligible=%+v unavailable=%+v", eligible, unavailable)
	}
	selected := trialQuotesFor(eligible, quotes.Quotes, "SPY")
	if len(selected) != 2 || selected["AAA"].Symbol != "AAA" || selected["SPY"].Symbol != "SPY" {
		t.Fatalf("unselected quote reached the staged subset: %+v", selected)
	}
}

func TestTrialsWithQuotesFailsClosedWhenBenchmarkIsUnavailable(t *testing.T) {
	after := time.Date(2026, time.December, 18, 16, 0, 0, 0, time.UTC)
	trials := []forwardtrial.Trial{{ID: "one", Symbols: []string{"AAA"}}}
	eligible, unavailable := trialsWithQuotes(trials, trialQuotes{
		Unavailable: map[string]string{"SPY": "stale_quote"}, After: after, CheckedAt: after.Add(time.Second),
	}, "SPY")
	if len(eligible) != 0 || unavailable["one"] != "SPY_stale_quote" {
		t.Fatalf("eligible=%+v unavailable=%+v", eligible, unavailable)
	}
}

func TestUnavailableActiveTrialPreventsARebalanceThatWouldOmitItsHolding(t *testing.T) {
	trials := []forwardtrial.Trial{{ID: "held", SleeveID: "held-sleeve"}, {ID: "fresh", SleeveID: "fresh-sleeve"}}
	if !unavailableActiveTrial(trials, map[string]string{"held": "AAA_stale_quote"}, map[string]bool{"held-sleeve": true}) {
		t.Fatal("active stale trial could have been omitted from the next rebalance")
	}
	if unavailableActiveTrial(trials, map[string]string{"fresh": "BBB_stale_quote"}, map[string]bool{"held-sleeve": true}) {
		t.Fatal("flat stale trial blocked unrelated fresh entry")
	}
}

func TestTrialQuoteAvailabilityReasonsAreSpecific(t *testing.T) {
	after := time.Date(2026, time.December, 18, 16, 0, 0, 0, time.UTC)
	valid := account.IncubationQuote{Symbol: "AAA", Bid: "10", Ask: "10.01", BidQuantity: "1", AskQuantity: "1", SourceSHA256: strings.Repeat("a", 64), EvidenceClass: "prospective_market_unqualified", OccurredAt: after.Add(time.Second), ReceivedAt: after.Add(2 * time.Second)}
	for name, change := range map[string]func(*account.IncubationQuote){
		"stale_quote":       func(q *account.IncubationQuote) { q.OccurredAt = after },
		"nonpositive_quote": func(q *account.IncubationQuote) { q.Ask = "0" },
		"crossed_quote":     func(q *account.IncubationQuote) { q.Ask = "9.99" },
		"invalid_quote":     func(q *account.IncubationQuote) { q.Bid = "not-a-number" },
	} {
		t.Run(name, func(t *testing.T) {
			q := valid
			change(&q)
			if got := trialQuoteAvailabilityReason(q, after, after.Add(2*time.Second)); got != name {
				t.Fatalf("reason=%q, want %q", got, name)
			}
		})
	}
}

func TestFetchTrialQuotesRetriesOnlyTheStaleSymbol(t *testing.T) {
	after := time.Now().UTC().Add(-time.Second)
	calls := [][]string{}
	fetch := func(_ context.Context, q alpaca.Query) (alpaca.Response, error) {
		calls = append(calls, slices.Clone(q.Symbols))
		at := after.Add(100 * time.Millisecond)
		if len(calls) == 1 {
			at = after
		}
		raw := fmt.Sprintf(`{"quotes":{"AAA":{"t":%q,"ap":10.01,"as":1,"bp":10,"bs":1},"BBB":{"t":%q,"ap":20.01,"as":1,"bp":20,"bs":1}}}`,
			after.Add(100*time.Millisecond).Format(time.RFC3339Nano), at.Format(time.RFC3339Nano))
		return alpaca.Response{Original: raw, ReceivedAt: time.Now().UTC()}, nil
	}
	quotes, err := fetchTrialQuotes(context.Background(), fetch, []string{"AAA", "BBB"}, after)
	if err != nil || len(quotes.Unavailable) != 0 || len(quotes.Quotes) != 2 {
		t.Fatalf("quotes=%+v err=%v", quotes, err)
	}
	if len(calls) != 2 || !slices.Equal(calls[0], []string{"AAA", "BBB"}) || !slices.Equal(calls[1], []string{"BBB"}) {
		t.Fatalf("retry calls=%v", calls)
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
