package socialwatch

import (
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// DelayStats summarizes whole-millisecond truncated durations.
type DelayStats struct {
	MinMS    int64 `json:"min_ms"`
	MedianMS int64 `json:"median_ms"`
	MeanMS   int64 `json:"mean_ms"`
	MaxMS    int64 `json:"max_ms"`
}

// DelayProfileGroup aggregates source delays for one provider/kind/activity/
// evidence-class slice of retained captures.
type DelayProfileGroup struct {
	Provider      string     `json:"provider"`
	Kind          string     `json:"kind"`
	ActivityKind  string     `json:"activity_kind,omitempty"`
	EvidenceClass string     `json:"evidence_class"`
	Captures      int        `json:"captures"`
	Accepted      int        `json:"accepted"`
	Observation   DelayStats `json:"observation"`
	Ingestion     DelayStats `json:"ingestion"`
	Availability  DelayStats `json:"availability"`
}

// DelayProfile is a read-time aggregation over a replayed catalog. It
// describes retained latency evidence only: observation times are recording
// claims, and no delay statistic verifies a provider, a decision input, or
// any economic outcome.
type DelayProfile struct {
	Schema              string              `json:"schema"`
	ReceiverID          string              `json:"receiver_id"`
	Groups              []DelayProfileGroup `json:"groups"`
	TotalCaptures       int                 `json:"total_captures"`
	ExcludedCaptures    int                 `json:"excluded_captures"`
	QualificationCredit bool                `json:"qualification_credit"`
	SHA256              string              `json:"sha256"`
}

func delayStats(values []time.Duration) DelayStats {
	slices.Sort(values)
	var sum time.Duration
	for _, v := range values {
		sum += v
	}
	median := values[len(values)/2]
	if len(values)%2 == 0 {
		median = (values[len(values)/2-1] + median) / 2
	}
	return DelayStats{values[0].Milliseconds(), median.Milliseconds(), (sum / time.Duration(len(values))).Milliseconds(), values[len(values)-1].Milliseconds()}
}

// DelayProfileOf aggregates every retained capture in the catalog by
// provider, source kind (social/copy), activity kind and evidence class.
// Duplicates count as retained records; accepted counts SourceAccepted.
// Deletions (not posts: their delay is zero by construction) and records with
// a negative delay are left out and counted in ExcludedCaptures.
func DelayProfileOf(c Catalog) DelayProfile {
	type group struct {
		summary                       DelayProfileGroup
		observed, ingested, available []time.Duration
	}
	groups := map[string]*group{}
	total, excluded := 0, 0
	for _, e := range c.History {
		rec := e.Capture
		if rec == nil {
			continue
		}
		o := rec.Source
		observation := o.ObservedAt.Sub(o.OccurredAt)
		ingestion := rec.RetainedAt.Sub(o.ObservedAt)
		availability := rec.RetainedAt.Sub(o.OccurredAt)
		if o.Kind == "delete" || observation < 0 || ingestion < 0 || availability < 0 {
			excluded++
			continue
		}
		kind := "social"
		if o.Schema == CopyRecordingSchema {
			kind = "copy"
		}
		activityKind := ""
		if o.Activity != nil {
			activityKind = o.Activity.Kind
		}
		key := o.Source.Provider + "\x00" + kind + "\x00" + activityKind + "\x00" + rec.Command.EvidenceClass
		g := groups[key]
		if g == nil {
			g = &group{summary: DelayProfileGroup{Provider: o.Source.Provider, Kind: kind, ActivityKind: activityKind, EvidenceClass: rec.Command.EvidenceClass}}
			groups[key] = g
		}
		g.summary.Captures++
		if rec.SourceAccepted {
			g.summary.Accepted++
		}
		g.observed = append(g.observed, observation)
		g.ingested = append(g.ingested, ingestion)
		g.available = append(g.available, availability)
		total++
	}
	profile := DelayProfile{Schema: "mantik-social-delay-profile-v1", ReceiverID: c.ReceiverID, Groups: []DelayProfileGroup{}, TotalCaptures: total, ExcludedCaptures: excluded}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		g := groups[k]
		g.summary.Observation = delayStats(g.observed)
		g.summary.Ingestion = delayStats(g.ingested)
		g.summary.Availability = delayStats(g.available)
		profile.Groups = append(profile.Groups, g.summary)
	}
	profile.SHA256 = workerplan.Hash(profile)
	return profile
}
