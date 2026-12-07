package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/analyst"
	"git.subcult.tv/subculture-collective/mantik/internal/model"
)

// installModelOutage puts failing claude and codex executables first on PATH.
// They never contact a provider; each launch appends one line to the log.
func installModelOutage(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	launches := filepath.Join(dir, "launches")
	for _, name := range []string{"claude", "codex"} {
		script := "#!/bin/sh\nprintf '%s\\n' " + name + " >> '" + launches + "'\nprintf 'model unavailable for this contract\\n' >&2\nexit 75\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return launches
}

func modelOutageLaunches(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(raw))
}

// An established model-driven sleeve keeps its position while its subscription
// model is unavailable, and the independent safety worker still delivers the
// protective exit at the holding deadline without launching a model.
func TestModelOutageKeepsEstablishedExposureAndProtection(t *testing.T) {
	ctx := context.Background()
	r, ar, q, j, _, b := analystBridgeFixture(t)

	// Establish exposure through a completed analyst cycle and a filled entry.
	if _, err := ar.Run(ctx, q); err != nil {
		t.Fatal(err)
	}
	original, result, err := analyst.Retained(ctx, j, q.ID)
	if err != nil || result.Status != "target" {
		t.Fatal(result, err)
	}
	req := analystBridgeRequest(t, original, result, result.Receipt.At.Add(time.Millisecond))
	req.ExecuteAt = req.DecidedAt.Add(time.Millisecond)
	quote := req.Quotes["SPY"]
	quote.OccurredAt, quote.ReceivedAt = req.ExecuteAt, req.ExecuteAt
	req.Quotes["SPY"] = quote
	r.now = func() time.Time { return req.ExecuteAt }
	policy := IncubationSafetyPolicy{Symbols: []string{"SPY"}, MaximumHolding: 10 * time.Minute, Fees: map[string]string{"SPY": "1"}}
	r.Safety = startIncubationTestSafetyWithPolicy(t, r, req.DecidedAt, policy)
	entry, err := r.Run(ctx, req)
	if err != nil || b.posts != 1 || len(entry.Distribution.Orders) != 1 {
		t.Fatal("entry", err, b.posts)
	}
	order := entry.Distribution.Orders[0]
	filled := req.ExecuteAt.Add(time.Millisecond)
	b.fill(t, order.ID, "outage-entry", order.Quantity, "100", "0", filled, true)
	if _, err = r.Sync(ctx, filled.Add(time.Millisecond), req.Quotes); err != nil {
		t.Fatal(err)
	}
	state, err := r.Store.CappedBook(ctx, r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	// The analyst samples the wall clock and refuses a book ahead of it.
	time.Sleep(time.Until(state.Events[len(state.Events)-1].At.Add(time.Millisecond)))

	// Outage: the actual subscription adapter launches a failing CLI.
	launches := installModelOutage(t)
	journalDir := filepath.Join(t.TempDir(), "subscription")
	caller, err := model.OpenJournal(journalDir)
	if err != nil {
		t.Fatal(err)
	}
	outage := ar
	outage.Caller = caller
	follow := original
	follow.ID = "outage-cycle"
	failed, err := outage.Run(ctx, follow)
	if err != nil || failed.Reason != "model_unavailable" || failed.Status != "no_target" || !failed.Target.HoldExposure || failed.Calls != 1 {
		t.Fatal("outage cycle", failed, err)
	}
	if got := modelOutageLaunches(t, launches); len(got) != 1 || got[0] != q.Config.Provider {
		t.Fatal("outage launches", got)
	}
	raw, err := os.ReadFile(filepath.Join(journalDir, "calls.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var statuses []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var record model.Record
		if err = json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		statuses = append(statuses, record.Status)
	}
	if strings.Join(statuses, ",") != "started,failed" {
		t.Fatal("subscription journal", statuses)
	}

	// The failed cycle holds the established position instead of exiting it.
	followRequest, followResult, err := analyst.Retained(ctx, j, follow.ID)
	if err != nil {
		t.Fatal(err)
	}
	nextAt := time.Now().UTC()
	next := analystBridgeRequest(t, followRequest, followResult, nextAt)
	r.now = func() time.Time { return next.ExecuteAt }
	held, err := r.Run(ctx, next)
	if err != nil || len(held.Distribution.Orders) != 0 || !held.Plan.Rebalance.Targets[0].Decision.HoldExposure || b.posts != 1 {
		t.Fatal("outage changed exposure", err, held.Distribution.Orders, b.posts)
	}

	// Safety cycles stay current during the outage, before the deadline.
	advanceIncubationTestSafety(t, r.Safety, next.ExecuteAt.Add(time.Second))
	clock := r.Safety.source.(*incubationSafetyFixture)
	state, err = r.Store.CappedBook(ctx, r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := account.SnapshotCapped(state, map[string]string{"SPY": "100"}, clock.Now())
	if err != nil || snap.Positions["SPY"] != order.Quantity {
		t.Fatal("established quantity", snap.Positions, err)
	}

	// The holding deadline passes while the model is still unavailable. Each
	// quote read then advances, so the exit sees a newer observation.
	clock.mu.Lock()
	clock.step = time.Millisecond
	clock.mu.Unlock()
	clock.next <- filled.Add(policy.MaximumHolding + time.Second)
	<-clock.waiting
	if b.posts != 2 {
		t.Fatal("protective exit not routed during outage", b.posts)
	}
	state, err = r.Store.CappedBook(ctx, r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	exits := 0
	for _, event := range state.Events {
		if event.Order != nil && event.Order.ReduceOnly && event.Order.Side == "sell" {
			exits++
			b.fill(t, event.Order.ID, "outage-exit", event.Order.Quantity, "99.99", "0", clock.Now().Add(time.Second), true)
		}
	}
	if exits != 1 {
		t.Fatal("protective exits", exits)
	}
	clock.next <- clock.Now().Add(2 * time.Second)
	<-clock.waiting
	state, err = r.Store.CappedBook(ctx, r.BookID)
	if err != nil {
		t.Fatal(err)
	}
	snap, err = account.SnapshotCapped(state, map[string]string{"SPY": "100"}, clock.Now())
	if err != nil || snap.Positions["SPY"] != "0.000000000" || len(snap.Pending) != 0 || b.posts != 2 {
		t.Fatal("position not closed", snap.Positions, snap.Pending, err, b.posts)
	}
	if got := modelOutageLaunches(t, launches); len(got) != 1 {
		t.Fatal("protection launched a model", got)
	}
}
