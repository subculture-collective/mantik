package bluesky

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
)

func TestValidation(t *testing.T) {
	for _, did := range []string{"did:plc:z6rujpf4u56jfie7aqic2nfg", "did:web:example.com"} {
		if !ValidDID(did) {
			t.Fatalf("expected valid DID: %s", did)
		}
	}
	for _, bad := range []string{"", "carlquintanilla.bsky.social", "did:plc:bad!char", "did:key:123"} {
		if ValidDID(bad) {
			t.Fatalf("expected invalid DID: %s", bad)
		}
	}
	if !ValidHandle("carlquintanilla.bsky.social") || ValidHandle("did:plc:z6rujpf4u56jfie7aqic2nfg") {
		t.Fatal("handle validation mismatch")
	}
	if !ValidPostURI("at://did:plc:z6rujpf4u56jfie7aqic2nfg/app.bsky.feed.post/3n464mhpn3k2h") {
		t.Fatal("expected valid post URI")
	}
	if ValidPostURI("https://bsky.app/profile/carl/post/123") {
		t.Fatal("expected invalid post URI")
	}
}

func TestClientOriginTrust(t *testing.T) {
	for _, origin := range []string{"http://example.com", "http://192.168.1.20:8080", "ftp://example.com", "https://user@example.com", "https://example.com/path?x=1", ""} {
		if _, err := NewClientWithOrigin(origin, nil); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for %q, got %v", origin, err)
		}
	}
	for _, origin := range []string{"https://public.api.bsky.app", "http://127.0.0.1:8080", "http://localhost:8080", "http://[::1]:8080"} {
		if _, err := NewClientWithOrigin(origin, nil); err != nil {
			t.Fatalf("expected accepted origin %q, got %v", origin, err)
		}
	}
}

func TestClientProfileFeedPostsAndErrors(t *testing.T) {
	watchedDID := "did:plc:z6rujpf4u56jfie7aqic2nfg"
	otherDID := "did:plc:pehp4bugsgjil44yqxji6gpi"
	postURI := "at://" + watchedDID + "/app.bsky.feed.post/3n464mhpn3k2h"
	parentURI := "at://" + otherDID + "/app.bsky.feed.post/3n464parent11"
	repostURI := "at://" + watchedDID + "/app.bsky.feed.repost/3n464ivzgko25"

	mode := "ok"
	srv := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/xrpc/app.bsky.actor.getProfile":
			switch mode {
			case "mismatch":
				_, _ = fmt.Fprintf(w, `{"did":%q,"handle":"wrong.bsky.social"}`, otherDID)
			case "deactivated":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"AccountDeactivated","message":"Account is deactivated"}`))
			case "notfound":
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"InvalidRequest","message":"Profile not found"}`))
			case "outage":
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":"UpstreamFailure"}`))
			case "redirect":
				http.Redirect(w, r, "https://example.invalid/other", http.StatusFound)
			default:
				_, _ = fmt.Fprintf(w, `{"did":%q,"handle":"carlquintanilla.bsky.social","displayName":"Carl"}`, watchedDID)
			}
		case "/xrpc/app.bsky.feed.getAuthorFeed":
			switch mode {
			case "feed_mismatch":
				_, _ = fmt.Fprintf(w, `{"feed":[{"post":{"uri":%q,"cid":"cid1","author":{"did":%q,"handle":"other"},"record":{"$type":"app.bsky.feed.post","text":"$AAPL","createdAt":"2026-12-08T15:00:00Z"}}}]}`, parentURI, otherDID)
			default:
				_, _ = fmt.Fprintf(w, `{"feed":[
					{"post":{"uri":%q,"cid":"cid1","author":{"did":%q,"handle":"carlquintanilla.bsky.social"},"record":{"$type":"app.bsky.feed.post","text":"Watch $NVDA today","createdAt":"2026-12-08T15:03:24Z","facets":[{"features":[{"$type":"app.bsky.richtext.facet#tag","tag":"$NVDA"}]}]}}},
					{"post":{"uri":%q,"cid":"cid2","author":{"did":%q,"handle":"other.bsky.social"},"record":{"$type":"app.bsky.feed.post","text":"AAPL earnings preview","createdAt":"2026-12-08T14:55:00Z"}},"reason":{"$type":"app.bsky.feed.defs#reasonRepost","uri":%q,"cid":"rcid1","indexedAt":"2026-12-08T15:01:25Z","by":{"did":%q}}}
				]}`, postURI, watchedDID, parentURI, otherDID, repostURI, watchedDID)
			}
		case "/xrpc/app.bsky.feed.getPosts":
			_, _ = fmt.Fprintf(w, `{"posts":[{"uri":%q}]}`, postURI)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})))
	defer srv.Close()

	client, err := NewClientWithOrigin(srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	client.now = func() time.Time { return time.Date(2026, 12, 8, 15, 5, 0, 0, time.UTC) }
	ctx := context.Background()

	prof, err := client.GetProfile(ctx, watchedDID)
	if err != nil || prof.Profile.DID != watchedDID || prof.Capture.BodySHA256 == "" {
		t.Fatal(prof, err)
	}
	byHandle, err := client.GetProfile(ctx, "carlquintanilla.bsky.social")
	if err != nil || byHandle.Profile.DID != watchedDID {
		t.Fatal(byHandle, err)
	}
	feed, err := client.GetAuthorFeed(ctx, watchedDID, 25)
	if err != nil || len(feed.Items) != 2 {
		t.Fatal(feed, err)
	}
	if feed.Items[0].URI != postURI || feed.Items[0].Repost != nil {
		t.Fatal(feed.Items[0])
	}
	if feed.Items[1].Repost == nil || feed.Items[1].Repost.URI != repostURI || feed.Items[1].AuthorDID != otherDID {
		t.Fatal(feed.Items[1])
	}
	deletedURI := "at://" + watchedDID + "/app.bsky.feed.post/3n464deleted1"
	posts, err := client.GetPosts(ctx, []string{postURI, deletedURI})
	if err != nil || !posts.Present[postURI] || posts.Present[deletedURI] {
		t.Fatal(posts, err)
	}

	mode = "mismatch"
	if _, err := client.GetProfile(ctx, watchedDID); !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("expected ErrIdentityMismatch, got %v", err)
	}
	mode = "deactivated"
	if _, err := client.GetProfile(ctx, watchedDID); !errors.Is(err, ErrAccountUnavailable) {
		t.Fatalf("expected ErrAccountUnavailable, got %v", err)
	}
	mode = "notfound"
	if _, err := client.GetProfile(ctx, watchedDID); !errors.Is(err, ErrAccountUnavailable) {
		t.Fatalf("expected ErrAccountUnavailable, got %v", err)
	}
	mode = "outage"
	if _, err := client.GetProfile(ctx, watchedDID); !errors.Is(err, ErrConnectorUnavailable) {
		t.Fatalf("expected ErrConnectorUnavailable, got %v", err)
	}
	mode = "redirect"
	if _, err := client.GetProfile(ctx, watchedDID); !errors.Is(err, ErrConnectorUnavailable) {
		t.Fatalf("expected ErrConnectorUnavailable on redirect, got %v", err)
	}
	mode = "feed_mismatch"
	if _, err := client.GetAuthorFeed(ctx, watchedDID, 10); !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("expected ErrIdentityMismatch on feed, got %v", err)
	}
}

func TestExtractSymbols(t *testing.T) {
	facets := []Facet{{Features: []FacetTag{{Type: "app.bsky.richtext.facet#tag", Tag: "$nvda"}}}}
	got := ExtractSymbols("A post about MSFT and $A, plus AAPL.", facets, []string{"A", "AAPL", "MSFT", "NVDA", "SPY"})
	want := []string{"A", "AAPL", "MSFT", "NVDA"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	// Bare single-character "A" without $ does not match single-char ticker A.
	got2 := ExtractSymbols("A post with no tickers", nil, []string{"A", "SPY"})
	if len(got2) != 0 {
		t.Fatalf("expected no match for bare article A, got %v", got2)
	}
}
