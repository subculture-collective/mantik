package backtest

import (
	"context"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func gateNews(source, article string, rev int, avail time.Time) marketdata.NewsEvent {
	return marketdata.NewsEvent{SourceID: source, ArticleID: article, Revision: rev, PublishedAt: avail.Add(-time.Hour), AvailableAt: avail, ReceivedAt: avail, EvidenceClass: "recorded_market_unqualified", OriginalSHA256: "abc"}
}

func gateFiling(doc string, avail time.Time) marketdata.FilingEvent {
	return marketdata.FilingEvent{DocumentID: doc, PublishedAt: avail.Add(-time.Hour), AvailableAt: avail, ReceivedAt: avail, EvidenceClass: "recorded_market_unqualified", OriginalSHA256: "def"}
}

// TestGateEventsBindAndRefuse covers Epic L #264 gate plumbing: retained
// news/filing sets validate at preparation, count in evidence, bind into
// the digest only when present, and serve known-at filtered.
func TestGateEventsBindAndRefuse(t *testing.T) {
	g, retained, pages, rates := pooledFixture(t, 300, .003)
	avail := time.Date(2023, 7, 3, 1, 0, 0, 0, time.UTC)
	g.NewsEvents = []marketdata.NewsEvent{gateNews("src-a", "art-1", 1, avail)}
	g.FilingEvents = []marketdata.FilingEvent{gateFiling("doc-1", avail)}

	p, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Evidence.NewsEvents != 1 || p.Evidence.FilingEvents != 1 {
		t.Fatalf("evidence = %+v", p.Evidence)
	}
	before, err := p.Source.NewsEvents(context.Background(), avail.Add(-time.Second))
	if err != nil || len(before) != 0 {
		t.Fatalf("before avail = %+v %v", before, err)
	}
	after, err := p.Source.NewsEvents(context.Background(), avail)
	if err != nil || len(after) != 1 || after[0].ArticleID != "art-1" {
		t.Fatalf("at avail = %+v %v", after, err)
	}
	if got, err := p.Source.FilingEvents(context.Background(), avail); err != nil || len(got) != 1 {
		t.Fatalf("filings = %+v %v", got, err)
	}

	// Unbound and unordered sets are refused at preparation.
	g.NewsEvents[0].OriginalSHA256 = ""
	if _, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil); err == nil || !strings.Contains(err.Error(), "unbound") {
		t.Fatalf("unbound news err = %v", err)
	}
	g.NewsEvents = []marketdata.NewsEvent{gateNews("src-a", "art-1", 1, avail)}
	g.FilingEvents = []marketdata.FilingEvent{gateFiling("doc-2", avail.Add(time.Hour)), gateFiling("doc-1", avail)}
	if _, err := PrepareWalkForwardGate(context.Background(), g, retained, pages, rates, map[string][]storage.TiingoDaily{}, nil); err == nil {
		t.Fatal("unordered filings accepted")
	}
}
