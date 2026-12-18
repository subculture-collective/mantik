package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

type kalshiRouteFixture struct {
	*cycleStore
	b        PortfolioBinding
	at       time.Time
	review   KalshiEntryReview
	funding  KalshiFunding
	approval string
}

func newKalshiRoute(t *testing.T, mode string) *kalshiRouteFixture {
	t.Helper()
	m, b, at := portfolioFixture(t)
	s := &cycleStore{Memory: m}
	recordLongshotMarket(t, s, at)
	r := routeReview(t, s, b, at, mode, 75_000_000)
	f, err := PrepareKalshiEntry(t.Context(), s, b, r, at)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := f.ApprovalSHA256()
	if err != nil {
		t.Fatal(err)
	}
	return &kalshiRouteFixture{s, b, at, r, f, hash}
}

func routeReview(t *testing.T, s KalshiRouteStore, b PortfolioBinding, at time.Time, mode string, cash int64) KalshiEntryReview {
	t.Helper()
	ctx := t.Context()
	params := kalshi.DefaultLongshotParameters()
	params.Execution, params.MaxContracts = mode, 4
	recipe, err := kalshi.NewLongshotRecipe(params, kalshi.RecipeScope{Series: []string{"KXHIGHNY"}}, kalshi.DefaultLongshotSafety(), kalshi.ProspectiveKalshiEventEvaluation())
	if err != nil {
		t.Fatal(err)
	}
	markets, err := s.KalshiMarketsAsOf(ctx, at)
	if err != nil {
		t.Fatal(err)
	}
	market := markets[0]
	books, err := s.KalshiBooksAsOf(ctx, market.Ticker, at)
	if err != nil {
		t.Fatal(err)
	}
	e, ok, err := s.KalshiEventAsOf(ctx, market.EventTicker, at)
	if err != nil || !ok {
		t.Fatal(err)
	}
	event, err := kalshi.NewSnapshotEvent(kalshi.EventObservation{Ticker: e.EventTicker, Original: e.Original, SHA256: e.SHA256, ObservedAt: e.ObservedAt})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := kalshi.RunRecipe(recipe, kalshi.RecipeSnapshot{AsOf: at, Markets: markets, Books: books, Events: []kalshi.SnapshotEvent{event}, Sleeve: kalshi.SleeveState{CashMicros: cash}})
	if err != nil || len(rows) != 1 || len(rows[0].Intents) != 1 {
		t.Fatal(rows, err)
	}
	terms := ShadowTerms{ExpiresAt: at.Add(10 * time.Second), MaxQuoteAge: 2 * time.Minute, MaxEvidenceAge: time.Minute, MinPriceMicros: 950000, Plan: tp.Plan{ThesisID: "test", InvalidateAtMicros: 900000, ExitBy: at.Add(time.Hour)}}
	signal, err := ShadowKalshi(recipe.Spec(), rows[0], terms)
	if err != nil {
		t.Fatal(err)
	}
	o := signal.Opportunity()
	r := KalshiEntryReview{Recipe: recipe, Decision: rows[0], Terms: terms,
		Cost: ShadowCost{Observation: tp.Observation{ID: "fee", ObservedAt: at, AvailableAt: at}, SourceID: o.ID, QuoteID: books[0].SHA256, Basis: "test", NetEdgeBPS: 10, FeeBoundMicros: rows[0].Intents[0].FeeBoundMicros},
		Plan: pr.Plan{Version: "v1", Market: pr.Market{Venue: "kalshi", Instrument: market.Ticker, Side: "no"}, ThesisID: "test", StopMicros: 900000, ExitBy: terms.Plan.ExitBy, MaxSignalAge: time.Minute, MaxQuoteAge: time.Minute},
		Policy: portfolio.Policy{ID: b.PolicyVersion, Budget: b.Budget, ComparisonBasis: "test", RemainingRiskMicros: 3000000,
			Strategies: map[string]int64{"previous": 30000000, o.StrategyID: 5000000}, Instruments: map[portfolio.Instrument]portfolio.InstrumentRule{
				{Venue: portfolio.Stocks, Symbol: "TEST"}:        {LimitMicros: 30000000, Groups: []string{}},
				{Venue: portfolio.Kalshi, Symbol: market.Ticker}: {LimitMicros: 5000000, Groups: []string{}, EntryAllowed: true}}},
		Owners: map[string]portfolio.Attribution{"stock-entry": {OpportunityID: "old", StrategyID: "previous", Symbol: "TEST"}}}
	return r
}

func TestPostgresContractsKalshiPortfolioRoute(t *testing.T) {
	ctx := t.Context()
	store := qualificationPostgres(t)
	b, at := reservationFixture(t, store)
	recordLongshotMarket(t, store, at)
	r := routeReview(t, store, b, at, "taker", 1_000_000)
	f, err := PrepareKalshiEntry(ctx, store, b, r, at)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := f.ApprovalSHA256()
	if err != nil {
		t.Fatal(err)
	}
	pos, err := RouteKalshiEntry(ctx, store, b, r, at, hash, func() time.Time { return at })
	if err != nil {
		t.Fatal(err)
	}
	got := readReserved(t, store, b, at)
	if got.ReservationVersion != 2 || got.Kalshi.Version != 2 || got.Capital.Kalshi.PendingMicros != 972100 {
		t.Fatal(got)
	}
	if _, err := ReviewPaperPosition(ctx, store, pos, 1, pr.Tick{At: at}, nil); !errors.Is(err, pr.ErrIdle) {
		t.Fatal(err)
	}
	// Persist a fill, stop and sale through both journals, then reopen.
	book, err := kalshi.OpenPaperBook(ctx, store, pos.Book)
	if err != nil {
		t.Fatal(err)
	}
	m := pos.Plan.Market
	recordReductionDepth(t, store, m.Instrument, at.Add(time.Second), "0.95", 3)
	registry, err := kalshi.DefaultRecipeRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kalshi.RunCycle(ctx, store, book, kalshi.CycleOptions{Recipes: registry}, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := book.Save(ctx, store); err != nil {
		t.Fatal(err)
	}
	stop := at.Add(2 * time.Second)
	q := pr.Quote{Market: m, BidMicros: 900000, Evidence: pr.Evidence{ID: "stop", ObservedAt: stop, AvailableAt: stop}}
	h, err := ReviewPaperPosition(ctx, store, pos, 1, pr.Tick{At: stop, Bid: q}, nil)
	if err != nil || h.Records[1].Request.Quantity != 1 {
		t.Fatal(h, err)
	}
	sale := stop.Add(time.Second)
	recordReductionDepth(t, store, m.Instrument, sale, "0.90", 1)
	for range 2 {
		h, err := DeliverKalshiReductions(ctx, store, pos, sale)
		if err != nil || len(h.Records) != 3 || h.Records[2].Position.Exited != 1 || h.Records[2].Position.PendingExit != 0 {
			t.Fatal(h, err)
		}
	}
}

func (s *kalshiRouteFixture) route(t *testing.T) pr.Binding {
	t.Helper()
	pos, err := RouteKalshiEntry(t.Context(), s, s.b, s.review, s.at, s.approval, func() time.Time { return s.at })
	if err != nil {
		t.Fatal(err)
	}
	if pos != s.funding.Position || s.funding.Allocation.Status != "reduced" || pos.Decision != s.funding.Allocation.Check || pos.Decision.Proposal.Quantity.Units != 4 || pos.KalshiContracts != 3 {
		t.Fatal(pos)
	}
	s.check(t, s.at, s.funding.Allocation.CostMicros, 0)
	return pos
}

func (s *kalshiRouteFixture) check(t *testing.T, at time.Time, pending, deployed int64) {
	t.Helper()
	r, err := ReadReservedPortfolio(t.Context(), s, s.b, at)
	if err != nil {
		t.Fatal(err)
	}
	if r.Capital.Kalshi.PendingMicros != pending || r.Capital.Kalshi.DeployedMicros != deployed || r.Capital.UncommittedMicros != 69850000-pending-deployed || r.Capital.Stocks.PendingMicros != 20150000 {
		t.Fatal(r.Capital)
	}
}

func (s *kalshiRouteFixture) cycle(t *testing.T, at time.Time) kalshi.NotionalReport {
	t.Helper()
	ctx := t.Context()
	book, err := kalshi.OpenPaperBook(ctx, s, s.b.KalshiBookID)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := kalshi.DefaultRecipeRegistry()
	if err != nil {
		t.Fatal(err)
	}
	report, err := kalshi.RunCycle(ctx, s, book, kalshi.CycleOptions{Recipes: registry, MakerFills: kalshi.FillMakersFromPrints}, at)
	if err != nil || len(report.Sleeves[0].Placed) != 0 {
		t.Fatal(report, err)
	}
	if err = book.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	replay, err := kalshi.OpenPaperBook(ctx, s, s.b.KalshiBookID)
	if err != nil {
		t.Fatal(err)
	}
	r := replay.Report()
	if r.IncludedInSPY || r.Sleeves[0].Report.IncludedInSPY || len(r.Sleeves[0].Report.MakerOrders) != 1 {
		t.Fatal(r)
	}
	return r.Sleeves[0].Report
}

func (s *kalshiRouteFixture) depth(t *testing.T, price string) {
	t.Helper()
	levels := fmt.Sprintf(`{"yes_dollars":[[%q,"2"]],"no_dollars":[["0.95","40"]]}`, price)
	raw := `{"orderbook_fp":` + levels + `}`
	_, err := s.RecordKalshiData(t.Context(), nil, []storage.KalshiOrderBook{{MarketTicker: s.review.Decision.Subject, ObservedAt: s.at.Add(time.Second), Original: raw, Book: []byte(levels), SHA256: cycleHash(raw)}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestKalshiRouteTaker(t *testing.T) {
	for _, test := range []struct{ name, price, result string }{
		{"settlement", "0.03", "no"}, {"unscored", "0.03", "void"},
		{"no fill", "0.02", ""}, {"below floor", "0.07", ""}, {"fee increase", "0.03", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newKalshiRoute(t, "taker")
			pos := s.route(t)
			s.depth(t, test.price)
			if test.name == "fee increase" {
				raw := `{"event":{"event_ticker":"KXHIGHNY-26DEC15","series_ticker":"KXHIGHNY","mutually_exclusive":true,"fee_multiplier_override":5}}`
				e, err := storage.NewKalshiEvent(raw, cycleHash(raw), s.at.Add(time.Second))
				if err != nil {
					t.Fatal(err)
				}
				if _, err = s.RecordKalshiEvents(t.Context(), []storage.KalshiEvent{e}); err != nil {
					t.Fatal(err)
				}
			}
			at := s.at.Add(2 * time.Second)
			r := s.cycle(t, at)
			if test.result == "" {
				s.check(t, at, 0, 0)
				if len(r.Fills) != 0 {
					t.Fatal(r)
				}
				return
			}
			s.check(t, at, 0, 1944100)
			if len(r.Fills) != 1 || r.FeesMicros != 4100 || r.Fills[0].Maker || r.Fills[0].OrderID != pos.EntryID() {
				t.Fatal(r)
			}
			h, err := ReviewPaperPosition(t.Context(), s, pos, 1, pr.Tick{At: at}, nil)
			if err != nil || h.Records[1].Position.Entered != 2 {
				t.Fatal(h, err)
			}
			settled := s.at.Add(7 * time.Hour)
			raw := fmt.Sprintf(`{"market":{"ticker":%q,"status":"finalized","market_type":"binary","result":%q,"close_time":%q,"settlement_ts":%q}}`, s.review.Decision.Subject, test.result, s.funding.Sources.CloseTime, settled.Format(time.RFC3339))
			result, err := storage.NewKalshiResult(raw, cycleHash(raw), storage.KalshiResultSourceMarkets, settled)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.RecordKalshiResult(t.Context(), result); err != nil {
				t.Fatal(err)
			}
			if _, err = s.ApplyCappedBook(t.Context(), s.b.StockBookID, 1, account.BookCommand{ID: "mark", Kind: "risk_observe", At: settled, Marks: map[string]string{"TEST": "40"}}); err != nil {
				t.Fatal(err)
			}
			got := s.cycle(t, settled)
			if test.result == "void" {
				s.check(t, settled, 0, 1944100)
				if got.PayoutMicros != 0 {
					t.Fatal(got)
				}
				return
			}
			if got.PayoutMicros != 2000000 {
				t.Fatal(got)
			}
			s.check(t, settled, 0, 0)
		})
	}
}

func TestKalshiRouteMaker(t *testing.T) {
	for _, end := range []string{"cancel", "expire"} {
		t.Run(end, func(t *testing.T) {
			s := newKalshiRoute(t, "maker")
			pos := s.route(t)
			at := s.at.Add(2 * time.Second)
			raw := fmt.Sprintf(`{"trade_id":"print","ticker":%q,"created_time":%q,"yes_price_dollars":"0.0400","no_price_dollars":"0.9600","count_fp":"1.00","taker_side":"yes","taker_book_side":"bid","is_block_trade":false}`, s.review.Decision.Subject, s.at.Add(time.Second).Format(time.RFC3339Nano))
			print, err := storage.NewKalshiTrade(raw, "KXHIGHNY", cycleHash(raw), at)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.RecordKalshiTrades(t.Context(), []storage.KalshiTrade{print}); err != nil {
				t.Fatal(err)
			}
			r := s.cycle(t, at)
			if len(r.MakerFills) != 1 || r.MakerFills[0].Prints[0].PageSHA256 != print.PageSHA256 || r.MakerOrders[0].PortfolioApproval != s.approval || r.MakerOrders[0].RecipeOrderID != s.review.Decision.Intents[0].Order.ID {
				t.Fatal(r)
			}
			s.check(t, at, 1927200, 960000)
			h, err := ReviewPaperPosition(t.Context(), s, pos, 1, pr.Tick{At: at}, nil)
			if err != nil || h.Records[1].Position.Entered != 1 {
				t.Fatal(h, err)
			}
			if end == "cancel" {
				book, err := kalshi.OpenPaperBook(t.Context(), s, s.b.KalshiBookID)
				if err != nil {
					t.Fatal(err)
				}
				if err = book.CancelMaker(pos.Sleeve, pos.EntryID(), at); err != nil {
					t.Fatal(err)
				}
				if err = book.Save(t.Context(), s); err != nil {
					t.Fatal(err)
				}
			} else {
				at = s.review.Terms.ExpiresAt
				s.cycle(t, at)
			}
			s.check(t, at, 0, 960000)
		})
	}
}

type lostKalshiAppend struct {
	*kalshiRouteFixture
	saved bool
}

func (s lostKalshiAppend) AppendKalshiBookCommands(ctx context.Context, id string, v int64, cmds []storage.KalshiBookCommand) (int64, error) {
	if s.saved {
		if _, err := s.Memory.AppendKalshiBookCommands(ctx, id, v, cmds); err != nil {
			return 0, err
		}
	}
	return 0, errors.New("lost acknowledgement")
}

func TestKalshiRouteLostReceipt(t *testing.T) {
	for _, saved := range []bool{false, true} {
		s := newKalshiRoute(t, "maker")
		clock := func() time.Time { return s.at }
		if _, err := RouteKalshiEntry(t.Context(), lostKalshiAppend{s, saved}, s.b, s.review, s.at, s.approval, clock); err == nil {
			t.Fatal("lost receipt")
		}
		if _, err := RouteKalshiEntry(t.Context(), s, s.b, s.review, s.at, s.approval, clock); err == nil {
			t.Fatal("resubmitted")
		}
		s.check(t, s.at, s.funding.Allocation.CostMicros, 0)
		log, err := s.KalshiBookLog(t.Context(), s.b.KalshiBookID)
		if err != nil || saved && log.Version != 2 || !saved && log.Version != 1 {
			t.Fatal(log.Version, err)
		}
	}
}

func TestKalshiRouteRejectsChangedTerms(t *testing.T) {
	for _, test := range []string{"disabled", "wrong approval", "fee", "side", "limit", "close", "unfunded", "late dispatch", "new depth", "age"} {
		t.Run(test, func(t *testing.T) {
			s := newKalshiRoute(t, "taker")
			now := s.at
			switch test {
			case "disabled":
				s.approval = ""
			case "wrong approval":
				s.approval = cycleHash("other")
			case "fee":
				s.review.Cost.FeeBoundMicros--
			case "side":
				s.review.Decision.Intents[0].Order.Side = "yes"
			case "limit":
				s.review.Decision.Intents[0].Order.Limit = "0.98"
			case "close":
				s.review.Terms.Plan.ExitBy = s.at.Add(8 * time.Hour)
				s.review.Plan.ExitBy = s.review.Terms.Plan.ExitBy
			case "unfunded":
				s.review.Policy.RemainingRiskMicros = 0
			case "new depth":
				s.depth(t, "0.03")
				now = s.at.Add(time.Second)
			case "age":
				s.review.Terms.MaxQuoteAge = time.Second
			}
			calls := 0
			clock := func() time.Time {
				calls++
				if test == "late dispatch" && calls >= 4 {
					return s.review.Terms.ExpiresAt
				}
				return now
			}
			if _, err := RouteKalshiEntry(t.Context(), s, s.b, s.review, s.at, s.approval, clock); err == nil {
				t.Fatal("routed")
			}
			r := readReserved(t, s, s.b, s.review.Terms.ExpiresAt)
			if r.Kalshi.Version != 1 || r.Capital.Kalshi.PendingMicros != 0 || test == "late dispatch" && r.ReservationVersion != 2 {
				t.Fatal(r)
			}
		})
	}
}

func TestKalshiRouteConcurrentApproval(t *testing.T) {
	s := newKalshiRoute(t, "maker")
	old := http.DefaultTransport
	var requests atomic.Int64
	http.DefaultTransport = incubationTransport(func(*http.Request) (*http.Response, error) {
		requests.Add(1)
		return nil, errors.New("unexpected external request")
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	ctx := t.Context()
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := RouteKalshiEntry(ctx, s, s.b, s.review, s.at, s.approval, func() time.Time { return s.at })
			results <- err
		}()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatal(first, second)
	}
	r := readReserved(t, s, s.b, s.at)
	if r.ReservationVersion != 2 || r.Kalshi.Version != 2 || requests.Load() != 0 {
		t.Fatal(r, requests.Load())
	}
	s.check(t, s.at, s.funding.Allocation.CostMicros, 0)
}
