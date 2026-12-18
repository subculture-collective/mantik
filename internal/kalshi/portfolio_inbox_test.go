package kalshi

import (
	"context"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func TestPortfolioLongshotUsesFreshPromotedSleeve(t *testing.T) {
	s := cycleStore{storage.NewMemory()}
	recorded := cycleStart.Add(-time.Minute)
	ticker := "KXHIGHCHI-E1-B1"
	market := longshotMarket(ticker, "KXHIGHCHI-E1", longshotSeries, cycleStart.Add(6*time.Hour), recorded)
	series := `{"series":{"ticker":"KXHIGHCHI","category":"Climate and Weather","fee_type":"quadratic","fee_multiplier":1,"settlement_sources":[{"name":"NWS","url":"https://www.weather.gov/"}]}}`
	market.SeriesTicker, market.SeriesOriginal, market.SeriesSHA256 = "KXHIGHCHI", series, simHash(series)
	if _, err := s.RecordKalshiData(context.Background(), []storage.KalshiMarket{market}, []storage.KalshiOrderBook{longshotBook(ticker, longshotLevels, recorded.Add(time.Minute))}); err != nil {
		t.Fatal(err)
	}
	eventRaw := `{"event":{"event_ticker":"KXHIGHCHI-E1","series_ticker":"KXHIGHCHI","mutually_exclusive":true,"fee_type_override":null,"fee_multiplier_override":null}}`
	event, err := NewSnapshotEvent(EventObservation{Ticker: "KXHIGHCHI-E1", Original: eventRaw, SHA256: simHash(eventRaw), ObservedAt: recorded.Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	record, err := event.StorageRecord()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordKalshiEvents(context.Background(), []storage.KalshiEvent{record}); err != nil {
		t.Fatal(err)
	}
	book := newPaperBook(t, s.Memory, 100*dollarMicros)
	if err := book.OpenSleeve("portfolio", storage.KalshiSleevePromoted, 50*dollarMicros, cycleStart.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := book.Save(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	loaded, err := OpenPaperBook(context.Background(), s, "kalshi-paper")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := PortfolioLongshot(context.Background(), s, loaded, "portfolio", cycleStart)
	if err != nil || len(rows) != 1 || rows[0].RecipeID == "" || len(rows[0].Decision.Intents) != 1 || !rows[0].Decision.Intents[0].PostOnly {
		t.Fatal(rows, err)
	}

	// The caller records post-only decisions for a replayable explicit deferral.
	// Stale sources and a non-portfolio sleeve cannot become a signal.
	rows, err = PortfolioLongshot(context.Background(), s, loaded, "missing", cycleStart)
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	rows, err = PortfolioLongshot(context.Background(), s, loaded, "portfolio", cycleStart.Add(16*time.Minute))
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}
