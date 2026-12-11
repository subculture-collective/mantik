package socialwatch

import (
	"testing"
	"time"
)

func TestDelayProfileExcludesDeletesAndReportsThem(t *testing.T) {
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	post := delayTestCapture("bluesky", "mantik-social-recording-v1", "recorded_social_unqualified", "", at, at.Add(time.Minute), at.Add(2*time.Minute), true)
	deleted := delayTestCapture("bluesky", "mantik-social-recording-v1", "recorded_social_unqualified", "", at, at, at, true)
	deleted.Source.Kind = "delete"
	skewed := delayTestCapture("bluesky", "mantik-social-recording-v1", "recorded_social_unqualified", "", at, at.Add(-time.Second), at, true)
	p := DelayProfileOf(Catalog{ReceiverID: testOwner, History: []Entry{{Capture: &post}, {Capture: &deleted}, {Capture: &skewed}}})
	if p.TotalCaptures != 1 || p.ExcludedCaptures != 2 || len(p.Groups) != 1 || p.Groups[0].Observation.MinMS != 60000 {
		t.Fatalf("profile = %+v", p)
	}
}
