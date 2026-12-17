package main

import (
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

var start = time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
var end = time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC)

func inside(t time.Time) bool { return !t.Before(start) && t.Before(end) }

type window struct {
	ExportedAt time.Time
	Complete   []string
	Trials     []forwardtrial.Trial
	Kalshi     []forwardtrial.KalshiTrial
	Outcomes   []forwardtrial.Outcome
}
type summary struct {
	Start, End, ExportedAt time.Time
	Complete               []string
	Hashes                 map[string]string
	Trials                 []trialResult
}
type trialResult struct {
	AdmissionHash string
	Deadline      time.Time
	Status        string
	Late          bool
	K             *int
}

func manifest(in input, now time.Time) (*summary, error) {
	w := in.Window
	if w.ExportedAt.Before(end) || w.ExportedAt.After(now) {
		return nil, invalid
	}
	seen := map[string]bool{}
	for _, s := range w.Complete {
		if seen[s] || !slices.Contains([]string{"Social", "Form4", "Copy", "Books", "SPY", "Programme"}, s) {
			return nil, invalid
		}
		seen[s] = true
	}
	m := &summary{Start: start, End: end, ExportedAt: w.ExportedAt, Complete: w.Complete, Hashes: map[string]string{
		"Journal": workerplan.Hash(in.Journal), "Receipts": workerplan.Hash(in.Receipts), "Filings": workerplan.Hash(in.Filings), "Cases": workerplan.Hash(in.Cases), "Books": workerplan.Hash(in.Books), "SPY": workerplan.Hash(in.SPY), "Window": workerplan.Hash(w),
	}}
	trials, err := w.reconcile()
	m.Trials = trials
	return m, err
}

func (w window) reconcile() ([]trialResult, error) {
	admitted := map[string]time.Time{}
	for _, t := range w.Trials {
		if t.Validate() != nil || !admitted[t.ID].IsZero() {
			return nil, invalid
		}
		admitted[t.ID] = t.AdmittedAt
	}
	for _, t := range w.Kalshi {
		if t.Validate() != nil || !admitted[t.ID].IsZero() {
			return nil, invalid
		}
		admitted[t.ID] = t.DeclaredAt
	}
	outcomes := map[string]forwardtrial.Outcome{}
	for _, o := range w.Outcomes {
		if o.Validate() != nil || outcomes[o.TrialID].TrialID != "" || admitted[o.TrialID].IsZero() {
			return nil, invalid
		}
		outcomes[o.TrialID] = o
	}
	var results []trialResult
	for _, t := range w.Trials {
		o, ok := outcomes[t.ID]
		delete(outcomes, t.ID)
		if !t.AdmittedAt.Before(end) || t.OutcomeDeadline.Before(start) && (!ok || !inside(o.At)) {
			continue
		}
		r := trialResult{AdmissionHash: workerplan.Hash(t), Deadline: t.OutcomeDeadline, Status: "pending"}
		if t.OutcomeDeadline.Before(end) {
			r.Status = "missing_outcome"
		}
		if ok && o.At.Before(end) {
			a := o.Assessment
			if o.BookID != t.BookID || o.SetID != t.SetID || o.Number != t.Number || o.Attempt != t.Attempt || o.StrategyID != t.StrategyID || o.PlanID != t.PlanID || o.At.Before(t.AdmittedAt) {
				return nil, invalid
			}
			r.Status = o.Status
			r.Late = o.At.After(t.OutcomeDeadline)
			if slices.Contains(w.Complete, "Programme") {
				var ids []string
				for id, at := range admitted {
					if !at.After(o.At) {
						ids = append(ids, id)
					}
				}
				slices.Sort(ids)
				if a.ProgrammeRule != forward.ProgrammeRule || !slices.Equal(a.Programme, ids) || a.ProgrammeTotal != len(ids) {
					return nil, invalid
				}
				r.K = &a.ProgrammeTotal
			}
		}
		results = append(results, r)
	}
	if len(outcomes) != 0 {
		return nil, invalid
	}
	return results, nil
}

// Replay the entire chain first. Earlier policy registrations remain context.
func project(c socialwatch.Catalog) socialwatch.Catalog {
	c.History = slices.DeleteFunc(slices.Clone(c.History), func(e socialwatch.Entry) bool { return e.Capture != nil && !inside(e.Capture.RetainedAt) })
	c.ResearchRequests = slices.DeleteFunc(c.ResearchRequests, func(x socialwatch.ResearchRequest) bool { return !inside(x.RequestedAt) })
	c.FollowProposals = slices.DeleteFunc(c.FollowProposals, func(x socialwatch.FollowProposal) bool { return !inside(x.RequestedAt) })
	c.FollowAcceptances = slices.DeleteFunc(c.FollowAcceptances, func(x socialwatch.FollowAcceptance) bool { return !inside(x.AcceptedAt) })
	c.FollowAdmissions = slices.DeleteFunc(c.FollowAdmissions, func(x socialwatch.FollowAdmission) bool { return !inside(x.RecordedAt) })
	c.FollowPlacements = slices.DeleteFunc(c.FollowPlacements, func(x socialwatch.FollowPlacement) bool { return !inside(x.PlacedAt) })
	c.FollowExits = slices.DeleteFunc(c.FollowExits, func(x socialwatch.FollowExit) bool { return !inside(x.PlacedAt) })
	return c
}

func (c *channel) symbol(s string) {
	if c.symbols == nil {
		c.symbols = map[string]bool{}
	}
	c.symbols[s] = true
	c.DistinctSymbols = len(c.symbols)
}
func (out *report) coverage(w *window) {
	for name, c := range map[string]*channel{"Social": &out.Social, "Copy": &out.Copy, "Form4": &out.Form4} {
		c.Status = "observed"
		if c.Mismatches+c.MissingCase+c.MissingReceipt+c.MissingAdmission+c.MissingBook+c.MissingPlacement+c.MissingExit+c.MissingEntry+c.MissingSPY > 0 {
			c.Status = "incomplete"
		}
		if !slices.Contains(w.Complete, name) || c.Observations == 0 {
			c.Status = "unavailable"
			c.Economics = nil
		}
	}
	c := &out.Copy
	if c.Status != "unavailable" {
		if !slices.Contains(w.Complete, "Books") {
			c.Status = "incomplete"
			c.Economics = nil
		}
		if c.Economics != nil && !slices.Contains(w.Complete, "SPY") {
			c.Status = "incomplete"
			c.Economics.MatchedNetReturn = nil
			c.Economics.MatchedSPYReturn = nil
			c.Economics.MatchedExcess = nil
		}
	}
}

// Count book transitions separately from placement-time venue statuses.
func (out *report) bookStates(cat socialwatch.Catalog, captures map[string]*socialwatch.CaptureRecord, books []account.CappedState) {
	type key struct{ book, order string }
	orders := map[key]string{}
	for _, p := range cat.FollowPlacements {
		if captures[p.CaptureID] == nil {
			continue
		}
		orders[key{p.BookID, p.ClientOrderID}] = "entry"
		for _, x := range cat.FollowExits {
			if x.PlacementID == p.ID {
				orders[key{x.BookID, x.ClientOrderID}] = "exit"
			}
		}
	}
	for _, b := range books {
		for _, e := range b.Events {
			if !inside(e.At) {
				continue
			}
			id := e.OrderID
			switch e.Kind {
			case "reserve", "portfolio_reserve":
				if e.Order == nil {
					continue
				}
				id = e.Order.ID
			case "bind", "reject", "release":
			default:
				continue
			}
			if leg := orders[key{b.Config.ID, id}]; leg != "" {
				out.Copy.OrderStates[leg+":book:"+e.Kind]++
			}
		}
	}
}
