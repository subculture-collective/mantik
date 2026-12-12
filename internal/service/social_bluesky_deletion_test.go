package service

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/bluesky"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type fakeBluesky struct {
	feed    []bluesky.FeedItem
	present []string
	asked   []string
}

func (f *fakeBluesky) GetProfile(context.Context, string) (bluesky.ProfileResult, error) {
	return bluesky.ProfileResult{}, nil
}

func (f *fakeBluesky) GetAuthorFeed(context.Context, string, int) (bluesky.FeedResult, error) {
	return bluesky.FeedResult{Items: f.feed, Capture: bluesky.RawCapture{URL: "feed", CompletedAt: time.Date(2026, 12, 8, 15, 0, 1, 0, time.UTC), Body: []byte("feed")}}, nil
}

func (f *fakeBluesky) GetPosts(_ context.Context, uris []string) (bluesky.PostsResult, error) {
	f.asked = uris
	res := bluesky.PostsResult{Present: map[string]bool{}}
	for _, u := range f.present {
		res.Present[u] = true
	}
	return res, nil
}

const fakeBlueskyDID = "did:plc:alice1111111111111111111"

func blueskyDeletionFixture(t *testing.T, at time.Time) (*SocialBlueskyWorker, *fakeBluesky, *bluesky.Journal, *storage.Memory) {
	t.Helper()
	store := storage.NewMemory()
	hist, err := store.SocialHistory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cmd := socialwatch.PolicyCommand{ID: "create-watch", ReceiverID: hist.ReceiverID, Policy: socialwatch.Policy{
		ID: "watch", Provider: "bluesky", AccountID: fakeBlueskyDID, Symbols: []string{"NVDA"},
		Behavior: "research", MaxObservationDelaySeconds: 300, Enabled: true,
	}}
	if _, err := store.ApplySocialCommand(context.Background(), socialwatch.Command{Policy: &cmd}, func() time.Time { return at.Add(-time.Minute) }); err != nil {
		t.Fatal(err)
	}
	j, err := bluesky.OpenJournal(filepath.Join(t.TempDir(), "bsky"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	source := &fakeBluesky{}
	w, err := NewSocialBlueskyWorker(source, j, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	return w, source, j, store
}

func TestSocialBlueskyDeletionNeedsTwoConsecutiveAbsences(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	w, source, j, store := blueskyDeletionFixture(t, at)
	post := "at://" + fakeBlueskyDID + "/app.bsky.feed.post/3n464mhpn3k2h"
	repost := "at://" + fakeBlueskyDID + "/app.bsky.feed.repost/3n464ivzgko25"
	feed := []bluesky.FeedItem{
		{URI: post, AuthorDID: fakeBlueskyDID, Text: "$NVDA", CreatedAt: at.Add(-10 * time.Second)},
		{URI: "at://did:plc:bob222222222222222222222/app.bsky.feed.post/3n464parent1", AuthorDID: "did:plc:bob222222222222222222222", Text: "$NVDA", CreatedAt: at.Add(-20 * time.Second),
			Repost: &bluesky.RepostReason{URI: repost, ByDID: fakeBlueskyDID, IndexedAt: at.Add(-5 * time.Second)}},
	}
	source.feed, source.present = feed, []string{post}
	active := func(step int) int {
		t.Helper()
		if err := w.Cycle(ctx, store, at.Add(time.Duration(step)*30*time.Second)); err != nil {
			t.Fatal(err)
		}
		items, err := j.ActiveItems()
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}
	if n := active(0); n != 2 {
		t.Fatalf("retained = %d", n)
	}
	items, _ := j.ActiveItems()
	for _, item := range items {
		if item.ReceivedAt.IsZero() || item.BodySHA256 == "" {
			t.Fatalf("marker lost its receive-time evidence: %+v", item)
		}
	}
	// One bad poll, then recovery, then another bad poll: nothing is deleted.
	source.feed, source.present = nil, nil
	if n := active(1); n != 2 {
		t.Fatalf("one empty response deleted %d items", 2-n)
	}
	source.feed, source.present = feed, []string{post}
	active(2)
	source.feed, source.present = nil, nil
	if n := active(3); n != 2 {
		t.Fatalf("non-consecutive absences deleted %d items", 2-n)
	}
	if n := active(4); n != 0 {
		t.Fatalf("two consecutive absences left %d items", n)
	}
}

func TestSocialBlueskyDeletionRecheckIsBoundedToThirtyDays(t *testing.T) {
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	w, source, j, store := blueskyDeletionFixture(t, at)
	day := 24 * time.Hour
	uri := func(name string) string { return "at://" + fakeBlueskyDID + "/app.bsky.feed.post/" + name }
	for _, item := range []bluesky.RetainedItem{
		{PostURI: uri("recent"), OccurredAt: at.Add(-40 * day), ReceivedAt: at.Add(-29 * day)},
		{PostURI: uri("old"), OccurredAt: at.Add(-40 * day), ReceivedAt: at.Add(-31 * day)},
		// Markers written before received_at existed use the post time.
		{PostURI: uri("legacyrecent"), OccurredAt: at.Add(-29 * day)},
		{PostURI: uri("legacyold"), OccurredAt: at.Add(-31 * day)},
	} {
		item.WatchID, item.AccountDID, item.Kind = "watch", fakeBlueskyDID, "post"
		if err := j.RecordRetained(item); err != nil {
			t.Fatal(err)
		}
	}
	source.present = []string{uri("recent"), uri("legacyrecent")}
	if err := w.Cycle(context.Background(), store, at); err != nil {
		t.Fatal(err)
	}
	slices.Sort(source.asked)
	if want := []string{uri("legacyrecent"), uri("recent")}; !slices.Equal(source.asked, want) {
		t.Fatalf("getPosts asked for %v", source.asked)
	}
}
