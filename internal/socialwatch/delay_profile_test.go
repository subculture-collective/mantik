package socialwatch

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func delayTestCapture(provider, schema, evidence, activityKind string, occurred, observed, retained time.Time, accepted bool) CaptureRecord {
	o := Original{Schema: schema, Source: SourceRef{Provider: provider, AccountID: "acct", PostID: "p"}, OccurredAt: occurred, ObservedAt: observed}
	if activityKind != "" {
		o.Activity = &Activity{Kind: activityKind, State: "reported", Symbol: "AAPL"}
	}
	return CaptureRecord{
		Command:        CaptureCommand{EvidenceClass: evidence},
		Source:         o,
		RetainedAt:     retained,
		SourceAccepted: accepted,
	}
}

func TestDelayProfileAggregation(t *testing.T) {
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	cat := Catalog{ReceiverID: testOwner, History: []Entry{
		{Capture: ptr(delayTestCapture("bluesky", "mantik-social-recording-v1", "recorded_social_unqualified", "", at, at.Add(time.Minute), at.Add(2*time.Minute), true))},
		{Capture: ptr(delayTestCapture("bluesky", "mantik-social-recording-v1", "recorded_social_unqualified", "", at, at.Add(3*time.Minute), at.Add(4*time.Minute), true))},
		{Capture: ptr(delayTestCapture("sec-edgar", CopyRecordingSchema, "recorded_copy_unqualified", "observed_fill", at.Add(-48*time.Hour), at.Add(-48*time.Hour+time.Hour), at, false))},
	}}
	p := DelayProfileOf(cat)
	if p.Schema != "mantik-social-delay-profile-v1" || p.ReceiverID != testOwner || p.TotalCaptures != 3 || p.QualificationCredit || len(p.Groups) != 2 {
		t.Fatalf("profile = %+v", p)
	}
	social := p.Groups[0]
	if social.Provider != "bluesky" || social.Kind != "social" || social.Captures != 2 || social.Accepted != 2 {
		t.Fatalf("social group = %+v", social)
	}
	// Observation delays 60s and 180s: min 60000, median/mean 120000, max 180000.
	if social.Observation != (DelayStats{MinMS: 60000, MedianMS: 120000, MeanMS: 120000, MaxMS: 180000}) {
		t.Fatalf("social observation = %+v", social.Observation)
	}
	if social.Availability.MaxMS != 240000 {
		t.Fatalf("social availability = %+v", social.Availability)
	}
	sec := p.Groups[1]
	if sec.Provider != "sec-edgar" || sec.Kind != "copy" || sec.ActivityKind != "observed_fill" || sec.Captures != 1 || sec.Accepted != 0 {
		t.Fatalf("sec group = %+v", sec)
	}
	if sec.Observation.MaxMS != int64(time.Hour/time.Millisecond) || sec.Availability.MaxMS != int64(48*time.Hour/time.Millisecond) {
		t.Fatalf("sec delays = obs %+v avail %+v", sec.Observation, sec.Availability)
	}
	// Hash verifies against the same construction.
	check := p
	hash := check.SHA256
	check.SHA256 = ""
	if hash == "" || workerplan.Hash(check) != hash {
		t.Fatal("profile hash does not verify")
	}
}

func TestDelayProfileEmpty(t *testing.T) {
	p := DelayProfileOf(Catalog{ReceiverID: testOwner, History: []Entry{}})
	if p.TotalCaptures != 0 || p.Groups == nil || len(p.Groups) != 0 {
		t.Fatalf("empty profile = %+v", p)
	}
}

func ptr[T any](v T) *T { return &v }
