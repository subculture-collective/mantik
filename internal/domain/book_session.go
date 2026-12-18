package domain

import "time"

// BookReviewSession counts persisted safety observations in one regular
// session. Missed counts expected intervals without a completed report.
// A failed review is a completed observation, never a successful review.
type BookReviewSession struct {
	Date          string    `json:"date"`
	Successful    int       `json:"successful"`
	Failed        int       `json:"failed"`
	Missed        int       `json:"missed"`
	LastReviewAt  time.Time `json:"last_review_at,omitzero"`
	LastSuccessAt time.Time `json:"last_success_at,omitzero"`
	LastFailureAt time.Time `json:"last_failure_at,omitzero"`
}
