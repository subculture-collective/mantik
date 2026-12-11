package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/routing"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
	"github.com/jackc/pgx/v5/pgxpool"
)

type socialArchiveBackend interface {
	Store
	RoutingStore
	SocialWatchStore
	SocialResearchDispatchStore
	SocialArchiveStore
}

// socialArchiveHooks reach past the store's interface: they change archive
// rows at rest, make one rotation fail, and open the store again.
type socialArchiveHooks struct {
	payload func(t *testing.T, kind string, sequence int64, payload []byte) []byte
	fail    func(t *testing.T, s socialArchiveBackend, owner string, now func() time.Time)
	restart func(t *testing.T) socialArchiveBackend
}

func TestMemorySocialArchive(t *testing.T) {
	m := NewMemory()
	socialArchiveContract(t, m, socialArchiveHooks{
		payload: func(t *testing.T, kind string, sequence int64, payload []byte) []byte {
			m.mu.Lock()
			defer m.mu.Unlock()
			row := &m.socialArchive.rows[kind][sequence-1]
			old := row.Payload
			row.Payload = payload
			return old
		},
		fail: func(t *testing.T, s socialArchiveBackend, owner string, now func() time.Time) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if got, err := s.RotateSocial(ctx, owner, now, nil); err == nil || !reflect.DeepEqual(got, SocialRotationReceipt{}) {
				t.Fatal("cancelled rotation acknowledged", got, err)
			}
		},
		restart: func(*testing.T) socialArchiveBackend { return m },
	})
}

func TestPostgresContractsSocialArchive(t *testing.T) {
	p := timerPostgres(t, "socialarchive")
	socialArchiveContract(t, p, socialArchiveHooks{
		payload: func(t *testing.T, kind string, sequence int64, payload []byte) []byte {
			ctx := t.Context()
			var old []byte
			if err := p.pool.QueryRow(ctx, "SELECT payload FROM mantik_social_archive WHERE kind=$1 AND sequence=$2", kind, sequence).Scan(&old); err != nil {
				t.Fatal(err)
			}
			if _, err := p.pool.Exec(ctx, "ALTER TABLE mantik_social_archive DISABLE TRIGGER mantik_social_archive_immutable"); err != nil {
				t.Fatal(err)
			}
			if _, err := p.pool.Exec(ctx, "UPDATE mantik_social_archive SET payload=$3 WHERE kind=$1 AND sequence=$2", kind, sequence, payload); err != nil {
				t.Fatal(err)
			}
			if _, err := p.pool.Exec(ctx, "ALTER TABLE mantik_social_archive ENABLE TRIGGER mantik_social_archive_immutable"); err != nil {
				t.Fatal(err)
			}
			return old
		},
		fail: func(t *testing.T, s socialArchiveBackend, owner string, now func() time.Time) {
			ctx := t.Context()
			// A deferred failure rejects the COMMIT after every write ran.
			if _, err := p.pool.Exec(ctx, `CREATE FUNCTION reject_social_rotation() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'manufactured social rotation rejection'; END $$; CREATE CONSTRAINT TRIGGER reject_social_rotation AFTER UPDATE ON mantik_social_watch_journal DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_social_rotation()`); err != nil {
				t.Fatal(err)
			}
			got, err := s.RotateSocial(ctx, owner, now, nil)
			if _, drop := p.pool.Exec(ctx, "DROP TRIGGER reject_social_rotation ON mantik_social_watch_journal; DROP FUNCTION reject_social_rotation()"); drop != nil {
				t.Fatal(drop)
			}
			if err == nil || !reflect.DeepEqual(got, SocialRotationReceipt{}) {
				t.Fatal("rejected rotation acknowledged", got, err)
			}
			// A COMMIT whose request is cancelled is not acknowledged either.
			request, cancel := context.WithCancel(ctx)
			defer cancel()
			tracer := &cancelCollectorCommit{cancel: cancel}
			config := p.pool.Config()
			config.ConnConfig.Tracer = tracer
			pool, err := pgxpool.NewWithConfig(ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			got, err = (&Postgres{pool: pool}).RotateSocial(request, owner, now, nil)
			if !tracer.fired.Load() || err == nil || !reflect.DeepEqual(got, SocialRotationReceipt{}) {
				t.Fatal("cancelled rotation acknowledged", got, err)
			}
		},
		restart: func(t *testing.T) socialArchiveBackend {
			reopened, err := OpenPostgres(t.Context(), p.pool.Config().ConnString())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(reopened.Close)
			return reopened
		},
	})
}

type socialArchiveState struct {
	History    socialwatch.Catalog
	Dispatches SocialResearchDispatchCatalog
	Entries    SocialArchivePage
	Dispatched SocialArchivePage
	Routing    *domain.RoutingState
}

func readSocialArchiveState(t *testing.T, s socialArchiveBackend) socialArchiveState {
	t.Helper()
	ctx := t.Context()
	var out socialArchiveState
	var err error
	if out.History, err = s.SocialHistory(ctx); err != nil {
		t.Fatal(err)
	}
	if out.Dispatches, err = s.SocialResearchDispatches(ctx); err != nil {
		t.Fatal(err)
	}
	if out.Entries, err = s.SocialArchive(ctx, "entry", 0, MaxSocialArchivePage); err != nil {
		t.Fatal(err)
	}
	if out.Dispatched, err = s.SocialArchive(ctx, "dispatch", 0, MaxSocialArchivePage); err != nil {
		t.Fatal(err)
	}
	snapshot, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out.Routing = snapshot.State.Routing
	return out
}

// pageSocialArchive reads one kind of archive from the head down and checks
// that it holds every sequence from the mark to 1.
func pageSocialArchive(t *testing.T, s socialArchiveBackend, kind string, head int64) {
	t.Helper()
	next, before := head, int64(0)
	for {
		page, err := s.SocialArchive(t.Context(), kind, before, MaxSocialArchivePage)
		if err != nil {
			t.Fatal(kind, before, err)
		}
		var sequences []int64
		for _, e := range page.Entries {
			sequences = append(sequences, int64(e.Sequence))
		}
		for _, d := range page.Dispatches {
			sequences = append(sequences, d.Sequence)
		}
		if len(sequences) == 0 || len(sequences) > MaxSocialArchivePage {
			t.Fatal(kind, "page size", len(sequences))
		}
		for _, n := range sequences {
			if n != next {
				t.Fatal(kind, "sequence", n, "want", next)
			}
			next--
		}
		if page.NextBefore == 0 {
			break
		}
		before = page.NextBefore
	}
	if next != 0 {
		t.Fatal(kind, "archive ends at", next+1)
	}
}

// socialArchivePosts is more than socialwatch.MaxEntries. The race detector
// makes each replay slow, so a race build follows fewer days.
var socialArchivePosts = 540

// socialArchiveContract follows one account for 27 days at 20 posts and 10
// research starts a day, rotating once a day as the retention worker would.
func socialArchiveContract(t *testing.T, s socialArchiveBackend, hooks socialArchiveHooks) {
	ctx := t.Context()
	h, err := s.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	owner := h.ReceiverID
	at := time.Date(2026, 12, 14, 14, 30, 0, 0, time.UTC)
	now := func() time.Time { return at }
	apply := func(c socialwatch.Command) socialwatch.Receipt {
		t.Helper()
		r, err := s.ApplySocialCommand(ctx, c, now)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	p := socialPolicy(owner)
	policy := apply(socialwatch.Command{Policy: &p}).Entry.Policy
	capture := func(id, post, text string, research bool) socialwatch.CaptureCommand {
		original := socialwatch.Original{Schema: "mantik-social-recording-v1", Source: socialwatch.SourceRef{Provider: "recorded", AccountID: "account-123", PostID: post}, Revision: 1, Kind: "post", OccurredAt: at, ObservedAt: at, Text: text, Symbols: []string{"SPY"}}
		raw, err := json.Marshal(original)
		if err != nil {
			t.Fatal(err)
		}
		return socialwatch.CaptureCommand{ID: id, ReceiverID: owner, WatchID: "watch", PolicySHA256: policy.SHA256, EvidenceClass: "recorded_social_unqualified", Original: string(raw), OriginalSHA256: workerplan.Digest(raw), RequestResearch: research}
	}
	dispatchOf := func(r socialwatch.Receipt) SocialResearchDispatchCommand {
		request := r.Entry.Capture.ResearchRequest
		return SocialResearchDispatchCommand{ReceiverID: owner, RequestID: request.ID, RequestSHA256: request.SHA256}
	}
	dispatch := func(r socialwatch.Receipt) SocialResearchDispatchReceipt {
		t.Helper()
		d, err := s.DispatchSocialResearch(ctx, dispatchOf(r), now)
		if err != nil || d.Duplicate {
			t.Fatal(d, err)
		}
		return d
	}
	closeCases := func(d SocialResearchDispatchReceipt) {
		t.Helper()
		for _, link := range d.Record.Links {
			if err := s.CloseRoutingCase(ctx, link.CaseID, routing.OwnedSocialResearchSource, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	rotate := func() SocialRotationReceipt {
		t.Helper()
		r, err := s.RotateSocial(ctx, owner, now, nil)
		if err != nil {
			t.Fatal("rotate:", err)
		}
		state := readSocialArchiveState(t, s)
		if len(state.History.History) > socialwatch.MaxEntries/2 || len(state.Dispatches.Records) > MaxSocialResearchDispatches/2 {
			t.Fatal("rotation left", len(state.History.History), "entries and", len(state.Dispatches.Records), "dispatches")
		}
		return r
	}

	posts := socialArchivePosts
	commands := make([]socialwatch.CaptureCommand, posts)
	receipts := make([]socialwatch.Receipt, posts)
	dispatched := map[int]SocialResearchDispatchReceipt{}
	for i := range posts {
		at = at.Add(72 * time.Minute)
		commands[i] = capture(fmt.Sprintf("capture-%d", i), fmt.Sprintf("post-%d", i), fmt.Sprintf("SPY source assertion %d", i), true)
		receipts[i] = apply(socialwatch.Command{Capture: &commands[i]})
		if i%2 == 0 {
			dispatched[i] = dispatch(receipts[i])
			if i != 0 { // the first case stays open
				closeCases(dispatched[i])
			}
		}
		if i%20 == 19 {
			if r := rotate(); r.Unchanged && i > 200 {
				t.Fatal("a day's rotation moved nothing", i)
			}
		}
	}
	state := readSocialArchiveState(t, s)
	mark := state.History.Archived
	if mark == nil || mark.Through < posts-socialwatch.MaxEntries/4 || mark.Dispatches < int64(posts/2-30) {
		t.Fatal("archive too small", mark)
	}
	if state.History.History[len(state.History.History)-1].Sequence != posts+1 {
		t.Fatal("entries were lost or added")
	}
	pageSocialArchive(t, s, "entry", int64(mark.Through))
	pageSocialArchive(t, s, "dispatch", mark.Dispatches)

	// The open case keeps its dispatch, and the newest undispatched request can
	// still start research.
	if !containsDispatch(state.Dispatches, dispatched[0].Record.SHA256) {
		t.Fatal("dispatch with an open case left the working list")
	}
	if last := dispatch(receipts[posts-1]); len(last.Record.Links) != 1 {
		t.Fatal(last)
	}

	// Archived posts stay duplicates: an exact retry, a new command for the
	// same post, and a new post with the same claim.
	if retry, err := s.ApplySocialCommand(ctx, socialwatch.Command{Capture: &commands[2]}, func() time.Time { panic("archived retry sampled the clock") }); err != nil || !retry.Duplicate || retry.Entry.SHA256 != receipts[2].Entry.SHA256 {
		t.Fatal("archived retry", err)
	}
	changed := capture("capture-2", "post-2", "SPY changed assertion", true)
	if _, err := s.ApplySocialCommand(ctx, socialwatch.Command{Capture: &changed}, now); !errors.Is(err, socialwatch.ErrConflict) {
		t.Fatal("changed archived command accepted", err)
	}
	again := commands[2]
	again.ID, again.RequestResearch = "capture-again", false
	if r := apply(socialwatch.Command{Capture: &again}); !r.Entry.Capture.SourceDuplicate || r.Entry.Capture.SourceAccepted {
		t.Fatal("archived post captured again", r.Entry.Capture)
	}
	// The full history refuses research on a claim whose request is older than
	// the watch's observation delay; the archive keeps that answer.
	same := capture("capture-same-claim", "post-same-claim", "SPY source assertion 2", true)
	if _, err := s.ApplySocialCommand(ctx, socialwatch.Command{Capture: &same}, now); !errors.Is(err, socialwatch.ErrConflict) {
		t.Fatal("archived claim requested research again", err)
	}
	if d, err := s.DispatchSocialResearch(ctx, dispatchOf(receipts[2]), func() time.Time { panic("archived dispatch retry sampled the clock") }); err != nil || !d.Duplicate || d.Record.SHA256 != dispatched[2].Record.SHA256 {
		t.Fatal("archived dispatch retry", d, err)
	}
	found, err := s.SocialHistoryWith(ctx, []string{socialwatch.CommandKey("capture-1")})
	if err != nil || !containsEntry(found, receipts[1].Entry.SHA256) {
		t.Fatal("archived post not found by its command", err)
	}

	// A failed or interrupted rotation leaves everything as it was.
	at = at.Add(25 * time.Hour)
	before := readSocialArchiveState(t, s)
	hooks.fail(t, s, owner, now)
	if after := readSocialArchiveState(t, s); !reflect.DeepEqual(before, after) {
		t.Fatal("failed rotation changed state")
	}

	// Closing the last case lets its dispatch leave, and its retry is still a
	// duplicate.
	closeCases(dispatched[0])
	rotate()
	state = readSocialArchiveState(t, s)
	if containsDispatch(state.Dispatches, dispatched[0].Record.SHA256) {
		t.Fatal("finished dispatch stayed")
	}
	if d, err := s.DispatchSocialResearch(ctx, dispatchOf(receipts[0]), func() time.Time { panic("clock") }); err != nil || !d.Duplicate || d.Record.SHA256 != dispatched[0].Record.SHA256 {
		t.Fatal(d, err)
	}

	// The journal and its archive read back the same after a restart.
	reopened := hooks.restart(t)
	if got := readSocialArchiveState(t, reopened); !reflect.DeepEqual(state, got) {
		t.Fatal("restart changed the social state")
	}
	pageSocialArchive(t, reopened, "entry", int64(state.History.Archived.Through))

	// A changed archive row is refused by every read that reaches it.
	head := int64(state.History.Archived.Through)
	old := hooks.payload(t, "entry", head, []byte(`{}`))
	if _, err := reopened.SocialArchive(ctx, "entry", 0, 1); err == nil {
		t.Fatal("tampered archive head accepted")
	}
	hooks.payload(t, "entry", head, old)
	old = hooks.payload(t, "entry", 2, tamperedEntry(t, receipts[0]))
	if _, err := reopened.SocialArchive(ctx, "entry", 3, 1); err == nil {
		t.Fatal("tampered archive row accepted")
	}
	if _, err := reopened.SocialHistoryWith(ctx, []string{socialwatch.CommandKey("capture-0")}); err == nil {
		t.Fatal("tampered archive row recalled")
	}
	hooks.payload(t, "entry", 2, old)
	if got := readSocialArchiveState(t, reopened); !reflect.DeepEqual(state, got) {
		t.Fatal("restored archive reads differently")
	}
}

// tamperedEntry re-signs the second archived entry with a changed time, so its
// own hash checks but the chain does not.
func tamperedEntry(t *testing.T, r socialwatch.Receipt) []byte {
	t.Helper()
	e := r.Entry
	e.At = e.At.Add(time.Second)
	e.SHA256 = ""
	e.SHA256 = workerplan.Hash(e)
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func containsDispatch(c SocialResearchDispatchCatalog, sha string) bool {
	for _, d := range c.Records {
		if d.SHA256 == sha {
			return true
		}
	}
	return false
}

func containsEntry(c socialwatch.Catalog, sha string) bool {
	for _, e := range c.History {
		if e.SHA256 == sha {
			return true
		}
	}
	return false
}
