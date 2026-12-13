package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func briefSourceFor(t *testing.T, store storage.Store, opts ServiceOptions, at time.Time) BriefSource {
	t.Helper()
	handler := handlerWithOptions(store, "brief-token", briefClock{at}, opts)
	req := httptest.NewRequest("POST", "/v1/capped-books/brief/daily-brief-source", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer brief-token")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	var src BriefSource
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &src) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	return src
}

func TestDailyBriefShowsKalshiBookApartFromStockBook(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	s, w := newCycleFixture(t, at)
	if _, err := w.Cycle(ctx, s, at); err != nil {
		t.Fatal(err)
	}
	b := briefTestBook(t)
	if _, e := s.CreateCappedBook(ctx, b.Config); e != nil {
		t.Fatal(e)
	}
	render := func(src BriefSource) string {
		t.Helper()
		brief, err := BuildDailyBrief(src, nil)
		if err != nil {
			t.Fatal(err)
		}
		var text bytes.Buffer
		if err = RenderDailyBrief(&text, brief); err != nil {
			t.Fatal(err)
		}
		return text.String()
	}
	// Without a Kalshi cycle the brief has no Kalshi part and keeps its bytes.
	without := briefSourceFor(t, s, ServiceOptions{}, at)
	if without.Kalshi != nil || strings.Contains(render(without), "Kalshi") {
		t.Fatal("a service without a Kalshi cycle shows Kalshi")
	}
	src := briefSourceFor(t, s, ServiceOptions{KalshiCycle: w}, at)
	text := render(src)
	for _, want := range []string{"Kalshi paper book kalshi (apart from the stock book and SPY", "Kalshi sleeve rehearsal (rehearsal; none: a rehearsal sleeve earns no credit)", "0 fills", "realized after fees USD 0.000000", "Kalshi calibration daily-high-normal-v1: 0 settled", "20 needed each"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in\n%s", want, text)
		}
	}
	// The stock figures are those of a brief without the Kalshi part.
	src.Kalshi = nil
	if a, c := render(src), render(without); a != c {
		t.Fatal("the Kalshi part changed the stock figures")
	}
}

func TestDailyBriefKalshiBookMissingIsOneLine(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	s, w := newCycleFixture(t, at)
	k := BuildBriefKalshi(ctx, s, "nobook", at)
	if k.Unavailable != "kalshi_book_not_found" {
		t.Fatal(k.Unavailable)
	}
	var text bytes.Buffer
	if err := renderBriefKalshi(&text, k); err != nil || strings.Count(text.String(), "\n") != 1 || !strings.Contains(text.String(), "unavailable (kalshi_book_not_found)") {
		t.Fatal(err, text.String())
	}
	// A book with a command after the brief clock is not shown as it was.
	if _, err := w.Cycle(ctx, s, at); err != nil {
		t.Fatal(err)
	}
	if k = BuildBriefKalshi(ctx, s, "kalshi", at.Add(-2*time.Hour)); k.Unavailable != "kalshi_book_newer_than_brief_clock" {
		t.Fatal(k.Unavailable)
	}
}
