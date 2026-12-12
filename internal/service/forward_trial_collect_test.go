package service

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial/admit"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func TestTrialsInCycleTakesStartedAndRunningTrials(t *testing.T) {
	at := time.Date(2027, 3, 1, 15, 0, 0, 0, time.UTC)
	trial := func(id string, start, deadline time.Time) forwardtrial.Trial {
		return forwardtrial.Trial{ID: id, BookID: "trial-book", SleeveID: "s-" + id, WindowStart: start, OutcomeDeadline: deadline}
	}
	day := 24 * time.Hour
	trials := []forwardtrial.Trial{
		trial("later", at.Add(day), at.Add(300*day)),
		trial("running", at.Add(-day), at.Add(300*day)),
		trial("opens-now", at, at.Add(300*day)),
		trial("done", at.Add(-300*day), at.Add(-day)),
		trial("closing", at.Add(-300*day), at.Add(-day)),
		{ID: "other", BookID: "other-book", SleeveID: "s-other", WindowStart: at.Add(-day), OutcomeDeadline: at.Add(day)},
	}
	got := TrialsInCycle(trials, "trial-book", map[string]bool{"s-closing": true}, at)
	var ids []string
	for _, t := range got {
		ids = append(ids, t.ID)
	}
	// Sorted by sleeve; a trial past its outcome stays only while its sleeve
	// still holds something.
	if !slices.Equal(ids, []string{"closing", "opens-now", "running"}) {
		t.Fatal(ids)
	}
}

// TestTrialCycleRunsEverySleeveOnItsOwnStocks admits three leads, one
// trading two stocks, and runs one assembled cycle through the incubation
// runner on a balance-funded book.
func TestTrialCycleRunsEverySleeveOnItsOwnStocks(t *testing.T) {
	ctx := context.Background()
	m, err := storage.NewMemoryWithQualificationEvaluator(EvaluateQualificationCollection)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	// The test broker answers as account paper-fixture.
	cfg := account.DefaultCappedConfig("trial-book", "paper-fixture", account.Cash, now.Add(-time.Hour))
	cfg.FundingMode, cfg.OpeningCash, cfg.DepositAmount, cfg.EveryWeeks = account.BalanceFunded, "100000", "0", 0
	if _, err = m.CreateCappedBook(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	noteAt := now.Add(-48 * time.Hour)
	recordLead(t, m, "LEE", []string{"LEE"}, 21, 0.6, noteAt)
	recordLead(t, m, "GCI", []string{"GCI", "NWSA"}, 22, 0.9, noteAt.Add(time.Hour))
	recordLead(t, m, "ABC", []string{"ABC"}, 23, 0.5, noteAt.Add(2*time.Hour))
	start := now.Add(2 * time.Minute)
	if _, _, err = AdmitForwardTrials(ctx, m, "trial-book", start, strings.Repeat("c", 64), nil); err != nil {
		t.Fatal(err)
	}
	all, err := m.ForwardTrials(ctx)
	if err != nil {
		t.Fatal(err)
	}
	decided := start.Add(time.Minute)
	execution := decided.Add(time.Second)
	trials := TrialsInCycle(all, "trial-book", nil, decided)
	if len(trials) != 3 || len(TrialsInCycle(all, "trial-book", nil, now)) != 0 {
		t.Fatal("trials join the cycle only once their windows open", len(trials))
	}
	symbols := TrialSymbols(trials)
	if !slices.Equal(symbols, []string{"ABC", "GCI", "LEE", "NWSA"}) {
		t.Fatal(symbols)
	}

	cal := trialTestCalendar(t, decided, 40)
	data := TrialCycleData{Calendar: cal, Bars: map[string][]storage.DailyBar{}, Quotes: map[string]account.IncubationQuote{}, Limits: map[string]string{}, Fees: map[string]string{}}
	for _, s := range symbols {
		data.Bars[s] = trialTestBars(s, cal.Sessions[:len(cal.Sessions)-1])
		data.Quotes[s] = account.IncubationQuote{Symbol: s, Bid: "99.99", Ask: "100.01", BidQuantity: "10000", AskQuantity: "10000", SourceSHA256: strings.Repeat("d", 64), EvidenceClass: "prospective_market_unqualified", OccurredAt: execution, ReceivedAt: execution}
		data.Limits[s], data.Fees[s] = "101", "1"
	}

	if _, err = AssembleTrialCycle("trial-book", trials, data, decided, execution); !errors.Is(err, account.ErrBalanceRequired) {
		t.Fatal("a trial cycle was assembled without a balance reading", err)
	}
	reading, err := allocation.NewAccountBalance("paper-fixture", "100000", strings.Repeat("f", 64), execution.Add(-10*time.Second), execution.Add(-5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	data.Balance = &reading
	if _, err = AssembleTrialCycle("trial-book", trials, data, decided, execution); err == nil {
		t.Fatal("a trial cycle was assembled without its benchmark observation")
	}
	data.Benchmark = trialTestBenchmark(t, execution)
	in, err := AssembleTrialCycle("trial-book", trials, data, decided, execution)
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Strategies) != 3 || in.Balance == nil || in.Qualification != nil || in.Benchmark == nil {
		t.Fatal(len(in.Strategies), in.Balance != nil, in.Qualification != nil, in.Benchmark != nil)
	}
	for i, entry := range in.Strategies {
		trial := trials[i]
		if entry.SleeveID != trial.SleeveID || entry.GateID != trial.GateID || entry.ForwardDeclarationID != trial.DeclarationID || entry.Expression == nil || !slices.Equal(entry.Assets, trial.Symbols) || len(entry.Bars) != len(trial.Symbols) {
			t.Fatal("sleeve is not bound to its own trial", entry.SleeveID, trial.ID)
		}
		for s := range entry.Bars {
			if !slices.Contains(trial.Symbols, s) {
				t.Fatal("a sleeve reads another trial's stock", entry.SleeveID, s)
			}
		}
	}
	missing := data
	missing.Quotes = map[string]account.IncubationQuote{"LEE": data.Quotes["LEE"]}
	if _, err = AssembleTrialCycle("trial-book", trials, missing, decided, execution); err == nil {
		t.Fatal("a trial without quotes for all its stocks joined the cycle")
	}
	closed := data
	closed.Calendar = &IncubationCalendar{From: cal.From, Through: cal.Through, SourceSHA256: cal.SourceSHA256, ObservedAt: cal.ObservedAt, Sessions: cal.Sessions[:len(cal.Sessions)-1]}
	if _, err = AssembleTrialCycle("trial-book", trials, closed, decided, execution); err == nil {
		t.Fatal("a cycle outside the session was assembled")
	}

	req, err := IncubationRequestFromInput(in)
	if err != nil {
		t.Fatal(err)
	}
	b := &incubationTestBroker{orders: map[string]alpaca.PaperOrder{}}
	r := IncubationRunner{Store: m, Broker: b, BookID: "trial-book", now: func() time.Time { return execution }}
	r.Safety = startIncubationTestSafetyWithPolicy(t, r, execution.Add(-time.Second), IncubationSafetyPolicy{Symbols: symbols, MaximumHolding: 90 * 24 * time.Hour, Fees: data.Fees})
	out, err := r.Run(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Distribution.Sleeves) != 3 {
		t.Fatal(out.Distribution.Sleeves)
	}
	limit := big.NewRat(1000, 1)
	for _, s := range out.Distribution.Sleeves {
		budget, _ := new(big.Rat).SetString(s.Budget)
		if budget == nil || budget.Sign() <= 0 || budget.Cmp(limit) > 0 {
			t.Fatal("each trial gets at most 1% of the balance", s)
		}
	}
	state, err := m.CappedBook(ctx, "trial-book")
	if err != nil {
		t.Fatal(err)
	}
	active, err := account.ActiveSleeves(state)
	if err != nil || len(active) != 3 || b.posts != 4 {
		t.Fatal("every sleeve should hold an open order for each of its stocks", active, b.posts, err)
	}
	owners := map[string][]string{}
	for _, trial := range trials {
		owners[trial.SleeveID] = trial.Symbols
	}
	orders := 0
	for _, e := range state.Events {
		if e.Order != nil {
			orders++
			if !slices.Contains(owners[e.Order.SleeveID], e.Order.Symbol) || e.Order.Side != "buy" {
				t.Fatal("a sleeve ordered a stock its trial does not trade", e.Order.SleeveID, e.Order.Symbol)
			}
		}
	}
	if orders != 4 {
		t.Fatal("expected one buy per trial stock", orders)
	}

	// The route reads each trial's record from its own sleeve.
	mux := http.NewServeMux()
	forwardTrialRoutes(mux, m)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/forward-trials", nil))
	var listing ForwardTrialListing
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &listing) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	book := listing.Books["trial-book"]
	if book.Unavailable != "" || len(book.Sleeves) != 3 {
		t.Fatal(book)
	}
	for _, trial := range trials {
		r := book.Sleeves[trial.SleeveID]
		if r.Cycles != 1 || r.Orders != len(trial.Symbols) || r.OpenOrders != len(trial.Symbols) || r.Fills != 0 || len(r.Holdings) != 0 || r.Target == nil || r.Allocation == nil || !r.LastCycle.Equal(execution) {
			t.Fatal("sleeve record", trial.SleeveID, r)
		}
	}
}

// trialTestCalendar is n whole New York sessions before at's day, and a
// session spanning at's day that is still open at at.
func trialTestCalendar(t *testing.T, at time.Time, n int) *IncubationCalendar {
	t.Helper()
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	local := at.In(zone)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone)
	cal := &IncubationCalendar{SourceSHA256: strings.Repeat("e", 64), ObservedAt: at.Add(-time.Second)}
	for i := n; i >= 1; i-- {
		day := today.AddDate(0, 0, -i)
		open := day.Add(9*time.Hour + 30*time.Minute)
		cal.Sessions = append(cal.Sessions, alpaca.Session{Date: day.Format(time.DateOnly), OpenAt: open, CloseAt: open.Add(6*time.Hour + 30*time.Minute)})
	}
	cal.Sessions = append(cal.Sessions, alpaca.Session{Date: today.Format(time.DateOnly), OpenAt: today.Add(time.Second), CloseAt: today.AddDate(0, 0, 1).Add(-time.Second)})
	cal.From, cal.Through = cal.Sessions[0].Date, today.AddDate(0, 0, 3).Format(time.DateOnly)
	return cal
}

// trialTestBars is one bar of a rising close per session, observed after
// the session's data embargo.
func trialTestBars(symbol string, sessions []alpaca.Session) []storage.DailyBar {
	var out []storage.DailyBar
	for i, session := range sessions {
		seen := session.CloseAt.Add(alpaca.RecentSIPDelay + time.Minute)
		price := big.NewRat(int64(9000+100*i), 100).FloatString(2)
		out = append(out, storage.DailyBar{AssetID: symbol, Symbol: symbol, Date: session.Date, Open: price, High: price, Low: price, Close: price, VWAP: price, Volume: 100000, ObservedAt: seen, PublishedAt: seen, AvailableAt: seen})
	}
	return out
}

// trialTestBenchmark is a hold-SPY index observation taken at at.
func trialTestBenchmark(t *testing.T, at time.Time) *forward.BenchmarkObservation {
	t.Helper()
	b, err := admit.Benchmark()
	if err != nil {
		t.Fatal(err)
	}
	obs, err := NewBenchmarkObservation(b.StrategyID, "1.2", "contract fixture", at, at)
	if err != nil {
		t.Fatal(err)
	}
	return &obs
}
