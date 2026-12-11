package cli

import (
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// The Posts page shows the newest archive page below the working posts, once,
// and the Limits page says how much is archived.
func TestTUIPostsReachTheArchive(t *testing.T) {
	now := time.Now().UTC()
	post := func(id, text string, at time.Time) *socialwatch.CaptureRecord {
		o := socialwatch.Original{Source: socialwatch.SourceRef{Provider: "bluesky", AccountID: "did:plc:someone", PostID: "at://did:plc:someone/app.bsky.feed.post/" + id}, Kind: "post", OccurredAt: at, ObservedAt: at, Text: text, Symbols: []string{"TEST"}}
		return &socialwatch.CaptureRecord{Command: socialwatch.CaptureCommand{WatchID: "watch-someone"}, Source: o}
	}
	carried := socialwatch.Entry{Sequence: 4, SHA256: "carried", At: now.Add(-50 * time.Hour), Capture: post("3carried", "kept for open work $TEST", now.Add(-50*time.Hour))}
	catalog := socialwatch.Catalog{ReceiverID: "receiver-1", Archived: &socialwatch.ArchiveMark{Through: 5, Dispatches: 2},
		History: []socialwatch.Entry{carried, {Sequence: 6, SHA256: "new", At: now, Capture: post("3new", "today on $TEST", now)}}}
	page := storage.SocialArchivePage{ReceiverID: "receiver-1", Entries: []socialwatch.Entry{
		{Sequence: 5, SHA256: "old", At: now.Add(-48 * time.Hour), Capture: post("3old", "an older word on $TEST", now.Add(-48*time.Hour))},
		carried,
	}}
	env := &tuiEnv{ctx: t.Context(), base: tuiService(t, map[string]any{"/v1/social-history": catalog, "/v1/social-archive": page}), dir: t.TempDir()}
	pane, err := loadPosts(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, row := range pane.rows {
		keys = append(keys, row.key)
	}
	if strings.Join(keys, " ") != "new old carried" {
		t.Fatal(keys)
	}
	limits, err := loadSocialLimits(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(limits.page(100), "\n"); !strings.Contains(text, "In the archive: 5 older posts and records, 2 finished research starts") {
		t.Fatal(text)
	}
}
