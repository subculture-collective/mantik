package operational

import (
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
)

// A supervisor waits its interval after a cycle. Allow ten seconds for
// scheduling and I/O before counting an absent report. Keep failures
// separate from gaps, and never count overnight time as a missed review.
func missedBookReviews(s domain.BookReviewSession, open, end time.Time, interval int64) int {
	if interval < 100 || interval > 60000 {
		return 0
	}
	start := s.LastReviewAt
	if start.IsZero() {
		start = open
	}
	return max(0, int((end.Sub(start)-10*time.Second)/(time.Duration(interval)*time.Millisecond)))
}

func updateBookSession(w *domain.WorkerHealth, previous domain.WorkerHealth) {
	w.Session = previous.Session
	if w.Book == "" {
		w.Session = nil
		return
	}
	if w.Stopped || !w.At.After(previous.At) {
		return
	}
	open, close, ok := exchangecalendar.RegularWindow(w.At)
	if !ok || w.At.Before(open) || !w.At.Before(close) {
		return
	}
	s := domain.BookReviewSession{Date: open.Format(time.DateOnly)}
	if previous.Session != nil && previous.Session.Date == s.Date {
		s = *previous.Session
	}
	s.Missed += missedBookReviews(s, open, w.At, w.IntervalMillis)
	s.LastReviewAt = w.At
	if w.ErrorCode != "" {
		s.Failed++
		s.LastFailureAt = w.At
	} else {
		s.Successful++
		s.LastSuccessAt = w.At
	}
	w.Session = &s
}

// Include a trailing outage without persisting it twice on the next write.
// Keep the last session visible through the weekend and before the next open.
func bookSessionAt(w domain.WorkerHealth, at time.Time) *domain.BookReviewSession {
	open, close, ok := exchangecalendar.RegularWindow(at)
	if !ok || at.Before(open) {
		if w.Session == nil {
			return nil
		}
		d, err := time.Parse(time.DateOnly, w.Session.Date)
		if err != nil {
			return nil
		}
		open, close, ok = exchangecalendar.RegularWindow(d.Add(16 * time.Hour))
		if !ok || at.Before(open) {
			return nil
		}
	}
	// A new installation after the closing bell has no evidence about the
	// preceding session. Never project today's counts back onto old records.
	if w.Session == nil && !at.Before(close) {
		return nil
	}
	s := domain.BookReviewSession{Date: open.Format(time.DateOnly)}
	if w.Session != nil && w.Session.Date == s.Date {
		s = *w.Session
	}
	if at.After(close) {
		at = close
	}
	s.Missed += missedBookReviews(s, open, at, w.IntervalMillis)
	return &s
}
