package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// Read-only views of the Kalshi records for the terminal app. Kalshi totals
// live only here: nothing below feeds a stock portfolio or the SPY comparison.

const kalshiViewDefaultLimit, kalshiViewMaxLimit = 500, 5000

// KalshiMarketReader lists the newest stored record of every market.
type KalshiMarketReader interface {
	KalshiMarketsAsOf(context.Context, time.Time) ([]storage.KalshiMarket, error)
}

// KalshiMarketView is one collected market without its raw venue response.
type KalshiMarketView struct {
	Ticker           string    `json:"ticker"`
	SeriesTicker     string    `json:"series_ticker"`
	EventTicker      string    `json:"event_ticker"`
	Title            string    `json:"title"`
	Status           string    `json:"status"`
	CloseTime        string    `json:"close_time"`
	ExpirationTime   string    `json:"expiration_time"`
	ResolutionSource string    `json:"resolution_source,omitempty"`
	ObservedAt       time.Time `json:"observed_at"`
	SHA256           string    `json:"sha256"`
}

// KalshiMarkets is the reply of GET /v1/kalshi/markets.
type KalshiMarkets struct {
	Total   int                `json:"total"`
	Markets []KalshiMarketView `json:"markets"`
}

// KalshiForecastView is one stored weather forecast and, once Kalshi settled
// the market, its outcome and Brier score.
type KalshiForecastView struct {
	ID           string     `json:"id"`
	MarketTicker string     `json:"market_ticker"`
	ModelVersion string     `json:"model_version"`
	AsOf         time.Time  `json:"as_of"`
	CloseTime    time.Time  `json:"close_time"`
	RecordedAt   time.Time  `json:"recorded_at"`
	Probability  float64    `json:"probability"`
	Settled      bool       `json:"settled"`
	Yes          *bool      `json:"yes,omitempty"`
	SettledAt    *time.Time `json:"settled_at,omitempty"`
	Brier        *float64   `json:"brier,omitempty"`
}

// KalshiForecasts is the reply of GET /v1/kalshi/forecasts.
type KalshiForecasts struct {
	Total     int                  `json:"total"`
	Forecasts []KalshiForecastView `json:"forecasts"`
}

// KalshiIntentView is a resting maker quote or taker intent.
type KalshiIntentView struct {
	ID             string    `json:"id"`
	MarketTicker   string    `json:"market_ticker"`
	Side           string    `json:"side"`
	Action         string    `json:"action"`
	Limit          string    `json:"limit"`
	Contracts      int64     `json:"contracts"`
	PostOnly       bool      `json:"post_only"`
	Active         bool      `json:"active"`
	At             time.Time `json:"at"`
	ExpiresAt      time.Time `json:"expires_at"`
	ReservedMicros int64     `json:"reserved_micros"`
	ModelVersion   string    `json:"model_version,omitempty"`
}

// KalshiFillView is one taker fill.
type KalshiFillView struct {
	OrderID      string    `json:"order_id"`
	MarketTicker string    `json:"market_ticker"`
	Side         string    `json:"side"`
	Action       string    `json:"action"`
	Contracts    int64     `json:"contracts"`
	PriceMicros  int64     `json:"price_micros"`
	FeeMicros    int64     `json:"fee_micros"`
	At           time.Time `json:"at"`
}

// KalshiSettlementView is Kalshi's official result applied to a sleeve.
type KalshiSettlementView struct {
	MarketTicker string    `json:"market_ticker"`
	Yes          bool      `json:"yes"`
	SettledAt    time.Time `json:"settled_at"`
	At           time.Time `json:"at"`
}

// KalshiSleeveView is one sleeve of the paper book.
type KalshiSleeveView struct {
	ID             string                 `json:"id"`
	Label          string                 `json:"label"`
	Recipe         string                 `json:"recipe,omitempty"`
	CapitalMicros  int64                  `json:"capital_micros"`
	EarnsCredit    bool                   `json:"earns_credit"`
	Credit         string                 `json:"credit"`
	CashMicros     int64                  `json:"cash_micros"`
	FeesMicros     int64                  `json:"fees_micros"`
	PayoutMicros   int64                  `json:"payout_micros"`
	ReservedMicros int64                  `json:"reserved_micros"`
	Positions      map[string]int64       `json:"positions"`
	Intents        []KalshiIntentView     `json:"intents"`
	Fills          []KalshiFillView       `json:"fills"`
	Settlements    []KalshiSettlementView `json:"settlements"`
}

// KalshiBookView is a paper book by sleeve. It is never part of a portfolio
// total or the SPY comparison.
type KalshiBookView struct {
	Kind              string             `json:"kind"`
	BookID            string             `json:"book_id"`
	Version           int64              `json:"version"`
	Paused            bool               `json:"paused"`
	IncludedInSPY     bool               `json:"included_in_spy"`
	InitialMicros     int64              `json:"initial_micros"`
	UnallocatedMicros int64              `json:"unallocated_micros"`
	Sleeves           []KalshiSleeveView `json:"sleeves"`
}

// KalshiBookReader is the storage the book view and its pause need.
type KalshiBookReader interface {
	kalshi.PaperBookStore
}

func kalshiViewLimit(r *http.Request) (int, bool) {
	limit := kalshiViewDefaultLimit
	for key, values := range r.URL.Query() {
		n, err := strconv.Atoi(values[0])
		if key != "limit" || len(values) != 1 || err != nil || n < 1 || n > kalshiViewMaxLimit {
			return 0, false
		}
		limit = n
	}
	return limit, true
}

func kalshiViewRoutes(mux *http.ServeMux, store storage.Store, clock Clock, defaultBook string) {
	if reader, ok := store.(KalshiMarketReader); ok {
		mux.HandleFunc("GET /v1/kalshi/markets", func(w http.ResponseWriter, r *http.Request) {
			limit, ok := kalshiViewLimit(r)
			if !ok {
				write(w, 400, map[string]string{"error": "only limit, 1 to 5000, is supported"})
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*10*time.Second)
			defer cancel()
			rows, err := reader.KalshiMarketsAsOf(ctx, clock.Now())
			if err != nil {
				failed(w, err)
				return
			}
			slices.SortFunc(rows, func(a, b storage.KalshiMarket) int {
				if c := b.ObservedAt.Compare(a.ObservedAt); c != 0 {
					return c
				}
				return compareStrings(a.Ticker, b.Ticker)
			})
			out := KalshiMarkets{Total: len(rows), Markets: []KalshiMarketView{}}
			for _, m := range rows[:min(limit, len(rows))] {
				out.Markets = append(out.Markets, KalshiMarketView{Ticker: m.Ticker, SeriesTicker: m.SeriesTicker, EventTicker: m.EventTicker, Title: m.Title, Status: m.Status,
					CloseTime: m.CloseTime, ExpirationTime: m.ExpirationTime, ResolutionSource: m.ResolutionSource, ObservedAt: m.ObservedAt, SHA256: m.SHA256})
			}
			write(w, 200, out)
		})
	}
	if history, ok := store.(kalshi.WeatherHistory); ok {
		mux.HandleFunc("GET /v1/kalshi/forecasts", func(w http.ResponseWriter, r *http.Request) {
			limit, ok := kalshiViewLimit(r)
			if !ok {
				write(w, 400, map[string]string{"error": "only limit, 1 to 5000, is supported"})
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*10*time.Second)
			defer cancel()
			at := clock.Now()
			predictions, err := history.KalshiWeatherPredictions(ctx, at)
			if err != nil {
				failed(w, err)
				return
			}
			settlements, err := history.KalshiWeatherSettlements(ctx, at)
			if err != nil {
				failed(w, err)
				return
			}
			write(w, 200, kalshiForecasts(predictions, settlements, limit))
		})
	}
	if books, ok := store.(KalshiBookReader); ok {
		mux.HandleFunc("GET /v1/kalshi/book", func(w http.ResponseWriter, r *http.Request) {
			id, ok := kalshiBookID(w, r, defaultBook)
			if !ok {
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*10*time.Second)
			defer cancel()
			log, err := books.KalshiBookLog(ctx, id)
			if err != nil {
				kalshiBookFailed(w, err)
				return
			}
			view, err := kalshiBookView(log)
			if err != nil {
				failed(w, err)
				return
			}
			write(w, 200, view)
		})
		for _, action := range []string{"pause", "resume"} {
			mux.HandleFunc("POST /v1/kalshi/book/"+action, func(w http.ResponseWriter, r *http.Request) {
				id, ok := kalshiBookID(w, r, defaultBook)
				if !ok {
					return
				}
				ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*10*time.Second)
				defer cancel()
				view, err := kalshiPauseBook(ctx, books, id, action == "pause", clock.Now())
				switch {
				case errors.Is(err, storage.ErrKalshiBookNotFound):
					write(w, 404, map[string]string{"error": "no such Kalshi paper book"})
				case errors.Is(err, errKalshiBookState):
					write(w, 409, map[string]string{"error": err.Error()})
				case errors.Is(err, kalshi.ErrPaperBookStale):
					write(w, 409, map[string]string{"error": "the book changed while it was saved; try again"})
				case err != nil:
					failed(w, err)
				default:
					write(w, 200, view)
				}
			})
		}
	}
}

var errKalshiBookState = errors.New("the book is already in that state")

func kalshiPauseBook(ctx context.Context, store KalshiBookReader, id string, pause bool, now time.Time) (KalshiBookView, error) {
	var err error
	for range 3 {
		var book *kalshi.PaperBook
		if book, err = kalshi.OpenPaperBook(ctx, store, id); err != nil {
			return KalshiBookView{}, err
		}
		if book.Paused() == pause {
			return KalshiBookView{}, errKalshiBookState
		}
		if pause {
			err = book.Pause(now)
		} else {
			err = book.Resume(now)
		}
		if err == nil {
			err = book.Save(ctx, store)
		}
		if errors.Is(err, kalshi.ErrPaperBookStale) {
			continue
		}
		if err != nil {
			return KalshiBookView{}, err
		}
		log, lerr := store.KalshiBookLog(ctx, id)
		if lerr != nil {
			return KalshiBookView{}, lerr
		}
		return kalshiBookView(log)
	}
	return KalshiBookView{}, err
}

// kalshiBookID takes ?book=, else the book the cycle runs.
func kalshiBookID(w http.ResponseWriter, r *http.Request, def string) (string, bool) {
	id := def
	for key, values := range r.URL.Query() {
		if key != "book" || len(values) != 1 || !kalshi.ValidTicker(values[0]) {
			write(w, 400, map[string]string{"error": "only book, a paper book ID, is supported"})
			return "", false
		}
		id = values[0]
	}
	if id == "" {
		write(w, 404, map[string]string{"error": "name a paper book with ?book=; the service runs no Kalshi cycle"})
		return "", false
	}
	return id, true
}

func kalshiBookFailed(w http.ResponseWriter, err error) {
	if errors.Is(err, storage.ErrKalshiBookNotFound) {
		write(w, 404, map[string]string{"error": "no such Kalshi paper book"})
		return
	}
	failed(w, err)
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// kalshiForecasts joins forecasts to final results, newest forecast first.
func kalshiForecasts(predictions []storage.KalshiWeatherPrediction, settlements []storage.KalshiWeatherSettlement, limit int) KalshiForecasts {
	final := map[string]storage.KalshiWeatherSettlement{}
	for _, s := range settlements {
		final[s.MarketTicker] = s
	}
	rows := slices.Clone(predictions)
	slices.SortFunc(rows, func(a, b storage.KalshiWeatherPrediction) int {
		if c := b.RecordedAt.Compare(a.RecordedAt); c != 0 {
			return c
		}
		return compareStrings(a.ID, b.ID)
	})
	out := KalshiForecasts{Total: len(rows), Forecasts: []KalshiForecastView{}}
	for _, p := range rows[:min(limit, len(rows))] {
		v := KalshiForecastView{ID: p.ID, MarketTicker: p.MarketTicker, ModelVersion: p.ModelVersion, AsOf: p.AsOf.UTC(), CloseTime: p.CloseTime.UTC(), RecordedAt: p.RecordedAt.UTC(), Probability: p.Probability}
		if s, ok := final[p.MarketTicker]; ok {
			yes, at := s.Yes, s.SettledAt.UTC()
			outcome := 0.0
			if yes {
				outcome = 1
			}
			brier := (p.Probability - outcome) * (p.Probability - outcome)
			v.Settled, v.Yes, v.SettledAt, v.Brier = true, &yes, &at, &brier
		}
		out.Forecasts = append(out.Forecasts, v)
	}
	return out
}

// kalshiBookView replays the log and lists each sleeve's records.
func kalshiBookView(log storage.KalshiBookLog) (KalshiBookView, error) {
	book, err := kalshi.LoadPaperBook(log)
	if err != nil {
		return KalshiBookView{}, err
	}
	report := book.Report()
	settled := map[string][]KalshiSettlementView{}
	for _, c := range log.Commands {
		if c.Kind != storage.KalshiBookSettlement {
			continue
		}
		var p struct {
			MarketTicker string    `json:"market_ticker"`
			Yes          bool      `json:"yes"`
			SettledAt    time.Time `json:"settled_at"`
			At           time.Time `json:"at"`
		}
		if err := json.Unmarshal(c.Payload, &p); err != nil {
			return KalshiBookView{}, err
		}
		settled[c.Sleeve] = append(settled[c.Sleeve], KalshiSettlementView{MarketTicker: p.MarketTicker, Yes: p.Yes, SettledAt: p.SettledAt.UTC(), At: p.At.UTC()})
	}
	out := KalshiBookView{Kind: report.Kind, BookID: report.BookID, Version: report.Version, Paused: report.Paused, IncludedInSPY: false,
		InitialMicros: report.InitialMicros, UnallocatedMicros: report.UnallocatedMicros, Sleeves: []KalshiSleeveView{}}
	for _, s := range report.Sleeves {
		n := s.Report
		v := KalshiSleeveView{ID: s.ID, Label: s.Label, Recipe: s.Recipe, CapitalMicros: s.CapitalMicros, EarnsCredit: s.EarnsCredit, Credit: s.Credit,
			CashMicros: n.CashMicros, FeesMicros: n.FeesMicros, PayoutMicros: n.PayoutMicros, ReservedMicros: n.ReservedMicros, Positions: map[string]int64{},
			Intents: []KalshiIntentView{}, Fills: []KalshiFillView{}, Settlements: settled[s.ID]}
		if v.Settlements == nil {
			v.Settlements = []KalshiSettlementView{}
		}
		for k, n := range n.Positions {
			v.Positions[k] = n
		}
		for _, q := range n.MakerOrders {
			o := q.Order
			v.Intents = append(v.Intents, KalshiIntentView{ID: o.ID, MarketTicker: o.MarketTicker, Side: o.Side, Action: o.Action, Limit: o.Limit, Contracts: o.Contracts, PostOnly: q.PostOnly,
				Active: q.Active, At: o.At.UTC(), ExpiresAt: q.ExpiresAt.UTC(), ReservedMicros: q.ReservedMicros, ModelVersion: q.ModelVersion})
		}
		for _, f := range n.Fills {
			v.Fills = append(v.Fills, KalshiFillView{OrderID: f.OrderID, MarketTicker: f.MarketTicker, Side: f.Side, Action: f.Action, Contracts: f.Contracts, PriceMicros: f.PriceMicros, FeeMicros: f.FeeMicros, At: f.At.UTC()})
		}
		out.Sleeves = append(out.Sleeves, v)
	}
	return out, nil
}
