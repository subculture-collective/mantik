package storage

import (
	"errors"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/routing"
)

type secMarketArchiveBackend interface {
	Store
	RoutingStore
	SECMarketResearchStore
	SECMarketArchiveStore
}

// secMarketArchiveHooks reach past the store's interface: they change an
// archive row's payload at rest and return the old one.
type secMarketArchiveHooks struct {
	payload func(t *testing.T, sequence int64, payload []byte) []byte
}

func TestMemorySECMarketArchive(t *testing.T) {
	m := NewMemory()
	secMarketArchiveContract(t, m, secMarketArchiveHooks{payload: func(t *testing.T, sequence int64, payload []byte) []byte {
		m.mu.Lock()
		defer m.mu.Unlock()
		row := &m.socialArchive.rows[secMarketArchiveKind][sequence-1]
		old := row.Payload
		row.Payload = payload
		return old
	}})
}

func TestPostgresContractsSECMarketArchive(t *testing.T) {
	p := timerPostgres(t, "secarchive")
	secMarketArchiveContract(t, p, secMarketArchiveHooks{payload: func(t *testing.T, sequence int64, payload []byte) []byte {
		ctx := t.Context()
		var old []byte
		if err := p.pool.QueryRow(ctx, "SELECT payload FROM mantik_social_archive WHERE kind=$1 AND sequence=$2", secMarketArchiveKind, sequence).Scan(&old); err != nil {
			t.Fatal(err)
		}
		if _, err := p.pool.Exec(ctx, "ALTER TABLE mantik_social_archive DISABLE TRIGGER mantik_social_archive_immutable"); err != nil {
			t.Fatal(err)
		}
		if _, err := p.pool.Exec(ctx, "UPDATE mantik_social_archive SET payload=$3 WHERE kind=$1 AND sequence=$2", secMarketArchiveKind, sequence, payload); err != nil {
			t.Fatal(err)
		}
		if _, err := p.pool.Exec(ctx, "ALTER TABLE mantik_social_archive ENABLE TRIGGER mantik_social_archive_immutable"); err != nil {
			t.Fatal(err)
		}
		return old
	}})
	ctx := t.Context()
	// The rows are append-only, and they do not look like a social archive
	// to the social journal.
	if _, err := p.pool.Exec(ctx, "UPDATE mantik_social_archive SET sha256=sha256 WHERE kind=$1", secMarketArchiveKind); err == nil {
		t.Fatal("an archived case was updated")
	}
	if _, err := p.pool.Exec(ctx, "DELETE FROM mantik_social_archive WHERE kind=$1", secMarketArchiveKind); err == nil {
		t.Fatal("an archived case was deleted")
	}
	if _, err := p.SocialHistory(ctx); err != nil {
		t.Fatal("insider-filing cases in the archive broke the social journal:", err)
	}
}

// pageSECMarketArchive reads the whole archive in pages of limit and checks it
// is contiguous, newest first, and ends at the head.
func pageSECMarketArchive(t *testing.T, s secMarketArchiveBackend, limit int, want int64) map[string]ArchivedSECMarketCase {
	t.Helper()
	ctx := t.Context()
	seen := map[string]ArchivedSECMarketCase{}
	var before, next int64
	for pages := 0; ; pages++ {
		page, err := s.SECMarketArchive(ctx, before, limit)
		if err != nil || page.Archived != want || len(page.Cases) > limit || pages > int(want)+1 {
			t.Fatal(page.Archived, want, pages, err)
		}
		for _, c := range page.Cases {
			if next != 0 && c.Sequence != next-1 || next == 0 && c.Sequence != want {
				t.Fatal("gap in the archive", c.Sequence, next)
			}
			next = c.Sequence
			seen[c.Dispatch.Command.Accession] = c
		}
		if page.NextBefore == 0 {
			break
		}
		before = page.NextBefore
	}
	if int64(len(seen)) != want || next != 1 && want > 0 {
		t.Fatal(len(seen), want, next)
	}
	return seen
}

func secMarketArchiveContract(t *testing.T, s secMarketArchiveBackend, hooks secMarketArchiveHooks) {
	ctx := t.Context()
	base := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	now := func() time.Time { return base }
	open := func(n int) SECMarketResearchReceipt {
		t.Helper()
		r, err := s.OpenSECMarketResearch(ctx, secMarketCommand(n, base), now)
		if err != nil {
			t.Fatal(n, err)
		}
		return r
	}
	empty, err := s.SECMarketArchive(ctx, 0, 10)
	if err != nil || empty.Archived != 0 || len(empty.Cases) != 0 {
		t.Fatal(empty, err)
	}
	if _, err := s.SECMarketArchive(ctx, 0, MaxSECMarketArchivePage+1); !errors.Is(err, routing.ErrInvalid) {
		t.Fatal(err)
	}
	// Fill the room. A case that is still working never moves.
	cases := make([]domain.SECMarketResearchDispatch, MaxSECMarketDispatches)
	for n := range cases {
		cases[n] = open(n).Record
	}
	if _, err := s.OpenSECMarketResearch(ctx, secMarketCommand(MaxSECMarketDispatches, base), now); !errors.Is(err, ErrSECMarketCapacity) {
		t.Fatal(err)
	}
	if r, err := s.RotateSECMarket(ctx, func() time.Time { return base.Add(48 * time.Hour) }); err != nil || !r.Unchanged || r.Working != MaxSECMarketDispatches {
		t.Fatal("open cases were archived", r, err)
	}
	// Finish 100 of them. They stay in the room until their day has passed,
	// because the daily limit counts the cases a day opened.
	const finished = 100
	for _, r := range cases[:finished] {
		if err := s.CloseRoutingCase(ctx, r.CaseID, routing.OwnedSECMarketSource, base.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if r, err := s.RotateSECMarket(ctx, func() time.Time { return base.Add(2 * time.Hour) }); err != nil || !r.Unchanged {
		t.Fatal("a case left on the day it opened", r, err)
	}
	later := func() time.Time { return base.Add(27 * time.Hour) }
	receipt, err := s.RotateSECMarket(ctx, later)
	if err != nil || receipt.Unchanged || receipt.Archived != finished || receipt.Working != MaxSECMarketDispatches-finished || receipt.Total != finished {
		t.Fatal(receipt, err)
	}
	if again, err := s.RotateSECMarket(ctx, later); err != nil || !again.Unchanged || again.Total != finished {
		t.Fatal(again, err)
	}
	// The limit counts only what still works, and new cases open.
	cat, err := s.SECMarketResearch(ctx)
	if err != nil || len(cat.Records) != MaxSECMarketDispatches-finished || cat.Archived != finished || cat.Capacity != MaxSECMarketDispatches || cat.ArchiveHeadSHA256 == "" {
		t.Fatal(len(cat.Records), cat.Archived, err)
	}
	later = func() time.Time { return base.Add(27 * time.Hour) }
	const refill = 3
	for n := MaxSECMarketDispatches; n < MaxSECMarketDispatches+refill; n++ {
		r, err := s.OpenSECMarketResearch(ctx, secMarketCommand(n, base.Add(27*time.Hour)), later)
		if err != nil || r.Duplicate {
			t.Fatal(n, r, err)
		}
	}
	// Nothing is deleted: every finished case reads back whole, in pages.
	archive := pageSECMarketArchive(t, s, 30, finished)
	for n, r := range cases[:finished] {
		c, ok := archive[r.Command.Accession]
		if !ok || c.Dispatch.SHA256 != r.SHA256 || c.Dispatch.Command != r.Command || c.Dispatch.Command.Question == "" || c.Dispatch.Command.DocumentSHA256 != r.Command.DocumentSHA256 ||
			c.Case.ID != r.CaseID || c.Case.Status != "closed" || c.Input.Input.ID != r.InputID || c.Definition.ID != r.DefinitionID || !c.ArchivedAt.Equal(later()) {
			t.Fatal(n, ok, c)
		}
	}
	// A retry of an archived signal answers with its archived receipt, even
	// with the room full, and a changed command is a conflict.
	retry, err := s.OpenSECMarketResearch(ctx, secMarketCommand(0, base), func() time.Time { panic("retry sampled clock") })
	if err != nil || !retry.Duplicate || retry.Record.SHA256 != cases[0].SHA256 {
		t.Fatal(retry, err)
	}
	changed := secMarketCommand(0, base)
	changed.PurchaseCents++
	if _, err := s.OpenSECMarketResearch(ctx, changed, later); !errors.Is(err, routing.ErrConflict) {
		t.Fatal(err)
	}
	// A second rotation continues the chain from the first.
	all, err := s.SECMarketResearch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range all.Records {
		if err := s.CloseRoutingCase(ctx, r.CaseID, routing.OwnedSECMarketSource, base.Add(28*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	far := func() time.Time { return base.Add(60 * time.Hour) }
	receipt, err = s.RotateSECMarket(ctx, far)
	const head = MaxSECMarketDispatches + refill
	if err != nil || receipt.Archived != head-finished || receipt.Working != 0 || receipt.Total != head {
		t.Fatal(receipt, err)
	}
	pageSECMarketArchive(t, s, MaxSECMarketArchivePage, head)
	if cat, err = s.SECMarketResearch(ctx); err != nil || len(cat.Records) != 0 || cat.Archived != head {
		t.Fatal(cat, err)
	}
	// A changed archive row is refused when its page is read.
	old := hooks.payload(t, head, []byte(`{"sequence":1}`))
	if _, err := s.SECMarketArchive(ctx, 0, MaxSECMarketArchivePage); !errors.Is(err, routing.ErrInvalid) {
		t.Fatal("a changed archive row was read", err)
	}
	hooks.payload(t, head, old)
	pageSECMarketArchive(t, s, MaxSECMarketArchivePage, head)
}

// Opening and rotating at once loses no case: each is either working or in the
// archive, exactly once.
func TestMemorySECMarketArchiveWithConcurrentOpens(t *testing.T) {
	secMarketArchiveRace(t, NewMemory())
}
func TestPostgresContractsSECMarketArchiveWithConcurrentOpens(t *testing.T) {
	secMarketArchiveRace(t, timerPostgres(t, "secarchiverace"))
}

func secMarketArchiveRace(t *testing.T, s secMarketArchiveBackend) {
	ctx := t.Context()
	base := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	const total = 60
	var wg sync.WaitGroup
	errs := make(chan error, total+20)
	opened := make(chan domain.SECMarketResearchDispatch, total)
	for n := range total {
		wg.Go(func() {
			r, err := s.OpenSECMarketResearch(ctx, secMarketCommand(n, base), func() time.Time { return base })
			if err != nil {
				errs <- err
				return
			}
			// Finish the case as soon as it exists, so rotation can take it.
			errs <- s.CloseRoutingCase(ctx, r.Record.CaseID, routing.OwnedSECMarketSource, base.Add(time.Minute))
			opened <- r.Record
		})
	}
	wg.Go(func() {
		for range 20 {
			if _, err := s.RotateSECMarket(ctx, func() time.Time { return base.Add(30 * time.Hour) }); err != nil {
				errs <- err
				return
			}
		}
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.RotateSECMarket(ctx, func() time.Time { return base.Add(30 * time.Hour) }); err != nil {
		t.Fatal(err)
	}
	cat, err := s.SECMarketResearch(ctx)
	if err != nil || len(cat.Records) != 0 || cat.Archived != total {
		t.Fatal(len(cat.Records), cat.Archived, err)
	}
	pageSECMarketArchive(t, s, 25, total)
}

// A feed retention made before v3 names market-wide SEC inputs by hash. A case
// whose input it names stays until a later retention leaves the input out, and
// a feed archive that held the input accepts that the rotation moved it.
func TestSECMarketRotationLeavesInputsARetentionNames(t *testing.T) {
	ctx := t.Context()
	base := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	m := NewMemory()
	r, err := m.OpenSECMarketResearch(ctx, secMarketCommand(0, base), func() time.Time { return base })
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CloseRoutingCase(ctx, r.Record.CaseID, routing.OwnedSECMarketSource, base.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	state := m.state.Routing
	later := base.Add(27 * time.Hour)
	named := &FeedRetention{Kept: []FeedKeptSource{{Kind: "input", ID: r.Record.InputID}}}
	if plan, err := planSECMarketRotation(state, named, later); err != nil || !plan.receipt.Unchanged {
		t.Fatal("a case left while a retention still named its input", plan.receipt, err)
	}
	plan, err := planSECMarketRotation(state, &FeedRetention{Kept: []FeedKeptSource{}}, later)
	if err != nil || plan.receipt.Archived != 1 {
		t.Fatal(plan.receipt, err)
	}
	if !retentionNamesInput(feedRetentionV2, routing.OwnedSECMarketSource) || retentionNamesInput(feedRetentionV3, routing.OwnedSECMarketSource) ||
		retentionNamesInput(feedRetentionV3, routing.OwnedSocialResearchSource) || !retentionNamesInput(feedRetentionV3, "alpaca") {
		t.Fatal("a v3 retention must leave out only the inputs a rotation owns")
	}
	before := FeedEvidenceSnapshot{ReceiverID: "receiver", Routing: state}
	after := FeedEvidenceSnapshot{ReceiverID: "receiver", Routing: plan.routing}
	if err := extendsActiveFeed(before, after); err != nil {
		t.Fatal("the feed refused an SEC input the rotation archived:", err)
	}
	other := clone(state)
	input := other.Inputs[r.Record.InputID]
	input.Input.Source = "alpaca"
	other.Inputs[r.Record.InputID] = input
	if err := extendsActiveFeed(FeedEvidenceSnapshot{ReceiverID: "receiver", Routing: other}, after); !errors.Is(err, ErrFeedArchiveConflict) {
		t.Fatal("the feed accepted a lost input that no rotation owns:", err)
	}
}
