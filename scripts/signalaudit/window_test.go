package main

import (
	"encoding/json"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/secfilings"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func TestNaturalWindowReplay(t *testing.T) {
	in := input{Window: &window{ExportedAt: end, Complete: []string{"Form4"}}}
	for i, at := range []time.Time{start.Add(-1), start, end.Add(-1), end} {
		f := secfilings.MarketFiling{Accession: []string{"a", "b", "c", "d"}[i], Form: "4", AcceptedAt: at.Add(-time.Hour), ProcessedAt: at, Symbol: "ABC"}
		f.SHA256 = workerplan.Hash(f)
		in.Filings = append(in.Filings, f)
	}
	if _, err := auditAt(in, end.Add(-1)); err == nil {
		t.Fatal("unfinished window")
	}
	a, err := auditAt(in, end)
	if err != nil || a.Form4.Status != "observed" || a.Form4.Observations != 2 || a.Form4.DistinctSymbols != 1 || a.Copy.Status != "unavailable" || a.Window.Hashes["Filings"] != workerplan.Hash(in.Filings) {
		t.Fatal(a, err)
	}
	b, err := auditAt(in, end)
	if err != nil || workerplan.Hash(a) != workerplan.Hash(b) {
		t.Fatal("unstable replay")
	}
	in.Window.Complete = nil
	c, err := auditAt(in, end)
	if err != nil || c.Form4.Status != "unavailable" {
		t.Fatal(c, err)
	}
	in.Filings[1].Symbol = "OTHER"
	if _, err := auditAt(in, end); err == nil {
		t.Fatal("accepted mutated filing")
	}
}

func TestAdmissionReconciliation(t *testing.T) {
	at := start.Add(time.Hour)
	ids := forwardtrial.TrialIDs("set", 1, at)
	tr := forwardtrial.Trial{Schema: forwardtrial.TrialSchema, ID: ids.Trial, RunID: "run", BookID: "book", SetID: "set", Number: 1, Attempt: 1, StrategyID: "strategy", Symbols: []string{"ABC"}, Definition: json.RawMessage("{}"), Family: ids.Family, SleeveID: ids.Sleeve, GateID: ids.Gate, DeclarationID: ids.Declaration, PlanID: ids.Plan, AdmittedAt: start, WindowStart: at, WindowEnd: at.Add(time.Hour), OutcomeDeadline: at.Add(2 * time.Hour)}
	w := window{Complete: []string{"Programme"}, Trials: []forwardtrial.Trial{tr}}
	rs, err := w.reconcile()
	if err != nil || len(rs) != 1 || rs[0].K != nil || rs[0].Status != "missing_outcome" {
		t.Fatal(rs, err)
	}
	a := forward.Assessment{Policy: forward.AssessmentPolicyForwardOnly, TrialID: tr.ID, PlanID: tr.PlanID, StrategyID: tr.StrategyID, Status: "failed", At: tr.OutcomeDeadline.Add(time.Minute), ProgrammeRule: forward.ProgrammeRule, Programme: []string{tr.ID}, ProgrammeTotal: 1}
	o, err := forwardtrial.NewOutcome(tr, a)
	if err != nil {
		t.Fatal(err)
	}
	w.Outcomes = []forwardtrial.Outcome{o}
	rs, err = w.reconcile()
	if err != nil || !rs[0].Late || rs[0].K == nil || *rs[0].K != 1 {
		t.Fatal(rs, err)
	}
	w.Outcomes[0].Assessment.ProgrammeTotal = 2
	if _, err := w.reconcile(); err == nil {
		t.Fatal("accepted inflated K")
	}
	w.Trials = nil
	if _, err := w.reconcile(); err == nil {
		t.Fatal("accepted outcome without admission")
	}
}

func TestCutoffAndRejections(t *testing.T) {
	cat := project(socialwatch.Catalog{FollowAdmissions: []socialwatch.FollowAdmission{{CaptureID: "a", RecordedAt: start, Reasons: []string{"limit"}}, {CaptureID: "a", RecordedAt: end, WithinBounds: true}}, FollowPlacements: []socialwatch.FollowPlacement{{PlacedAt: end}}, FollowExits: []socialwatch.FollowExit{{PlacedAt: end}}})
	out, err := outWithPairs(report{}, cat, map[string]*socialwatch.CaptureRecord{"a": {}}, nil, nil)
	if err != nil || out.Copy.Rejected != 1 || out.Copy.RejectionReasons["limit"] != 1 || out.Copy.Admissions != 0 || len(cat.FollowPlacements)+len(cat.FollowExits) != 0 {
		t.Fatal(out, err)
	}
}

func TestBookCoverage(t *testing.T) {
	cat := socialwatch.Catalog{FollowPlacements: []socialwatch.FollowPlacement{{CaptureID: "capture", BookID: "book", ClientOrderID: "order"}}}
	book := account.CappedState{Config: account.CappedConfig{ID: "book"}, Events: []account.BookCommand{
		{Kind: "bind", OrderID: "order", At: start},
		{Kind: "release", OrderID: "order", At: end},
		{Kind: "reject", OrderID: "unrelated", At: start},
	}}
	excess := "0.03"
	out := report{Copy: channel{Observations: 1, OrderStates: map[string]int{}, Economics: &economics{MatchedExcess: &excess}}}
	out.bookStates(cat, map[string]*socialwatch.CaptureRecord{"capture": {}}, []account.CappedState{book})
	if len(out.Copy.OrderStates) != 1 || out.Copy.OrderStates["entry:book:bind"] != 1 {
		t.Fatal(out.Copy)
	}
	out.coverage(&window{Complete: []string{"Books", "Copy"}})
	if out.Copy.Status != "incomplete" || out.Copy.Economics.MatchedExcess != nil {
		t.Fatal(out.Copy)
	}
	out.coverage(&window{Complete: []string{"Copy"}})
	if out.Copy.Economics != nil {
		t.Fatal("book outage retained economics")
	}
}
