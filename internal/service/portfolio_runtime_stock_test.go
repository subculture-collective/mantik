package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

// Reuse the loopback-only broker but give the runtime a real finalized
// decision, a current feed registration and a stock priced at $99.
func TestPortfolioRuntimeStock(t *testing.T) {
	t.Run("exact grant", func(t *testing.T) { stockRuntimeApproval(t, false) })
	t.Run("standing policy", func(t *testing.T) { stockRuntimeApproval(t, true) })
}

func stockRuntimeApproval(t *testing.T, standing bool) {
	ctx := t.Context()
	store := &cycleStore{Memory: storage.NewMemory()}
	var posts atomic.Int32
	venue := func(f *stockFixture, w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/v2/assets/SPY":
			if _, err := fmt.Fprint(w, `{"symbol":"SPY","class":"us_equity","tradable":true}`); err != nil {
				t.Error(err)
			}
		case "/v2/orders", "/v2/orders:by_client_order_id":
			id := r.URL.Query().Get("client_order_id")
			if r.Method == http.MethodPost {
				posts.Add(1)
				var o alpaca.StockOrder
				if json.NewDecoder(r.Body).Decode(&o) != nil || o.Symbol != "SPY" || o.Side != "buy" || o.Qty != "0.040000000" || o.LimitPrice != "99.000000" {
					t.Errorf("unexpected order %+v", o)
				}
				id = o.ClientOrderID
			}
			if _, err := fmt.Fprintf(w, `{"id":"venue","client_order_id":%q,"symbol":"SPY","qty":"0.04","side":"buy","type":"limit","time_in_force":"day","limit_price":"99","filled_qty":"0","status":"new"}`, id); err != nil {
				t.Error(err)
			}
		default:
			return false
		}
		return true
	}
	f := stockFixtureWithBroker(t, store, venue)
	b, at := f.Binding, f.now
	feed := newQuoteFixtureAt(t, store.Memory, at.Add(-time.Second))
	feed.at = at
	feed.quote("stock-entry", 9900)
	in, policy := stockRuntimeInbox(t, store, feed, b, f.review.Session)
	s := PortfolioSchedule{Binding: b, Policy: policy, Interval: time.Second, Start: at, End: at.Add(time.Minute), Protect: true}
	var g PortfolioGrant
	start := func() *PortfolioRuntime {
		inbox := func() (PortfolioInbox, error) { return in, nil }
		var w *PortfolioRuntime
		var err error
		if standing {
			rule := StandingRule{StrategyVersion: feed.strategy.Record.SHA256, Sleeve: in.Dispatch.Sleeve, PlanVersion: in.Dispatch.Plan.Version, MinNetEdgeBPS: 25, MaxEntryMicros: 3_960_000, MaxHolding: time.Hour}
			p := StandingPolicy{Schedule: s, Strategies: map[string]StandingRule{feed.definition.ID: rule}, MaxSessionMicros: 3_960_000}
			w, err = NewStandingPortfolioRuntime(s, f.Trader, inbox, func() (StandingPolicy, error) { return p, nil })
		} else {
			w, err = NewPortfolioRuntime(s, f.Trader, inbox, func() (PortfolioGrant, error) { return g, nil })
		}
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := start()
	if standing {
		w.protect(ctx, store, f.Now)
		w.review(ctx, store, f.Now)
	} else {
		w.Run(ctx, store, singlePortfolioTick{at})
		status := runtimeStatus(t, store, w, at)
		if status.Preview == nil || posts.Load() != 0 {
			t.Fatal(status, status.Allocation)
		}
		g = *status.Preview
		f.now = at.Add(time.Second)
		w.review(ctx, store, f.Now)
	}
	if posts.Load() != 1 || w.status.Entry != "dispatched" {
		t.Fatal(posts.Load(), w.status, f.requests.Load(), readReserved(t, store, b, f.now).ReservationVersion)
	}
	now := f.now.Add(time.Second)
	w = start()
	w.Run(ctx, store, singlePortfolioTick{now})
	read := readReserved(t, store, b, now)
	if posts.Load() != 1 || read.Capital.Stocks.PendingMicros != 3_960_000 || read.ReservationVersion != 2 {
		t.Fatal(posts.Load(), read.Capital, w.status)
	}
}

func stockRuntimeInbox(t *testing.T, store PortfolioRuntimeStore, f *quoteFixture, b PortfolioBinding, session alpaca.Session) (PortfolioInbox, portfolio.Policy) {
	t.Helper()
	ctx, at := t.Context(), f.at
	c := storage.PaperDecisionCommand{ID: "runtime-signal", ReceiverID: f.owner, StrategyID: f.definition.ID, StrategySHA256: f.strategy.Record.SHA256, RegistrationID: f.reg.ID}
	d, err := f.publisher.FinalizePaperDecision(ctx, c, f.now, evaluateOwnedPaperDecision)
	if err != nil || !d.Record.Evaluation.Signal {
		t.Fatal(err, d.Record.Evaluation)
	}
	terms := ShadowTerms{ExpiresAt: at.Add(15 * time.Second), MaxQuoteAge: time.Minute, MaxEvidenceAge: time.Minute, MinPriceMicros: 96_000_000, Plan: tp.Plan{ThesisID: "test", ExitBy: at.Add(time.Hour), InvalidateAtMicros: 95_000_000}}
	sig, err := ShadowStock(d.Record, f.strategy.Record, terms)
	if err != nil {
		t.Fatal(err)
	}
	row := PortfolioInput{Signal: PortfolioSignal{Stock: &c, Proposal: sig.proposal}}
	feed, err := store.FeedEvidence(ctx)
	if err != nil {
		t.Fatal(err)
	}
	row.stockQuote(ctx, feed, at)
	if row.Problem != "" {
		t.Fatal(row.Problem)
	}
	policy := portfolio.Policy{ID: b.PolicyVersion, Budget: b.Budget, ComparisonBasis: "test", RemainingRiskMicros: 100_000_000, Strategies: map[string]int64{c.StrategyID: 100_000_000},
		Instruments: map[portfolio.Instrument]portfolio.InstrumentRule{{Venue: portfolio.Stocks, Symbol: "SPY"}: {LimitMicros: 3_960_000, Fractionable: true, Groups: []string{}, EntryAllowed: true}}}
	o := sig.Opportunity()
	fee := int64(0)
	estimate := PortfolioEstimate{Observation: tp.Observation{ID: "cost-spy", ObservedAt: at, AvailableAt: at}, SourceID: o.ID, QuoteID: row.Quote.ID, EvidenceID: sig.proposal.EvidenceID, Basis: policy.ComparisonBasis, NetEdgeBPS: 25, FeeBoundMicros: &fee}
	plan := pr.Plan{Version: "v1", ThesisID: "test", Market: pr.Market{Venue: "stock", Instrument: "SPY", Side: "long"}, StopMicros: 95_000_000, TargetMicros: 110_000_000, ExitBy: terms.Plan.ExitBy, MaxHolding: time.Hour, MaxQuoteAge: time.Minute, MaxSignalAge: time.Minute}
	return PortfolioInbox{Stocks: []PortfolioStockSignal{{DecisionID: c.ID, Terms: terms}}, Estimates: []PortfolioEstimate{estimate}, Dispatch: &PortfolioDispatch{OpportunityID: o.ID, Sleeve: "main", Terms: terms, Session: session, Plan: plan}}, policy
}
