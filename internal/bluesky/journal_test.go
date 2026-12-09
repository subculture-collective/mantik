package bluesky

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/privatejournal"
)

func TestJournalRawAndActiveLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bsky-journal")
	j, err := OpenJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenExistingJournal(dir); !errors.Is(err, privatejournal.ErrBusy) {
		t.Fatalf("expected ErrBusy on second open, got %v", err)
	}

	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	cap := RawCapture{
		Endpoint:    "/xrpc/app.bsky.actor.getProfile",
		URL:         "https://public.api.bsky.app/xrpc/app.bsky.actor.getProfile?actor=did:plc:z6rujpf4u56jfie7aqic2nfg",
		RequestedAt: at,
		CompletedAt: at.Add(time.Second),
		HTTPStatus:  200,
		BodySHA256:  "abc",
		Body:        []byte(`{"did":"did:plc:z6rujpf4u56jfie7aqic2nfg"}`),
	}
	if err := j.RecordRaw("watch-1", "did:plc:z6rujpf4u56jfie7aqic2nfg", cap, nil); err != nil {
		t.Fatal(err)
	}

	postURI := "at://did:plc:z6rujpf4u56jfie7aqic2nfg/app.bsky.feed.post/3n464mhpn3k2h"
	repostURI := "at://did:plc:z6rujpf4u56jfie7aqic2nfg/app.bsky.feed.repost/3n464ivzgko25"
	if err := j.RecordRetained(RetainedItem{
		WatchID:       "watch-1",
		AccountDID:    "did:plc:z6rujpf4u56jfie7aqic2nfg",
		PostURI:       postURI,
		Kind:          "post",
		OccurredAt:    at,
		CaptureID:     "cap-1",
		CaptureSHA256: "sha-1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := j.RecordRetained(RetainedItem{
		WatchID:       "watch-1",
		AccountDID:    "did:plc:z6rujpf4u56jfie7aqic2nfg",
		PostURI:       repostURI,
		Kind:          "repost",
		RepostOfDID:   "did:plc:pehp4bugsgjil44yqxji6gpi",
		RepostOfURI:   "at://did:plc:pehp4bugsgjil44yqxji6gpi/app.bsky.feed.post/parent",
		OccurredAt:    at,
		CaptureID:     "cap-2",
		CaptureSHA256: "sha-2",
	}); err != nil {
		t.Fatal(err)
	}
	has, err := j.HasRetained("watch-1", postURI)
	if err != nil || !has {
		t.Fatal(has, err)
	}
	active, err := j.ActiveItems()
	if err != nil || len(active) != 2 {
		t.Fatal(active, err)
	}

	if err := j.RecordDeleted(DeletedItem{
		WatchID:       "watch-1",
		AccountDID:    "did:plc:z6rujpf4u56jfie7aqic2nfg",
		PostURI:       postURI,
		DeletedAt:     at.Add(time.Minute),
		CaptureID:     "del-1",
		CaptureSHA256: "sha-del-1",
	}); err != nil {
		t.Fatal(err)
	}
	active, err = j.ActiveItems()
	if err != nil || len(active) != 1 || active[0].PostURI != repostURI {
		t.Fatal(active, err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenExistingJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	active2, err := reopened.ActiveItems()
	if err != nil || len(active2) != 1 || active2[0].PostURI != repostURI {
		t.Fatal(active2, err)
	}
}
