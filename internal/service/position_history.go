package service

import (
	"context"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// PositionHistory contains display facts only. Each source opens independently
// with the same original terms and latest reviewed outcome in both clients.
type PositionHistory struct {
	At        time.Time
	Positions []PositionTrace
	Notice    string
}

type PositionTrace struct {
	Opportunity, Market, State string
	Summary                    []HistoryFact
	Records                    []HistoryRecord
}

type HistoryRecord struct {
	Key, Kind string
	At        time.Time
	Facts     []HistoryFact
}

type HistoryFact struct{ Label, Value string }

func readPositionHistory(ctx context.Context, reader PortfolioReader, reviews storage.PositionReviews, e overviewEvidence, at time.Time) (PositionHistory, error) {
	view := PositionHistory{At: at}
	r := PortfolioReadback{Binding: e.Binding, At: at}
	books, err := r.readBooks(ctx, reader)
	if err != nil {
		return view, err
	}
	if books.Stock.Config.OpenedAt.After(at) {
		return view, pr.ErrHistory
	}
	if err = checkPortfolioStockRole(books.Stock); err != nil {
		return view, err
	}
	if _, _, err = kalshiCapital(books.Kalshi, e.Binding.KalshiSleeveID, at); err != nil {
		return view, err
	}
	bindings, err := reviews.PositionBindings(ctx)
	if err != nil {
		return view, err
	}
	seen := map[string]bool{}
	sources := map[portfolio.Venue]outcomeSource{}
	for _, b := range bindings {
		if b.Decision.At.After(at) {
			continue
		}
		venue := portfolio.Stocks
		switch {
		case b.Plan.Market.Venue == "stock" && b.Book == e.Binding.StockBookID:
		case b.Plan.Market.Venue == "kalshi" && b.Book == e.Binding.KalshiBookID && b.Sleeve == e.Binding.KalshiSleeveID:
			venue = portfolio.Kalshi
		default:
			continue
		}
		source, ok := sources[venue]
		if !ok {
			source, err = feedbackSource(at, FeedbackPolicy{Venue: venue, Book: b.Book, Sleeve: b.Sleeve}, books)
			if err != nil {
				return view, err
			}
			sources[venue] = source
		}
		h, err := reviews.ReviewPosition(ctx, b, 0, nil)
		if err != nil || h.Binding != b {
			return view, pr.ErrHistory
		}
		trace, err := reviewTrace(h, source, e.PositionAllocations[b.Allocation], at)
		if err != nil {
			return view, err
		}
		seen[b.ID()] = true
		view.Positions = append(view.Positions, trace)
	}

	// An expired proposal never acquired a position. Only include explicit
	// deferred decisions, never infer a loss from an absent history.
	addExpired := func(a portfolio.Allocation) {
		d := a.Check
		id := d.Proposal.Opportunity.ID
		if seen[id] || d.At.After(at) || d.Status != tp.Expired || d != tp.Evaluate(d.At, d.Proposal, d.Evidence, d.Quote) ||
			a.Status != "deferred" || a.CostMicros != 0 || a.Quantity != (tp.Quantity{}) || !slices.Equal(a.Reasons, []string{"entry_expired"}) {
			return
		}
		trace := proposalTrace(d)
		trace.State = "Expired · missed entry"
		trace.Summary = append(trace.Summary, HistoryFact{"Capital", "Deferred · entry expired"}, HistoryFact{"Outcome", "No trade"})
		trace.add("Capital decision", d.At, HistoryFact{"Decision", "Deferred · entry expired"})
		view.Positions = append(view.Positions, trace)
		seen[id] = true
	}
	for _, key := range slices.Sorted(maps.Keys(e.PositionAllocations)) {
		addExpired(e.PositionAllocations[key])
	}
	if e.Allocation != nil {
		snap, err := r.reconcileBooks(books)
		if err == nil && e.Allocation.matches(snap) {
			for _, a := range e.Allocation.Plan.Decisions {
				addExpired(a)
			}
		} else {
			view.Notice = "Offline allocation unavailable or stale."
		}
	}
	return view, nil
}

// Keep private native IDs and free-form evidence out of both the response and URLs.
func historyID(id string) string {
	if id == "" {
		return "Unavailable"
	}
	if paperaccount.ID.MatchString(id) {
		return id
	}
	return workerplan.Hash(id)
}

func historyTime(t time.Time) string {
	if t.IsZero() {
		return "Unavailable"
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func (t *PositionTrace) add(kind string, at time.Time, facts ...HistoryFact) {
	key := fmt.Sprintf("%s/%d", t.Opportunity, len(t.Records))
	t.Records = append(t.Records, HistoryRecord{key, kind, at.UTC(), facts})
}

func positionQuantity(q, scale int64) string {
	if scale == 1 {
		if q == 1 {
			return "1 contract"
		}
		return fmt.Sprintf("%d contracts", q)
	}
	if q == scale {
		return "1 share"
	}
	return strings.TrimRight(strings.TrimRight(big.NewRat(q, scale).FloatString(9), "0"), ".") + " shares"
}

func proposalTrace(d tp.Decision) PositionTrace {
	p := d.Proposal
	o := p.Opportunity
	m := o.Market
	venue := "Kalshi simulation"
	if m.Venue == tp.AlpacaPaper {
		venue = "Alpaca paper"
	}
	t := PositionTrace{Opportunity: historyID(o.ID), Market: historyID(m.Instrument) + " · " + venue + " " + m.Side}
	stop, prices := "Unavailable", "Unavailable"
	if p.Plan.InvalidateAtMicros > 0 {
		stop = overviewUSD(p.Plan.InvalidateAtMicros)
	}
	if p.MinPriceMicros > 0 && p.MaxPriceMicros >= p.MinPriceMicros {
		prices = overviewUSD(p.MinPriceMicros) + " to " + overviewUSD(p.MaxPriceMicros)
	}
	t.Summary = []HistoryFact{
		{"Strategy", historyID(o.StrategyID) + " · " + historyID(o.StrategyVersion)},
		{"Thesis", historyID(p.Plan.ThesisID)},
		{"Entry window", historyTime(p.ProposedAt) + " to " + historyTime(p.ExpiresAt)},
		{"Invalidate at or below", stop},
		{"Exit by", historyTime(p.Plan.ExitBy)},
	}
	requested := "Unavailable"
	q := p.Quantity
	if q.Units >= 0 && q.Units <= 1_000_000 && q.Nanos >= 0 && q.Nanos < pr.StockUnitsPerShare &&
		(q.Units > 0 || q.Nanos > 0) && (m.Venue == tp.AlpacaPaper || q.Nanos == 0) {
		requested = positionQuantity(q.Units, 1)
		if m.Venue == tp.AlpacaPaper {
			requested = positionQuantity(q.Units*pr.StockUnitsPerShare+q.Nanos, pr.StockUnitsPerShare)
		}
	}
	t.add("Proposal", p.ProposedAt, HistoryFact{"Evidence", historyID(p.EvidenceID)},
		HistoryFact{"Requested", requested},
		HistoryFact{"Price range", prices})
	if d.Status == tp.Eligible {
		t.add("Evidence", d.Evidence.ObservedAt, HistoryFact{"Source", historyID(d.Evidence.ID)}, HistoryFact{"Available", historyTime(d.Evidence.AvailableAt)})
		t.add("Quote", d.Quote.ObservedAt, HistoryFact{"Source", historyID(d.Quote.ID)}, HistoryFact{"Available", historyTime(d.Quote.AvailableAt)},
			HistoryFact{"Bid / ask", overviewUSD(d.Quote.BidMicros) + " / " + overviewUSD(d.Quote.AskMicros)})
	}
	t.add("Entry check", d.At, HistoryFact{"Decision", string(d.Status) + " · " + d.Reason})
	return t
}

func fundingReasons(reasons []string) string {
	var safe []string
	for _, reason := range reasons {
		switch reason {
		case "strategy", "instrument", "portfolio_after_reserve", "remaining_risk", "venue_cash", "venue_limit", "shared_depth", "stock_cost_precision", "request_met":
			safe = append(safe, strings.ReplaceAll(reason, "_", " "))
		default:
			if strings.HasPrefix(reason, "group/") {
				safe = append(safe, "correlation group")
			}
		}
	}
	if len(safe) == 0 {
		return "Unavailable"
	}
	return strings.Join(safe, ", ")
}

func reviewTrace(h pr.History, source outcomeSource, a portfolio.Allocation, at time.Time) (PositionTrace, error) {
	b := h.Binding
	var trace PositionTrace
	n := 0
	for n < len(h.Records) && !h.Records[n].Tick.At.After(at) {
		n++
	}
	h.Records = h.Records[:n]
	effects, err := source.effects(h)
	if err != nil || n == 0 || h.Validate(effects) != nil {
		return trace, pr.ErrHistory
	}
	trace = proposalTrace(b.Decision)
	last := h.Records[n-1]
	pos := last.Position
	qty := func(q int64) string { return positionQuantity(q, source.scale) }
	fact := func(label, value string) { trace.Summary = append(trace.Summary, HistoryFact{label, value}) }
	fact("Plan", historyID(b.Plan.Version))
	if b.Plan.TrimQuantity > 0 {
		fact("Weakened thesis trim", qty(b.Plan.TrimQuantity))
	}
	if b.Plan.AllocationBidMicros > 0 {
		fact("Allocation review bid", overviewUSD(b.Plan.AllocationBidMicros))
	}
	if b.Plan.MaxHolding > 0 {
		fact("Maximum hold", b.Plan.MaxHolding.String())
	}
	if b.Plan.TargetMicros > 0 {
		fact("Profit target", overviewUSD(b.Plan.TargetMicros))
	}
	if units, ok := a.FundedUnits(b.Decision); ok && units >= pos.Entered {
		fact("Capital", a.Status+" · "+overviewUSD(a.CostMicros))
		trace.add("Capital decision", a.Check.At, HistoryFact{"Allocation", historyID(b.Allocation)}, HistoryFact{"Funded", qty(units)},
			HistoryFact{"Fee bound", overviewUSD(a.FeeBoundMicros)}, HistoryFact{"Reason", fundingReasons(a.Reasons)})
	} else {
		fact("Capital", "Original allocation missing or inconsistent")
		trace.add("Capital reference", b.Decision.At, HistoryFact{"Allocation", historyID(b.Allocation)}, HistoryFact{"Decision", "Unavailable"})
	}
	count := 0
	for i, r := range h.Records[1:] {
		count += len(r.Effects)
		for _, f := range r.Effects {
			if f.Settlement {
				trace.add("Settlement", f.At, HistoryFact{"Settled", qty(r.Position.Settled)}, HistoryFact{"Source SHA256", historyID(f.Source)})
				continue
			}
			kind := "Exit fill"
			if f.Terminal {
				kind = "Exit order ended"
			} else if f.OrderID == b.EntryID() {
				kind = "Entry fill"
			}
			facts := []HistoryFact{{"Available", historyTime(f.AvailableAt)}, {"Order reference", workerplan.Hash(f.OrderID)}}
			if !f.Terminal {
				facts = append(facts, HistoryFact{"Filled", qty(f.Quantity)}, HistoryFact{"Source SHA256", historyID(f.Source)})
				if amount, ok := source.fills[f.ID]; ok {
					price := new(big.Rat).Mul(amount.gross, big.NewRat(source.scale, f.Quantity))
					facts = append(facts, HistoryFact{"Price", "$" + price.FloatString(9)}, HistoryFact{"Fee", "$" + amount.fee.FloatString(9)})
				} else {
					facts = append(facts, HistoryFact{"Costs", "Unavailable"})
				}
			}
			trace.add(kind, f.At, facts...)
		}
		trace.addReview(i+1, r, qty)
	}
	fact("Reviewed through", historyTime(last.Tick.At))
	if count < len(effects) {
		fact("Warning", "Later book activity awaits review. Current exposure unknown.")
	}
	if pos.Entered == 0 {
		trace.State = "No reviewed entry"
		if count < len(effects) {
			trace.State = "Awaiting review"
		} else if !at.Before(b.Decision.Proposal.ExpiresAt) {
			trace.State = "Expired · missed entry"
		}
		fact("Outcome", "No reviewed fills")
		return trace, nil
	}
	open := pos.Open()
	trace.State = "Open"
	if open == 0 {
		trace.State = "Closed"
	} else if pos.Exited > 0 {
		trace.State = "Partial exit"
	}
	fact("Entered / exited", qty(pos.Entered)+" / "+qty(pos.Exited))
	fact("Open at review", qty(open))
	fact("Pending exit", qty(pos.PendingExit))
	if pos.Settled > 0 {
		trace.State = "Settled"
		fact("Settled", qty(pos.Settled))
		return trace, nil
	}
	if !last.NextReview.IsZero() {
		fact("Next review", historyTime(last.NextReview))
	}
	if pos.Triggered != "" && open > 0 {
		fact("Protection due", string(pos.Triggered))
	}
	x, basis, err := source.measure(h, at)
	if err != nil {
		fact("Outcome", "Fill costs or exact result unavailable")
		return trace, nil
	}
	fact("Paid fees", overviewUSD(x.FeesMicros))
	if count == len(effects) {
		fact("Time exposed", x.Exposure.String())
	}
	if pos.Exited > 0 {
		fact("Realized net", overviewUSD(x.RealizedMicros))
		if open == 0 && x.RealizedMicros < 0 {
			trace.State = "Closed loss"
		}
	}
	if open > 0 {
		if micros, exact := stockMicros(basis); exact {
			fact("Open cost at review", overviewUSD(micros))
		} else {
			fact("Open cost at review", "About $"+basis.FloatString(9))
		}
		if x.MarkedMicros == nil || count < len(effects) {
			fact("Unrealized", "Current mark unavailable")
		} else {
			fact("Unrealized", overviewUSD(*x.MarkedMicros))
		}
	}
	return trace, nil
}

func (t *PositionTrace) addReview(seq int, r pr.Record, qty func(int64) string) {
	at := r.Tick.At
	if q := r.Tick.Bid; q.ID != "" {
		t.add("Review bid", q.ObservedAt, HistoryFact{"Source", historyID(q.ID)}, HistoryFact{"Available", historyTime(q.AvailableAt)}, HistoryFact{"Bid", overviewUSD(q.BidMicros)})
	}
	if s := r.Tick.Signal; s.ID != "" {
		t.add("Signal", s.ObservedAt, HistoryFact{"Source", historyID(s.ID)}, HistoryFact{"Available", historyTime(s.AvailableAt)}, HistoryFact{"State", s.State})
	}
	facts := []HistoryFact{{"Action", string(r.Result.Action)}, {"Reason", r.Result.Reason}, {"Open", qty(r.Position.Open())}, {"Pending exit", qty(r.Position.PendingExit)}}
	if r.Result.Protection != "" {
		facts = append(facts, HistoryFact{"Protection", string(r.Result.Protection)})
	}
	if r.Deferred {
		facts = append(facts, HistoryFact{"Safety", "Reduction deferred"})
	}
	t.add(fmt.Sprintf("Review %d", seq), at, facts...)
	if x := r.Request; x.ID != "" {
		t.add("Exit request", x.At, HistoryFact{"Order reference", workerplan.Hash(x.ID)}, HistoryFact{"Requested", qty(x.Quantity)}, HistoryFact{"Limit", overviewUSD(x.LimitMicros)}, HistoryFact{"Delivery", "Unconfirmed by request"})
	}
}
