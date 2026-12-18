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

func TestPortfolioLongshotThesisUsesRetainedConditionAndHashes(t *testing.T) {
	s := cycleStore{storage.NewMemory()}
	recorded := cycleStart.Add(-time.Minute)
	ticker := "KXHIGHCHI-E1-B1"
	market := longshotMarket(ticker, "KXHIGHCHI-E1", longshotSeries, cycleStart.Add(6*time.Hour), recorded)
	series := `{"series":{"ticker":"KXHIGHCHI","category":"Climate and Weather","fee_type":"quadratic","fee_multiplier":1,"settlement_sources":[{"name":"NWS","url":"https://www.weather.gov/"}]}}`
	market.SeriesTicker, market.SeriesOriginal, market.SeriesSHA256 = "KXHIGHCHI", series, simHash(series)
	bookRow := longshotBook(ticker, longshotLevels, recorded.Add(time.Minute))
	if _, err := s.RecordKalshiData(context.Background(), []storage.KalshiMarket{market}, []storage.KalshiOrderBook{bookRow}); err != nil {
		t.Fatal(err)
	}
	eventRaw := `{"event":{"event_ticker":"KXHIGHCHI-E1","series_ticker":"KXHIGHCHI","mutually_exclusive":true,"fee_type_override":null,"fee_multiplier_override":null}}`
	event, err := NewSnapshotEvent(EventObservation{Ticker: "KXHIGHCHI-E1", Original: eventRaw, SHA256: simHash(eventRaw), ObservedAt: recorded.Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	eventRow, err := event.StorageRecord()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.RecordKalshiEvents(context.Background(), []storage.KalshiEvent{eventRow}); err != nil {
		t.Fatal(err)
	}
	book := newPaperBook(t, s.Memory, 100*dollarMicros)
	if err = book.OpenSleeve("portfolio", storage.KalshiSleevePromoted, 50*dollarMicros, cycleStart.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	intact, ok, err := PortfolioLongshotThesis(context.Background(), s, book, "portfolio", ticker, "no", cycleStart)
	if err != nil || !ok || intact.State != "intact" || intact.ID == "" || !intact.ObservedAt.Equal(bookRow.ObservedAt) || !intact.AvailableAt.Equal(cycleStart) {
		t.Fatal(intact, ok, err)
	}
	// A fresh opposite favourite is a direct contradiction. A neutral book
	// would only weaken the thesis and cannot force a sale by itself.
	flippedAt := cycleStart.Add(2 * time.Minute)
	flipped := longshotBook(ticker, `{"yes_dollars":[["0.95","40"]],"no_dollars":[["0.03","50"]]}`, flippedAt.Add(-time.Second))
	if _, err = s.RecordKalshiData(context.Background(), []storage.KalshiMarket{market}, []storage.KalshiOrderBook{flipped}); err != nil {
		t.Fatal(err)
	}
	changed, ok, err := PortfolioLongshotThesis(context.Background(), s, book, "portfolio", ticker, "no", flippedAt)
	if err != nil || !ok || changed.State != "invalidated" || changed.ID == intact.ID || !changed.ObservedAt.Equal(flipped.ObservedAt) {
		t.Fatal(changed, intact, ok, err)
	}
}
