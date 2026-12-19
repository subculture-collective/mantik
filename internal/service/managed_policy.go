package service

import (
	"context"
	"math/big"
	"reflect"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// ManagedPolicy is part of both the runtime schedule and the independent
// standing approval. Omitting it preserves existing schedule identities.
type ManagedPolicy struct {
	// StockRisk opts a standing cash screen into stressed stock sizing.
	StockRisk               bool `json:",omitempty"`
	Capital                 portfolio.CapitalPolicy
	Risk                    portfolio.RiskPolicy
	Framework               account.ComplianceFramework
	RequireBrokerSettlement bool
	LossLimitsOnly          bool
}

// BrokerControls comes from a trusted, private broker adapter. Broker and
// capped modes require flow-adjusted reference levels for the current NY day.
// Neither a browser nor a proposed trade can supply these amounts.
type BrokerControls struct {
	AccountID                         string
	ObservedAt                        time.Time
	DayOpeningMicros, HighWaterMicros int64
	Settlement                        *account.SettlementEvidence
	Legacy                            *account.LegacyPDTWindow
}

func (p ManagedPolicy) valid(s PortfolioSchedule) bool {
	if p.StockRisk && (!s.AutoDispatch || !s.Protect || !s.Reevaluate || s.Screen == nil || s.Sizing == nil || s.Binding.SharedParent == "" ||
		!p.LossLimitsOnly || p.Framework != account.CashSettlement || p.Capital.Mode != portfolio.CapitalSimulated ||
		p.Risk.StockPositionBPS <= 0 || p.Risk.StockPositionBPS > 500 || p.Risk.TradeRiskBPS > 50 || p.Risk.DailyLossBPS > 200 || p.Risk.DrawdownBPS > 1000 ||
		p.Risk.ReserveBPS < 2000 || p.Risk.StockBPS+p.Risk.KalshiBPS > 10000-p.Risk.ReserveBPS) {
		return false
	}
	switch p.Framework {
	case account.AlpacaIntraday, account.CashSettlement, account.LegacyPDT, account.UnleveragedMargin:
	default:
		return false
	}
	c := p.Capital
	switch c.Mode {
	case portfolio.CapitalSimulated:
		if c.StartingMicros <= 0 || c.CapMicros != 0 {
			return false
		}
	case portfolio.CapitalBroker, portfolio.CapitalCapped:
		if c.StartingMicros != 0 || c.MaxAge <= 0 || c.MaxAge > s.Binding.Budget.MaxAge || c.Mode == portfolio.CapitalBroker && c.CapMicros != 0 || c.Mode == portfolio.CapitalCapped && c.CapMicros <= 0 {
			return false
		}
	default:
		return false
	}
	_, err := portfolio.EvaluateRisk(p.Risk, portfolio.RiskInput{EquityMicros: 1, HighWaterMicros: 1, DayOpeningMicros: 1})
	return err == nil
}

// SetBrokerControls supplies the private read-only adapter before startup.
// A required reading that cannot be refreshed prevents new commitments.
func (w *PortfolioRuntime) SetBrokerControls(read func() (BrokerControls, error)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.evidence = read
}

func (w *PortfolioRuntime) controls(s PortfolioSchedule, at time.Time) (BrokerControls, error) {
	w.mu.Lock()
	read := w.evidence
	w.mu.Unlock()
	p := s.Managed
	if read == nil {
		if p.RequireBrokerSettlement || p.Capital.Mode != portfolio.CapitalSimulated || p.Framework == account.LegacyPDT {
			return BrokerControls{}, errRuntime
		}
		return BrokerControls{}, nil
	}
	c, err := read()
	day, _ := portfolioNewYorkDay(at)
	age := s.Binding.Budget.MaxAge
	if err != nil || c.AccountID != s.Binding.BrokerAccountID || c.ObservedAt.Before(day) || c.ObservedAt.After(at) || at.Sub(c.ObservedAt) > age ||
		p.RequireBrokerSettlement && c.Settlement == nil || p.Framework == account.LegacyPDT && c.Legacy == nil {
		return BrokerControls{}, errRuntime
	}
	if e := c.Settlement; e != nil {
		if e.ObservedAt.After(c.ObservedAt) || at.Sub(e.ObservedAt) > age {
			return BrokerControls{}, errRuntime
		}
	}
	if c.Legacy != nil && c.Legacy.End.After(c.ObservedAt) {
		return BrokerControls{}, errRuntime
	}
	return c, nil
}

func (p ManagedPolicy) riskInput(books storage.PositionBook, s PortfolioSchedule, a alpaca.PaperAccountStatus, c BrokerControls, at, bookAt time.Time) (portfolio.RiskInput, error) {
	var none portfolio.RiskInput
	equity, ok := paperMicros(a.Equity)
	if !ok {
		return none, errPortfolioSizing
	}
	e := portfolio.CapitalEvidence{AccountID: a.AccountID, Currency: "USD", Source: "alpaca_paper", AsOf: a.ReadAt, BrokerEquityMicros: equity}
	if p.Capital.Mode == portfolio.CapitalSimulated {
		at = bookAt
		results, err := managedResults(books, s.Binding.KalshiSleeveID, at)
		if err != nil {
			return none, err
		}
		e.Source, e.AsOf, e.Results = "bound_paper_books", at, results
	}
	cap, err := portfolio.EvaluateCapital(p.Capital, e, at)
	if err != nil {
		return none, err
	}
	if p.Capital.Mode == portfolio.CapitalSimulated {
		return simulatedRisk(p.Capital.StartingMicros, e.Results, at), nil
	}
	in := portfolio.RiskInput{EquityMicros: cap.EquityMicros, DayOpeningMicros: c.DayOpeningMicros, HighWaterMicros: c.HighWaterMicros}
	if p.Capital.Mode == portfolio.CapitalCapped {
		in.HighWaterMicros = min(in.HighWaterMicros, p.Capital.CapMicros)
		in.DayOpeningMicros = min(in.DayOpeningMicros, p.Capital.CapMicros)
	}
	return in, nil
}

func compliance(p ManagedPolicy, a alpaca.PaperAccountStatus, at time.Time, age time.Duration, settlement account.SettlementSummary, legacy *account.LegacyPDTWindow, cost int64) account.ComplianceResult {
	evidence := account.BrokerEvidence{Equity: a.Equity, MaintenanceMargin: a.MaintenanceMargin,
		AccountID: a.AccountID, Status: a.Status, Blocked: a.Blocked, TradeSuspended: a.TradeSuspended, ReadAt: a.ReadAt, At: at, MaxAge: age,
		Cash: a.Cash, NonMarginableBuyingPower: a.NonMarginableBuyingPower, SettledCash: big.NewRat(settlement.AvailableMicros, 1_000_000).FloatString(6),
	}
	if a.EffectiveBuyingPower != nil {
		evidence.EffectiveBuyingPower = *a.EffectiveBuyingPower
	}
	return account.CheckCompliance(p.Framework, evidence, account.ComplianceRequest{Side: "buy", PotentialSameDayExit: true, Cost: big.NewRat(cost, 1_000_000).FloatString(6)}, legacy)
}

type managedReading struct {
	at                          time.Time
	stockVersion, kalshiVersion int64
	view                        ManagedOverview
	entry                       portfolio.EntryLimits
}

func (w *PortfolioRuntime) screenLimits(ctx context.Context, store PortfolioRuntimeStore, s PortfolioSchedule, bookAt time.Time, stockCost int64) (policy portfolio.Policy, err error) {
	if s.Managed == nil {
		return w.size(ctx, s)
	}
	var reading *managedReading
	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.managed = reading
	}()
	a, err := w.capacity(ctx, s)
	if err != nil {
		return policy, err
	}
	at := time.Now().UTC()
	controls, err := w.controls(s, at)
	if err != nil {
		return policy, err
	}
	r := PortfolioReadback{Binding: s.Binding, At: bookAt}
	books, err := r.readBooks(ctx, store)
	if err != nil {
		return policy, err
	}
	if _, err = r.reconcileBooks(books); err != nil {
		return policy, err
	}
	limited, m, err := managedLimits(s, a, books, controls, at, bookAt, stockCost)
	if err != nil {
		return policy, err
	}
	reading = &m
	return limited, nil
}

func managedLimits(s PortfolioSchedule, a alpaca.PaperAccountStatus, books storage.PositionBook, c BrokerControls, at, bookAt time.Time, stockCost int64) (portfolio.Policy, managedReading, error) {
	var empty managedReading
	p := *s.Managed
	policy, err := SizedPortfolioPolicy(s.Policy, a, at, *s.Sizing)
	if err != nil {
		return portfolio.Policy{}, empty, err
	}
	settled, err := account.ReconcileSettlements(books.Stock, bookAt, c.Settlement)
	if err != nil {
		return portfolio.Policy{}, empty, err
	}
	in, err := p.riskInput(books, s, a, c, at, bookAt)
	if err != nil {
		return portfolio.Policy{}, empty, err
	}
	// The allocator charges the current snapshot's pending and deployed cost
	// against this gross ceiling. Rechecking our own reservation before POST
	// must not subtract it a second time.
	limits, err := portfolio.EvaluateRisk(p.Risk, in)
	if err != nil {
		return portfolio.Policy{}, empty, err
	}
	e := portfolio.EntryLimits{TradeMicros: limits.TradeRiskMicros, RiskMicros: min(limits.RemainingRiskMicros, in.EquityMicros-limits.ReserveMicros), SettledMicros: settled.AvailableMicros, Reason: limits.Reason}
	// Eligibility for any nonzero quantity. The allocator checks the exact
	// total including fees against every cash, broker and instrument cap.
	check := compliance(p, a, at, s.Binding.Budget.MaxAge, settled, c.Legacy, stockCost)
	if !check.Allowed {
		e.StockReason = string(check.Code)
	}
	if p.StockRisk {
		if !p.valid(s) {
			return portfolio.Policy{}, empty, errPortfolioSizing
		}
		e.StockRisk = true
		// Concurrent loss exposure has its own ceiling even on a winning day.
		e.RiskMicros = min(e.RiskMicros, in.EquityMicros/50)
		for id, limit := range policy.Strategies {
			policy.Strategies[id] = min(limit, in.EquityMicros/5)
		}
	}
	policy.Entry = &e
	group := s.Sizing.StockGroup
	stockLimit := min(policy.Groups[group], limits.StockMicros)
	if p.Framework == account.AlpacaIntraday {
		equity, ok := paperMicros(a.Equity)
		maintenance, known := paperMicros(a.MaintenanceMargin)
		if !ok || !known {
			e.StockReason = string(account.ComplianceMaintenance)
			stockLimit = 0
		} else {
			stockLimit = min(stockLimit, max(0, equity-maintenance))
		}
	}
	if s.Binding.SharedParent != "" && !p.StockRisk {
		cash, err := account.SharedScreenLimit(books.Stock)
		if err != nil {
			return portfolio.Policy{}, empty, err
		}
		bound, ok := stockMicrosFloor(cash)
		if !ok {
			return portfolio.Policy{}, empty, errPortfolioSizing
		}
		stockLimit = min(stockLimit, bound)
	}
	policy.Groups[group] = stockLimit
	const sim = "managed-kalshi"
	if _, exists := policy.Groups[sim]; exists {
		return portfolio.Policy{}, empty, errPortfolioSizing
	}
	policy.Groups[sim] = min(limits.KalshiMicros, s.Binding.Budget.KalshiLimitMicros)
	for key, rule := range policy.Instruments {
		if key.Venue == portfolio.Stocks {
			rule.LimitMicros = min(rule.LimitMicros, limits.StockPositionMicros)
		} else {
			rule.LimitMicros = min(rule.LimitMicros, limits.KalshiPositionMicros)
			rule.Groups = append(append([]string{}, rule.Groups...), sim)
		}
		policy.Instruments[key] = rule
	}
	view := ManagedOverview{
		Mode: string(p.Capital.Mode), Framework: string(p.Framework), AsOf: at.Format(time.RFC3339Nano),
		BrokerEquity: brokerAmount(a.Equity), BrokerCash: brokerAmount(a.Cash), BuyingPower: brokerAmount(a.BuyingPower),
		ManagedEquity: overviewUSD(in.EquityMicros), Settled: overviewUSD(settled.AvailableMicros), Unsettled: overviewUSD(settled.UnsettledMicros),
		SettlementSource: "Local T+1 ledger", DailyLoss: overviewUSD(limits.DailyLossMicros), Drawdown: overviewUSD(limits.DrawdownMicros),
		StockLimit: overviewUSD(stockLimit), KalshiLimit: overviewUSD(policy.Groups[sim]),
	}
	if c.Settlement != nil {
		view.SettlementSource = "Local ledger and broker"
	}
	if !settled.NextSettlement.IsZero() {
		view.NextSettlement = settled.NextSettlement.Format(time.DateOnly)
	}
	if a.EffectiveBuyingPower != nil {
		view.BuyingPower = brokerAmount(*a.EffectiveBuyingPower)
	}
	return policy, managedReading{at: at, stockVersion: books.Stock.Version, kalshiVersion: books.Kalshi.Version, view: view, entry: e}, nil
}

func brokerAmount(value string) string {
	n, ok := paperMicros(value)
	if !ok {
		return ""
	}
	return overviewUSD(n)
}

// Use the same reservation version as the overview. Reading standing
// authority here cannot grant it or reserve funds.
func (w *PortfolioRuntime) sessionHeadroom(ctx context.Context, store PortfolioRuntimeStore, r PortfolioReadback, at time.Time) int64 {
	if w.standing == nil {
		return -1
	}
	p, err := w.standing()
	if err != nil || !reflect.DeepEqual(p.Schedule, w.schedule) || !p.validSessionLimit() {
		return -1
	}
	if p.lossLimitsOnly() {
		return p.Schedule.Policy.RemainingRiskMicros
	}
	b := r.Binding
	rows, err := store.PortfolioReservations(ctx, b.Budget.ID, b.StockBookID, b.KalshiBookID, nil)
	if err != nil || int64(len(rows)) != r.ReservationVersion {
		return -1
	}
	return (standingStore{policy: p, at: at}).sessionLeft(rows)
}

// Never fetch the broker from a browser request. A changed owner book
// invalidates the previous reading until the next successful review.
func (w *PortfolioRuntime) managedOverview(r PortfolioReadback, at time.Time, session int64, ownership ...map[string]portfolio.Attribution) *ManagedOverview {
	p := w.schedule.Managed
	if p == nil {
		return nil
	}
	w.mu.Lock()
	m, status := w.managed, w.status
	w.mu.Unlock()
	if m == nil || at.Before(m.at) || at.Sub(m.at) > w.schedule.Binding.Budget.MaxAge || m.stockVersion != r.Stocks.Version || m.kalshiVersion != r.Kalshi.Version || status.Review != "healthy" {
		return &ManagedOverview{Mode: string(p.Capital.Mode), Framework: string(p.Framework), Reason: "A fresh review of the account and both books is required."}
	}
	result := m.view
	snapshot := r.Capital
	var owners map[string]portfolio.Attribution
	if len(ownership) == 1 {
		owners = ownership[0]
	}
	deployed := snapshot.Stocks.DeployedMicros + snapshot.Kalshi.DeployedMicros
	open := deployed + snapshot.Stocks.PendingMicros + snapshot.Kalshi.PendingMicros
	if m.entry.StockRisk {
		for _, c := range r.Stocks.Statement.Commitments {
			if risk := owners[c.ID].RiskMicros; risk > 0 {
				open += risk - c.PendingMicros - c.DeployedMicros
			}
		}
	}
	result.StockRisk = m.entry.StockRisk
	result.OpenRisk = overviewUSD(open)
	result.Deployed = overviewUSD(deployed)
	result.Allocated = overviewUSD(snapshot.Budget.AuthorizedMicros - snapshot.Budget.ReserveMicros)
	result.AvailableCash = overviewUSD(min(snapshot.UncommittedMicros, snapshot.Stocks.Balance.AvailableMicros+snapshot.Kalshi.Balance.AvailableMicros))
	remaining := max(0, m.entry.RiskMicros-open)
	remaining = min(remaining, w.schedule.Policy.RemainingRiskMicros, snapshot.UncommittedMicros)
	if session >= 0 {
		remaining = min(remaining, session)
	}
	result.RemainingRisk = overviewUSD(remaining)
	result.TradeRisk = overviewUSD(min(m.entry.TradeMicros, remaining))
	result.Pending = overviewUSD(snapshot.Stocks.PendingMicros)
	switch {
	case m.entry.Reason != "":
		result.Reason = managedReason(m.entry.Reason)
	case session < 0:
		result.RemainingRisk, result.TradeRisk = "", ""
		result.Reason = "Standing approval or session reservations are unavailable."
	case session == 0:
		result.Reason = "The session spending limit has been reached."
	case remaining == 0:
		result.Reason = "No risk capacity remains after outstanding commitments and cash reserves."
	case m.entry.StockReason != "":
		result.Reason = managedReason(m.entry.StockReason)
	case m.entry.SettledMicros <= snapshot.Stocks.PendingMicros:
		result.Reason = "Stock entries need additional settled funds."
	case status.Protection != "healthy" || status.Entry == "paused" || status.Entry == "disabled":
		result.Reason = "New entries are paused."
	case status.Entry == "refused":
		result.Reason = "The latest entry failed its approval or execution checks."
	default:
		result.Reason = "Each entry still requires a fresh quote, available funds and execution checks."
	}
	return &result
}

func managedReason(code string) string {
	switch code {
	case "daily_loss_limit":
		return "Daily loss limit reached."
	case "drawdown_limit":
		return "Portfolio drawdown limit reached."
	case "maintenance_capacity_unavailable":
		return "Insufficient verified maintenance excess for stock purchases."
	case "legacy_pdt_limit":
		return "A same-day exit could exceed the legacy day trade limit."
	case "legacy_pdt_window_incomplete":
		return "Complete broker day trade history is unavailable."
	case "settled_cash_unavailable":
		return "Stock entries need additional settled funds."
	case "insufficient_capital":
		return "Insufficient capital for new positions."
	default:
		return "Account restrictions prevent new purchases."
	}
}
