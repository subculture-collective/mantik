package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/paperstrategy"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

type stockFixture struct {
	StockSupervisor
	review                  StockReview
	now                     time.Time
	entry                   StockEntry
	root                    string
	journal                 *alpaca.Journal
	posts, requests, filled atomic.Int32
	lost, wrongAccount      atomic.Bool
	fillDelay               time.Duration
	fillPrice               string
}

func (f *stockFixture) open(t *testing.T) {
	t.Helper()
	j, err := alpaca.OpenJournal(f.root)
	if err != nil {
		t.Fatal(err)
	}
	f.journal = j
	t.Cleanup(func() {
		if f.journal == j {
			if err := j.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	f.Trader, err = alpaca.NewPaperTrader(alpaca.PaperCredentials{OAuthToken: "synthetic"}, f.Binding.BrokerAccountID, j)
	if err != nil {
		t.Fatal(err)
	}
}

type stockTestStore interface {
	reservationTestStore
	StockEntryStore
}

func newStockFixture(t *testing.T, store stockTestStore) *stockFixture {
	t.Helper()
	return stockFixtureWithBroker(t, store, nil)
}

func stockFixtureWithBroker(t *testing.T, store stockTestStore, broker func(*stockFixture, http.ResponseWriter, *http.Request) bool) *stockFixture {
	t.Helper()
	b, first := reservationFixture(t, store)
	created, err := store.CappedBook(t.Context(), b.StockBookID)
	if err != nil {
		t.Fatal(err)
	}
	b.SharedParent = created.Config.SharedParent
	day, ok := exchangecalendar.NextOpen(first.Add(24 * time.Hour))
	if !ok {
		t.Fatal("no synthetic session")
	}
	at := day.Add(16 * time.Hour)
	source := at.Add(-time.Second)
	d := explanationEnvelope("entry_candidate")
	strategy, err := paperstrategy.New(paperstrategy.Command{ReceiverID: d.Command.ReceiverID, Definition: paperstrategy.Definition{
		ID: d.Command.StrategyID, Symbol: "TEST", Feed: "iex", Method: paperstrategy.Method, InputEvidenceClass: "synthetic_unqualified",
		Quantity: 3, EntryAtOrBelowCents: 250, Safety: domain.Safety{MaxNotionalCents: 750, StopCents: 100, TargetCents: 300, MaxQuoteAgeSeconds: 5, MaxHoldingSeconds: 3600},
	}}, source)
	if err != nil {
		t.Fatal(err)
	}
	d.Command.StrategySHA256, d.FinalizedAt, d.SHA256 = strategy.SHA256, source, ""
	d.Evaluation.Signal, d.Evaluation.PriceCents, d.Evaluation.Coverage.Spec.Symbol = true, 200, "TEST"
	d.SHA256 = workerplan.Hash(d)
	terms := ShadowTerms{ExpiresAt: at.Add(15 * time.Second), MaxEvidenceAge: time.Minute, MaxQuoteAge: time.Minute, MinPriceMicros: 1_500_000,
		Plan: tp.Plan{ThesisID: "thesis", InvalidateAtMicros: 1_000_000, ExitBy: at.Add(time.Hour)}}
	signal, err := ShadowStock(d, strategy, terms)
	if err != nil {
		t.Fatal(err)
	}
	o := signal.Opportunity()
	q := tp.Quote{Observation: tp.Observation{ID: "quote", ObservedAt: at, AvailableAt: at}, Market: o.Market, Tradable: true, BidMicros: 1_990_000, AskMicros: 2_000_000, AskQuantity: 3}
	cost := ShadowCost{Observation: tp.Observation{ID: "cost", ObservedAt: at, AvailableAt: at}, SourceID: o.ID, QuoteID: q.ID, Basis: "v1", NetEdgeBPS: 10, FeeBoundMicros: 1000}
	r := StockReview{OpportunityID: o.ID, Sleeve: "main", Strategy: strategy,
		Session: alpaca.Session{Date: day.Format(time.DateOnly), InputID: "calendar", Revision: 1, OpenAt: at.Add(-time.Hour), CloseAt: at.Add(time.Hour)},
		Plan: pr.Plan{Version: "p1", ThesisID: "thesis", Market: pr.Market{Venue: "stock", Instrument: "TEST", Side: "long"}, StopMicros: 1_000_000, TargetMicros: 3_000_000,
			ExitBy: terms.Plan.ExitBy, MaxHolding: time.Hour, MaxQuoteAge: 5 * time.Second, MaxSignalAge: time.Minute},
		ShadowReview: ShadowReview{At: at, Trigger: ShadowEvent, Deliveries: []ShadowDelivery{{Signal: signal, ReceivedAt: source}}, Quotes: []tp.Quote{q}, Costs: []ShadowCost{cost},
			Policy: portfolio.Policy{ID: b.PolicyVersion, Budget: b.Budget, ComparisonBasis: "v1", RemainingRiskMicros: 5_000_000, Strategies: map[string]int64{o.StrategyID: 5_000_000},
				Instruments: map[portfolio.Instrument]portfolio.InstrumentRule{{Venue: portfolio.Stocks, Symbol: "TEST"}: {LimitMicros: 10_000_000, EntryAllowed: true, Groups: []string{}}}}}}
	f := &stockFixture{fillPrice: "2", review: r, now: at, root: filepath.Join(t.TempDir(), "paper")}
	f.Store, f.Binding, f.Enabled = store, b, true
	f.Now = func() time.Time { return f.now }
	f.Current = func(context.Context) (StockReview, error) { return f.review, nil }
	f.Authorize = func(_ context.Context, hash string) error {
		if hash != f.entry.SHA256 {
			return errStockEntry
		}
		return nil
	}
	f.open(t)
	f.entry, err = f.Prepare(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		if broker != nil && broker(f, w, r) {
			return
		}
		reply := func(format string, args ...any) {
			if _, err := fmt.Fprintf(w, format, args...); err != nil {
				t.Error(err)
			}
		}
		switch r.URL.Path {
		case "/v2/account":
			id := b.BrokerAccountID
			if f.wrongAccount.Load() {
				id = "other"
			}
			reply(`{"id":%q,"status":"ACTIVE"}`, id)
		case "/v2/assets/TEST":
			reply(`{"symbol":"TEST","class":"us_equity","tradable":true}`)
		case "/v2/account/activities/FILL":
			reply("[")
			for i := range f.filled.Load() {
				if i > 0 {
					reply(",")
				}
				reply(`{"id":"fill-%d","order_id":"venue","symbol":"TEST","qty":"1","price":%q,"side":"buy","transaction_time":%q}`, i, f.fillPrice, at.Add(f.fillDelay+time.Duration(i+1)*time.Second).Format(time.RFC3339Nano))
			}
			reply("]")
		case "/v2/orders", "/v2/orders:by_client_order_id":
			id := f.entry.Position.EntryID()
			if r.Method == "POST" {
				f.posts.Add(1)
				var got alpaca.StockOrder
				want := alpaca.StockOrder{ClientOrderID: id, Symbol: "TEST", Qty: "2.000000000", Side: "buy", Type: "limit", TimeInForce: "day", LimitPrice: "2.000000"}
				if json.NewDecoder(r.Body).Decode(&got) != nil || got != want {
					t.Errorf("wrong funded order %+v", got)
				}
			} else if r.URL.Query().Get("client_order_id") != id {
				t.Error("wrong recovery ID")
			}
			if f.lost.Load() {
				w.WriteHeader(http.StatusGatewayTimeout)
				return
			}
			n := f.filled.Load()
			reply(`{"id":"venue","client_order_id":%q,"symbol":"TEST","qty":"2","side":"buy","type":"limit","time_in_force":"day","limit_price":"2","filled_qty":"%d","status":%q}`, id, n, []string{"new", "partially_filled", "filled"}[n])
		default:
			t.Error("unexpected broker path", r.URL.Path)
			w.WriteHeader(404)
		}
	})))
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	http.DefaultTransport = incubationTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != "paper-api.alpaca.markets" {
			return nil, errors.New("unexpected endpoint")
		}
		req := r.Clone(r.Context())
		req.URL.Scheme, req.URL.Host, req.Host = target.Scheme, target.Host, target.Host
		return server.Client().Transport.RoundTrip(req)
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	return f
}

func TestStockSupervisorRoute(t *testing.T) {
	m := storage.NewMemory()
	f := newStockFixture(t, m)
	ctx := t.Context()
	namespace, err := m.ResearchSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.CreatePaperAccount(ctx, namespace.ID, paperaccount.Config{ID: f.Binding.BrokerAccountID, Currency: "USD", OpeningCashCents: 10000, CapitalLimitCents: 10000}, f.Now); err != nil {
		t.Fatal(err)
	}
	before, err := m.PaperLedgerRehearsal(ctx, f.Binding.BrokerAccountID)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := f.Route(ctx); err != nil || v.ID != "venue" {
		t.Fatal(v, err)
	}
	if _, err := f.Route(ctx); err == nil || f.posts.Load() != 1 {
		t.Fatal("duplicate dispatch", err, f.posts.Load())
	}
	read := readReserved(t, m, f.Binding, f.now)
	if read.ReservationVersion != 2 || read.Capital.Stocks.PendingMicros != 4_001_000 {
		t.Fatal(read)
	}
	after, err := m.PaperLedgerRehearsal(ctx, f.Binding.BrokerAccountID)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("rehearsal changed", err)
	}
}

func TestStockSupervisorRecovery(t *testing.T)          { stockRecovery(t, storage.NewMemory()) }
func TestPostgresContractsStockSupervisor(t *testing.T) { stockRecovery(t, qualificationPostgres(t)) }

func stockRecovery(t *testing.T, m stockTestStore) {
	f := newStockFixture(t, m)
	ctx := t.Context()
	f.lost.Store(true)
	if _, err := f.Route(ctx); !errors.Is(err, alpaca.ErrSubmissionUnknown) {
		t.Fatal(err)
	}
	if readReserved(t, m, f.Binding, f.now).Capital.Stocks.PendingMicros != 4_001_000 {
		t.Fatal("unknown released")
	}
	if err := f.journal.Close(); err != nil {
		t.Fatal(err)
	}
	if pg, ok := m.(*storage.Postgres); ok {
		pg.Close()
		reopened, err := storage.OpenPostgres(ctx, qualificationPostgresURL(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(reopened.Close)
		m, f.Store = reopened, reopened
	}
	f.open(t)
	f.Enabled, f.Current, f.Authorize = false, nil, nil
	f.lost.Store(false)
	bindings, err := f.Store.PositionBindings(ctx)
	if err != nil || len(bindings) != 1 {
		t.Fatal(err, bindings)
	}
	if units, ok := f.entry.Funding.FundedUnits(bindings[0].Decision); !ok || units != 2*pr.StockUnitsPerShare || bindings[0].Decision.Proposal.Quantity.Units != 3 {
		t.Fatal("original proposal and two-share allocation cannot be replayed together")
	}
	wrong := f.StockSupervisor
	journal, err := alpaca.OpenJournal(filepath.Join(t.TempDir(), "wrong"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := journal.Close(); err != nil {
			t.Error(err)
		}
	})
	wrong.Trader, err = alpaca.NewPaperTrader(alpaca.PaperCredentials{OAuthToken: "synthetic"}, f.Binding.BrokerAccountID, journal)
	if err != nil {
		t.Fatal(err)
	}
	requests := f.requests.Load()
	if _, err = wrong.Sync(ctx, bindings[0], nil); err == nil || requests != f.requests.Load() {
		t.Fatal("changed journal reached recovery", err)
	}
	f.now = f.now.Add(20 * time.Second)
	for _, n := range []int32{1, 1, 2, 2} {
		f.filled.Store(n)
		h, err := f.Sync(ctx, bindings[0], map[string]string{"TEST": "2"})
		if err != nil || len(h.Records) != int(n)+1 || h.Records[n].Position.Entered != int64(n)*pr.StockUnitsPerShare {
			t.Fatal(err, h)
		}
		b := bindings[0]
		state, err := m.CappedBook(ctx, b.Book)
		if err != nil {
			t.Fatal(err)
		}
		p := feedbackPolicy(portfolio.Stocks)
		o := b.Decision.Proposal.Opportunity
		p.DeclaredAt, p.Book, p.Sleeve = b.Decision.At, b.Book, b.Sleeve
		p.StrategyID, p.StrategyVersion = o.StrategyID, o.StrategyVersion
		got, err := ReviewPaperBudget(f.now, p, storage.PositionBook{Stock: state}, []pr.History{h}, map[string]portfolio.Allocation{b.Allocation: f.entry.Funding})
		if err != nil || len(got.Positions) != 1 || got.Closed != 0 {
			t.Fatal("reduced position did not match original allocation", err, got)
		}
		c := readReserved(t, m, f.Binding, f.now).Capital.Stocks
		if c.DeployedMicros != int64(n)*2_000_000 || c.PendingMicros != []int64{0, 2_001_000, 0}[n] || f.posts.Load() != 1 {
			t.Fatal(c, f.posts.Load())
		}
	}
}

type stockTrialOwner struct{ *storage.Memory }

func (s stockTrialOwner) ForwardTrials(context.Context) ([]forwardtrial.Trial, error) {
	return []forwardtrial.Trial{{BookID: "other", StrategyID: "baseline"}}, nil
}

func TestStockSupervisorRefusals(t *testing.T) {
	for _, test := range []string{"disabled", "trial", "account", "broker", "policy", "unfunded", "expiry", "stale quote", "ask", "depth", "cost", "close", "risk", "revoked"} {
		t.Run(test, func(t *testing.T) {
			m := storage.NewMemory()
			f := newStockFixture(t, m)
			ctx := t.Context()
			switch test {
			case "disabled":
				f.Enabled = false
			case "trial":
				f.Store = stockTrialOwner{m}
			case "account":
				f.Binding.BrokerAccountID = "other"
			case "broker":
				f.wrongAccount.Store(true)
			case "policy":
				f.review.Policy.RemainingRiskMicros++
			case "unfunded":
				f.review.Policy.RemainingRiskMicros = 0
			default:
				authorize := f.Authorize
				checks := 0
				f.Authorize = func(ctx context.Context, hash string) error {
					checks++
					if checks == 2 {
						switch test {
						case "expiry":
							f.now = f.now.Add(15 * time.Second)
						case "stale quote":
							f.now = f.now.Add(6 * time.Second)
						case "ask":
							f.review.Quotes[0].AskMicros++
						case "depth":
							f.review.Quotes[0].AskQuantity = 1
						case "cost":
							f.review.Costs[0].FeeBoundMicros++
						case "close":
							f.review.Session.CloseAt = f.now
						case "risk":
							book, err := m.CappedBook(ctx, f.Binding.StockBookID)
							if err != nil {
								t.Fatal(err)
							}
							if _, err = m.ApplyCappedBook(ctx, book.Config.ID, book.Version, account.BookCommand{ID: "halt", Kind: "halt", At: f.now}); err != nil {
								t.Fatal(err)
							}
						case "revoked":
							return errStockEntry
						}
					}
					return authorize(ctx, hash)
				}
				defer func() {
					if checks != 2 {
						t.Errorf("missed final check %d", checks)
					}
				}()
			}
			if _, err := f.Route(ctx); err == nil || f.posts.Load() != 0 {
				t.Fatal("unexpected admission", err, f.posts.Load())
			}
			if test == "disabled" && f.requests.Load() != 0 {
				t.Fatal("disabled supervisor contacted broker")
			}
		})
	}
}

func TestStockSupervisorConcurrentAttempts(t *testing.T) {
	m := storage.NewMemory()
	f := newStockFixture(t, m)
	ctx := t.Context()
	done := make(chan error, 2)
	for range 2 {
		go func() { _, err := f.Route(ctx); done <- err }()
	}
	first, second := <-done, <-done
	if (first == nil) == (second == nil) || f.posts.Load() != 1 || readReserved(t, m, f.Binding, f.now).ReservationVersion != 2 {
		t.Fatal("expected one dispatch", first, second, f.posts.Load())
	}
}

func TestStockSupervisorOutstandingClaimReducesSize(t *testing.T) {
	m := storage.NewMemory()
	f := newStockFixture(t, m)
	read := readReserved(t, m, f.Binding, f.now)
	claim := reservationCommand(read, "other-claim", "other", "other-order", 97_000_000, f.now)
	applyReservation(t, m, f.Binding, claim, f.now)
	f.review.Owners = map[string]portfolio.Attribution{"claim-" + claim.Terms.ApprovalSHA256: {OpportunityID: "other", StrategyID: "other-strategy", Symbol: "OTHER"}}
	f.review.Policy.Strategies["other-strategy"] = 100_000_000
	f.review.Policy.Instruments[portfolio.Instrument{Venue: portfolio.Stocks, Symbol: "OTHER"}] = portfolio.InstrumentRule{LimitMicros: 100_000_000, Groups: []string{}}
	e, err := f.Prepare(t.Context())
	if err != nil || e.Funding.Quantity != (tp.Quantity{Units: 1}) || e.SHA256 == f.entry.SHA256 {
		t.Fatal("pending claim did not reduce two approved shares to one", e, err)
	}
	if _, err = f.Route(t.Context()); err == nil || f.requests.Load() != 0 {
		t.Fatal("reused prior approval", err)
	}
}

func TestStockSupervisorOutsidePlan(t *testing.T) {
	for _, tc := range []struct {
		name, price string
		delay       time.Duration
	}{{"at expiry", "2", 14 * time.Second}, {"below floor", "1.49", 0}} {
		t.Run(tc.name, func(t *testing.T) {
			stockOutsidePlan(t, tc.price, tc.delay)
		})
	}
}

func stockOutsidePlan(t *testing.T, price string, delay time.Duration) {
	m := storage.NewMemory()
	f := newStockFixture(t, m)
	f.fillDelay, f.fillPrice = delay, price
	ctx := t.Context()
	if _, err := f.Route(ctx); err != nil {
		t.Fatal(err)
	}
	f.Enabled = false
	f.filled.Store(1)
	f.now = f.now.Add(17 * time.Second)
	b := f.entry.Position
	marks := map[string]string{"TEST": "2"}
	h, err := f.Sync(ctx, b, marks)
	if err != nil || len(h.Records) != 2 {
		t.Fatal("lost a late broker fill", err)
	}
	r := h.Records[1]
	if r.Position.Entered != pr.StockUnitsPerShare || r.Position.Triggered != pr.EntryOutsidePlan || r.Request.ID != "" {
		t.Fatal("late fill needs protection without assuming a bid", r)
	}
	q := pr.Quote{Market: b.Plan.Market, BidMicros: 1990000, Evidence: pr.Evidence{ID: "updated", ObservedAt: f.now, AvailableAt: f.now}}
	h, err = ReviewPaperPosition(ctx, m, b, 2, pr.Tick{At: f.now, Bid: q}, marks)
	if err != nil || h.Records[2].Request.Quantity != pr.StockUnitsPerShare || f.posts.Load() != 1 {
		t.Fatal("missing covered reduction or duplicate submission", err, h)
	}
}
