package storage

import "time"

// ForecastBookMaxAge is the inclusive freshness limit for both models.
const ForecastBookMaxAge = 15 * time.Minute

// KalshiBenchmark belongs to its prediction's ticker and AsOf clock.
// Prices are YES dollar amounts in millionths. Zero denotes an absent side.
type KalshiBenchmark struct {
	Status               string
	ObservedAt           time.Time
	AgeMicros            int64
	BidMicros, AskMicros int64
	MidpointMicros       float64
	SHA256               string
}

func (b *KalshiBenchmark) valid(at time.Time) bool {
	if b == nil || *b == (KalshiBenchmark{Status: "missing"}) {
		return true
	}
	age := at.Sub(b.ObservedAt)
	if b.ObservedAt.IsZero() || age < 0 || b.AgeMicros != age.Microseconds() || !sha256Hex.MatchString(b.SHA256) || b.BidMicros < 0 || b.AskMicros < 0 || b.BidMicros >= 1000000 || b.AskMicros >= 1000000 {
		return false
	}
	if b.BidMicros == 0 || b.AskMicros == 0 {
		return b.Status == "one_sided" && b.BidMicros+b.AskMicros > 0 && b.MidpointMicros == 0
	}
	return b.BidMicros < b.AskMicros && b.MidpointMicros == float64(b.BidMicros+b.AskMicros)/2 && ((age <= ForecastBookMaxAge && b.Status == "fresh") || (age > ForecastBookMaxAge && b.Status == "stale"))
}
