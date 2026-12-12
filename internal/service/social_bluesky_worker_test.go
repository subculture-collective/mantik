package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/bluesky"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func TestSocialBlueskyWorkerIntakeDeduplicationDeletionAndDispatch(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	aliceDID := "did:plc:alice1111111111111111111"
	bobDID := "did:plc:bob222222222222222222222"
	alicePostURI := "at://" + aliceDID + "/app.bsky.feed.post/3n464mhpn3k2h"
	aliceChatterURI := "at://" + aliceDID + "/app.bsky.feed.post/3n464chatter1"
	bobRepostURI := "at://" + bobDID + "/app.bsky.feed.repost/3n464ivzgko25"

	var mu sync.Mutex
	aliceDeleted := false

	bskyServer := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		deleted := aliceDeleted
		mu.Unlock()
		actor := r.URL.Query().Get("actor")
		switch r.URL.Path {
		case "/xrpc/app.bsky.actor.getProfile":
			handle := "alice.bsky.social"
			if actor == bobDID {
				handle = "bob.bsky.social"
			}
			_, _ = fmt.Fprintf(w, `{"did":%q,"handle":%q}`, actor, handle)
		case "/xrpc/app.bsky.feed.getAuthorFeed":
			if actor == aliceDID {
				if deleted {
					_, _ = fmt.Fprintf(w, `{"feed":[]}`)
					return
				}
				_, _ = fmt.Fprintf(w, `{"feed":[
					{"post":{"uri":%q,"cid":"c2","author":{"did":%q,"handle":"alice.bsky.social"},"record":{"$type":"app.bsky.feed.post","text":"Good morning everyone","createdAt":"2026-12-08T14:59:30Z"}}},
					{"post":{"uri":%q,"cid":"c1","author":{"did":%q,"handle":"alice.bsky.social"},"record":{"$type":"app.bsky.feed.post","text":"Watching $NVDA margins closely","createdAt":"2026-12-08T14:59:45Z","facets":[{"features":[{"$type":"app.bsky.richtext.facet#tag","tag":"$NVDA"}]}]}}}
				]}`, aliceChatterURI, aliceDID, alicePostURI, aliceDID)
				return
			}
			if actor == bobDID {
				_, _ = fmt.Fprintf(w, `{"feed":[
					{"post":{"uri":%q,"cid":"c1","author":{"did":%q,"handle":"alice.bsky.social"},"record":{"$type":"app.bsky.feed.post","text":"Watching $NVDA margins closely","createdAt":"2026-12-08T14:59:45Z"}},"reason":{"$type":"app.bsky.feed.defs#reasonRepost","uri":%q,"cid":"rc1","indexedAt":"2026-12-08T14:59:55Z","by":{"did":%q}}}
				]}`, alicePostURI, aliceDID, bobRepostURI, bobDID)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case "/xrpc/app.bsky.feed.getPosts":
			if deleted {
				_, _ = w.Write([]byte(`{"posts":[]}`))
				return
			}
			_, _ = fmt.Fprintf(w, `{"posts":[{"uri":%q}]}`, alicePostURI)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})))
	defer bskyServer.Close()

	store := storage.NewMemory()
	hist, err := store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	owner := hist.ReceiverID

	createWatch := func(id, did string) {
		t.Helper()
		cmd := socialwatch.PolicyCommand{
			ID:         "create-" + id,
			ReceiverID: owner,
			Policy: socialwatch.Policy{
				ID:                         id,
				Provider:                   "bluesky",
				AccountID:                  did,
				Symbols:                    []string{"NVDA"},
				Behavior:                   "research",
				MaxObservationDelaySeconds: 300,
				Enabled:                    true,
			},
		}
		if _, err := store.ApplySocialCommand(ctx, socialwatch.Command{Policy: &cmd}, func() time.Time { return at.Add(-time.Minute) }); err != nil {
			t.Fatal(err)
		}
	}
	createWatch("bsky-alice", aliceDID)
	createWatch("bsky-bob", bobDID)

	client, err := bluesky.NewClientWithOrigin(bskyServer.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	journalDir := filepath.Join(t.TempDir(), "bsky-intake")
	j, err := bluesky.OpenJournal(journalDir)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := NewSocialBlueskyWorker(client, j, true, nil)
	if err != nil {
		t.Fatal(err)
	}

	clock := newFakeClock(at)
	handler, err := HandlerWithOptions(store, "test-token", clock, ServiceOptions{Bluesky: worker})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(loopbacktest.GoClientOnly(handler))
	defer srv.Close()

	if err := worker.Cycle(ctx, store, at); err != nil {
		t.Fatal(err)
	}

	// Verify WatchView reflects live verified DID status and active dispatch.
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/social-watches/bsky-alice", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var aliceWatch socialwatch.WatchView
	if err := json.NewDecoder(res.Body).Decode(&aliceWatch); err != nil {
		res.Body.Close()
		t.Fatal(err)
	}
	res.Body.Close()
	if aliceWatch.ConnectorStatus != "connector_active" || !aliceWatch.ProviderAccessVerified || !aliceWatch.DispatchAvailable || aliceWatch.ConnectorHandle != "alice.bsky.social" {
		t.Fatalf("unexpected watch view: %+v", aliceWatch)
	}

	// Verify only the NVDA post and its repost entered SocialWatchStore (chatter stayed in raw journal only),
	// and the repost deduplicated against the same canonical ResearchRequest without multiplying research.
	cat, err := store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.ResearchRequests) != 1 {
		t.Fatalf("expected 1 canonical research request across post+repost, got %d", len(cat.ResearchRequests))
	}
	var aliceCapID string
	captureCount := 0
	for _, entry := range cat.History {
		if entry.Capture == nil {
			continue
		}
		captureCount++
		if entry.Capture.ExecutionAvailable || entry.Capture.IndependentEvidenceCredit || entry.Capture.QualificationCredit {
			t.Fatalf("unexpected authority flag on social capture: %+v", entry.Capture)
		}
		if entry.Capture.Source.Source.PostID == alicePostURI {
			aliceCapID = entry.Capture.Command.ID
		}
		if entry.Capture.Source.Source.PostID == bobRepostURI && !entry.Capture.ResearchRequestDuplicate {
			t.Fatalf("expected bob repost to deduplicate research request: %+v", entry.Capture)
		}
	}
	if captureCount != 2 || aliceCapID == "" {
		t.Fatalf("expected 2 symbol-matched captures (post+repost), got %d", captureCount)
	}

	// Dispatch pending research into a routing case via the existing research worker cycle.
	if err := RunSocialResearchCycle(ctx, store, clock); err != nil {
		t.Fatal(err)
	}
	dispatches, err := store.SocialResearchDispatches(ctx)
	if err != nil || len(dispatches.Records) != 1 || len(dispatches.Records[0].Links) != 1 {
		t.Fatalf("expected 1 dispatched research case, got %+v err=%v", dispatches, err)
	}

	// Simulate restart + deletion of Alice's post on Bluesky.
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	aliceDeleted = true
	mu.Unlock()

	j2, err := bluesky.OpenExistingJournal(journalDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j2.Close() }()
	worker2, err := NewSocialBlueskyWorker(client, j2, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	at2 := at.Add(30 * time.Second)
	clock.mu.Lock()
	clock.at = at2.Add(30 * time.Second)
	clock.mu.Unlock()
	// A deletion needs the post to be absent from two consecutive polls.
	for _, now := range []time.Time{at2, at2.Add(30 * time.Second)} {
		if err := worker2.Cycle(ctx, store, now); err != nil {
			t.Fatal(err)
		}
	}

	// Applicability of Alice's post must now report source_deleted.
	appReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/social-recordings/"+aliceCapID+"/applicability", nil)
	appReq.Header.Set("Authorization", "Bearer test-token")
	appRes, err := http.DefaultClient.Do(appReq)
	if err != nil {
		t.Fatal(err)
	}
	var app socialwatch.Applicability
	if err := json.NewDecoder(appRes.Body).Decode(&app); err != nil {
		appRes.Body.Close()
		t.Fatal(err)
	}
	appRes.Body.Close()
	if app.Status != "source_deleted" {
		t.Fatalf("expected source_deleted after post removal, got %+v", app)
	}
}

func TestSocialBlueskyWorkerScopedFailuresOutageAndReconnect(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	okDID := "did:plc:okaccount111111111111111"
	badDID := "did:plc:badaccount22222222222222"
	otherDID := "did:plc:impostor333333333333333"

	var mu sync.Mutex
	badMode := "mismatch"
	outage := false

	bskyServer := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		mode := badMode
		down := outage
		mu.Unlock()
		if down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		actor := r.URL.Query().Get("actor")
		switch r.URL.Path {
		case "/xrpc/app.bsky.actor.getProfile":
			if actor == badDID {
				switch mode {
				case "mismatch":
					_, _ = fmt.Fprintf(w, `{"did":%q,"handle":"spoofed.bsky.social"}`, otherDID)
				case "unavailable":
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"error":"InvalidRequest","message":"Profile not found"}`))
				default:
					_, _ = fmt.Fprintf(w, `{"did":%q,"handle":"recovered.bsky.social"}`, badDID)
				}
				return
			}
			_, _ = fmt.Fprintf(w, `{"did":%q,"handle":"ok.bsky.social"}`, okDID)
		case "/xrpc/app.bsky.feed.getAuthorFeed":
			_, _ = w.Write([]byte(`{"feed":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})))
	defer bskyServer.Close()

	store := storage.NewMemory()
	hist, _ := store.SocialHistory(ctx)
	for _, pair := range [][2]string{{"watch-ok", okDID}, {"watch-bad", badDID}} {
		cmd := socialwatch.PolicyCommand{
			ID:         "create-" + pair[0],
			ReceiverID: hist.ReceiverID,
			Policy: socialwatch.Policy{
				ID:                         pair[0],
				Provider:                   "bluesky",
				AccountID:                  pair[1],
				Symbols:                    []string{"SPY"},
				Behavior:                   "research",
				MaxObservationDelaySeconds: 120,
				Enabled:                    true,
			},
		}
		if _, err := store.ApplySocialCommand(ctx, socialwatch.Command{Policy: &cmd}, func() time.Time { return at.Add(-time.Minute) }); err != nil {
			t.Fatal(err)
		}
	}

	client, err := bluesky.NewClientWithOrigin(bskyServer.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	j, err := bluesky.OpenJournal(filepath.Join(t.TempDir(), "bsky"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()
	worker, err := NewSocialBlueskyWorker(client, j, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock(at)
	handler, err := HandlerWithOptions(store, "test-token", clock, ServiceOptions{Bluesky: worker})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(loopbacktest.GoClientOnly(handler))
	defer srv.Close()

	checkReady := func(wantCode int, wantReady bool, wantReason string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/readyz?scope="+SocialBlueskyWorkerCapability, nil)
		req.Header.Set("Authorization", "Bearer test-token")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var rep domain.ReadinessReport
		if err := json.NewDecoder(res.Body).Decode(&rep); err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != wantCode || rep.Ready != wantReady || rep.Capabilities[SocialBlueskyWorkerCapability].Code != wantReason {
			t.Fatalf("status=%d report=%+v", res.StatusCode, rep)
		}
	}

	// 1. Identity mismatch on watch-bad leaves watch-ok verified while watch-bad and readiness fail scoped.
	if err := worker.Cycle(ctx, store, at); err == nil {
		t.Fatal("expected identity mismatch error")
	}
	checkReady(http.StatusServiceUnavailable, false, "account_identity_mismatch")

	catReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/social-history", nil)
	catReq.Header.Set("Authorization", "Bearer test-token")
	catRes, err := http.DefaultClient.Do(catReq)
	if err != nil {
		t.Fatal(err)
	}
	var cat socialwatch.Catalog
	_ = json.NewDecoder(catRes.Body).Decode(&cat)
	catRes.Body.Close()
	byID := map[string]socialwatch.WatchView{}
	for _, w := range cat.Watches {
		byID[w.Policy.Command.Policy.ID] = w
	}
	if byID["watch-ok"].ConnectorStatus != "connector_active" || !byID["watch-ok"].ProviderAccessVerified {
		t.Fatalf("expected watch-ok active, got %+v", byID["watch-ok"])
	}
	if byID["watch-bad"].ConnectorStatus != "account_identity_mismatch" || byID["watch-bad"].ProviderAccessVerified {
		t.Fatalf("expected watch-bad mismatch, got %+v", byID["watch-bad"])
	}

	// 2. Account unavailable (404).
	mu.Lock()
	badMode = "unavailable"
	mu.Unlock()
	clock.mu.Lock()
	clock.at = at.Add(10 * time.Second)
	clock.mu.Unlock()
	if err := worker.Cycle(ctx, store, at.Add(10*time.Second)); err == nil {
		t.Fatal("expected account unavailable error")
	}
	checkReady(http.StatusServiceUnavailable, false, "account_unavailable")

	// 3. Connector outage (503).
	mu.Lock()
	outage = true
	mu.Unlock()
	clock.mu.Lock()
	clock.at = at.Add(20 * time.Second)
	clock.mu.Unlock()
	if err := worker.Cycle(ctx, store, at.Add(20*time.Second)); err == nil {
		t.Fatal("expected connector outage error")
	}
	checkReady(http.StatusServiceUnavailable, false, "connector_unavailable")

	// 4. Reconnect & recovery.
	mu.Lock()
	outage = false
	badMode = "ok"
	mu.Unlock()
	clock.mu.Lock()
	clock.at = at.Add(30 * time.Second)
	clock.mu.Unlock()
	if err := worker.Cycle(ctx, store, at.Add(30*time.Second)); err != nil {
		t.Fatalf("expected recovery after outage, got %v", err)
	}
	checkReady(http.StatusOK, true, "social_bluesky_current")
}
