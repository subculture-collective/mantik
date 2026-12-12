package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // the daily case limit counts New York days

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/secfilings"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

const SecMarketWorkerCapability = "sec_market_intake"

// SecMarketWorkerInterval is the wait between polls of EDGAR's
// current-filings feed.
const SecMarketWorkerInterval = 10 * time.Minute

// SecMarketRequestInterval paces this intake's EDGAR requests to at most two
// a second, a fifth of EDGAR's fair-access limit of ten. The client it shares
// with the per-filer copy intake also keeps all requests 120 ms apart.
const SecMarketRequestInterval = 500 * time.Millisecond

// SecMarketPurchaseThresholdCents is the smallest open-market purchase, in
// total for one filing, that opens a research case: $100,000. Directors
// often buy a token amount after joining a board; a six-figure purchase of
// the insider's own money is the kind worth a look.
const SecMarketPurchaseThresholdCents = 100_000_00

// SecMarketMaxCasesPerDay bounds the research cases the intake opens in one
// New York calendar day, so research is not flooded. Purchases over the limit
// are recorded with outcome daily_limit and open no case later.
const SecMarketMaxCasesPerDay = 3

const (
	secMarketFeedPages          = 5
	secMarketMaxFilingsPerCycle = 120
	secMarketRecent             = 100
	secMarketTickerRefresh      = 24 * time.Hour
	secMarketStale              = 25 * time.Minute
)

var secMarketZone, _ = time.LoadLocation("America/New_York")

// SecMarketSource is the EDGAR surface the market-wide intake reads.
type SecMarketSource interface {
	CurrentFilings(ctx context.Context, form string, start, count int) ([]secfilings.CurrentFiling, int, secfilings.RawCapture, error)
	FilingIndexFiles(ctx context.Context, cik, accession string) ([]string, secfilings.RawCapture, error)
	GetDocument(ctx context.Context, cik, accession, primaryDocument string) (secfilings.DocumentResult, error)
	IssuerTickers(ctx context.Context) (map[string][]string, secfilings.RawCapture, error)
}

// SecMarketWorker reads Form 4 filings for every US issuer from EDGAR's
// current-filings feed, retains each raw response, and opens a research case
// for a large open-market purchase by an officer or director.
// It is research input only: it creates no copy observation, follow intent,
// order or decision.
type SecMarketWorker struct {
	source  SecMarketSource
	journal *secfilings.Journal
	pace    time.Duration

	mu            sync.RWMutex
	polled        time.Time
	failure       bool
	lastErrorCode string
	capacityFull  bool
	recent        []secfilings.MarketFiling
	tickers       map[string][]string
	tickersAt     time.Time
	lastRequest   time.Time
}

func NewSecMarketWorker(source SecMarketSource, journal *secfilings.Journal) (*SecMarketWorker, error) {
	if source == nil || journal == nil {
		return nil, errors.New("sec market intake requires a source and private journal")
	}
	recent, err := journal.RecentMarketFilings(secMarketRecent)
	if err != nil {
		return nil, err
	}
	return &SecMarketWorker{source: source, journal: journal, pace: SecMarketRequestInterval, recent: recent}, nil
}

// SecMarketFilings is what the intake has read lately.
type SecMarketFilings struct {
	Configured     bool                      `json:"configured"`
	ThresholdCents int64                     `json:"threshold_cents"`
	MaxCasesPerDay int                       `json:"max_cases_per_day"`
	PolledAt       time.Time                 `json:"polled_at,omitzero"`
	Filings        []secfilings.MarketFiling `json:"filings"`
}

// Filings lists the most recent filings, oldest first.
func (w *SecMarketWorker) Filings() SecMarketFilings {
	out := SecMarketFilings{ThresholdCents: SecMarketPurchaseThresholdCents, MaxCasesPerDay: SecMarketMaxCasesPerDay, Filings: []secfilings.MarketFiling{}}
	if w == nil {
		return out
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	out.Configured, out.PolledAt = true, w.polled
	out.Filings = append(out.Filings, w.recent...)
	return out
}

// request keeps this intake's EDGAR requests at least pace apart.
func (w *SecMarketWorker) request(ctx context.Context, clock Clock) error {
	if !w.lastRequest.IsZero() {
		if wait := w.pace - clock.Now().Sub(w.lastRequest); wait > 0 {
			if err := clock.Wait(ctx, wait); err != nil {
				return err
			}
		}
	}
	w.lastRequest = clock.Now()
	return nil
}

// secMarketFailure stops a poll. A transient EDGAR answer (403, 429, 5xx or a
// network failure) stops the whole poll, so a throttled intake backs off
// until the next interval.
type secMarketFailure struct {
	code string
	err  error
}

func (f *secMarketFailure) Error() string { return f.err.Error() }
func (f *secMarketFailure) Unwrap() error { return f.err }

func marketFail(code string, err error) error { return &secMarketFailure{code: code, err: err} }

func marketSourceFail(what string, err error) error {
	_, code := classifySecError(err)
	return marketFail(code, fmt.Errorf("%s: %w", what, err))
}

func secPermanent(err error) bool {
	return errors.Is(err, secfilings.ErrPermanent) || errors.Is(err, secfilings.ErrInvalidInput)
}

// Cycle polls the feed once and reads every new Form 4 filing it lists.
func (w *SecMarketWorker) Cycle(ctx context.Context, store storage.SECMarketResearchStore, clock Clock) (err error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	capacityFull := false
	defer func() {
		code := ""
		if f := (*secMarketFailure)(nil); errors.As(err, &f) {
			code = f.code
		} else if err != nil {
			code = "sec_market_cycle_failed"
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		w.polled = clock.Now().UTC()
		w.failure, w.lastErrorCode, w.capacityFull = err != nil, code, capacityFull
	}()
	record := func(cap secfilings.RawCapture, cause error) error {
		if err := w.journal.RecordRaw(secfilings.MarketScope, "", cap, cause); err != nil {
			return marketFail("sec_journal_unavailable", err)
		}
		return nil
	}

	now := clock.Now().UTC()
	if w.tickers == nil || now.Sub(w.tickersAt) >= secMarketTickerRefresh || now.Before(w.tickersAt) {
		if err := w.request(ctx, clock); err != nil {
			return err
		}
		tickers, cap, tickErr := w.source.IssuerTickers(ctx)
		if err := record(cap, tickErr); err != nil {
			return err
		}
		switch {
		case tickErr == nil:
			w.tickers, w.tickersAt = tickers, now
		case w.tickers == nil:
			return marketSourceFail("tickers directory", tickErr)
		default:
			slog.Warn("sec market intake keeps yesterday's tickers directory", "error", tickErr)
		}
	}

	// Read the feed until a page reaches filings already read. Filings are
	// read oldest first, so a backlog left by the per-poll limit is still
	// newer than every read filing and keeps paging going.
	var pending []secfilings.CurrentFiling
	seen := map[string]bool{}
	for page := range secMarketFeedPages {
		if err := w.request(ctx, clock); err != nil {
			return err
		}
		filings, entries, cap, feedErr := w.source.CurrentFilings(ctx, "4", page*secfilings.MaxFeedPageSize, secfilings.MaxFeedPageSize)
		if err := record(cap, feedErr); err != nil {
			return err
		}
		if feedErr != nil {
			return marketSourceFail("current filings", feedErr)
		}
		reached := false
		for _, f := range filings {
			if seen[f.Accession] || f.Form != "4" && f.Form != "4/A" {
				continue
			}
			seen[f.Accession] = true
			done, err := w.journal.HasFiling(secfilings.MarketScope, f.Accession)
			if err != nil {
				return marketFail("sec_journal_unavailable", err)
			}
			if done {
				reached = true
				continue
			}
			pending = append(pending, f)
		}
		if reached || entries < secfilings.MaxFeedPageSize {
			break
		}
	}
	slices.SortStableFunc(pending, func(a, b secfilings.CurrentFiling) int {
		return a.AcceptedAt.Compare(b.AcceptedAt)
	})
	pending = pending[:min(len(pending), secMarketMaxFilingsPerCycle)]

	cat, catErr := store.SECMarketResearch(ctx)
	if catErr != nil {
		return marketFail("sec_market_research_unavailable", catErr)
	}
	opened := map[string]domain.SECMarketResearchDispatch{}
	today := 0
	for _, r := range cat.Records {
		opened[r.Command.SignalID] = r
		if sameNewYorkDay(r.At, now) {
			today++
		}
	}
	capacityFull = len(cat.Records) >= cat.Capacity && cat.Capacity > 0

	for _, f := range pending {
		summary, doc, err := w.read(ctx, clock, f, record)
		if err != nil {
			return err
		}
		if doc != nil {
			w.decide(&summary, doc, clock.Now().UTC())
		}
		if summary.Outcome == "signal" {
			signal := storage.SECMarketSignalID(f.Accession)
			r, ok := opened[signal]
			switch {
			case ok:
			case today >= SecMarketMaxCasesPerDay:
				summary.Outcome = "daily_limit"
			case capacityFull:
				summary.Outcome = "case_capacity"
			default:
				receipt, openErr := store.OpenSECMarketResearch(ctx, domain.SECMarketResearchCommand{
					SignalID: signal, Accession: f.Accession, IssuerCIK: summary.IssuerCIK, Symbol: summary.Symbol,
					Question: summary.Question, PurchaseCents: summary.PurchaseCents, AcceptedAt: f.AcceptedAt,
					RetainedAt: summary.ProcessedAt, DocumentSHA256: summary.DocumentSHA256,
				}, func() time.Time { return clock.Now().UTC() })
				switch {
				case errors.Is(openErr, storage.ErrSECMarketCapacity):
					capacityFull = true
					summary.Outcome = "case_capacity"
				case openErr != nil:
					return marketFail("sec_market_case_failed", fmt.Errorf("filing %s: %w", f.Accession, openErr))
				default:
					r, ok = receipt.Record, true
					opened[signal] = r
					today++
				}
			}
			if ok {
				summary.Outcome, summary.CaseID = "case_opened", r.CaseID
			}
		}
		if summary.Outcome != "case_opened" {
			summary.Question = ""
		}
		retained, recErr := w.journal.RecordMarketFiling(summary)
		if recErr != nil {
			return marketFail("sec_journal_unavailable", recErr)
		}
		emitted, failure := 0, ""
		if summary.Outcome == "case_opened" {
			emitted = 1
		}
		if summary.Outcome == "unreadable" {
			failure = "no readable Form 4 document"
		}
		if err := w.journal.RecordFiling(secfilings.FilingItem{
			WatchID: secfilings.MarketScope, CIK: f.FilerCIK, Accession: f.Accession, Form: f.Form,
			ProcessedAt: summary.ProcessedAt, EmittedCount: emitted, Failure: failure,
		}); err != nil {
			return marketFail("sec_journal_unavailable", err)
		}
		w.mu.Lock()
		w.recent = append(w.recent, retained)
		w.recent = w.recent[max(0, len(w.recent)-secMarketRecent):]
		w.mu.Unlock()
	}
	return nil
}

// read fetches one filing's index and its Form 4 document. A filing that can
// never be read comes back with outcome unreadable and no document; a
// transient failure stops the poll and leaves the filing for the next one.
func (w *SecMarketWorker) read(ctx context.Context, clock Clock, f secfilings.CurrentFiling, record func(secfilings.RawCapture, error) error) (secfilings.MarketFiling, *secfilings.Form4Document, error) {
	summary := secfilings.MarketFiling{Accession: f.Accession, Form: f.Form, AcceptedAt: f.AcceptedAt, Outcome: "unreadable"}
	stamp := func() { summary.ProcessedAt = clock.Now().UTC() }
	if err := w.request(ctx, clock); err != nil {
		return summary, nil, err
	}
	files, cap, err := w.source.FilingIndexFiles(ctx, f.FilerCIK, f.Accession)
	if recErr := record(cap, err); recErr != nil {
		return summary, nil, recErr
	}
	if err != nil {
		if secPermanent(err) {
			stamp()
			return summary, nil, nil
		}
		return summary, nil, marketSourceFail("filing "+f.Accession+" index", err)
	}
	for _, name := range files {
		if !strings.HasSuffix(strings.ToLower(name), ".xml") {
			continue
		}
		if err := w.request(ctx, clock); err != nil {
			return summary, nil, err
		}
		res, docErr := w.source.GetDocument(ctx, f.FilerCIK, f.Accession, name)
		if recErr := record(res.Capture, docErr); recErr != nil {
			return summary, nil, recErr
		}
		if docErr != nil {
			if secPermanent(docErr) {
				continue
			}
			return summary, nil, marketSourceFail("filing "+f.Accession+" document", docErr)
		}
		doc, parseErr := secfilings.ParseForm4(res.Body)
		if parseErr != nil {
			continue
		}
		stamp()
		summary.DocumentSHA256 = res.Capture.BodySHA256
		return summary, &doc, nil
	}
	stamp()
	return summary, nil, nil
}

// decide records what the filing says and applies the signal rule: an
// original Form 4 reporting open-market purchases by an officer, director or
// 10% owner worth at least SecMarketPurchaseThresholdCents in total, from an
// issuer that maps to exactly one ticker, accepted within the last day.
func (w *SecMarketWorker) decide(s *secfilings.MarketFiling, doc *secfilings.Form4Document, now time.Time) {
	s.IssuerCIK, s.IssuerName = doc.IssuerCIK, doc.IssuerName
	insiders := []secfilings.MarketOwner{}
	for i, cik := range doc.OwnerCIKs {
		o := secfilings.MarketOwner{CIK: cik, Roles: []string{}}
		if i < len(doc.OwnerNames) {
			o.Name = doc.OwnerNames[i]
		}
		if i < len(doc.OwnerRoles) {
			r := doc.OwnerRoles[i]
			for _, role := range []struct {
				on   bool
				name string
			}{{r.Director, "director"}, {r.Officer, "officer"}, {r.TenPercent, "ten_percent_owner"}, {r.Other, "other"}} {
				if role.on {
					o.Roles = append(o.Roles, role.name)
				}
			}
			if r.Officer {
				o.OfficerTitle = r.OfficerTitle
			}
			if r.Insider() {
				insiders = append(insiders, o)
			}
		}
		s.Owners = append(s.Owners, o)
	}
	s.PurchaseShares, s.PurchaseCents, s.UnreadPurchases = doc.OpenMarketPurchases()
	for _, t := range doc.Transactions {
		switch {
		case t.Code == "S":
			s.Sales++
		case t.Code != "P":
			s.Other++
		}
	}
	// An issuer with preferred shares, warrants or units has several
	// tickers; the filing's own symbol says which one it reports.
	tickers := w.tickers[doc.IssuerCIK]
	for _, t := range tickers {
		if sameTicker(t, doc.IssuerSymbol) {
			s.Symbol = t
		}
	}
	switch {
	case len(tickers) == 0:
		s.Outcome = "unmapped_issuer"
	case len(tickers) > 1 && s.Symbol == "":
		s.Outcome = "multi_ticker_issuer"
	case s.Symbol == "":
		s.Outcome = "symbol_mismatch"
	case s.PurchaseCents == 0 && s.Sales > 0:
		s.Outcome = "sale_recorded"
	case s.PurchaseCents == 0:
		s.Outcome = "no_open_market_purchase"
	case s.Form != "4":
		s.Outcome = "amendment_recorded"
	case len(insiders) == 0:
		s.Outcome = "not_insider"
	// Activist funds that hold 10% of closed-end funds buy them most days to
	// narrow the discount; that says little about the issuer's business.
	case !slices.ContainsFunc(insiders, func(o secfilings.MarketOwner) bool {
		return slices.Contains(o.Roles, "officer") || slices.Contains(o.Roles, "director")
	}):
		s.Outcome = "ten_percent_owner_only"
	case s.PurchaseCents < SecMarketPurchaseThresholdCents:
		s.Outcome = "below_threshold"
	case now.Sub(s.AcceptedAt) > 23*time.Hour: // routing accepts a day; leave room to open the case
		s.Outcome = "stale_disclosure"
	default:
		s.Outcome = "signal"
		s.Question = insiderPhrase(insiders) + " bought " + ShortDollars(s.PurchaseCents) + " of " + s.Symbol +
			" on the open market. What in the other evidence explains the purchase?"
	}
}

// sameTicker treats EDGAR's class separator "-" and a filer's "." alike.
func sameTicker(directory, filed string) bool {
	return directory == strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(filed)), ".", "-")
}

// insiderPhrase names who bought in plain words, for example "A director"
// or "Two officers".
func insiderPhrase(insiders []secfilings.MarketOwner) string {
	role := func(o secfilings.MarketOwner) string {
		switch {
		case slices.Contains(o.Roles, "officer"):
			return "officer"
		case slices.Contains(o.Roles, "director"):
			return "director"
		}
		return "10% owner"
	}
	first := role(insiders[0])
	if len(insiders) == 1 {
		title := insiders[0].OfficerTitle
		if first == "officer" && title != "" && len(title) <= 40 && !strings.Contains(strings.ToLower(title), "remark") {
			return "An officer (" + title + ")"
		}
		if first == "officer" {
			return "An officer"
		}
		return "A " + first
	}
	for _, o := range insiders[1:] {
		if role(o) != first {
			first = "insider"
		}
	}
	count := strconv.Itoa(len(insiders))
	if len(insiders) < 10 {
		count = []string{"", "", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine"}[len(insiders)]
	}
	return count + " " + first + "s"
}

// ShortDollars writes an amount the way people say it: $150K, $1.2M.
func ShortDollars(cents int64) string {
	d := float64(cents) / 100
	short := func(v float64, unit string) string {
		s := strconv.FormatFloat(v, 'f', 1, 64)
		return "$" + strings.TrimSuffix(s, ".0") + unit
	}
	switch {
	case d >= 1e9:
		return short(d/1e9, "B")
	case d >= 1e6:
		return short(d/1e6, "M")
	case d >= 1e3:
		return "$" + strconv.FormatFloat(d/1e3, 'f', 0, 64) + "K"
	}
	return "$" + strconv.FormatFloat(d, 'f', 0, 64)
}

func sameNewYorkDay(a, b time.Time) bool {
	return a.In(secMarketZone).Format(time.DateOnly) == b.In(secMarketZone).Format(time.DateOnly)
}

// Readiness reports whether market-wide intake has polled recently and
// without failure. It is never ready before its first poll.
func (w *SecMarketWorker) Readiness(now time.Time) domain.CapabilityReadiness {
	cap := domain.CapabilityReadiness{Status: "not_configured", Code: "sec_market_not_configured", EvidenceRefs: []string{}}
	if w == nil {
		return cap
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	switch {
	case w.polled.IsZero():
		cap.Status, cap.Code = "pending", "sec_market_not_polled"
	case now.Before(w.polled) || now.Sub(w.polled) > secMarketStale:
		cap.Status, cap.Code = "degraded", "sec_market_stale"
	case w.failure:
		cap.Status, cap.Code = "degraded", w.lastErrorCode
	case w.capacityFull:
		cap.Status, cap.Code = "degraded", "sec_market_case_capacity"
	default:
		cap.Ready, cap.Status, cap.Code = true, "ready", "sec_market_current"
	}
	return cap
}

// Run polls immediately and then every SecMarketWorkerInterval.
func (w *SecMarketWorker) Run(ctx context.Context, store storage.SECMarketResearchStore, clock Clock) {
	for ctx.Err() == nil {
		cycleCtx, cancel := context.WithTimeout(ctx, 8*time.Minute)
		if err := w.Cycle(cycleCtx, store, clock); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("sec market intake cycle failed", "error", err)
		}
		cancel()
		if err := clock.Wait(ctx, SecMarketWorkerInterval); err != nil {
			return
		}
	}
}
