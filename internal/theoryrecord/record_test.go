package theoryrecord

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theorycheck"
)

func spec(name string, window int) string {
	return `{"name":"` + name + `","score":{"op":"return","window":` + itoa(window) + `,"args":[{"op":"field","field":"close"}]},"gross":0.5,"long_only":true,"universe":false}`
}

func itoa(n int) string { raw, _ := json.Marshal(n); return string(raw) }

// set builds a checked set on symbol whose theories are the given specs,
// each trading symbol.
func set(t *testing.T, symbol string, at time.Time, specs ...string) theory.Set {
	t.Helper()
	sub := theory.Submission{Symbol: symbol, NoteAt: at, Proposer: theory.Proposer{Provider: "claude", Model: "claude-sonnet-5-5", PromptSHA256: strings.Repeat("a", 64)},
		Summary: "It fell.", Evidence: []theory.Fact{{ID: "P1", Kind: "price", Source: "Alpaca prices", Text: "Move: -3%"}}}
	for _, s := range specs {
		sub.Proposals = append(sub.Proposals, theory.Proposal{Spec: json.RawMessage(s), Symbols: []string{symbol}, Reason: "It may reverse.", Evidence: []string{"P1"}})
	}
	s, err := theorycheck.Build(sub, at.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func check(s theory.Set, number, attempt int, status, reason string) theory.Check {
	c := theory.Check{Schema: theory.CheckSchema, SetID: s.ID, Number: number, Attempt: attempt, Symbol: s.Symbol, StrategyID: s.Theories[number-1].StrategyID, Status: status, Reason: reason,
		CheckedAt: s.NoteAt.Add(time.Duration(attempt) * time.Hour)}
	if status == theory.Lead {
		score := 0.4
		c.Score = &score
	}
	return c
}

func trial(s theory.Set, number int) forwardtrial.Trial {
	start := s.NoteAt.Add(48 * time.Hour)
	ids := forwardtrial.TrialIDs(s.ID, number, start)
	return forwardtrial.Trial{ID: ids.Trial, BookID: "trial-book", SetID: s.ID, Number: number, Attempt: 1, StrategyID: s.Theories[number-1].StrategyID,
		WindowStart: start, WindowEnd: start.Add(189 * 24 * time.Hour), OutcomeDeadline: start.Add(279 * 24 * time.Hour), AdmittedAt: s.NoteAt.Add(24 * time.Hour)}
}

func outcome(tr forwardtrial.Trial, status, reason string) forwardtrial.Outcome {
	return forwardtrial.Outcome{TrialID: tr.ID, SetID: tr.SetID, Number: tr.Number, Status: status, Reason: reason, At: tr.OutcomeDeadline}
}

func TestBuildStages(t *testing.T) {
	day := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	// One set per stage, each with its own window so the rules differ.
	stages := []string{Waiting, Checking, Unchecked, Dropped, Lead, InTrial, Passed, Failed, Aborted}
	sets := []theory.Set{}
	checks := []theory.Check{}
	trials := []forwardtrial.Trial{}
	outcomes := []forwardtrial.Outcome{}
	for i, stage := range stages {
		s := set(t, "LEE", day.Add(time.Duration(i)*time.Hour), spec("r", i+2))
		sets = append(sets, s)
		switch stage {
		case Checking:
			checks = append(checks, check(s, 1, 1, theory.Failed, "the check could not run: no bars"))
		case Unchecked:
			for a := 1; a <= theory.MaxCheckAttempts; a++ {
				checks = append(checks, check(s, 1, a, theory.Failed, "the check could not run: no bars"))
			}
		case Dropped:
			checks = append(checks, check(s, 1, 1, theory.Failed, "the check could not run: no bars"), check(s, 1, 2, theory.Dropped, "it lost 4.0% after costs over the whole window"))
		case Lead, InTrial, Passed, Failed, Aborted:
			checks = append(checks, check(s, 1, 1, theory.Lead, "it returned 9%. A lead passed a filter on history and nothing more"))
		}
		if stage == InTrial || stage == Passed || stage == Failed || stage == Aborted {
			tr := trial(s, 1)
			trials = append(trials, tr)
			switch stage {
			case Passed:
				outcomes = append(outcomes, outcome(tr, "passed", "forward t 3.1 cleared 2.9"))
			case Failed:
				outcomes = append(outcomes, outcome(tr, "failed", "forward t 0.4 is below 2.9"))
			case Aborted:
				outcomes = append(outcomes, outcome(tr, "aborted_operational", "the trial missed 40 sessions"))
			}
		}
	}
	// A theory dropped when proposed, and one dropped as a repeat.
	notKept := set(t, "LEE", day.Add(20*time.Hour), `{"name":"x","score":{"op":"forecast"},"gross":0.5}`)
	sets = append(sets, notKept)
	repeat := set(t, "LEE", day.Add(21*time.Hour), spec("r", 5))
	repeat = MarkRepeats(repeat, Build(sets, checks, trials, outcomes))
	sets = append(sets, repeat)
	records := Build(sets, checks, trials, outcomes)
	if len(records) != len(stages)+2 {
		t.Fatalf("%d records", len(records))
	}
	if records[0].SetID != repeat.ID || records[0].Stage != Repeat || records[0].Repeats == nil || records[0].Repeats.SetID != sets[3].ID || records[0].Blocks() {
		t.Fatalf("repeat of the dropped theory: %+v", records[0])
	}
	if !strings.Contains(records[0].Reason, "which the history check dropped: it lost 4.0%") || records[0].Failed {
		t.Fatalf("repeat reason: %q", records[0].Reason)
	}
	if records[1].Stage != NotKept || records[1].Blocks() || records[1].Rule != "" {
		t.Fatalf("not kept: %+v", records[1])
	}
	for i, stage := range stages {
		r := records[len(records)-1-i]
		if r.Stage != stage {
			t.Fatalf("set %d is %q, want %q (%+v)", i, r.Stage, stage, r)
		}
		if r.Rule == "" || r.Blocks() != (stage != Unchecked) || r.Failed != (stage == Dropped || stage == Failed) {
			t.Errorf("%s: rule %q, blocks %v, failed %v", stage, r.Rule, r.Blocks(), r.Failed)
		}
		if (r.Trial != nil) != (stage == InTrial || stage == Passed || stage == Failed || stage == Aborted) || (r.Outcome != nil) != (stage == Passed || stage == Failed || stage == Aborted) {
			t.Errorf("%s: trial %v, outcome %v", stage, r.Trial, r.Outcome)
		}
		if r.Reason == "" || !theory.Text(RepeatReason(r), 1, 600) {
			t.Errorf("%s: reason %q, repeat reason %q", stage, r.Reason, RepeatReason(r))
		}
	}
	if !strings.Contains(records[len(records)-1-7].Reason, "forward t 0.4") || !strings.Contains(RepeatReason(records[len(records)-1-7]), "whose forward trial failed: forward t 0.4") {
		t.Fatalf("failed trial: %+v", records[len(records)-1-7])
	}
	if got := RepeatReason(records[len(records)-1-8]); !strings.Contains(got, "an outage ended") {
		t.Fatalf("aborted: %q", got)
	}
}

func TestMarkRepeats(t *testing.T) {
	day := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	tried := set(t, "LEE", day, spec("lee_fall", 5), spec("lee_fall", 10))
	unchecked := set(t, "LEE", day.Add(time.Hour), spec("lee_slow", 20))
	checks := []theory.Check{check(tried, 1, 1, theory.Dropped, "it never traded"), check(tried, 2, 1, theory.Lead, "A lead passed a filter on history and nothing more")}
	for a := 1; a <= theory.MaxCheckAttempts; a++ {
		checks = append(checks, check(unchecked, 1, a, theory.Failed, "the check could not run"))
	}
	prior := Build([]theory.Set{tried, unchecked}, checks, nil, nil)
	// Renamed copies of all three, and the first rule on another stock.
	next := set(t, "LEE", day.Add(24*time.Hour), spec("lee_again", 5), spec("lee_more", 10), spec("lee_retry", 20))
	other := set(t, "GCI", day.Add(25*time.Hour), spec("lee_fall", 5))
	marked := MarkRepeats(next, prior)
	first, second, third := marked.Theories[0], marked.Theories[1], marked.Theories[2]
	if first.Status != theory.Dropped || first.Repeats == nil || *first.Repeats != (theory.Ref{SetID: tried.ID, Number: 1}) || !strings.Contains(first.Dropped, "which the history check dropped: it never traded") || first.StrategyID != "" {
		t.Fatalf("repeat of a dropped theory: %+v", first)
	}
	if second.Status != theory.Dropped || second.Repeats == nil || second.Repeats.Number != 2 || !strings.Contains(second.Dropped, "which is a lead") {
		t.Fatalf("repeat of a lead: %+v", second)
	}
	if third.Status != theory.Kept || third.Repeats != nil {
		t.Fatalf("a rule whose every check failed may be tried again: %+v", third)
	}
	if err := marked.Validate(); err != nil {
		t.Fatal(err)
	}
	if next.Theories[0].Status != theory.Kept {
		t.Fatal("MarkRepeats changed the set it was given")
	}
	if got := MarkRepeats(other, prior); got.Theories[0].Status != theory.Kept {
		t.Fatalf("the same rule on another stock is a new theory: %+v", got.Theories[0])
	}
	// A note sent again is not a repeat of itself.
	if again := MarkRepeats(tried, prior); again.Theories[0].Status != theory.Kept {
		t.Fatalf("a set repeated itself: %+v", again.Theories[0])
	}
}

// A theory the history check dropped for its data got no verdict on its
// rule, so it neither counts as failed nor blocks a later copy.
func TestDataDropDoesNotBlock(t *testing.T) {
	day := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	thin := set(t, "LEE", day, spec("lee_thin", 5))
	drop := check(thin, 1, 1, theory.Dropped, "its stocks have 40 sessions after the spec's 5-session warm-up; the check needs 126")
	drop.DataDrop = true
	prior := Build([]theory.Set{thin}, []theory.Check{drop}, nil, nil)
	if r := prior[0]; r.Stage != Unchecked || r.Blocks() || r.Failed || !strings.Contains(r.Reason, "40 sessions") || !r.Checks[0].DataDrop {
		t.Fatalf("data drop: %+v", r)
	}
	if got := MarkRepeats(set(t, "LEE", day.Add(24*time.Hour), spec("lee_thin_again", 5)), prior); got.Theories[0].Status != theory.Kept || got.Theories[0].Repeats != nil {
		t.Fatalf("a rule dropped for its data may be tried again: %+v", got.Theories[0])
	}
}

func TestFirstBlockingTakesTheEarliest(t *testing.T) {
	day := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	a := set(t, "LEE", day, spec("a", 5))
	b := set(t, "LEE", day.Add(time.Hour), spec("b", 5))
	records := Build([]theory.Set{a, b}, nil, nil, nil)
	rule := records[0].Rule
	if rule == "" || records[1].Rule != rule {
		t.Fatal(records)
	}
	first, ok := FirstBlocking(rule, records, nil)
	if !ok || first.SetID != a.ID {
		t.Fatalf("first blocking: %+v %v", first, ok)
	}
	self := Self(a.ID, 1, a.Theories[0])
	if !self.NoteAt.Equal(a.NoteAt) {
		t.Fatalf("Self reads the note time %v from %s", self.NoteAt, a.ID)
	}
	if _, ok := FirstBlocking(rule, records, func(r Record) bool { return Before(r, self) }); ok {
		t.Fatal("the earliest theory repeats nothing")
	}
	if first, ok := FirstBlocking(rule, records, func(r Record) bool { return Before(r, Self(b.ID, 1, b.Theories[0])) }); !ok || first.SetID != a.ID {
		t.Fatal("the later theory repeats the earlier one")
	}
	if _, ok := FirstBlocking("", records, nil); ok {
		t.Fatal("an empty rule matched")
	}
	long := records[0]
	long.Stage, long.Reason = Dropped, strings.Repeat("a reason ", 200)
	if got := RepeatReason(long); !theory.Text(got, 1, 600) || !strings.HasSuffix(got, "…") {
		t.Fatalf("a long reason is not clipped to plain text: %q", got)
	}
}
