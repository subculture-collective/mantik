package theorycheck

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

const (
	reversal = `{"name":"lee_reversal","score":{"op":"sub","args":[{"op":"const","value":0},{"op":"return","window":5,"args":[{"op":"field","field":"close"}]}]},"gross":0.5,"long_only":true,"universe":false,"cadence":"weekly"}`
	momentum = `{"name":"lee_momentum","library":{"kind":"momentum","lookbacks":[63,126],"skip":21,"vol_window":63,"count":1,"cadence":"monthly","gross":0.7,"cash_rate":0,"turnover":0.25},"gross":0.7,"long_only":false,"universe":false}`
	macro    = `{"name":"lee_jobs","score":{"op":"macro","field":"EMPLOY"},"gross":0.5,"long_only":true,"universe":false}`
	universe = `{"name":"lee_screen","score":{"op":"field","field":"close"},"gross":0.5,"long_only":true,"universe":true}`
	unknown  = `{"name":"lee_magic","score":{"op":"forecast","args":[]},"gross":0.5,"long_only":true,"universe":false}`
	extra    = `{"name":"lee_extra","score":{"op":"field","field":"close"},"gross":0.5,"long_only":true,"universe":false,"size":1000}`
)

func submission(proposals ...theory.Proposal) theory.Submission {
	return theory.Submission{
		Symbol: "LEE", Question: "Why did an insider buy?", NoteAt: time.Date(2026, 12, 12, 4, 14, 45, 900, time.UTC),
		Proposer: theory.Proposer{Provider: "claude", Model: "claude-sonnet-5-5", PromptSHA256: strings.Repeat("a", 64)},
		Summary:  "A director bought shares.",
		Evidence: []theory.Fact{
			{ID: "P1", Kind: "price", At: "2026-12-11", Source: "Alpaca prices", Text: "Move: -3.1%"},
			{ID: "N1", Kind: "news", At: "2026-12-10", Source: "Benzinga", Text: "Director buys shares", URL: "https://example.com/n1"},
		},
		Proposals: proposals,
	}
}

func proposal(spec string, symbols ...string) theory.Proposal {
	return theory.Proposal{Spec: json.RawMessage(spec), Symbols: symbols, Reason: "Insider buying after a fall may mark a low.", Evidence: []string{"P1", "N1"}}
}

func TestBuildKeepsCompiledTheories(t *testing.T) {
	at := time.Date(2026, 12, 12, 5, 0, 0, 0, time.UTC)
	s, err := Build(submission(proposal(reversal, "LEE"), proposal(momentum, "LEE", "GCI")), at)
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != "20261212T041445Z-LEE" || s.Schema != theory.Schema || !s.RecordedAt.Equal(at) || len(s.Evidence) != 2 {
		t.Fatalf("set header: %+v", s)
	}
	first, second := s.Theories[0], s.Theories[1]
	if first.Status != theory.Kept || first.Kind != "expression" || first.Cadence != "weekly" || first.Name != "lee_reversal" || first.StrategyID == "" || first.Warmup < 5 {
		t.Fatalf("expression theory: %+v", first)
	}
	if second.Status != theory.Kept || second.Kind != "momentum" || second.Cadence != "monthly" || second.StrategyID == first.StrategyID {
		t.Fatalf("library theory: %+v", second)
	}
	if u, err := Build(submission(proposal(universe, "LEE", "GCI")), at); err != nil || u.Theories[0].Status != theory.Kept {
		t.Fatalf("a theory over its own stocks as a universe: %+v %v", u.Theories, err)
	}
	if strings.Contains(string(first.Spec), " ") {
		t.Fatalf("spec is not compacted: %s", first.Spec)
	}
}

func TestBuildDropsWithReasons(t *testing.T) {
	noEvidence := proposal(reversal, "LEE")
	noEvidence.Evidence = []string{"N9"}
	noReason := proposal(reversal, "LEE")
	noReason.Reason = ""
	cases := []struct {
		p    theory.Proposal
		want string
	}{
		{proposal(unknown, "LEE"), "does not compile"},
		{proposal(macro, "LEE"), "data the history check does not have: rtdsm_vintage_employ"},
		{proposal(extra, "LEE"), "not a strategy definition"},
		{proposal(reversal, "lee"), "not a stock symbol"},
		{proposal(reversal, "LEE", "LEE"), "repeated"},
		{proposal(reversal), "1 to 20 stocks"},
		{proposal(`"not a spec"`, "LEE"), "not a strategy definition"},
		{noEvidence, "cites none"},
		{noReason, "no one-sentence reason"},
	}
	for _, c := range cases {
		s, err := Build(submission(c.p), time.Now())
		if err != nil {
			t.Fatalf("%s: %v", c.want, err)
		}
		got := s.Theories[0]
		if got.Status != theory.Dropped || !strings.Contains(got.Dropped, c.want) || got.StrategyID != "" {
			t.Fatalf("want dropped for %q, got %+v", c.want, got)
		}
	}
}

func TestBuildKeepsAtMostThreeDistinctTheories(t *testing.T) {
	spec := func(window string) string {
		return `{"name":"w` + window + `","score":{"op":"return","window":` + window + `,"args":[{"op":"field","field":"close"}]},"gross":0.5,"long_only":true,"universe":false}`
	}
	s, err := Build(submission(proposal(spec("5"), "LEE"), proposal(spec("5"), "LEE"), proposal(spec("10"), "LEE"), proposal(spec("20"), "LEE"), proposal(spec("40"), "LEE")), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	status := []string{}
	for _, th := range s.Theories {
		status = append(status, th.Status)
	}
	if strings.Join(status, ",") != "kept,dropped,kept,kept,dropped" {
		t.Fatalf("statuses %v", status)
	}
	if !strings.Contains(s.Theories[1].Dropped, "same strategy as theory 1") || !strings.Contains(s.Theories[4].Dropped, "at most 3") {
		t.Fatalf("reasons %q / %q", s.Theories[1].Dropped, s.Theories[4].Dropped)
	}
	raw, _ := json.Marshal(s)
	var back theory.Set
	if err := json.Unmarshal(raw, &back); err != nil || back.Validate() != nil {
		t.Fatalf("round trip: %v %v", err, back.Validate())
	}
}

func TestBuildRejectsMalformedSubmissions(t *testing.T) {
	good := submission(proposal(reversal, "LEE"))
	mutations := map[string]func(*theory.Submission){
		"no proposals":     func(s *theory.Submission) { s.Proposals = nil },
		"too many":         func(s *theory.Submission) { s.Proposals = make([]theory.Proposal, theory.MaxProposals+1) },
		"bad provider":     func(s *theory.Submission) { s.Proposer.Provider = "gpt" },
		"bad prompt hash":  func(s *theory.Submission) { s.Proposer.PromptSHA256 = "abc" },
		"bad symbol":       func(s *theory.Submission) { s.Symbol = "$LEE" },
		"no note time":     func(s *theory.Submission) { s.NoteAt = time.Time{} },
		"no evidence":      func(s *theory.Submission) { s.Evidence = nil },
		"repeated fact":    func(s *theory.Submission) { s.Evidence[1].ID = "P1" },
		"control in fact":  func(s *theory.Submission) { s.Evidence[0].Text = "a\x00b" },
		"unknown kind":     func(s *theory.Submission) { s.Evidence[0].Kind = "rumour" },
		"padded summary":   func(s *theory.Submission) { s.Summary = " text" },
		"oversized reason": func(s *theory.Submission) { s.Proposals[0].Reason = strings.Repeat("x", 5000) },
	}
	for name, mutate := range mutations {
		s := good
		s.Evidence = append([]theory.Fact(nil), good.Evidence...)
		s.Proposals = append([]theory.Proposal(nil), good.Proposals...)
		mutate(&s)
		if _, err := Build(s, time.Now()); !errors.Is(err, theory.ErrInvalid) {
			t.Fatalf("%s: got %v", name, err)
		}
	}
}

func TestSetValidateRejectsForgedRecords(t *testing.T) {
	s, err := Build(submission(proposal(reversal, "LEE")), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	forged := s
	forged.Theories = []theory.Theory{s.Theories[0]}
	forged.Theories[0].Dropped = "both"
	if forged.Validate() == nil {
		t.Fatal("a kept theory with a drop reason passed")
	}
	forged = s
	forged.ID = "20261212T041446Z-LEE"
	if forged.Validate() == nil {
		t.Fatal("an ID that does not match the note passed")
	}
}
