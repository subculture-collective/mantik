package kalshi

import "time"

// Tests answer HTTP 429 on purpose; retry at once instead of waiting.
func init() {
	rateLimitWaits = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond}
}
