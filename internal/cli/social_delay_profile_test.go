package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func TestSocialDelayProfileCommand(t *testing.T) {
	ctx := context.Background()
	store := storage.NewMemory()
	history, err := store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	apply := func(c socialwatch.Command, now time.Time) socialwatch.Receipt {
		t.Helper()
		receipt, err := store.ApplySocialCommand(ctx, c, func() time.Time { return now })
		if err != nil {
			t.Fatal(err)
		}
		return receipt
	}
	// SEC copy watch + capture: transaction two days before retention.
	secPolicy := socialwatch.PolicyCommand{ID: "delay-sec-policy", ReceiverID: history.ReceiverID, Policy: socialwatch.Policy{
		ID: "delay-sec", Provider: "sec-edgar", AccountID: "0000320193",
		Symbols: []string{"AAPL"}, Behavior: "bounded_paper_follow",
		Follow:                     &socialwatch.FollowBounds{MaxOrderNotionalCents: 10000, MaxExposureCents: 50000, StopDistanceBPS: 500, MaxHoldingSeconds: 3600},
		MaxObservationDelaySeconds: 86400, Enabled: true,
	}}
	secRegistered := apply(socialwatch.Command{Policy: &secPolicy}, at.Add(-72*time.Hour))

	// Social watch + capture: observed 1h after occurrence, retained 1h later.
	socialPolicy := socialwatch.PolicyCommand{ID: "delay-social-policy", ReceiverID: history.ReceiverID, Policy: socialwatch.Policy{ID: "delay-social", Provider: "bluesky", AccountID: "did:plc:alice1111111111111111111", Symbols: []string{"AAPL"}, Behavior: "research", MaxObservationDelaySeconds: 86400, Enabled: true}}
	socialRegistered := apply(socialwatch.Command{Policy: &socialPolicy}, at.Add(-24*time.Hour))
	socialOriginal := socialwatch.Original{
		Schema:     "mantik-social-recording-v1",
		Source:     socialwatch.SourceRef{Provider: "bluesky", AccountID: "did:plc:alice1111111111111111111", PostID: "at://did:plc:alice1111111111111111111/app.bsky.feed.post/abc"},
		Revision:   1,
		Kind:       "post",
		OccurredAt: at.Add(-2 * time.Hour),
		ObservedAt: at.Add(-time.Hour),
		Text:       "AAPL delay fixture",
		Symbols:    []string{"AAPL"},
	}
	socialRaw, _ := json.Marshal(socialOriginal)
	apply(socialwatch.Command{Capture: &socialwatch.CaptureCommand{
		ID: "delay-social-capture", ReceiverID: history.ReceiverID, WatchID: "delay-social",
		PolicySHA256: socialRegistered.Entry.Policy.SHA256, EvidenceClass: "recorded_social_unqualified",
		Original: string(socialRaw), OriginalSHA256: workerplan.Digest(socialRaw),
	}}, at)

	copyOriginal := socialwatch.Original{
		Schema:     socialwatch.CopyRecordingSchema,
		Source:     socialwatch.SourceRef{Provider: "sec-edgar", AccountID: "0000320193", PostID: "0001140361-26-046868-t1"},
		Revision:   1,
		Kind:       "post",
		OccurredAt: at.Add(-48 * time.Hour),
		ObservedAt: at.Add(-48*time.Hour + time.Hour),
		Text:       "Form 4 fixture",
		Symbols:    []string{"AAPL"},
		Activity: &socialwatch.Activity{
			Kind: "observed_fill", State: "reported", SourceSymbol: "AAPL", Symbol: "AAPL",
			MappingVersion: "sec-edgar-form4-v1", Side: "sell", QuantityUnits: 2398,
			QuantityUnitClaim: "shares", PriceCents: 35093, OrderRef: "0001140361-26-046868",
		},
	}
	copyRaw, _ := json.Marshal(copyOriginal)
	apply(socialwatch.Command{Capture: &socialwatch.CaptureCommand{
		ID: "delay-sec-capture", ReceiverID: history.ReceiverID, WatchID: "delay-sec",
		PolicySHA256: secRegistered.Entry.Policy.SHA256, EvidenceClass: "recorded_copy_unqualified",
		Original: string(copyRaw), OriginalSHA256: workerplan.Digest(copyRaw),
	}}, at)

	clock := &ownedDecisionClock{at: at}
	server := httptest.NewServer(loopbacktest.GoClientOnly(service.HandlerWithClock(store, "delay-fixture-token", clock)))
	defer server.Close()
	t.Setenv("MANTIK_API_TOKEN", "delay-fixture-token")

	var out bytes.Buffer
	if err := Run(ctx, []string{"social-delay-profile", "--api-url", server.URL, "--format", "json"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var profile socialwatch.DelayProfile
	if err := json.Unmarshal(out.Bytes(), &profile); err != nil {
		t.Fatal(err, out.String())
	}
	if profile.TotalCaptures != 2 || len(profile.Groups) != 2 {
		t.Fatalf("profile = %+v", profile)
	}
	var sec *socialwatch.DelayProfileGroup
	for i := range profile.Groups {
		if profile.Groups[i].Provider == "sec-edgar" {
			sec = &profile.Groups[i]
		}
	}
	if sec == nil || sec.Kind != "copy" || sec.ActivityKind != "observed_fill" || sec.Availability.MaxMS != int64(48*time.Hour/time.Millisecond) || sec.Observation.MaxMS != int64(time.Hour/time.Millisecond) {
		t.Fatalf("sec group = %+v", sec)
	}

	out.Reset()
	if err := Run(ctx, []string{"social-delay-profile", "--api-url", server.URL}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "sec-edgar") || !strings.Contains(out.String(), "available_ms") {
		t.Fatalf("table output = %s", out.String())
	}
}
