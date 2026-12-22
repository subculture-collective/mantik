package service

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// PortfolioScreen opts a standing schedule into reusable stock rules. Existing
// per-instrument restrictions take precedence over the universe limit.
type PortfolioScreen struct {
	Models                                []PortfolioModelConfig
	Feedback                              []FeedbackPolicy
	StockLimitMicros, ContractLimitMicros int64
}

func (s PortfolioSchedule) validScreen() bool {
	c := s.Screen
	if s.Recurrence == nil || !s.Recurrence.Stock || s.Sizing == nil || !s.Reevaluate ||
		s.Interval < 5*time.Second || s.Interval > 15*time.Second ||
		c.StockLimitMicros <= 0 || c.ContractLimitMicros < 0 || len(c.Models) == 0 || len(c.Models) > 4 ||
		s.Discovery != nil && (len(s.Discovery.Stocks) != 0 || !s.Recurrence.Kalshi || c.ContractLimitMicros == 0 || s.Discovery.Kalshi == nil || s.Discovery.Kalshi.Basis != s.Policy.ComparisonBasis) {
		return false
	}
	seen := map[string]bool{}
	for _, model := range c.Models {
		id := model.StrategyID()
		if !model.valid() || seen[id] || !slices.Contains(s.Sizing.StockStrategies, id) || s.Policy.Strategies[id] <= 0 {
			return false
		}
		seen[id] = true
	}
	feedback := map[string]bool{}
	for _, f := range c.Feedback {
		if feedback[f.StrategyID] || f.CapMicros > s.Policy.Strategies[f.StrategyID] ||
			f.Venue == portfolio.Stocks && (f.Book != s.Binding.StockBookID || !seen[f.StrategyID] || f.StrategyVersion != PortfolioDailyPullbackStrategyVersion) ||
			f.Venue == portfolio.Kalshi && (f.Book != s.Binding.KalshiBookID || f.Sleeve != s.Binding.KalshiSleeveID) {
			return false
		}
		feedback[f.StrategyID] = true
		if !f.valid(s.Start) || f.DeclaredAt.Before(s.Start) {
			return false
		}
	}
	return true
}

func (c PortfolioScreen) approves(e ScreenEvidence) bool {
	return slices.Contains(c.Models, e.Model.Config) && e.Asset.Symbol != "SPY"
}

// ScreenEvidence is the finalized, replayable decision input. The runtime
// never accepts it from a file. One review commits quotes, costs, decisions
// and the comparison atomically, without consuming legacy registry slots.
type ScreenEvidence struct {
	OrderCeilingMicros int64 `json:",omitempty"`
	Asset              alpaca.PortfolioAsset
	Session            alpaca.Session
	Model              PortfolioStockModel
	Quote              alpaca.PortfolioQuote
}

func (e ScreenEvidence) target() int64 {
	price, ok := bpsPrice(e.Quote.AskCents*10000, e.Model.Config.TargetBPS)
	if !ok {
		return 0
	}
	return price / 10_000 * 10_000
}

func (e ScreenEvidence) input(at time.Time, basis string) (PortfolioInput, bool) {
	q, m, session := e.Quote, e.Model, e.Session
	proposed := q.ReceivedAt
	const age = 30 * time.Second
	if basis == "" || e.Asset.ID != m.AssetID || e.Asset.Symbol != m.Symbol || m.Symbol != q.Symbol || m.Symbol == "SPY" ||
		m.AsOf.After(proposed) || proposed.Sub(m.AsOf) > 2*time.Hour || proposed.After(at) || at.Sub(q.ObservedAt) >= age ||
		session.InputID == "" || session.Revision < 1 || q.ObservedAt.Before(session.OpenAt) || !at.Before(session.CloseAt) ||
		q.BidSize <= 0 || q.AskSize <= 0 || q.AskCents <= 0 || q.BidCents <= 0 || q.BidCents > q.AskCents || q.AskCents > math.MaxInt64/100000 ||
		q.ObservedAt.After(proposed) {
		return PortfolioInput{}, false
	}
	day, err := time.Parse(time.DateOnly, session.Date)
	previous, ok := exchangecalendar.At(at).Previous(day)
	if err != nil || !ok || previous.Format(time.DateOnly) != m.ReferenceDate || exchangecalendar.NewYork(at).Format(time.DateOnly) != session.Date {
		return PortfolioInput{}, false
	}
	bid, ask := q.BidCents*10000, q.AskCents*10000
	evaluated := EvaluatePortfolioStockModel(m, PortfolioModelQuote{Symbol: q.Symbol, BidMicros: bid, AskMicros: ask, BidSize: q.BidSize, AskSize: q.AskSize, ObservedAt: q.ObservedAt, AvailableAt: proposed, SHA256: q.SHA256}, proposed)
	// Round on the executable cent grid, tightening both protective levels.
	stop := (evaluated.StopMicros + 9999) / 10000 * 10000
	floor := max((m.MinEntryMicros+9999)/10000*10000, stop+10000)
	if !evaluated.Eligible || stop >= bid || floor > ask || e.target() <= ask {
		return PortfolioInput{}, false
	}
	// Never charge less than the observed spread. The historical result
	// already includes the configured spread and fees.
	spread := ((q.AskCents-q.BidCents)*10000 + q.AskCents - 1) / q.AskCents
	edge := m.Evaluation.MeanNetBPS - max(0, spread-m.Config.SpreadBPS)
	// A stock quoted wider than protection can judge would be held unpriced.
	if edge <= 0 || spread > maxStopSpreadBPS {
		return PortfolioInput{}, false
	}
	exit := screenExit(day, session, proposed, m.Config)
	if exit.IsZero() || exit.After(evaluated.ExitBy) {
		return PortfolioInput{}, false
	}
	expiry := q.ObservedAt.Add(age)
	if expiry.After(session.CloseAt) {
		expiry = session.CloseAt
	}
	if !exit.After(expiry) || !expiry.After(at) {
		return PortfolioInput{}, false
	}
	// A repeated quote, an overnight refit, and a restart cannot authorize
	// a second order for the same strategy, asset, and session.
	o := tp.Opportunity{ID: "screen-" + workerplan.Hash([]string{session.Date, e.Asset.ID, m.StrategyID}), StrategyID: m.StrategyID, StrategyVersion: m.StrategyVersion, Market: tp.Market{Venue: tp.AlpacaPaper, Instrument: m.Symbol, Side: "buy"}}
	terms := ShadowTerms{ExpiresAt: expiry, MaxEvidenceAge: age, MaxQuoteAge: age, MinPriceMicros: floor, Plan: tp.Plan{ThesisID: m.ModelSHA256, InvalidateAtMicros: stop, ExitBy: exit}}
	units := int64(1)
	if e.OrderCeilingMicros > 0 {
		units = min(1+(e.OrderCeilingMicros-1)/ask, q.AskSize, q.BidSize, 1_000_000)
	}
	p := shadowSignal(o, workerplan.Hash(e), proposed, units, ask, terms).proposal
	quote := tp.Quote{Observation: tp.Observation{ID: workerplan.Hash(q), ObservedAt: q.ObservedAt, AvailableAt: proposed}, Market: o.Market, Tradable: true, BidMicros: bid, AskMicros: ask, AskQuantity: q.AskSize}
	if units > math.MaxInt64/ask {
		return PortfolioInput{}, false
	}
	fee, ok := bps(ask*units, m.Config.FeeBPS)
	if ok && e.OrderCeilingMicros > 0 && ask*units*m.Config.FeeBPS%10000 != 0 {
		fee++
	}
	if !ok {
		return PortfolioInput{}, false
	}
	estimate := &PortfolioEstimate{Observation: tp.Observation{ID: "screen-" + p.EvidenceID, ObservedAt: proposed, AvailableAt: proposed}, SourceID: o.ID, EvidenceID: p.EvidenceID, QuoteID: quote.ID, Basis: basis, NetEdgeBPS: edge, FeeBoundMicros: &fee}
	return PortfolioInput{Signal: PortfolioSignal{ReceivedAt: proposed, Proposal: p}, Quote: quote, Estimate: estimate, Screen: &e}, true
}

// Count trading sessions, including the entry date. Leave time to
// reconcile a covered exit before the regular closing auction.
func screenExit(day time.Time, session alpaca.Session, proposed time.Time, c PortfolioModelConfig) time.Time {
	closeAt := session.CloseAt
	if c.IntradayHolding > 0 {
		deadline := proposed.Add(c.IntradayHolding)
		if deadline.Before(closeAt.Add(-2 * time.Minute)) {
			return deadline.UTC()
		}
	} else {
		cal := exchangecalendar.At(proposed)
		for left := c.MaxHoldingSessions - 1; left > 0; {
			day = day.AddDate(0, 0, 1)
			if !cal.Session(day) {
				continue
			}
			left--
			hour := 16
			if nyseEarlyClose(day) {
				hour = 13
			}
			closeAt = time.Date(day.Year(), day.Month(), day.Day(), hour, 0, 0, 0, exchangecalendar.NewYork(proposed).Location())
		}
	}
	return closeAt.UTC().Add(-2 * time.Minute)
}

func (i PortfolioInput) screenValid(at time.Time) bool {
	if i.Screen == nil || i.Estimate == nil {
		return false
	}
	expected, ok := i.Screen.input(at, i.Estimate.Basis)
	return ok && reflect.DeepEqual(expected, i)
}

func screenReviewID(at time.Time) string { return "session-" + strconv.FormatInt(at.UnixNano(), 10) }

type screenBroker interface {
	PortfolioUniverse(context.Context) ([]alpaca.PortfolioAsset, error)
	PortfolioQuotes(context.Context, []string) ([]alpaca.PortfolioQuote, error)
	PortfolioSession(context.Context, time.Time) (alpaca.Session, error)
}
type screenHistory interface {
	DailyBarsAsOf(context.Context, string, time.Time) ([]storage.DailyBar, error)
}

type screenUniverse struct {
	at     time.Time
	assets []alpaca.PortfolioAsset
	models map[string][]PortfolioStockModel
}

// ScreenStatus contains coverage counts only. An empty eligible set is valid.
type ScreenStatus struct {
	Research, Market                                                  string
	TrainedAt, LastSweep                                              time.Time
	Universe, Evaluated, Qualified, Quoted, FailedBatches, Candidates int
	Daily                                                             *DailyScreenReport `json:",omitempty"`
}

type marketScreen struct {
	broker     screenBroker
	mu         sync.Mutex
	universe   *screenUniverse
	candidates map[string][]PortfolioInput
	progress   ScreenStatus
	report     *DailyScreenReport
	wake       chan struct{}
}

func newMarketScreen(broker screenBroker) *marketScreen {
	return &marketScreen{broker: broker, candidates: map[string][]PortfolioInput{}, wake: make(chan struct{}, 1), progress: ScreenStatus{Research: "starting", Market: "waiting"}}
}

func (m *marketScreen) status() *ScreenStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.progress
	s.Daily = m.report
	return &s
}

// Fit from immutable as-of reads, one asset at a time. Publish a complete
// generation in one swap. A partial or interrupted read never replaces it.
func (m *marketScreen) train(ctx context.Context, history screenHistory, broker screenBroker, s PortfolioSchedule, at time.Time) error {
	assets, err := broker.PortfolioUniverse(ctx)
	if err != nil || len(assets) == 0 {
		return errRuntime
	}
	u := &screenUniverse{at: at, assets: assets, models: map[string][]PortfolioStockModel{}}
	evaluated := 0
	cutoff := exchangecalendar.NewYork(at).Format(time.DateOnly)
	for _, a := range assets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		bars, err := history.DailyBarsAsOf(ctx, a.ID, at)
		if err != nil {
			return err
		}
		// DailyBarsAsOf returns the latest visible revision in ascending
		// session order. Limit parsing and retrospective work to the declared
		// tail, excluding the still-forming New York session.
		for len(bars) > 0 && bars[len(bars)-1].Date >= cutoff {
			bars = bars[:len(bars)-1]
		}
		trained := false
		for _, config := range s.Screen.Models {
			model, err := TrainPortfolioStockModel(PortfolioDailyModelInput{AssetID: a.ID, Symbol: a.Symbol, Bars: bars[max(0, len(bars)-config.MaxHistorySessions):], AsOf: at}, config)
			if err != nil {
				continue
			}
			trained = true
			if model.Evaluation.Eligible && slices.Contains(s.Sizing.StockStrategies, model.StrategyID) && s.Policy.Strategies[model.StrategyID] > 0 {
				u.models[a.Symbol] = append(u.models[a.Symbol], model)
			}
		}
		if trained {
			evaluated++
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.universe = u
	m.candidates = map[string][]PortfolioInput{}
	m.progress.TrainedAt, m.progress.Universe, m.progress.Evaluated, m.progress.Qualified = at, len(assets), evaluated, len(u.models)
	return nil
}

func (m *marketScreen) research(ctx context.Context, store PortfolioRuntimeStore, broker screenBroker, s PortfolioSchedule, clock Clock) {
	history, ok := store.(screenHistory)
	for ctx.Err() == nil {
		at := clock.Now().UTC()
		good := ok && m.train(ctx, history, broker, s, at) == nil
		m.mu.Lock()
		m.progress.Research = "unavailable"
		if good {
			m.progress.Research = "healthy"
			if m.progress.Evaluated == 0 {
				m.progress.Research = "no_history"
			} else if m.progress.Qualified == 0 {
				m.progress.Research = "no_eligible_models"
			}
		}
		m.mu.Unlock()
		delay := 5 * time.Minute
		if good {
			delay = time.Hour
			// Include a final premarket refresh even if the process started late.
			local := exchangecalendar.NewYork(at)
			premarket := time.Date(local.Year(), local.Month(), local.Day(), 9, 0, 0, 0, local.Location())
			if premarket.After(clock.Now()) {
				delay = min(delay, premarket.Sub(clock.Now()))
			}
		}
		if clock.Wait(ctx, delay) != nil {
			return
		}
	}
}

func (m *marketScreen) scan(ctx context.Context, broker screenBroker, s PortfolioSchedule, clock Clock) {
	for ctx.Err() == nil {
		at := clock.Now().UTC()
		m.mu.Lock()
		u := m.universe
		m.mu.Unlock()
		_, _, open := s.window(at, "stock")
		delay := 10 * time.Second
		state := "closed"
		if open {
			state = "unavailable"
			if u != nil && at.Sub(u.at) < 2*time.Hour {
				cal, err := broker.PortfolioSession(ctx, at)
				if err == nil && !at.Before(cal.OpenAt) && at.Before(cal.CloseAt) {
					m.sweep(ctx, broker, s, clock, u, cal)
					if delay := 30*time.Second - clock.Now().Sub(at); delay > 0 && clock.Wait(ctx, delay) != nil {
						return
					}
					continue
				}
			}
		}
		m.mu.Lock()
		m.progress.Market = state
		m.progress.Candidates = 0
		m.candidates = map[string][]PortfolioInput{}
		m.mu.Unlock()
		if clock.Wait(ctx, delay) != nil {
			return
		}
	}
}

func (m *marketScreen) sweep(ctx context.Context, broker screenBroker, s PortfolioSchedule, clock Clock, u *screenUniverse, session alpaca.Session) {
	failures, quoted := 0, 0
	for batch := range slices.Chunk(u.assets, alpaca.MaxPortfolioQuoteSymbols) {
		if _, _, ok := s.window(clock.Now(), "stock"); !ok || !clock.Now().Before(session.CloseAt) {
			return
		}
		symbols := make([]string, len(batch))
		group := map[string]alpaca.PortfolioAsset{}
		for j, a := range batch {
			symbols[j] = a.Symbol
			group[a.Symbol] = a
		}
		quotes, err := broker.PortfolioQuotes(ctx, symbols)
		if err != nil {
			failures++
			quotes = nil
		}
		quoted += len(quotes)
		found := map[string][]PortfolioInput{}
		for _, q := range quotes {
			for _, model := range u.models[q.Symbol] {
				e := ScreenEvidence{Asset: group[q.Symbol], Model: model, Quote: q, Session: session}
				if s.Managed != nil && s.Managed.StockRisk {
					e.OrderCeilingMicros = s.Screen.StockLimitMicros
				}
				if row, ok := e.input(clock.Now().UTC(), s.Policy.ComparisonBasis); ok {
					found[q.Symbol] = append(found[q.Symbol], row)
				}
			}
		}
		m.mu.Lock()
		if m.universe != u {
			m.mu.Unlock()
			return
		}
		for _, symbol := range symbols {
			delete(m.candidates, symbol)
		}
		maps.Copy(m.candidates, found)
		m.mu.Unlock()
		if len(found) > 0 {
			select {
			case m.wake <- struct{}{}:
			default:
			}
		}
		delay := 600 * time.Millisecond
		if err != nil {
			delay = time.Duration(min(failures, 6)) * time.Second
		}
		if clock.Wait(ctx, delay) != nil {
			return
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.progress.LastSweep, m.progress.Quoted, m.progress.FailedBatches = clock.Now().UTC(), quoted, failures
	m.progress.Market = "healthy"
	if failures != 0 || quoted == 0 {
		m.progress.Market = "degraded"
	}
}

func (m *marketScreen) inputs(at time.Time, s PortfolioSchedule) []PortfolioInput {
	if _, _, ok := s.window(at, "stock"); !ok {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var rows []PortfolioInput
	for _, batch := range m.candidates {
		for _, i := range batch {
			if at.Before(i.Signal.Proposal.ExpiresAt) && !at.Before(i.Signal.Proposal.ProposedAt) && !i.Signal.Proposal.ExpiresAt.After(s.End) {
				rows = append(rows, i)
			}
		}
	}
	slices.SortFunc(rows, func(a, b PortfolioInput) int {
		if n := cmp.Compare(b.Estimate.NetEdgeBPS, a.Estimate.NetEdgeBPS); n != 0 {
			return n
		}
		return cmp.Compare(a.Signal.Proposal.Opportunity.ID, b.Signal.Proposal.Opportunity.ID)
	})
	m.progress.Candidates = len(rows)
	return rows[:min(len(rows), 64)]
}

// Coalesce market events while keeping a periodic shared review even when
// the stock venue is closed. Protection has its own worker and clock.
func (m *marketScreen) reviews(ctx context.Context, review func()) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-m.wake:
		case <-timer.C:
		}
		review()
		timer.Reset(30 * time.Second)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

// current rereads the winner's quote. IEX changes its best quote many times a
// second, so a refused quote is read again before the entry is given up. The
// order keeps the approved limit and size throughout.
func (m *marketScreen) current(ctx context.Context, broker screenBroker, r PortfolioReview, d PortfolioDispatch, minEdge int64) error {
	i, err := dispatchInput(r, d)
	if err != nil {
		return err
	}
	if i.Screen == nil {
		if i.Signal.Kalshi == nil {
			return errRuntime
		}
		return nil
	}
	for attempt := 1; ; attempt++ {
		reason := m.supports(ctx, broker, r, d, i, minEdge)
		if reason == "" {
			return nil
		}
		if attempt == quoteAttempts || !pause(ctx, quoteDelay) {
			return errors.New(reason)
		}
	}
}

// supports names why one fresh quote cannot carry the approved entry. An
// empty reason means the approved limit is marketable and still worth taking.
func (m *marketScreen) supports(ctx context.Context, broker screenBroker, r PortfolioReview, d PortfolioDispatch, i PortfolioInput, minEdge int64) string {
	old := i.Screen.Quote
	rows, err := broker.PortfolioQuotes(ctx, []string{old.Symbol})
	if err != nil || len(rows) != 1 {
		return "quote_unavailable"
	}
	q := rows[0]
	switch {
	case q.Symbol != old.Symbol || q.ObservedAt.Before(old.ObservedAt) || q.ReceivedAt.Before(old.ReceivedAt):
		return "quote_out_of_order"
	case q.AskCents > old.AskCents:
		return "ask_above_limit"
	case q.BidCents*10_000 <= i.Signal.Proposal.Plan.InvalidateAtMicros:
		return "bid_at_stop"
	case q.AskSize < 1:
		return "size_too_small"
	}
	if i.Screen.OrderCeilingMicros > 0 {
		funded, err := dispatchAllocation(r.Plan, d.OpportunityID)
		if err != nil || min(q.BidSize, q.AskSize) < funded.Quantity.Units+min(funded.Quantity.Nanos, 1) {
			return "size_too_small"
		}
	}
	fresh := *i.Screen
	fresh.Quote = q
	updated, ok := fresh.input(q.ReceivedAt, i.Estimate.Basis)
	if !ok {
		return "model_refused_quote"
	}
	if updated.Estimate.NetEdgeBPS < min(minEdge, i.Estimate.NetEdgeBPS) {
		return "edge_below_minimum"
	}
	return ""
}

func (w *PortfolioRuntime) reviewLimits(ctx context.Context, store PortfolioRuntimeStore, in PortfolioInbox, at time.Time, stockCost int64) (portfolio.Policy, error) {
	s := w.schedule
	if s.Screen == nil {
		return w.limits(ctx)
	}
	positions, err := store.PositionBindings(ctx)
	if err != nil {
		return portfolio.Policy{}, err
	}
	rules := maps.Clone(s.Policy.Instruments)
	if rules == nil {
		rules = map[portfolio.Instrument]portfolio.InstrumentRule{}
	}
	add := func(venue portfolio.Venue, symbol string, fractional bool) {
		k := portfolio.Instrument{Venue: venue, Symbol: symbol}
		limit := s.Screen.StockLimitMicros
		if venue == portfolio.Kalshi {
			limit = s.Screen.ContractLimitMicros
		}
		if prev, exists := rules[k]; exists {
			limit = min(limit, prev.LimitMicros)
			prev.LimitMicros = limit
			prev.Fractionable = prev.Fractionable && fractional
			rules[k] = prev
			return
		}
		rules[k] = portfolio.InstrumentRule{LimitMicros: limit, EntryAllowed: limit > 0, Fractionable: fractional, Groups: []string{}}
	}
	for _, i := range in.Screen {
		add(portfolio.Stocks, i.Screen.Asset.Symbol, i.Screen.Asset.Fractionable)
	}
	for _, k := range in.Kalshi {
		for _, intent := range k.Decision.Intents {
			add(portfolio.Kalshi, intent.Order.MarketTicker, false)
		}
	}
	for _, b := range positions {
		if b.Book == s.Binding.StockBookID {
			add(portfolio.Stocks, b.Plan.Market.Instrument, true)
		}
		if b.Book == s.Binding.KalshiBookID {
			add(portfolio.Kalshi, b.Plan.Market.Instrument, false)
		}
	}
	s.Policy.Instruments = rules
	sized, err := w.screenLimits(ctx, store, s, at, stockCost)
	if err != nil || s.Managed != nil || s.Sizing == nil || s.Binding.SharedParent == "" {
		return sized, err
	}
	// Every screen entry shares the child's incubation pool. Reducing the
	// stock group charges existing commitments before sizing any new order.
	book, err := store.CappedBook(ctx, s.Binding.StockBookID)
	if err != nil || book.Config.ID != s.Binding.StockBookID || book.Config.BrokerAccountID != s.Binding.BrokerAccountID || book.Config.SharedParent != s.Binding.SharedParent {
		return portfolio.Policy{}, errPortfolioSizing
	}
	limit, err := account.SharedScreenLimit(book)
	if err != nil {
		return portfolio.Policy{}, errPortfolioSizing
	}
	capMicros, ok := stockMicrosFloor(limit)
	if !ok {
		return portfolio.Policy{}, errPortfolioSizing
	}
	group := s.Sizing.StockGroup
	sized.Groups[group] = min(sized.Groups[group], capMicros)
	return sized, nil
}
