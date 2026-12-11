package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// A filled copy-follow buy is still protected after the retention worker
// archives the journal around it: the exit worker finds the placement and
// sells at its deadline.
func TestPaperRetentionRotatesSocialAroundWorkingFollows(t *testing.T) {
	ctx := context.Background()
	store, broker, at := followExitFixture(t)
	history, err := store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clock := at
	now := func() time.Time { return clock }
	policy, err := store.ApplySocialCommand(ctx, socialwatch.Command{Policy: &socialwatch.PolicyCommand{
		ID: "filler-watch-policy", ReceiverID: history.ReceiverID,
		Policy: socialwatch.Policy{ID: "filler-watch", Provider: "recorded", AccountID: "account-b", Symbols: []string{"SPY"}, Behavior: "research", MaxObservationDelaySeconds: 60, Enabled: true},
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	for i := range socialwatch.MaxEntries / 2 {
		clock = clock.Add(20 * time.Minute)
		o := socialwatch.Original{Schema: "mantik-social-recording-v1", Source: socialwatch.SourceRef{Provider: "recorded", AccountID: "account-b", PostID: fmt.Sprintf("filler-%d", i)}, Revision: 1, Kind: "post", OccurredAt: clock, ObservedAt: clock, Text: fmt.Sprintf("SPY filler %d", i), Symbols: []string{"SPY"}}
		raw, _ := json.Marshal(o)
		c := socialwatch.CaptureCommand{ID: fmt.Sprintf("filler-%d", i), ReceiverID: history.ReceiverID, WatchID: "filler-watch", PolicySHA256: policy.Entry.Policy.SHA256, EvidenceClass: "recorded_social_unqualified", Original: string(raw), OriginalSHA256: workerplan.Digest(raw)}
		if _, err := store.ApplySocialCommand(ctx, socialwatch.Command{Capture: &c}, now); err != nil {
			t.Fatal(err)
		}
	}

	state := &PaperRetentionState{}
	report, err := RunPaperRetentionCycle(ctx, store, briefClock{clock}, DefaultPaperRetentionLimits, state)
	if err != nil || report.Social == nil || report.Social.Unchanged || report.Social.Entries == 0 {
		t.Fatal(report.Social, err)
	}
	rotated, err := store.SocialHistory(ctx)
	if err != nil || rotated.Archived == nil || len(rotated.History) >= socialwatch.MaxEntries/2 {
		t.Fatal("journal not rotated", err)
	}
	if len(rotated.FollowPlacements) != 1 || len(rotated.FollowExecutionIntents) != 1 || len(rotated.FollowProposals) != 1 {
		t.Fatal("working copy-follow left the journal")
	}
	// Inside the hour, a journal under half its limit is not rotated again.
	if again, err := RunPaperRetentionCycle(ctx, store, briefClock{clock.Add(time.Minute)}, DefaultPaperRetentionLimits, state); err != nil || again.Social != nil {
		t.Fatal(again.Social, err)
	}

	worker, err := NewFollowExitWorker(followExitFakeQuotes{bid: "100"}, broker, "0.05")
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Cycle(ctx, store, briefClock{clock}); err != nil {
		t.Fatal(err)
	}
	exited, err := store.SocialHistory(ctx)
	if err != nil || len(exited.FollowExits) != 1 || exited.FollowExits[0].Reason != "holding_deadline" || broker.posts != 2 {
		t.Fatal("exit after rotation", err, broker.posts)
	}

	// The archived posts are still readable by ID and by page.
	mux := http.NewServeMux()
	socialWatchRoutes(mux, store, briefClock{clock}, nil, nil, nil)
	for _, path := range []string{"/v1/social-recordings/filler-0", "/v1/social-archive?kind=entry&limit=2", "/v1/copy-follow-placements/" + rotated.FollowPlacements[0].ID} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/social-archive?kind=entry&limit=2", nil))
	var page storage.SocialArchivePage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Entries) != 2 || page.NextBefore == 0 || page.Entries[0].Sequence != rotated.Archived.Through {
		t.Fatal("archive page", err)
	}
	for _, path := range []string{"/v1/social-archive?kind=other", "/v1/social-archive?limit=101", "/v1/social-archive?before=-1", "/v1/social-archive?unknown=1"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != 422 {
			t.Fatal(path, w.Code)
		}
	}
}

// A repost of a post that rotation moved to the archive still finds the post
// there, so it can start research.
func TestArchivedSourceStaysActiveForReposts(t *testing.T) {
	ctx := context.Background()
	store := storage.NewMemory()
	history, err := store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	policy, err := store.ApplySocialCommand(ctx, socialwatch.Command{Policy: &socialwatch.PolicyCommand{
		ID: "watch-policy", ReceiverID: history.ReceiverID,
		Policy: socialwatch.Policy{ID: "watch", Provider: "recorded", AccountID: "account-b", Symbols: []string{"SPY"}, Behavior: "research", MaxObservationDelaySeconds: 60, Enabled: true},
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	source := func(i int) socialwatch.SourceRef {
		return socialwatch.SourceRef{Provider: "recorded", AccountID: "account-b", PostID: fmt.Sprintf("post-%d", i)}
	}
	for i := range socialwatch.MaxEntries / 2 {
		clock = clock.Add(20 * time.Minute)
		o := socialwatch.Original{Schema: "mantik-social-recording-v1", Source: source(i), Revision: 1, Kind: "post", OccurredAt: clock, ObservedAt: clock, Text: fmt.Sprintf("SPY post %d", i), Symbols: []string{"SPY"}}
		raw, _ := json.Marshal(o)
		c := socialwatch.CaptureCommand{ID: fmt.Sprintf("post-%d", i), ReceiverID: history.ReceiverID, WatchID: "watch", PolicySHA256: policy.Entry.Policy.SHA256, EvidenceClass: "recorded_social_unqualified", Original: string(raw), OriginalSHA256: workerplan.Digest(raw)}
		if _, err := store.ApplySocialCommand(ctx, socialwatch.Command{Capture: &c}, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.RotateSocial(ctx, history.ReceiverID, now, nil); err != nil {
		t.Fatal(err)
	}
	rotated, err := store.SocialHistory(ctx)
	if err != nil || rotated.Archived == nil {
		t.Fatal("journal not rotated", err)
	}
	key := sourceKeyString(source(0))
	if activeSocialSources(rotated.History)[key] {
		t.Fatal("fixture: the first post should have left the working journal")
	}
	if !archivedSourceActive(ctx, store, source(0)) {
		t.Fatal("an archived post no longer counts for its reposts")
	}
	if archivedSourceActive(ctx, store, socialwatch.SourceRef{Provider: "recorded", AccountID: "account-b", PostID: "never-captured"}) {
		t.Fatal("a post never captured counts")
	}
}
