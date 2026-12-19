package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

// The owner supplies one private document. Never accept account selectors,
// policy terms or proposed trades from the browser.
type overviewEvidence struct {
	Binding             PortfolioBinding
	Allocation          *allocationEvidence
	PositionAllocations map[string]portfolio.Allocation
}

type allocationEvidence struct {
	StockSHA256, KalshiSHA256 string
	Owners                    map[string]portfolio.Attribution
	Plan                      portfolio.Plan
}

// PortfolioOverview contains only display fields. Dollar strings keep exact
// microdollars across the browser's safe integer boundary.
type PortfolioOverview struct {
	Managed                                              *ManagedOverview `json:",omitempty"`
	At                                                   time.Time
	Policy, StockBook, Spendable                         string
	Authorized, Reserve, Committed, Uncommitted, Deficit string
	Stocks, Kalshi                                       OverviewVenue
	Allocation                                           *OverviewAllocation
	AllocationProblem                                    string
	Strategies                                           []OverviewStrategy
}

// ManagedOverview separates the latest broker limits from the owner's
// managed balance. These display fields are never accepted as order inputs.
type ManagedOverview struct {
	Mode, Framework, BrokerEquity, BrokerCash, BuyingPower, ManagedEquity  string
	Settled, Unsettled, Pending, NextSettlement, SettlementSource          string
	Allocated, AvailableCash, Deployed, OpenRisk                           string
	RemainingRisk, DailyLoss, Drawdown, StockLimit, KalshiLimit, TradeRisk string
	Reason, AsOf                                                           string
	StockRisk                                                              bool
}

// OverviewStrategy groups current commitments across both venues.
type OverviewStrategy struct {
	Strategy, Pending, Deployed, OpenRisk string
}

// OverviewVenue reports one ledger's restrictions before shared reservations.
type OverviewVenue struct {
	Limit, Settled, Unsettled, Locked, BookCash, Ceiling, Deficit string
	BuyingPower, Margin                                           string
	Pending, Deployed                                             string
	Commitments                                                   []OverviewCommitment
}

// OverviewCommitment omits private native order and account keys.
type OverviewCommitment struct {
	Pending, Deployed, OpenRisk string
	Strategy, Symbol            string
}

// OverviewAllocation describes an offline plan, separate from actual usage.
type OverviewAllocation struct {
	At        time.Time
	Idle      string
	Decisions []OverviewDecision
}

// OverviewDecision retains the planner's order and binding reasons.
type OverviewDecision struct {
	Opportunity, Strategy, Venue, Symbol, Side, Status, Cost, Risk string
	Reasons                                                        []string
}

func portfolioOverviewRoute(mux *http.ServeMux, store storage.Store, token string, clock Clock, path string, runtime *PortfolioRuntime) {
	servePortfolio := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		// The service middleware verifies the bearer token when configured.
		if token == "" {
			write(w, 503, map[string]string{"error": "Owner authentication is not configured."})
			return
		}
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "Account selection is unavailable."})
			return
		}
		if path == "" && runtime == nil {
			write(w, 404, map[string]string{"code": "portfolio_unbound", "error": "No main paper portfolio is bound."})
			return
		}
		reader, ok := store.(PortfolioReader)
		var e overviewEvidence
		var err error
		if path != "" {
			e, err = readOverviewEvidence(path)
		}
		if runtime != nil {
			if path != "" && e.Binding != runtime.schedule.Binding {
				err = errRuntime
			}
			e.Binding = runtime.schedule.Binding
		}
		if !ok || err != nil {
			write(w, 503, map[string]string{"error": "Portfolio binding or evidence unavailable."})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), raceDeadlineScale*5*time.Second)
		defer cancel()
		at := clock.Now().UTC()
		if r.Pattern == "GET /v1/position-history" {
			reviews, ok := store.(storage.PositionReviews)
			if !ok {
				write(w, 503, map[string]string{"error": "Position reviews unavailable."})
				return
			}
			view, err := readPositionHistory(ctx, reader, reviews, e, at)
			if err != nil {
				write(w, 503, map[string]string{"error": "Position history or bound paper books unavailable."})
				return
			}
			write(w, 200, view)
			return
		}
		var read PortfolioReadback
		var owners map[string]portfolio.Attribution
		if runtime == nil {
			read, err = ReadPortfolioSnapshot(ctx, reader, e.Binding, at)
		} else {
			backend := store.(PortfolioRuntimeStore)
			read, err = ReadReservedPortfolio(ctx, backend, e.Binding, at)
			e.Allocation = nil
			if review, problem := ReadPortfolioReview(ctx, backend, e.Binding, ""); problem == nil && review.Problem == "" && review.Snapshot.ReservationVersion == read.ReservationVersion {
				e.Allocation = &allocationEvidence{StockSHA256: review.Snapshot.Stocks.StateSHA256, KalshiSHA256: review.Snapshot.Kalshi.StateSHA256, Owners: review.Owners, Plan: review.Plan}
				if e.Allocation.matches(read) {
					owners = maps.Clone(review.Owners)
				}
			}
		}
		if err != nil {
			message := "The paper books could not be reconciled."
			switch {
			case errors.Is(err, account.ErrPortfolioMarkUnavailable):
				message = "Stock marks are stale or missing."
			case errors.Is(err, errPortfolioStocks):
				message = "The bound stock book is unavailable."
			case errors.Is(err, errPortfolioKalshi):
				message = "The bound Kalshi simulation is unavailable."
			}
			write(w, 503, map[string]string{"error": message})
			return
		}
		view := overviewFromRead(read, e.Allocation)
		if runtime != nil {
			view.Spendable = overviewUSD(read.Capital.UncommittedMicros)
			if runtime.schedule.Managed != nil {
				session := runtime.sessionHeadroom(ctx, store.(PortfolioRuntimeStore), read, at)
				view.Managed = runtime.managedOverview(read, at, session, owners)
				view.Spendable = view.Managed.RemainingRisk
				if view.Spendable == "" {
					view.Spendable = "Unavailable"
				}
				view.Stocks.BuyingPower = view.Managed.BuyingPower
			}
		}
		write(w, 200, view)
	}
	mux.HandleFunc("GET /v1/portfolio-overview", servePortfolio)
	mux.HandleFunc("GET /v1/position-history", servePortfolio)
}

func readOverviewEvidence(path string) (overviewEvidence, error) {
	// Omitted or null amounts must not silently remove the reserve or
	// declare a venue limit. Reconcile rejects these negative sentinels.
	e := overviewEvidence{Binding: PortfolioBinding{Budget: portfolio.Budget{
		ReserveMicros: -1, StockLimitMicros: -1, KalshiLimitMicros: -1,
	}}}
	f, err := os.Open(path)
	if err != nil {
		return e, err
	}
	defer f.Close()
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(body) > limit {
		return e, errors.New("unreadable overview evidence")
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if d.Decode(&e) != nil || d.Decode(new(any)) != io.EOF {
		return e, errors.New("invalid overview evidence")
	}
	return e, nil
}

func overviewUSD(n int64) string {
	sign := ""
	whole, fraction := n/1_000_000, n%1_000_000
	if n < 0 {
		sign, whole, fraction = "-", -whole, -fraction
	}
	v := fmt.Sprintf("%s$%d.%06d", sign, whole, fraction)
	// Keep cents even for whole dollars.
	cents := len(v) - 4
	return v[:cents] + strings.TrimRight(v[cents:], "0")
}

func overviewFromRead(r PortfolioReadback, e *allocationEvidence) PortfolioOverview {
	s := r.Capital
	o := PortfolioOverview{
		At: r.At, Policy: r.Binding.PolicyVersion,
		Spendable:  "Unavailable until shared reservations are reconciled.",
		Authorized: overviewUSD(s.Budget.AuthorizedMicros), Reserve: overviewUSD(s.Budget.ReserveMicros),
		Committed:   overviewUSD(s.Stocks.PendingMicros + s.Stocks.DeployedMicros + s.Kalshi.PendingMicros + s.Kalshi.DeployedMicros),
		Uncommitted: overviewUSD(s.UncommittedMicros), Deficit: overviewUSD(s.DeficitMicros),
	}
	if r.Binding.StockBookID != r.Binding.BrokerAccountID {
		o.StockBook = r.Binding.StockBookID
	}
	var owners map[string]portfolio.Attribution
	switch {
	case e == nil:
		o.AllocationProblem = "No offline allocation or strategy attribution supplied."
	case !e.matches(r):
		o.AllocationProblem = "Allocation evidence is stale or inconsistent with the books or policy. Strategy attribution withheld."
	default:
		owners = e.Owners
		o.Strategies = overviewStrategies(r, owners)
		o.Allocation = overviewAllocation(e.Plan)
	}
	o.Stocks = overviewVenue(portfolio.Stocks, s.Stocks, s.Budget.StockLimitMicros, r.Stocks.Statement.Commitments, owners)
	o.Kalshi = overviewVenue(portfolio.Kalshi, s.Kalshi, s.Budget.KalshiLimitMicros, r.Kalshi.Statement.Commitments, owners)
	o.Stocks.BuyingPower, o.Stocks.Margin = "Broker value unavailable", "Cash only"
	o.Kalshi.BuyingPower, o.Kalshi.Margin = "Not applicable", "No borrowing"
	return o
}

func overviewStrategies(r PortfolioReadback, owners map[string]portfolio.Attribution) []OverviewStrategy {
	var rows []OverviewStrategy
	totals := make(map[string]portfolio.Commitment)
	risk := make(map[string]int64)
	for _, source := range []PortfolioSource{r.Stocks, r.Kalshi} {
		for _, c := range source.Statement.Commitments {
			if c.PendingMicros == 0 && c.DeployedMicros == 0 {
				continue
			}
			id := owners[c.ID].StrategyID
			sum := totals[id]
			sum.PendingMicros += c.PendingMicros
			sum.DeployedMicros += c.DeployedMicros
			totals[id] = sum
			if n, ok := overviewCommitmentRisk(source.Statement.Venue, c, owners[c.ID], true); ok {
				risk[id] += n
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(totals)) {
		sum := totals[id]
		rows = append(rows, OverviewStrategy{Strategy: id, Pending: overviewUSD(sum.PendingMicros), Deployed: overviewUSD(sum.DeployedMicros), OpenRisk: overviewUSD(risk[id])})
	}
	return rows
}

func overviewVenue(venue portfolio.Venue, v portfolio.VenueCapital, limit int64, rows []portfolio.Commitment, owners map[string]portfolio.Attribution) OverviewVenue {
	b := v.Balance
	out := OverviewVenue{
		Limit: overviewUSD(limit), Settled: overviewUSD(b.SettledMicros), Unsettled: overviewUSD(b.UnsettledMicros),
		Locked: overviewUSD(b.LockedMicros), BookCash: overviewUSD(b.AvailableMicros), Ceiling: overviewUSD(v.CapacityMicros), Deficit: overviewUSD(v.DeficitMicros),
		Pending: overviewUSD(v.PendingMicros), Deployed: overviewUSD(v.DeployedMicros),
	}
	for _, c := range rows {
		if c.PendingMicros == 0 && c.DeployedMicros == 0 {
			continue
		}
		owner, attributed := owners[c.ID]
		risk := "Unavailable"
		if n, ok := overviewCommitmentRisk(venue, c, owner, attributed); ok {
			risk = overviewUSD(n)
		}
		out.Commitments = append(out.Commitments, OverviewCommitment{
			Pending: overviewUSD(c.PendingMicros), Deployed: overviewUSD(c.DeployedMicros),
			OpenRisk: risk, Strategy: owner.StrategyID, Symbol: owner.Symbol,
		})
	}
	return out
}

// overviewCommitmentRisk preserves a verified stressed-loss attribution. Old
// stock allocations and every Kalshi commitment use full outstanding cost,
// which is conservative and avoids showing a false zero.
func overviewCommitmentRisk(venue portfolio.Venue, c portfolio.Commitment, owner portfolio.Attribution, attributed bool) (int64, bool) {
	if !attributed {
		return 0, false
	}
	cost := c.PendingMicros + c.DeployedMicros
	if cost <= 0 {
		return 0, false
	}
	if venue == portfolio.Stocks && owner.RiskMicros > 0 {
		return owner.RiskMicros, true
	}
	return cost, true
}

// Check a retained plan without evaluating any new proposal. Both book
// statements use the read clock, so only those clocks may advance.
func (e allocationEvidence) matches(r PortfolioReadback) bool {
	p := e.Plan
	at := p.Snapshot.At
	if e.StockSHA256 != r.Stocks.StateSHA256 || e.KalshiSHA256 != r.Kalshi.StateSHA256 ||
		p.PolicyID != r.Binding.PolicyVersion || at.IsZero() || at.After(r.At) || r.At.Sub(at) > r.Binding.Budget.MaxAge {
		return false
	}
	want := *r.Capital
	want.At, want.Stocks.AsOf, want.Kalshi.AsOf = at, at, at
	if p.Snapshot != want || !want.Fits(p.StockMicros, p.KalshiMicros) ||
		p.IdleMicros != want.UncommittedMicros-p.StockMicros-p.KalshiMicros || p.RemainingRiskMicros < 0 {
		return false
	}
	if len(e.Owners) != len(r.Stocks.Statement.Commitments)+len(r.Kalshi.Statement.Commitments) {
		return false
	}
	for _, source := range []PortfolioSource{r.Stocks, r.Kalshi} {
		for _, c := range source.Statement.Commitments {
			a := e.Owners[c.ID]
			if strings.TrimSpace(a.OpportunityID) == "" || strings.TrimSpace(a.StrategyID) == "" || strings.TrimSpace(a.Symbol) == "" {
				return false
			}
		}
	}
	left := map[string]int64{tradeproposal.AlpacaPaper: p.StockMicros, tradeproposal.KalshiSim: p.KalshiMicros}
	seen := make(map[string]bool)
	for _, d := range p.Decisions {
		o := d.Check.Proposal.Opportunity
		venue := o.Market.Venue
		if !d.Check.At.Equal(at) || o.ID == "" || seen[o.ID] || len(d.Reasons) == 0 || d.Reasons[0] == "" {
			return false
		}
		seen[o.ID] = true
		switch d.Status {
		case "allocated", "reduced":
			if d.Check.Status != tradeproposal.Eligible || o.StrategyID == "" || o.Market.Instrument == "" || d.CostMicros <= 0 || d.CostMicros > left[venue] {
				return false
			}
			left[venue] -= d.CostMicros
		case "deferred":
			if d.CostMicros != 0 {
				return false
			}
		default:
			return false
		}
	}
	return left[tradeproposal.AlpacaPaper] == 0 && left[tradeproposal.KalshiSim] == 0
}

func overviewAllocation(plan portfolio.Plan) *OverviewAllocation {
	a := &OverviewAllocation{At: plan.Snapshot.At, Idle: overviewUSD(plan.IdleMicros)}
	for _, d := range plan.Decisions {
		p := d.Check.Proposal.Opportunity
		a.Decisions = append(a.Decisions, OverviewDecision{
			Opportunity: p.ID, Strategy: p.StrategyID, Venue: p.Market.Venue,
			Symbol: p.Market.Instrument, Side: p.Market.Side, Status: d.Status,
			Cost: overviewUSD(d.CostMicros), Risk: overviewUSD(max(d.RiskMicros, d.CostMicros)), Reasons: d.Reasons,
		})
	}
	return a
}
