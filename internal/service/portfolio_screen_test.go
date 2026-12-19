package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type screenFixture struct {
	session alpaca.Session
	quote   alpaca.PortfolioQuote
	assets  []alpaca.PortfolioAsset
	bars    []storage.DailyBar
	batches int
}

func (f *screenFixture) PortfolioUniverse(context.Context) ([]alpaca.PortfolioAsset, error) {
	return f.assets, nil
}
func (f *screenFixture) PortfolioSession(context.Context, time.Time) (alpaca.Session, error) {
	return f.session, nil
}
func (f *screenFixture) DailyBarsAsOf(_ context.Context, id string, _ time.Time) ([]storage.DailyBar, error) {
	if id == "asset" {
		return f.bars, nil
	}
	return nil, nil
}
func (f *screenFixture) PortfolioQuotes(_ context.Context, symbols []string) ([]alpaca.PortfolioQuote, error) {
	f.batches++
	for _, s := range symbols {
		if s == f.quote.Symbol {
			return []alpaca.PortfolioQuote{f.quote}, nil
		}
	}
	return nil, nil
}

type screenClock struct{ at time.Time }

func (c screenClock) Now() time.Time                                  { return c.at }
func (c screenClock) Wait(ctx context.Context, _ time.Duration) error { return ctx.Err() }

func screenSource(t *testing.T, at time.Time, session alpaca.Session) *screenFixture {
	t.Helper()
	day, err := time.Parse(time.DateOnly, session.Date)
	if err != nil {
		t.Fatal(err)
	}
	bars := modelInput(at, 90).Bars
	for i := len(bars) - 1; i >= 0; i-- {
		var ok bool
		day, ok = exchangecalendar.At(at).Previous(day)
		if !ok {
			t.Fatal("no previous session")
		}
		bars[i].Date = day.Format(time.DateOnly)
		bars[i].PublishedAt = day.Add(21 * time.Hour)
		bars[i].ObservedAt = day.Add(22 * time.Hour)
		bars[i].AvailableAt = day.Add(22 * time.Hour)
	}
	f := &screenFixture{bars: bars, session: session, quote: alpaca.PortfolioQuote{Symbol: "TEST", ObservedAt: at.Add(-time.Second), ReceivedAt: at, SHA256: "batch", BidCents: 1979, AskCents: 1980, BidSize: 2, AskSize: 2}}
	for i := range 301 {
		f.assets = append(f.assets, alpaca.PortfolioAsset{ID: fmt.Sprint(i), Symbol: fmt.Sprintf("Z%d", i)})
	}
	f.assets = append(f.assets, alpaca.PortfolioAsset{ID: "asset", Symbol: "TEST", Fractionable: true})
	return f
}

type screenBookStore struct {
	*cycleStore
	shared bool
}

func (s screenBookStore) CreateCappedBook(ctx context.Context, c account.CappedConfig) (account.CappedState, error) {
	if !s.shared {
		return s.Memory.CreateCappedBook(ctx, c)
	}
	c.OpeningCash = "75"
	return sharedFixtureStore{s.Memory}.CreateCappedBook(ctx, c)
}

func TestPortfolioScreenPaperLifecycle(t *testing.T) {
	for _, mode := range []string{"funded", "shared", "managed", "stressed", "managed session", "changed quote", "no approval"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			stressed := mode == "stressed"
			managed := mode == "managed" || mode == "managed session" || stressed
			store := screenBookStore{&cycleStore{Memory: storage.NewMemory()}, mode == "shared" || managed}
			qty, cash := "0.200000000", "396"
			if store.shared {
				qty, cash = "0.189390000", "10000"
			}
			equity := "396"
			if mode == "managed" {
				qty, equity = "0.252525000", "10000"
			}
			if stressed {
				qty, equity = "2.525250000", "10000"
			}
			var posts atomic.Int32
			fixture := stockFixtureWithBroker(t, store, func(f *stockFixture, w http.ResponseWriter, r *http.Request) bool {
				switch r.URL.Path {
				case "/v2/account":
					_, _ = fmt.Fprintf(w, `{"id":%q,"status":"ACTIVE","currency":"USD","multiplier":"4","equity":%q,"cash":%q,"buying_power":"1584","effective_buying_power":"1584","non_marginable_buying_power":%q,"account_blocked":false,"trading_blocked":false,"trade_suspended_by_user":false}`, f.Binding.BrokerAccountID, equity, cash, cash)
				case "/v2/positions":
					_, _ = w.Write([]byte("[]"))
				case "/v2/orders", "/v2/orders:by_client_order_id":
					if r.URL.Query().Get("status") == "open" {
						_, _ = w.Write([]byte("[]"))
						return true
					}
					id := r.URL.Query().Get("client_order_id")
					if r.Method == http.MethodPost {
						var order alpaca.StockOrder
						if json.NewDecoder(r.Body).Decode(&order) != nil || order.Side != "buy" || order.Symbol != "TEST" || order.Qty != qty || order.LimitPrice != "19.800000" {
							t.Error("wrong order", order)
						}
						id = order.ClientOrderID
						posts.Add(1)
					}
					_, _ = fmt.Fprintf(w, `{"id":"venue","client_order_id":%q,"symbol":"TEST","qty":%q,"side":"buy","type":"limit","time_in_force":"day","limit_price":"19.80","filled_qty":"0","status":"new"}`, id, qty)
				default:
					return false
				}
				return true
			})
			at, b := fixture.now, fixture.Binding
			src := screenSource(t, at, fixture.review.Session)
			c := DefaultPortfolioModelConfig()
			c.FeeBPS = 0
			id := c.StrategyID()
			policy := fixture.review.Policy
			policy.Strategies = map[string]int64{id: 5_000_000}
			policy.Instruments = nil
			s := PortfolioSchedule{Binding: b, Policy: policy, Start: at.Add(-time.Hour), End: at.Add(10 * 24 * time.Hour), Interval: 10 * time.Second, AutoDispatch: true, Protect: true, Reevaluate: true, Recurrence: &PortfolioRecurrence{Stock: true}, Screen: &PortfolioScreen{Models: []PortfolioModelConfig{c}, StockLimitMicros: 10_000_000}, Sizing: &PortfolioSizing{StockGroup: "stocks", StockStrategies: []string{id}, EquityBPS: 100, CashBPS: 10000, StrategyBPS: 10000, InstrumentBPS: 10000}}
			if managed {
				s.Managed = managedFixture()
				s.Managed.LossLimitsOnly = mode == "managed" || stressed
				if s.Managed.LossLimitsOnly {
					child, err := store.CappedBook(ctx, b.StockBookID)
					if err != nil {
						t.Fatal(err)
					}
					flow, err := account.SharedAllocation(child.Config, 700_000_000, at.Add(-time.Minute))
					if err != nil {
						t.Fatal(err)
					}
					if _, err = store.ApplyCappedBook(ctx, b.StockBookID, 0, flow); err != nil {
						t.Fatal(err)
					}
					s.Policy.Strategies[id] = 50_000_000
					s.Screen.StockLimitMicros = 50_000_000
					if stressed {
						src.quote.BidSize, src.quote.AskSize = 4, 5
						s.Managed.StockRisk = true
						s.Sizing.EquityBPS = 10000
						b.Budget.AuthorizedMicros, b.Budget.ReserveMicros, b.Budget.StockLimitMicros = 1000000000, 200000000, 700000000
						s.Policy.Budget, s.Binding = b.Budget, b
						s.Policy.Strategies[id] = 700000000
						s.Policy.RemainingRiskMicros = 800000000
					}
				}
			}
			var grant StandingPolicy
			w, err := NewStandingPortfolioRuntime(s, fixture.Trader, nil, func() (StandingPolicy, error) { return grant, nil })
			if err != nil {
				t.Fatal(err)
			}
			m := w.screen
			m.broker = src
			if err = m.train(ctx, src, src, s, at); err != nil {
				t.Fatal(err)
			}
			m.sweep(ctx, src, s, screenClock{at}, m.universe, src.session)
			rows := m.inputs(at, s)
			if src.batches != 3 || len(rows) != 1 || !rows[0].screenValid(at) {
				t.Fatalf("sweep %+v, batches %d", m.status(), src.batches)
			}
			row := rows[0]
			if row.screenValid(at.Add(time.Minute)) || len(m.inputs(at.Add(31*time.Second), s)) != 0 {
				t.Fatal("expired evidence reused")
			}
			changed := *row.Screen
			changed.Model.Evaluation.MeanNetBPS++
			if _, ok := changed.input(at, "v1"); ok {
				t.Fatal("tampered model accepted")
			}
			rule := StandingRule{StrategyVersion: row.Screen.Model.StrategyVersion, Sleeve: "main", PlanVersion: "p1", MaxHolding: row.Screen.Model.MaxHolding, MinNetEdgeBPS: 1, MaxEntryMicros: 4_000_000}
			if mode != "no approval" {
				grant = StandingPolicy{Schedule: s, Strategies: map[string]StandingRule{id: rule}, MaxSessionMicros: 4_000_000}
			}
			if mode == "managed" || stressed {
				grant.MaxSessionMicros = 0
				rule.MaxEntryMicros = 50_000_000
				grant.Strategies[id] = rule
			}
			src.quote.ObservedAt = at
			if mode == "changed quote" {
				src.quote.AskCents++
			}
			w.protect(ctx, store, fixture.Now)
			w.review(ctx, store, fixture.Now)
			retained, err := ReadPortfolioReview(ctx, store, b, screenReviewID(at))
			if err != nil || len(retained.Inputs) != 1 || !retained.Inputs[0].screenValid(at) || !winningOpportunity(retained.Plan, row.Signal.Proposal.Opportunity.ID) {
				t.Fatalf("review %v status %+v decisions %+v", err, w.status, retained.Plan.Decisions)
			}
			settled, stockGroup, cost := int64(75_000_000), int64(3_750_000), int64(3_749_922)
			if mode == "managed" {
				settled, stockGroup, cost = 700_000_000, 35_000_000, 4_999_995
			}
			if stressed {
				settled, stockGroup, cost = 700000000, 700000000, 49999950
				a := retained.Plan.Decisions[0]
				if retained.Policy.Strategies[id] != 200000000 || a.RiskMicros <= 0 || a.RiskMicros >= 5000000 || a.StockRiskMicros <= 0 || a.Check.Proposal.Quantity.Units != 3 || retained.Plan.RemainingRiskMicros != 20000000-a.RiskMicros {
					t.Fatal("stress sizing", a, retained.Plan.RemainingRiskMicros)
				}
			}
			if managed && (retained.Policy.Entry == nil || retained.Policy.Entry.TradeMicros != 5_000_000 || retained.Policy.Entry.SettledMicros != settled) {
				t.Fatal("managed policy was not retained", retained.Policy.Entry)
			}
			if store.shared && (retained.Policy.Groups["stocks"] != stockGroup || retained.Plan.StockMicros != cost) {
				t.Fatalf("shared screen group=%d funded=%d", retained.Policy.Groups["stocks"], retained.Plan.StockMicros)
			}
			if mode != "funded" && !store.shared {
				if posts.Load() != 0 || readReserved(t, store, b, at).ReservationVersion != 0 {
					t.Fatal("unapproved order")
				}
				return
			}
			if posts.Load() != 1 {
				t.Fatalf("dispatch count %d status %+v", posts.Load(), w.status)
			}
			if mode == "managed session" {
				read := readReserved(t, store, b, at)
				if left := w.sessionHeadroom(ctx, store, read, at); left != 4_000_000-retained.Plan.StockMicros {
					t.Fatalf("remaining after dispatch %d", left)
				}
				read.ReservationVersion++
				if w.sessionHeadroom(ctx, store, read, at) >= 0 {
					t.Fatal("accepted inconsistent reservation count")
				}
			}
			fixture.now = at.Add(time.Second)
			w.review(ctx, store, fixture.Now)
			if posts.Load() != 1 {
				t.Fatal("duplicate purchase")
			}
			positions, err := store.PositionBindings(ctx)
			if err != nil || len(positions) != 1 {
				t.Fatal("missing screened binding", err)
			}
			binding := positions[0]
			if stressed {
				next, err := ReadPortfolioReview(ctx, store, b, screenReviewID(fixture.now))
				if err != nil {
					t.Fatal(err)
				}
				initial := retained.Plan.Decisions[0]
				owner := next.Owners["stock-"+binding.EntryID()]
				if owner.RiskMicros != initial.RiskMicros || next.Plan.RemainingRiskMicros != 20000000-owner.RiskMicros || next.Snapshot.Capital.Stocks.PendingMicros != cost || binding.StockRiskMicros != initial.StockRiskMicros {
					t.Fatalf("restart risk=%d remaining=%d pending=%d problem=%s", owner.RiskMicros, next.Plan.RemainingRiskMicros, next.Snapshot.Capital.Stocks.PendingMicros, next.Problem)
				}
				m := w.managedOverview(next.Snapshot, w.managed.at, 800000000, next.Owners)
				if m.OpenRisk != overviewUSD(owner.RiskMicros) || m.RemainingRisk != overviewUSD(20000000-owner.RiskMicros) || m.StockLimit != "$700.00" {
					t.Fatal("managed overview", m)
				}
			}
			// Revocation must not stop held-side reads or restore consumed funds.
			grant = StandingPolicy{}
			src.quote.ObservedAt, src.quote.ReceivedAt = fixture.now, fixture.now
			src.quote.BidCents = 1965
			bid := screenBids(ctx, store, b, positions, src, fixture.Now)["TEST"]
			if bid.BidMicros != 19650000 || screenThesis(binding, bid).State != "weakened" {
				t.Fatal("missing independent trim signal", bid)
			}
			bid.BidMicros = binding.Plan.StopMicros
			if screenThesis(binding, bid).State != "invalidated" {
				t.Fatal("stop ignored")
			}
			fixture.now = at.Add(32 * time.Second)
			if len(screenBids(ctx, store, b, positions, src, fixture.Now)) != 0 {
				t.Fatal("stale protective price")
			}
			s.Screen.Feedback = []FeedbackPolicy{{ID: "review", Book: binding.Book, Sleeve: binding.Sleeve, StrategyID: id, StrategyVersion: row.Screen.Model.StrategyVersion, Venue: portfolio.Stocks, DeclaredAt: s.Start, CapMicros: 5000000, ReducedCapMicros: 2500000, MinClosed: 10, SuspendLosses: 3, RecoveryWins: 3, CutDrawdownMicros: 500000, RetireDrawdownMicros: 1000000}}
			report, err := dailyScreenReport(ctx, store, s, fixture.now)
			if err != nil || report.Status != "ready" || len(report.Strategies) != 1 || report.Closed != 0 || report.ClosedNetMicros != 0 {
				t.Fatal("unfilled order contributed to returns", report, err)
			}
		})
	}
}

func TestPortfolioScreenStandingDayAndExit(t *testing.T) {
	at := time.Date(2026, 12, 18, 16, 0, 0, 0, time.UTC)
	s := PortfolioSchedule{Start: at.AddDate(0, 0, -1), End: at.AddDate(0, 1, 0), Recurrence: &PortfolioRecurrence{Stock: true, Kalshi: true}}
	session := alpaca.Session{CloseAt: at.Add(5 * time.Hour)}
	day, _ := time.Parse(time.DateOnly, "2026-12-18")
	c := DefaultPortfolioModelConfig()
	if got := screenExit(day, session, at, c); !got.Equal(time.Date(2026, 12, 22, 20, 58, 0, 0, time.UTC)) {
		t.Fatal("weekend counted as exposure session", got)
	}
	c.MaxHoldingSessions, c.IntradayHolding = 0, 45*time.Minute
	if got := screenExit(day, session, at, c); !got.Equal(at.Add(45 * time.Minute)) {
		t.Fatal(got)
	}
	if got := screenExit(day, session, session.CloseAt.Add(-15*time.Minute), c); !got.Equal(session.CloseAt.Add(-2 * time.Minute)) {
		t.Fatal(got)
	}
	st := standingStore{policy: StandingPolicy{Schedule: s, MaxSessionMicros: 100}, version: 2, cost: 21, at: at}
	reserve := func(at time.Time, amount int64, v portfolio.Venue) portfolio.Record {
		return portfolio.Record{At: at, Command: portfolio.ReservationCommand{Kind: "reserve", ExpectedVersion: 2, Terms: portfolio.Terms{Venue: v, AmountMicros: amount}}}
	}
	rows := []portfolio.Record{reserve(at.Add(-12*time.Hour), 100, portfolio.Kalshi), reserve(at.Add(-8*time.Hour), 80, portfolio.Kalshi)}
	if st.fits(rows) {
		t.Fatal("ignored overnight contract")
	}
	st.cost = 20
	if !st.admits(rows, reserve(at, 20, portfolio.Stocks)) || st.admits(rows, reserve(at.Add(6*time.Hour), 20, portfolio.Stocks)) || st.admits(rows, reserve(at.Add(14*time.Hour), 20, portfolio.Kalshi)) {
		t.Fatal("daily guard allowed the wrong day or venue")
	}
}

func TestPortfolioScreenArchive(t *testing.T) {
	ctx := t.Context()
	store := &cycleStore{Memory: storage.NewMemory()}
	b, at, _, _, s := runtimeInputs(t, store)
	first := screenReviewID(at)
	for i := range 260 {
		tick := at.Add(time.Duration(i) * time.Second)
		if _, err := reviewPortfolio(ctx, store, b, screenReviewID(tick), ShadowTimer, tick, s.Policy, nil, &PortfolioInbox{}); err != nil {
			t.Fatal(i, err)
		}
	}
	r, err := ReadPortfolioReview(ctx, store, b, first)
	if err != nil || r.ID != first || !r.Snapshot.At.Equal(at) {
		t.Fatal("lost archived review", err)
	}
}
