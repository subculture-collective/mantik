package marketdata

import (
	"context"
	"slices"
	"time"
)

// NewsEvent is one retained news recording normalised for strategy reads
// (#264): source identity travels with the event, ties are by
// (AvailableAt, SourceID, ArticleID, Revision). AvailableAt is the causal
// clock: a strategy may use the event only at decision times at or after
// it.
type NewsEvent struct {
	SourceID       string    `json:"source_id"`
	ArticleID      string    `json:"article_id"`
	Revision       int       `json:"revision"`
	Kind           string    `json:"kind,omitempty"`
	Publisher      string    `json:"publisher,omitempty"`
	PublishedAt    time.Time `json:"published_at"`
	AvailableAt    time.Time `json:"available_at"`
	ReceivedAt     time.Time `json:"received_at"`
	EvidenceClass  string    `json:"evidence_class"`
	OriginalSHA256 string    `json:"original_sha256"`
}

// NewsKnownAt returns the retained news events known at `at`, in causal
// order. The set is operator-supplied gate input data, like earnings dates.
func NewsKnownAt(events []NewsEvent, at time.Time) []NewsEvent {
	out := []NewsEvent{}
	for _, e := range events {
		if !e.AvailableAt.After(at) {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b NewsEvent) int {
		if !a.AvailableAt.Equal(b.AvailableAt) {
			if a.AvailableAt.Before(b.AvailableAt) {
				return -1
			}
			return 1
		}
		if a.SourceID != b.SourceID {
			if a.SourceID < b.SourceID {
				return -1
			}
			return 1
		}
		if a.ArticleID != b.ArticleID {
			if a.ArticleID < b.ArticleID {
				return -1
			}
			return 1
		}
		if a.Revision != b.Revision {
			if a.Revision < b.Revision {
				return -1
			}
			return 1
		}
		return 0
	})
	return out
}

// FilingEvent is one retained issuer-document filing normalised for
// strategy reads (#264): the document identity and its availability clock.
type FilingEvent struct {
	DocumentID     string    `json:"document_id"`
	SourceID       string    `json:"source_id,omitempty"`
	Form           string    `json:"form,omitempty"`
	PublishedAt    time.Time `json:"published_at"`
	AvailableAt    time.Time `json:"available_at"`
	ReceivedAt     time.Time `json:"received_at"`
	EvidenceClass  string    `json:"evidence_class"`
	OriginalSHA256 string    `json:"original_sha256"`
}

// FilingsKnownAt returns the retained filing events known at `at`, in
// causal order.
func FilingsKnownAt(events []FilingEvent, at time.Time) []FilingEvent {
	out := []FilingEvent{}
	for _, e := range events {
		if !e.AvailableAt.After(at) {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b FilingEvent) int {
		if !a.AvailableAt.Equal(b.AvailableAt) {
			if a.AvailableAt.Before(b.AvailableAt) {
				return -1
			}
			return 1
		}
		if a.DocumentID != b.DocumentID {
			if a.DocumentID < b.DocumentID {
				return -1
			}
			return 1
		}
		return 0
	})
	return out
}

// EventSetSource adapts retained news/filing sets to the strategy event
// source shapes without importing the strategy package.
type EventSetSource struct {
	News    []NewsEvent
	Filings []FilingEvent
}

// NewsEvents returns the set's news known at `at`.
func (s EventSetSource) NewsEvents(_ context.Context, at time.Time) ([]NewsEvent, error) {
	return NewsKnownAt(s.News, at), nil
}

// FilingEvents returns the set's filings known at `at`.
func (s EventSetSource) FilingEvents(_ context.Context, at time.Time) ([]FilingEvent, error) {
	return FilingsKnownAt(s.Filings, at), nil
}
