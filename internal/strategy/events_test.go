package strategy

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
)

type eventsSource struct {
	memorySource
	news    []marketdata.NewsEvent
	filings []marketdata.FilingEvent
}

func (s *eventsSource) NewsEvents(context.Context, time.Time) ([]marketdata.NewsEvent, error) {
	return s.news, nil
}
func (s *eventsSource) FilingEvents(context.Context, time.Time) ([]marketdata.FilingEvent, error) {
	return s.filings, nil
}

func newsEvent(source, article string, rev int, avail time.Time) marketdata.NewsEvent {
	return marketdata.NewsEvent{SourceID: source, ArticleID: article, Revision: rev, PublishedAt: avail.Add(-time.Hour), AvailableAt: avail, ReceivedAt: avail, EvidenceClass: "recorded_market_unqualified", OriginalSHA256: "abc"}
}

func filingEvent(doc string, avail time.Time) marketdata.FilingEvent {
	return marketdata.FilingEvent{DocumentID: doc, PublishedAt: avail.Add(-time.Hour), AvailableAt: avail, ReceivedAt: avail, EvidenceClass: "recorded_market_unqualified", OriginalSHA256: "def"}
}

func TestEventKindsLoadOnlyWhenDeclaredAndRefuseLookAhead(t *testing.T) {
	ctx := context.Background()
	at := day(7, 22)
	src := &eventsSource{
		memorySource: memorySource{store(t)},
		news:         []marketdata.NewsEvent{newsEvent("src-a", "art-1", 1, day(6, 21))},
		filings:      []marketdata.FilingEvent{filingEvent("doc-1", day(7, 21))},
	}
	v, err := Build(ctx, spec, src, at, []string{"asset-spy"}, Book{})
	if err != nil || len(v.NewsEvents()) != 0 || len(v.FilingEvents()) != 0 {
		t.Fatal("undeclared events loaded", err)
	}
	s := spec
	s.Data = []string{KindDailyBars, KindNewsEvents, KindFilingEvents}
	if v, err = Build(ctx, s, src, at, []string{"asset-spy"}, Book{}); err != nil {
		t.Fatal(err)
	}
	if len(v.NewsEvents()) != 1 || v.NewsEvents()[0].ArticleID != "art-1" || len(v.FilingEvents()) != 1 {
		t.Fatalf("events = %+v %+v", v.NewsEvents(), v.FilingEvents())
	}
	got := v.NewsEvents()
	got[0].ArticleID = "edited"
	if v.NewsEvents()[0].ArticleID != "art-1" {
		t.Fatal("mutable news events")
	}

	// Look-ahead, unbound, and unordered sets refuse; future is ErrFutureData.
	for name, mutate := range map[string]func(*eventsSource){
		"future news":    func(s *eventsSource) { s.news[0].AvailableAt = at.Add(time.Second) },
		"unbound news":   func(s *eventsSource) { s.news[0].OriginalSHA256 = "" },
		"future filing":  func(s *eventsSource) { s.filings[0].AvailableAt = at.Add(time.Second) },
		"unbound filing": func(s *eventsSource) { s.filings[0].DocumentID = "" },
	} {
		bad := &eventsSource{memorySource: memorySource{store(t)}, news: append([]marketdata.NewsEvent{}, src.news...), filings: append([]marketdata.FilingEvent{}, src.filings...)}
		mutate(bad)
		if _, err := Build(ctx, s, bad, at, []string{"asset-spy"}, Book{}); err == nil {
			t.Errorf("%s: built", name)
		} else if name == "future news" || name == "future filing" {
			if !errors.Is(err, ErrFutureData) {
				t.Errorf("%s: err = %v, want ErrFutureData", name, err)
			}
		}
	}
	// Missing capability refuses.
	if _, err := Build(ctx, s, memorySource{store(t)}, at, []string{"asset-spy"}, Book{}); err == nil {
		t.Fatal("built without event-capable source")
	}
	// Unordered news refuses.
	reversed := &eventsSource{memorySource: memorySource{store(t)}, news: []marketdata.NewsEvent{newsEvent("src-a", "art-2", 1, day(7, 21)), newsEvent("src-a", "art-1", 1, day(6, 21))}, filings: src.filings}
	if _, err := Build(ctx, s, reversed, at, []string{"asset-spy"}, Book{}); err == nil {
		t.Fatal("unordered news built")
	}
}
