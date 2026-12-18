package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
	"git.subcult.tv/subculture-collective/mantik/internal/overview"
	"git.subcult.tv/subculture-collective/mantik/internal/programme"
	"git.subcult.tv/subculture-collective/mantik/internal/recordlists"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func tuiTabs() []tuiTab {
	const quick, slow = 15 * time.Second, time.Minute
	return []tuiTab{
		{"home", "Home", []*tuiSection{{id: "home", title: "Overview", every: quick, load: loadHome}}},
		{"stocks", "Stocks", []*tuiSection{
			{id: "stocks", title: "Stocks", every: 20 * time.Second, load: loadStocks, actions: stockActions()},
			{id: "scan", title: "Market scan", every: slow, load: loadMarketScan, actions: stockActions()},
			{id: "all", title: "All stocks", every: allStocksEvery, load: loadAllStocks, actions: stockActions()},
		}},
		{"portfolio", "Portfolio", []*tuiSection{
			{id: "account", title: "Holdings", every: quick, load: loadHoldings, actions: stockActions()},
			{id: "orders", title: "Orders", every: quick, load: loadOrders, actions: stockActions()},
			{id: "book", title: "Paper book", every: quick, load: loadBook, actions: bookActions()},
			{id: "fills", title: "Fills", every: slow, load: loadFills},
			{id: "deposits", title: "Deposits", every: slow, load: loadDeposits},
			{id: "position-history", title: "Position history", every: quick, load: loadPositionHistory},
		}},
		{"social", "Social", []*tuiSection{
			{id: "accounts", title: "Accounts", every: quick, load: loadWatches, actions: watchActions()},
			{id: "posts", title: "Posts", every: quick, load: loadPosts, actions: postActions()},
			{id: "research", title: "Research started", every: slow, load: recordsOf("/v1/social-research-dispatches", "records", true, researchStartedEmpty, researchStartedColumns)},
			{id: "insider", title: "Insider filings", every: slow, load: loadInsiderFilings},
			{id: "limits", title: "Limits", every: slow, load: loadSocialLimits},
		}},
		{"trading", "Trading", []*tuiSection{
			{id: "windows", title: "Windows", every: slow, load: loadWindows},
			{id: "forward-trials", title: "Forward trials", every: slow, load: loadForwardTrials},
			{id: "trial-admissions", title: "Trial admissions", every: slow, load: loadTrialAdmissions},
			{id: "collector", title: "Collector", every: quick, load: loadCollector, actions: collectorActions()},
			{id: "strategies", title: "Tests", every: slow, load: loadGates},
			{id: "ideas", title: "Ideas", every: slow, load: loadIdeas},
			{id: "decisions", title: "Decisions", every: slow, load: loadDecisions},
		}},
		{"research", "Research", []*tuiSection{
			{id: "notes", title: "Investigations", every: 10 * time.Second, load: loadNotes, actions: noteActions()},
			{id: "theories", title: "Theories", every: slow, load: loadTheories},
			{id: "theory-outcomes", title: "Theory outcomes", every: slow, load: loadTheoryOutcomes},
			{id: "briefs", title: "Daily briefs", every: slow, load: loadBriefs},
			{id: "cases", title: "Cases", every: slow, load: researchCases.load()},
			{id: "news", title: "News cases", every: slow, load: researchNewsCases.load()},
			{id: "questions", title: "Questions", every: slow, load: researchQuestions.load()},
			{id: "trials", title: "Trials", every: slow, load: loadTrials},
			{id: "methods", title: "Methods", every: slow, load: researchMethods.load()},
		}},
		{"system", "System", []*tuiSection{
			{id: "health", title: "Health", every: quick, load: loadHealth},
			{id: "problems", title: "Problems", every: quick, load: loadProblems, actions: problemActions()},
			{id: "services", title: "Services", every: 10 * time.Second, load: loadUnits, actions: unitActions()},
			{id: "data", title: "Data", every: slow, load: loadData, actions: stockActions()},
			{id: "activity", title: "Activity", every: 5 * time.Second, load: loadActivity},
		}},
		{"runs", "Runs", []*tuiSection{
			{id: "start", title: "Start a run", every: time.Hour, load: loadRuns, actions: runActions()},
			{id: "jobs", title: "Output", every: time.Second, load: loadJobs, actions: jobActions()},
			{id: "commands", title: "All commands", every: time.Hour, load: loadCommands, actions: commandActions()},
		}},
		{"records", "Records", []*tuiSection{
			{id: "lists", title: "All records", every: time.Hour, load: loadRecordLists, actions: recordListActions()},
			{id: "list", title: "Opened", every: slow, load: loadRecordList, actions: recordActions()},
		}},
		{"kalshi", "Kalshi", []*tuiSection{
			{id: "markets", title: "Markets", every: slow, load: loadKalshiMarkets},
			{id: "forecasts", title: "Forecasts", every: slow, load: loadKalshiForecasts},
			{id: "calibration", title: "Calibration", every: slow, load: loadKalshiCalibration},
			{id: "book", title: "Book", every: quick, load: loadKalshiBook, actions: kalshiBookActions()},
			{id: "opportunities", title: "Opportunities", every: slow, load: loadKalshiOpportunities},
		}},
	}
}

// recordList is a catalogue of the service that Research lists with recordsOf.
// The web app (web/src/sections/research-records.ts) copies each one;
// TestWebResearchRecordsFixture keeps the two the same.
type recordList struct {
	path        string
	list        string // the field of the answer that holds the records
	newestFirst bool
	empty       string
	columns     []recordColumn // nil: guessed from the first record
}

func (l recordList) load() func(context.Context, *tuiEnv) (tuiPane, error) {
	return recordsOf(l.path, l.list, l.newestFirst, l.empty, l.columns)
}

var (
	researchCases = recordList{"/v1/cases", "routing", true, "No research case is open.", []recordColumn{
		{tuiColumn{title: "Case"}, "id"}, {tuiColumn{title: "Started by", width: 22, optional: true}, "owner"}, {tuiColumn{title: "Status", width: 10}, "status"}, {tuiColumn{title: "Matches", width: 8, right: true, optional: true}, "match_count"}, {tuiColumn{title: "Updated", width: 13}, "updated_at"}}}
	researchNewsCases = recordList{"/v1/news-cases", "cases", true, "No news case is retained.", nil}
	researchQuestions = recordList{"/v1/hypotheses", "questions", true, "No research question is retained.", nil}
	researchMethods   = recordList{"/v1/library", "methods", false, "The service has no methods.", []recordColumn{
		{tuiColumn{title: "Method"}, "id"}, {tuiColumn{title: "Kind", width: 12}, "definition.entry.kind"}, {tuiColumn{title: "Evidence", width: 24, optional: true}, "definition.entry.evidenceclass"}}}
)

// recordsOf lists one catalogue of the service.
func recordsOf(path, list string, newestFirst bool, empty string, columns []recordColumn) func(context.Context, *tuiEnv) (tuiPane, error) {
	return func(ctx context.Context, e *tuiEnv) (tuiPane, error) {
		raw, err := e.raw(ctx, path, tuiFresh)
		if err != nil {
			return tuiPane{}, err
		}
		v, err := decodeOrdered(raw)
		if err != nil {
			return tuiPane{}, errors.New("the service's answer could not be read")
		}
		items, _ := jsonPath(v, list).([]any)
		return recordPane(items, columns, newestFirst, empty), nil
	}
}

func recordPane(items []any, columns []recordColumn, newestFirst bool, empty string) tuiPane {
	if columns == nil {
		columns = guessColumns(items)
	}
	if len(columns) == 0 {
		columns = []recordColumn{{tuiColumn{title: "Record"}, ""}}
	}
	pane := tuiPane{empty: empty}
	for _, c := range columns {
		pane.columns = append(pane.columns, c.tuiColumn)
	}
	seen := map[string]int{}
	for i, item := range items {
		row := recordRow(item, columns, i)
		if seen[row.key]++; seen[row.key] > 1 {
			row.key += fmt.Sprintf(" #%d", seen[row.key])
		}
		pane.rows = append(pane.rows, row)
	}
	if newestFirst {
		slices.Reverse(pane.rows)
	}
	return pane
}

// structLines draws any Go value as a record.
func structLines(v any, width int) []string {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	ordered, err := decodeOrdered(raw)
	if err != nil {
		return nil
	}
	return recordLines(ordered, width)
}

// --- portfolio ---------------------------------------------------------------

func loadHoldings(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	a, err := e.account(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	pane, err := holdingsPane(a)
	if err != nil {
		return pane, err
	}
	for i := range pane.rows {
		p := a.Status.Positions[i]
		if stockSymbol.MatchString(p.Symbol) {
			pane.rows[i].load = func() (func(int) []string, error) { return loadStock(e, p.Symbol, &p) }
		}
	}
	return pane, nil
}

// shareText writes a share of the account's equity as a percentage.
func shareText(ratio float64) string { return fmt.Sprintf("%.1f%%", ratio*100) }

// holdingsPane lays out the account's positions, one row each in order. A row
// for a stock symbol has no detail: loadHoldings gives it the stock's page.
// The web app's Portfolio › Holdings (web/src/sections/portfolio.ts) copies it;
// TestWebPortfolioFixture keeps the two the same.
func holdingsPane(a brokerAccount) (tuiPane, error) {
	pane := tuiPane{columns: []tuiColumn{{title: "Stock", width: 8}, {title: "Shares", width: 12, right: true}, {title: "Price", width: 11, right: true}, {title: "Worth", width: 13, right: true}, {title: "Gain or loss", width: 13, right: true}, {title: "Share", width: 7, right: true, optional: true}}}
	switch {
	case !a.Configured:
		pane.empty = "The service was started without an Alpaca paper account."
		return pane, nil
	case a.Failure != "":
		return pane, errors.New(a.Failure)
	}
	pane.empty = "The account holds nothing."
	pane.head = func(width int) []string { return append(accountFacts(a, width), "") }
	equity := decimal(a.Status.Equity)
	for _, p := range a.Status.Positions {
		worth, gain := decimal(p.MarketValue), decimal(p.UnrealizedPL)
		gainCell := numCell(signedDollars(gain), gain)
		gainCell.tone = moveTone(gain)
		row := tuiRow{key: p.Symbol, value: p.Symbol, cells: []tuiCell{
			textCell(p.Symbol), numCell(trimDecimal(p.Qty), decimal(p.Qty)), numCell(usd(p.CurrentPrice), decimal(p.CurrentPrice)), numCell(usd(p.MarketValue), worth), gainCell, numCell(shareText(worth/equity), worth/equity),
		}}
		if !stockSymbol.MatchString(p.Symbol) {
			row.detail = func(width int) []string { return structLines(p, width) }
		}
		pane.rows = append(pane.rows, row)
	}
	return pane, nil
}

func loadOrders(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	a, err := e.account(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	return ordersPane(a)
}

// ordersPane lists the account's recent orders, newest first as the service
// sends them. The web app's Portfolio › Orders copies it.
func ordersPane(a brokerAccount) (tuiPane, error) {
	if a.Failure != "" {
		return tuiPane{}, errors.New(a.Failure)
	}
	pane := tuiPane{columns: []tuiColumn{{title: "Sent", width: 13}, {title: "Order", width: 6}, {title: "Stock", width: 8}, {title: "Shares", width: 11, right: true}, {title: "Filled", width: 11, right: true}, {title: "At", width: 11, right: true}, {title: "Status"}}, empty: "The account has no recent orders."}
	if !a.Configured {
		pane.empty = "The service was started without an Alpaca paper account."
	}
	for i, o := range a.Status.Orders {
		symbol := o.Symbol
		if symbol == "" {
			symbol = "several"
		}
		pane.rows = append(pane.rows, tuiRow{key: fmt.Sprint(o.SubmittedAt.UnixNano(), i), value: o.Symbol, detail: func(width int) []string { return append([]string{titleLine("Order")}, structLines(o, width)...) }, cells: []tuiCell{
			timeCell(o.SubmittedAt), textCell(o.Side), textCell(symbol), numCell(trimDecimal(o.Qty), decimal(o.Qty)), numCell(trimDecimal(o.FilledQty), decimal(o.FilledQty)), numCell(usd(o.FilledAvgPrice), decimal(o.FilledAvgPrice)), toneCell(strings.ReplaceAll(o.Status, "_", " "), wordTone(o.Status)),
		}})
	}
	return pane, nil
}

func (e *tuiEnv) bookView(ctx context.Context) (account.OwnerBookView, error) {
	if e.bookID() == "" {
		if _, err := e.trading(ctx); err != nil && !isStatus(err, 404) {
			return account.OwnerBookView{}, err
		}
	}
	id := e.bookID()
	if id == "" {
		return account.OwnerBookView{}, errors.New("there is no paper book yet")
	}
	return tuiGet[account.OwnerBookView](ctx, e, "/v1/capped-books/"+id+"/owner-view", tuiFresh)
}

func loadBook(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	v, err := e.bookView(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	return tuiPane{page: func(width int) []string { return bookLines(v, width) }}, nil
}

// bookPageData is the Paper book page as data: the book's state, its facts
// and the blocks under headings. The web app's Portfolio › Paper book
// (web/src/sections/portfolio.ts) copies bookPage; TestWebPortfolioFixture
// keeps the two the same.
type bookPageData struct {
	ID        string            `json:"id"`
	State     string            `json:"state"`
	StateTone tone              `json:"-"`
	Facts     [][2]string       `json:"facts"`
	Sections  []bookSectionData `json:"sections"`
}

type bookSectionData struct {
	Heading string `json:"heading"`
	// Groups are aligned facts, one block each.
	Groups [][][2]string `json:"groups,omitempty"`
	// Note stands in for the groups when there is nothing to list.
	Note string `json:"note,omitempty"`
	// Spaced puts a blank line after each group.
	Spaced bool `json:"spaced,omitempty"`
}

func bookPage(v account.OwnerBookView) bookPageData {
	state, t := bookState(v)
	equity := usd(v.Equity)
	if v.EquityUnavailable != "" {
		equity = "unknown (" + strings.ReplaceAll(plainText(v.EquityUnavailable), "_", " ") + ")"
	}
	page := bookPageData{ID: v.Config.ID, State: state, StateTone: t, Facts: [][2]string{
		{"Equity", equity + " (from Mantik's own records)"}, {"Cash", usd(v.Cash)}, {"Settled cash", usd(v.SettledCash)},
		{"Opened with", usd(v.Config.OpeningCash) + " on " + v.Config.OpenedAt.Local().Format("2 Jan 2006")},
		{"Deposits", usd(v.Config.DepositAmount) + " every " + plural(v.Config.EveryWeeks, "week")}, {"Account type", string(v.Config.Type)},
		{"Changes recorded", compact(float64(v.Version))}, {"As of", v.AsOf.Local().Format("2 Jan 2006 15:04:05")},
	}}
	if x := v.Execution; x != nil {
		page.Sections = append(page.Sections, bookSectionData{Heading: "Trading so far", Groups: [][][2]string{{{"Bought", usd(x.GrossBuys)}, {"Sold", usd(x.GrossSells)}, {"Fees", usd(x.Fees)}, {"Fills", compact(float64(len(x.Fills)))}}}})
	}
	var holdings [][2]string
	for _, s := range sortedKeys(v.Positions) {
		holdings = append(holdings, [2]string{s, trimDecimal(v.Positions[s]) + " shares"})
	}
	if len(holdings) == 0 {
		holdings = [][2]string{{"Nothing", ""}}
	}
	page.Sections = append(page.Sections, bookSectionData{Heading: "Holdings", Groups: [][][2]string{holdings}})
	strategies := bookSectionData{Heading: "Strategies", Spaced: true}
	if len(v.Sleeves) == 0 {
		strategies.Note = "No strategy runs in this book yet. The first collector run adds it."
	}
	for _, s := range v.Sleeves {
		status := "active"
		switch {
		case s.Retired:
			status = "retired"
		case s.Paused:
			status = "paused"
		}
		facts := [][2]string{{"Strategy", plainText(s.Sleeve.StrategyID)}, {"Stage", plainText(s.Sleeve.Stage)}, {"Status", status}, {"Gate", plainText(s.Sleeve.GateID)}}
		if a := s.LastAllocation; a != nil {
			facts = append(facts, [2]string{"Last budget", usd(a.Budget) + " " + plainText(a.Status) + " " + plainText(strings.ReplaceAll(a.Reason, "_", " "))})
		}
		if r := s.LastReview; r != nil {
			facts = append(facts, [2]string{"Last review", plainText(r.Action) + " on " + shortTime(r.Input.At)})
		}
		strategies.Groups = append(strategies.Groups, facts)
	}
	page.Sections = append(page.Sections, strategies, bookSectionData{Heading: "Safety brakes", Groups: [][][2]string{{{"Halted", yesNo(v.Halted)}, {"Paused", yesNo(v.Risk.Paused)}, {"Kill switch", yesNo(v.Risk.Kill)}, {"Reduce only", yesNo(v.Risk.ReduceOnly)}, {"Highest value", usd(v.Risk.HighNAV)}}}})
	return page
}

func bookLines(v account.OwnerBookView, width int) []string {
	page := bookPage(v)
	out := []string{"", titleLine("Paper book " + page.ID), paint(toneDim, "State") + "  " + paint(page.StateTone, page.State)}
	out = append(out, factLines(page.Facts, width)...)
	for _, s := range page.Sections {
		out = append(out, "", titleLine(s.Heading))
		if s.Note != "" {
			out = append(out, paint(toneDim, s.Note))
		}
		for _, g := range s.Groups {
			out = append(out, factLines(g, width)...)
			if s.Spaced {
				out = append(out, "")
			}
		}
	}
	return out
}

func yesNo(b bool) string { return map[bool]string{true: "yes", false: "no"}[b] }

func loadFills(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	v, err := e.bookView(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	return fillsPane(v), nil
}

// fillsPane lists the book's fills, newest first. The web app's Portfolio ›
// Fills copies it.
func fillsPane(v account.OwnerBookView) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "When", width: 13}, {title: "Order", width: 6}, {title: "Stock", width: 8}, {title: "Shares", width: 13, right: true}, {title: "Price", width: 11, right: true}, {title: "Total", width: 12, right: true}, {title: "Fee", width: 8, right: true, optional: true}, {title: "Strategy", optional: true}}, empty: "The paper book has traded nothing yet."}
	if v.Execution == nil {
		return pane
	}
	for _, x := range slices.Backward(v.Execution.Fills) {
		f := x.Fill
		pane.rows = append(pane.rows, tuiRow{key: f.ID, detail: func(width int) []string { return structLines(x, width) }, cells: []tuiCell{
			timeCell(f.At), textCell(f.Side), textCell(f.Symbol), numCell(trimDecimal(f.Quantity), decimal(f.Quantity)), numCell(usd(f.Price), decimal(f.Price)), numCell(usd(x.Gross), decimal(x.Gross)), numCell(usd(f.Fee), decimal(f.Fee)), textCell(x.StrategyID),
		}})
	}
	return pane
}

func loadDeposits(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	v, err := e.bookView(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	return depositsPane(v), nil
}

// depositsPane lists the book's deposits, newest first. The web app's
// Portfolio › Deposits copies it.
func depositsPane(v account.OwnerBookView) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Received", width: 13}, {title: "Amount", width: 12, right: true}, {title: "Deposit", width: 22}, {title: "Where it came from"}}, empty: "The paper book has received no deposits."}
	for _, d := range slices.Backward(v.Deposits) {
		source := "the book's own schedule"
		if d.OwnerAction != nil {
			source = plainText(d.OwnerAction.Source)
		}
		pane.rows = append(pane.rows, tuiRow{key: d.ID, detail: func(width int) []string { return structLines(d, width) }, cells: []tuiCell{timeCell(d.EffectiveAt), numCell(usd(d.Amount), decimal(d.Amount)), textCell(d.ID), textCell(source)}})
	}
	return pane
}

// --- social ------------------------------------------------------------------

func loadWatches(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	c, err := e.social(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	return watchesPane(c), nil
}

// researchStartedColumns are Social › Research started's columns, read from
// each research dispatch. The web app (web/src/sections/research.ts) copies
// them; TestWebSocialFixture keeps the two the same.
var researchStartedColumns = []recordColumn{
	{tuiColumn{title: "Stock", width: 8}, "links.0.symbol"}, {tuiColumn{title: "When", width: 13}, "at"}, {tuiColumn{title: "Case", optional: true}, "links.0.case_id"},
}

const researchStartedEmpty = "No post has started research yet."

// watchesPane lists the followed accounts, with what each looks for and what
// state it is in. The web app's Social › Accounts (web/src/sections/watches.ts)
// copies it; TestWebSocialFixture keeps the two the same.
func watchesPane(c socialwatch.Catalog) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Account"}, {title: "Stocks", width: 22}, {title: "Posts", width: 6, right: true}, {title: "State", width: 12}, {title: "Last read", width: 13, optional: true}}, empty: "You follow no accounts. Press b to add one."}
	posts := map[string]int{}
	for _, entry := range c.History {
		if entry.Capture != nil {
			posts[entry.Capture.Command.WatchID]++
		}
	}
	for _, w := range c.Watches {
		p := w.Policy.Command.Policy
		state, t := "reading", toneGood
		switch {
		case !p.Enabled:
			state, t = "paused", toneDim
		case p.Provider != "bluesky":
			state, t = p.Provider, toneNone
		case w.ConnectorError != "":
			state, t = "failing", toneBad
		case w.LastCheckedAt.IsZero():
			state, t = "waiting", toneWarn
		}
		n := posts[p.ID]
		detail := func(width int) []string {
			facts := [][2]string{{"Account", watchName(w)}, {"Looks for", watchStocks(p)}, {"State", state}, {"Posts kept", fmt.Sprint(n)}, {"Posts may be", "up to " + plural(int(p.MaxObservationDelaySeconds/3600), "hour") + " old"}, {"Last read", shortTime(w.LastCheckedAt)}, {"Followed since", shortTime(w.Policy.RegisteredAt)}, {"Version", fmt.Sprint(w.Policy.Version)}, {"Account ID", p.AccountID}}
			if w.ConnectorError != "" {
				facts = append(facts, [2]string{"Problem", strings.ReplaceAll(plainText(w.ConnectorError), "_", " ")})
			}
			if p.Provider == "bluesky" && w.ConnectorHandle != "" {
				facts = append(facts, [2]string{"Profile", "https://bsky.app/profile/" + plainText(w.ConnectorHandle)})
			}
			out := append([]string{titleLine(watchName(w))}, factLines(facts, width)...)
			var lines []string
			for _, entry := range slices.Backward(c.History) {
				if entry.Capture != nil && entry.Capture.Command.WatchID == p.ID && len(lines) < 60 {
					o := entry.Capture.Source
					lines = append(lines, bulletLines(shortTime(o.OccurredAt), postText(o), width)...)
				}
			}
			if len(lines) > 0 {
				out = append(out, headed("Posts", lines)...)
			}
			return out
		}
		pane.rows = append(pane.rows, tuiRow{key: p.ID, value: w, detail: detail, cells: []tuiCell{textCell(watchName(w)), textCell(watchStocks(p)), numCell(fmt.Sprint(n), float64(n)), toneCell(state, t), timeCell(w.LastCheckedAt)}})
	}
	return pane
}

func loadPosts(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	c, err := e.social(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	var archive *storage.SocialArchivePage
	if c.Archived != nil {
		// Older posts are in the archive. The newest page of it is enough here;
		// the service reads further pages with before=.
		if page, err := tuiGet[storage.SocialArchivePage](ctx, e, "/v1/social-archive?kind=entry", tuiSlower); err == nil {
			archive = &page
		}
	}
	return postsPane(c, archive), nil
}

// postsPane lists the posts the followed accounts made about their stocks,
// newest first, with the newest page of the archive when there is one. The web
// app's Social › Posts (web/src/sections/posts.ts) copies it;
// TestWebSocialFixture keeps the two the same.
func postsPane(c socialwatch.Catalog, archive *storage.SocialArchivePage) tuiPane {
	names := watchNames(c)
	pane := tuiPane{columns: []tuiColumn{{title: "Posted", width: 13}, {title: "Account", width: 20, optional: true}, {title: "Stocks", width: 12}, {title: "Post"}}, empty: "No followed account has posted about its stocks yet."}
	entries := c.History
	if archive != nil {
		entries = slices.Concat(archive.Entries, entries)
		slices.SortStableFunc(entries, func(a, b socialwatch.Entry) int { return a.Sequence - b.Sequence })
		entries = slices.CompactFunc(entries, func(a, b socialwatch.Entry) bool { return a.Sequence == b.Sequence })
	}
	for _, entry := range slices.Backward(entries) {
		if entry.Capture == nil {
			continue
		}
		p := entry.Capture
		o := p.Source
		detail := func(width int) []string {
			out := []string{titleLine(names[o.Source.AccountID]), ""}
			out = append(out, wrapText(postText(o), width)...)
			started := "no"
			if p.ResearchRequest != nil {
				started = "yes"
			} else if p.ResearchRequestDuplicate {
				started = "no, the same claim already had"
			}
			facts := [][2]string{{"Stocks", strings.Join(o.Symbols, ", ")}, {"Posted", o.OccurredAt.Local().Format("2 Jan 2006 15:04:05")}, {"Read", o.ObservedAt.Local().Format("2 Jan 2006 15:04:05")}, {"Kind", plainText(o.Kind)}, {"Started research", started}, {"Status", plainText(strings.ReplaceAll(p.PolicyStatus, "_", " "))}}
			if link := postLink(o.Source); link != "" {
				facts = append(facts, [2]string{"Link", link})
			}
			return append(out, append([]string{""}, factLines(facts, width)...)...)
		}
		pane.rows = append(pane.rows, tuiRow{key: entry.SHA256, value: entry, detail: detail, cells: []tuiCell{timeCell(o.OccurredAt), textCell(names[o.Source.AccountID]), textCell(strings.Join(o.Symbols, " ")), textCell(postText(o))}})
	}
	return pane
}

// postText is what a post says, or what happened to it.
func postText(o socialwatch.Original) string { return overview.PostText(o) }

// postLink is where a post can be read.
func postLink(s socialwatch.SourceRef) string {
	rest, ok := strings.CutPrefix(s.PostID, "at://")
	parts := strings.Split(rest, "/")
	if !ok || s.Provider != "bluesky" || len(parts) != 3 {
		return ""
	}
	return plainText("https://bsky.app/profile/" + parts[0] + "/post/" + parts[2])
}

func loadSocialLimits(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	c, err := e.social(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	sent, sentErr := tuiGet[struct{ Records []json.RawMessage }](ctx, e, "/v1/social-research-dispatches", tuiFresh)
	delays, _ := tuiGet[socialwatch.DelayProfile](ctx, e, "/v1/social-delay-profile", tuiSlower)
	return tuiPane{page: func(width int) []string {
		w := min(40, width-30)
		line := func(name string, used, limit int) []string {
			return []string{"", fmt.Sprintf("%s: %d of %d", name, used, limit), bar(float64(used), float64(limit), w)}
		}
		out := []string{"", titleLine("How much room is left")}
		out = append(out, line("Posts and account changes kept", len(c.History), socialwatch.MaxEntries)...)
		if sentErr == nil {
			out = append(out, line("Posts that started research", len(sent.Records), storage.MaxSocialResearchDispatches)...)
		}
		if a := c.Archived; a != nil {
			out = append(out, "", fmt.Sprintf("In the archive: %d older posts and records, %d finished research starts", a.Through, a.Dispatches))
		}
		out = append(out, "")
		out = append(out, paragraph(toneDim, "With automatic retention on, Mantik moves posts older than a day and finished research to the archive once either count passes half its limit. It keeps recent posts, open cases and copy-follow orders that are still working. If a limit is reached anyway, Mantik stops keeping new posts or stops starting research from them.", width)...)
		for _, g := range delays.Groups {
			span := func(ms int64) string { return strings.TrimSuffix(ago(time.Duration(ms)*time.Millisecond), " ago") }
			out = append(out, headed("How soon after posting Mantik reads a post ("+plainText(g.Provider)+")", factLines([][2]string{
				{"Usually", span(g.Availability.MedianMS)}, {"Fastest", span(g.Availability.MinMS)}, {"Slowest", span(g.Availability.MaxMS)}, {"Posts", fmt.Sprint(g.Captures)},
			}, width))...)
		}
		return out
	}}, nil
}

// --- trading -----------------------------------------------------------------

func loadWindows(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	r, err := e.trading(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	return windowsPane(r, time.Now(), e), nil
}

// windowsPane lists the declared trading windows. The web app's Trading ›
// Windows (web/src/sections/windows.ts) copies it; TestWebTradingFixture keeps
// the two the same. e only loads a window's eligibility when its row is opened.
func windowsPane(r storage.TradingRecords, now time.Time, e *tuiEnv) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Window"}, {title: "State", width: 20}, {title: "Closes", width: 12}, {title: "Strategy", width: 18, optional: true}, {title: "Opens", width: 12, optional: true}, {title: "Kind", width: 10, optional: true}}, empty: "No trading window is declared."}
	for _, w := range r.Windows {
		d := w.Declaration
		state, t := windowState(w, r.Windows, now)
		kind := "qualifying"
		if d.Rehearsal {
			kind = "rehearsal"
		}
		base := func(width int) []string {
			out := []string{titleLine(plainText(d.ID)), paint(t, state)}
			out = append(out, factLines([][2]string{
				{"Kind", kind}, {"Strategy", plainText(d.Spec.Name) + " " + plainText(d.Spec.Version)}, {"Paper book", plainText(d.BookID)}, {"Compared with", plainText(d.Benchmark.Spec.Name)},
				{"Opens", d.WindowStart.Local().Format("2 Jan 2006 15:04")}, {"Buys until", windowEntryEnd(d).Local().Format("2 Jan 2006 15:04")}, {"Ends", d.WindowEnd.Local().Format("2 Jan 2006 15:04")}, {"All sold by", d.OutcomeDeadline.Local().Format("2 Jan 2006 15:04")},
				{"Holds each for", holdingText(d)}, {"Needs", plural(d.MinSessions, "session") + " and " + plural(d.MinIndependentDecisions, "decision")}, {"Must beat by", plainText(d.MinimumNetExcess)}, {"Largest fall", plainText(d.MaximumDrawdown)},
			}, width)...)
			for _, p := range r.Plans {
				if p.Plan.DeclarationID == d.ID {
					out = append(out, headed("Assessment plan", structLines(p.Plan, width))...)
				}
			}
			return append(out, headed("Full record", structLines(w, width))...)
		}
		pane.rows = append(pane.rows, tuiRow{key: d.ID, value: d, detail: base, cells: []tuiCell{textCell(d.ID), toneCell(state, t), timeCell(d.WindowEnd), textCell(d.Spec.Name), timeCell(d.WindowStart), textCell(kind)}, load: func() (func(int) []string, error) {
			v, err := tuiGet[forward.Eligibility](e.ctx, e, "/v1/forward-declarations/"+d.ID+"/eligibility", tuiSlower)
			if err != nil {
				return nil, err
			}
			return func(width int) []string {
				return append(factLines(windowEligibilityFacts(v), width), append([]string{""}, base(width)...)...)
			}, nil
		}})
	}
	return pane
}

// windowEligibilityFacts says what the service allows a window now. The web
// app's eligibilityFacts (web/src/sections/windows.ts) copies it, and
// TestWebTradingFixture keeps the two the same.
func windowEligibilityFacts(v forward.Eligibility) [][2]string {
	return [][2]string{{"May buy now", yesNo(v.EntryEligible)}, {"Results are open", yesNo(v.OutcomeOpen)}, {"Must sell now", yesNo(v.ExitDue || v.HoldExpired)}}
}

// cycleState says what came of one collector run and why.
func cycleState(c service.QualCycleRecord, windows []forward.Record) (state, why string, t tone) {
	state, why, ot := overview.CycleState(c, windows)
	return state, why, toneOf(ot)
}

func loadCollector(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	s := collectorSettings()
	cycles, err := collectorCycles(s["QUAL_JOURNAL"])
	if err != nil {
		return tuiPane{}, err
	}
	records, err := e.trading(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	return collectorPane(cycles, records.Windows, len(s) > 0, collectorEnvFile()), nil
}

// collectorPane lists the collector's runs, newest first. configured says
// whether a settings file names a collector here; file is where it is kept.
// The web app's Trading › Collector (web/src/sections/collector.ts) copies it.
func collectorPane(cycles []service.QualCycleRecord, windows []forward.Record, configured bool, file string) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Run", width: 13}, {title: "Result", width: 10}, {title: "Window", width: 24, optional: true}, {title: "Why"}}, empty: "The collector has not run on this machine yet."}
	if !configured {
		pane.empty = "No collector is set up on this machine. It is configured in " + file + "."
	}
	for i, c := range cycles {
		state, why, t := cycleState(c, windows)
		pane.rows = append(pane.rows, tuiRow{key: fmt.Sprint(len(cycles) - i), detail: func(width int) []string {
			return append([]string{titleLine("Collector run")}, structLines(c, width)...)
		}, cells: []tuiCell{timeCell(c.At), toneCell(state, t), textCell(c.DeclarationID), textCell(why)}})
	}
	return pane
}

func loadGates(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	r, err := e.trading(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	return gatesPane(r), nil
}

// gatesPane lists the strategy tests. The web app's Trading › Tests
// (web/src/sections/gates.ts) copies it.
func gatesPane(r storage.TradingRecords) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Test"}, {title: "Result", width: 12}, {title: "Strategy", width: 18}, {title: "Declared", width: 13, optional: true}, {title: "Stocks", width: 12, optional: true}}, empty: "No strategy has been tested yet."}
	for _, g := range r.Gates {
		spec, _ := decodeOrdered(g.Spec)
		name, _ := scalarText(jsonPath(spec, "name"))
		result, t := "not decided", toneWarn
		if g.Decision != nil {
			result = strings.ReplaceAll(g.Decision.Status, "_", " ")
			t = wordTone(g.Decision.Status)
		}
		detail := func(width int) []string {
			out := append([]string{titleLine(plainText(g.ID))}, factLines([][2]string{{"Strategy", name}, {"Result", result}, {"Rules", plainText(g.Policy)}, {"Stocks", strings.Join(g.Assets, ", ")}, {"Compared with", plainText(g.Benchmark)}, {"Family", plainText(g.Family)}}, width)...)
			if d := g.Decision; d != nil {
				out = append(out, headed("Checks", nil)...)
				for _, c := range d.Checks {
					mark, t := "✗", toneBad
					switch {
					case c.Skipped:
						mark, t = "–", toneDim
					case c.Passed:
						mark, t = "✓", toneGood
					}
					for i, line := range wrapText(strings.ReplaceAll(plainText(c.Code), "_", " ")+": "+strings.ReplaceAll(plainText(c.Reason), "_", " "), width-2) {
						if i > 0 {
							mark = " "
						}
						out = append(out, paint(t, mark)+" "+line)
					}
				}
			}
			return append(out, headed("Full record", structLines(g, width))...)
		}
		pane.rows = append(pane.rows, tuiRow{key: g.ID, value: g, detail: detail, cells: []tuiCell{textCell(g.ID), toneCell(result, t), textCell(name), timeCell(g.DeclaredAt), textCell(strings.Join(g.Assets, " "))}})
	}
	return pane
}

// loadIdeas lists every registered strategy idea and what became of it.
func loadIdeas(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	r, err := e.trading(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	var registries []programme.Registry
	for _, name := range programme.Programmes {
		registry, err := programme.LoadProgramme(name)
		if err != nil {
			return tuiPane{}, err
		}
		registries = append(registries, registry)
	}
	return ideasPane(registries, r.Runs), nil
}

// ideasPane lists each registry's hypotheses and what became of them. The web
// app's Trading › Ideas (web/src/sections/ideas.ts) copies it, reading the
// registries from mantik web's /api/ideas; TestWebTradingFixture keeps the two
// the same.
func ideasPane(registries []programme.Registry, runs []storage.ProgrammeRun) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Idea", width: 18}, {title: "State", width: 16}, {title: "Claim"}}, empty: "No strategy idea is registered."}
	for _, registry := range registries {
		for _, h := range registry.Hypotheses {
			state, t := "not tested", toneNone
			var run *storage.ProgrammeRun
			for i := range runs {
				if runs[i].Programme == registry.Programme && runs[i].Hypothesis == h.Name {
					run = &runs[i]
				}
			}
			facts := [][2]string{{"Programme", registry.Programme}, {"Registered", h.Registered}, {"Idea from", h.Proposer.Kind}, {"Signal", h.Signal}, {"Trades", h.Cadence}, {"Stocks", h.Universe.Rule}, {"Compared with", h.Benchmark}, {"Tested over", h.TestWindow}, {"Source", h.Citation.Text}}
			switch {
			case run != nil && run.Outcome != nil:
				state = strings.ReplaceAll(run.Outcome.Status, "_", " ")
				t = wordTone(run.Outcome.Status)
				facts = append(facts, [2]string{"Result", run.Outcome.Status + " " + run.Outcome.Error})
			case run != nil:
				state, t = "running", toneWarn
			case h.Spent != nil:
				state, t = "tested", toneDim
				facts = append(facts, [2]string{"Result", h.Spent.Result}, [2]string{"Tested on", h.Spent.Ran})
			case h.ReplacedBy != "":
				state, t = "replaced", toneDim
				_, by, _ := strings.Cut(h.ReplacedBy, "/")
				facts = append(facts, [2]string{"Replaced by", by}, [2]string{"Why", h.Hold})
			case h.Hold != "":
				state, t = "on hold", toneWarn
				facts = append(facts, [2]string{"On hold", h.Hold})
			}
			for i := range facts {
				facts[i][1] = plainText(facts[i][1])
			}
			pane.rows = append(pane.rows, tuiRow{key: registry.Programme + "/" + h.Name, value: h, cells: []tuiCell{textCell(h.Name), toneCell(state, t), textCell(h.Statement)}, detail: func(width int) []string {
				out := []string{titleLine(plainText(h.Name)), paint(t, state), ""}
				out = append(out, wrapText(plainText(h.Statement), width)...)
				out = append(out, "")
				out = append(out, factLines(facts, width)...)
				if run != nil {
					out = append(out, headed("Run", structLines(run, width))...)
				}
				return out
			}})
		}
	}
	return pane
}

func loadTrials(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	r, err := e.trading(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	return trialsPane(r.Trials), nil
}

// trialsPane lists each strategy family's registered trials in the service's
// order. The web app's Research › Trials (web/src/sections/trials.ts) copies
// it; TestWebResearchRecordsFixture keeps the two the same.
func trialsPane(trials []storage.TrialListing) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Strategy family"}, {title: "Trials", width: 8, right: true}, {title: "Latest", width: 13}}, empty: "No strategy trial is registered."}
	for _, t := range trials {
		pane.rows = append(pane.rows, tuiRow{key: t.Family, detail: func(width int) []string {
			return append([]string{titleLine(plainText(t.Family))}, append(structLines(t, width), append([]string{""}, paragraph(toneDim, "Every trial counts against the family: more tries need stronger evidence to pass.", width)...)...)...)
		}, cells: []tuiCell{textCell(t.Family), numCell(fmt.Sprint(t.Starts), float64(t.Starts)), timeCell(t.Last)}})
	}
	return pane
}

// decisionParts are the three lists Decisions joins, with the paths that may
// hold each one's records.
var decisionParts = []struct{ kind, path, list string }{{"decision", "/v1/paper-decisions", "proposals|decisions|records|items"}, {"outcome", "/v1/paper-outcomes", "outcomes|records|items"}, {"attribution", "/v1/paper-attribution", "rows"}}

func loadDecisions(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	answers := make([][]byte, len(decisionParts)) // nil: the service does not offer the list
	for i, part := range decisionParts {
		raw, err := e.raw(ctx, part.path, tuiSlower)
		if isStatus(err, 404) {
			continue
		}
		if err != nil {
			return tuiPane{}, err
		}
		answers[i] = raw
	}
	return decisionsPane(answers), nil
}

// decisionsPane lists the records of decisionParts, newest first. The web
// app's Trading › Decisions (web/src/sections/decisions.ts) copies it.
func decisionsPane(answers [][]byte) tuiPane {
	items := []any{}
	for i, part := range decisionParts {
		if answers[i] == nil {
			continue
		}
		v, err := decodeOrdered(answers[i])
		if err != nil {
			continue
		}
		for list := range strings.SplitSeq(part.list, "|") {
			found, _ := jsonPath(v, list).([]any)
			for _, item := range found {
				if o, ok := item.(jsonObjectValue); ok {
					items = append(items, append(jsonObjectValue{{"record", part.kind}}, o...))
				}
			}
		}
	}
	columns := []recordColumn{{tuiColumn{title: "Record", width: 12}, "record"}, {tuiColumn{title: "ID"}, "id|decision_id|outcome_id|command.id"}, {tuiColumn{title: "Action", width: 14, optional: true}, "action|status|outcome|command.action"}, {tuiColumn{title: "When", width: 13}, "at|finalized_at|recorded_at|created_at|decided_at"}}
	return recordPane(items, columns, true, "No decision is finalized yet. Open trading windows and their decisions appear here.")
}

// --- research ----------------------------------------------------------------

func loadNotes(_ context.Context, e *tuiEnv) (tuiPane, error) {
	notes, err := e.notes()
	if err != nil {
		return tuiPane{}, err
	}
	return notesPane(notes), nil
}

// notesPane lists saved investigations, newest first as given. The web app's
// Research › Investigations (web/src/sections/investigations.ts) copies it;
// TestWebNotesFixture keeps the two the same.
func notesPane(notes []stockNote) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "When", width: 13}, {title: "Stock", width: 8}, {title: "Facts", width: 6, right: true, optional: true}, {title: "What it found"}}, empty: "No investigations yet. Press n to start one."}
	for _, n := range notes {
		text := "No write-up. " + n.WriteUpFailure
		if n.WriteUp != nil {
			text = n.WriteUp.Summary
		}
		pane.rows = append(pane.rows, tuiRow{key: n.At.Format(time.RFC3339) + n.Symbol, value: n.Symbol, detail: func(width int) []string { return colourNote(stockNoteLines(n, min(width, 110))) }, cells: []tuiCell{timeCell(n.At), textCell(n.Symbol), numCell(fmt.Sprint(len(n.Evidence)), float64(len(n.Evidence))), textCell(text)}})
	}
	return pane
}

// loadBriefs lists the paper book's saved daily reports, newest first.
func loadBriefs(_ context.Context, e *tuiEnv) (tuiPane, error) {
	receipts, err := hostinfo.LoadBriefs(filepath.Join(e.dir, "briefs"))
	return briefsPane(receipts), err
}

// briefsPane lists saved daily briefs as given. The web app's Research › Daily
// briefs (web/src/sections/briefs.ts) copies it; TestWebNotesFixture keeps the
// two the same.
func briefsPane(receipts []hostinfo.BriefReceipt) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Day", width: 12}, {title: "Equity", width: 12, right: true}, {title: "Return", width: 10, right: true}, {title: "Paper book"}}, empty: "No daily brief is saved yet. Start one in Runs."}
	for _, r := range receipts {
		b := r.Brief
		pane.rows = append(pane.rows, tuiRow{key: b.BookID + r.Request.Date, cells: []tuiCell{textCell(r.Request.Date), textCell(briefValue(b.Equity)), textCell(briefReturn(b)), textCell(b.BookID)}, detail: func(width int) []string {
			out := append([]string{titleLine("Daily brief, " + r.Request.Date)}, factLines(briefFacts(b), width)...)
			return append(out, headed("Full record", structLines(b, width))...)
		}})
	}
	return pane
}

func briefValue(v service.BriefValue) string {
	if v.Value == "" {
		return "—"
	}
	return usd(v.Value)
}

func briefReturn(b service.DailyBrief) string {
	if v := decimal(b.BookTWR.Value); known(v) {
		return percent(v * 100)
	}
	return "—"
}

// briefFacts are the lines an opened brief starts with. The web app's
// briefParts copies them.
func briefFacts(b service.DailyBrief) [][2]string {
	return [][2]string{{"Paper book", plainText(b.BookID)}, {"Equity", briefValue(b.Equity)}, {"Return", briefReturn(b)}, {"Cash", briefValue(b.Cash)}, {"Deposits", briefValue(b.Deposits)}, {"Strategies", fmt.Sprint(len(b.Strategies))}, {"Written", shortTime(b.AsOf)}}
}

// bookWorkerState is how a paper book's safety worker row reads. Its cycle
// fails whenever there is no fresh quote, so outside regular hours a failed
// cycle is greyed. A stopped or stale worker stays red at any hour.
func bookWorkerState(c domain.CapabilityReadiness, phase exchangecalendar.Phase) (string, tone) {
	switch {
	case c.Ready:
		return "working", toneGood
	case c.Status == "degraded" && phase != exchangecalendar.Regular:
		return "market closed", toneDim
	}
	return strings.ReplaceAll(c.Status, "_", " "), toneBad
}

// colourNote paints the headings of a plain-text note.
func colourNote(lines []string) []string {
	for i, line := range lines {
		if i == 0 || line != "" && line == strings.ToUpper(line) && !strings.HasPrefix(line, " ") {
			lines[i] = titleLine(line)
		}
	}
	return lines
}

// --- system ------------------------------------------------------------------

func loadHealth(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	ops, err := e.operations(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	return healthPane(ops, exchangecalendar.PhaseAt(time.Now())), nil
}

// healthPane lists the service's parts and each paper book's safety workers,
// failing ones first. The web app's System › Health (web/src/sections/health.ts)
// copies it; TestWebHealthFixture keeps the two the same.
func healthPane(ops domain.OperationsSnapshot, phase exchangecalendar.Phase) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Part"}, {title: "State", width: 16}, {title: "Why", optional: true}, {title: "Last worked", width: 13}}}
	for _, name := range sortedKeys(ops.Readiness.Capabilities) {
		c := ops.Readiness.Capabilities[name]
		state, t := strings.ReplaceAll(c.Status, "_", " "), toneBad
		switch {
		case c.Ready:
			state, t = "working", toneGood
		case c.Status == "not_applicable":
			state, t = "market closed", toneDim
		case c.Status == "not_configured":
			state, t = "off", toneDim
		}
		worker, has := ops.Workers[name]
		last := tuiCell{}
		if has {
			last = timeCell(worker.LastSuccessAt)
		}
		pane.rows = append(pane.rows, tuiRow{key: name, cells: []tuiCell{textCell(capabilityName(name)), toneCell(state, t), textCell(strings.ReplaceAll(c.Code, "_", " ")), last}, detail: func(width int) []string {
			out := append([]string{titleLine(capabilityName(name))}, structLines(c, width)...)
			if has {
				out = append(out, headed("Worker", structLines(worker, width))...)
			}
			return out
		}})
	}
	// The server's exchange calendar also accounts for early closes.
	if ops.Readiness.Capabilities["book_protective_monitoring"].Status == "not_applicable" {
		phase = exchangecalendar.Closed
	}
	for _, b := range ops.BookWorkers {
		c := b.Readiness
		state, t := bookWorkerState(c, phase)
		if t == toneDim && overview.SessionFailed(b.Worker.Session) {
			state, t = "review failed", toneBad
		}
		name := capabilityName(b.Capability) + ", " + b.Book
		pane.rows = append(pane.rows, tuiRow{key: "book:" + b.Book + "/" + b.Capability, cells: []tuiCell{textCell(name), toneCell(state, t), textCell(overview.BookWorkerReason(b)), timeCell(b.Worker.LastSuccessAt)}, detail: func(width int) []string {
			out := []string{titleLine(name)}
			var facts [][2]string
			if s := b.Worker.Session; s != nil {
				facts = append(facts, [2]string{"Session " + s.Date, fmt.Sprintf("%d successful, %d failed, %d missed", s.Successful, s.Failed, s.Missed)})
				if !s.LastReviewAt.IsZero() {
					facts = append(facts, [2]string{"Last session review", shortTime(s.LastReviewAt)})
				}
			}
			if !b.DegradedSince.IsZero() {
				facts = append(facts, [2]string{"Degraded since", shortTime(b.DegradedSince)})
			}
			if len(b.Worker.CoveredSymbols) > 0 {
				facts = append(facts, [2]string{"Covered", strings.Join(b.Worker.CoveredSymbols, ", ")})
			}
			if len(b.Worker.UncoveredSymbols) > 0 {
				facts = append(facts, [2]string{"Uncovered", strings.Join(b.Worker.UncoveredSymbols, ", ")})
			}
			out = append(out, factLines(facts, width)...)
			out = append(out, structLines(c, width)...)
			return append(out, headed("Worker", structLines(b.Worker, width))...)
		}})
	}
	slices.SortStableFunc(pane.rows, func(a, b tuiRow) int {
		rank := map[tone]int{toneBad: 0, toneGood: 1, toneDim: 2}
		return rank[a.cells[1].tone] - rank[b.cells[1].tone]
	})
	return pane
}

func loadProblems(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	page, err := tuiGet[domain.ExceptionPage](ctx, e, "/v1/exceptions?limit=100", tuiFresh)
	if err != nil {
		return tuiPane{}, err
	}
	return problemsPane(page), nil
}

// problemsPane lists recorded problems, open ones first and then newest first.
// The web app's System › Problems (web/src/sections/problems.ts) copies it;
// TestWebProblemsFixture keeps the two the same.
func problemsPane(page domain.ExceptionPage) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Seen", width: 13}, {title: "State", width: 10}, {title: "Problem"}, {title: "Part", width: 24, optional: true}}, empty: "No problem has been recorded."}
	items := slices.Clone(page.Items)
	slices.SortStableFunc(items, func(a, b domain.OperationalException) int {
		if (a.Status == "open") != (b.Status == "open") {
			if a.Status == "open" {
				return -1
			}
			return 1
		}
		return b.At.Compare(a.At)
	})
	if page.HasMore {
		pane.head = func(width int) []string {
			return paragraph(toneDim, "These are 100 of the recorded problems. The rest are in Records.", width)
		}
	}
	for _, x := range items {
		pane.rows = append(pane.rows, tuiRow{key: x.ID, value: x, detail: func(width int) []string {
			return append([]string{titleLine(strings.ReplaceAll(plainText(x.Code), "_", " "))}, structLines(x, width)...)
		}, cells: []tuiCell{timeCell(x.At), toneCell(x.Status, wordTone(x.Status)), textCell(strings.ReplaceAll(x.Code, "_", " ")), textCell(capabilityName(x.Capability))}})
	}
	return pane
}

func loadUnits(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	units, err := e.units(ctx)
	if err != nil {
		return unitsPane(nil, nil), err
	}
	return unitsPane(units, func(u tuiUnit) ([]string, error) { return e.log(e.ctx, u) }), nil
}

// unitsPane lists Mantik's background services; a row opens to the unit's
// log, read by log. The web app's System › Services (web/src/sections/services.ts)
// copies it; TestWebServicesFixture keeps the two the same.
func unitsPane(units []tuiUnit, log func(tuiUnit) ([]string, error)) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Service", width: 30}, {title: "State", width: 24}, {title: "Next run", width: 13, optional: true}, {title: "What it does", optional: true}}, empty: "Mantik has no background services on this machine."}
	for _, u := range units {
		state, t := u.state()
		next := tuiCell{}
		if !u.Next.IsZero() {
			next = timeCell(u.Next)
		}
		head := func(width int) []string {
			facts := [][2]string{{"What it does", plainText(u.Description)}, {"State", state}}
			if !u.Next.IsZero() {
				facts = append(facts, [2]string{"Next run", u.Next.Local().Format("Mon 2 Jan 2006 15:04")}, [2]string{"Last run", shortTime(u.Last)})
			}
			return append([]string{titleLine(u.Unit)}, factLines(facts, width)...)
		}
		pane.rows = append(pane.rows, tuiRow{key: u.Unit, value: u, detail: head, cells: []tuiCell{textCell(u.Unit), toneCell(state, t), next, textCell(u.Description)}, load: func() (func(int) []string, error) {
			lines, err := log(u)
			if err != nil {
				return nil, err
			}
			return func(width int) []string {
				out := append(head(width), headed("Log, newest first", nil)...)
				for _, line := range lines {
					out = append(out, wrapText(plainText(line), width)...)
				}
				return out
			}, nil
		}})
	}
	return pane
}

func loadData(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	r, err := e.trading(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	pane := dataPane(r)
	for i := range pane.rows {
		symbol := pane.rows[i].key
		pane.rows[i].load = func() (func(int) []string, error) { return loadStock(e, symbol, nil) }
	}
	return pane, nil
}

// dataPane lists the stocks with retained daily prices, under the cash rates.
// The web app's System › Data (web/src/sections/data.ts) copies it;
// TestWebDataFixture keeps the two the same.
func dataPane(r storage.TradingRecords) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Stock", width: 10}, {title: "Days", width: 8, right: true}, {title: "From", width: 12}, {title: "To", width: 12}}, empty: "No daily price is retained."}
	pane.head = func(width int) []string {
		var out []string
		for _, c := range r.CashRates {
			out = append(out, "Cash rate "+plainText(c.Series)+": "+trimDecimal(c.Percent)+"% on "+c.Last+paint(toneDim, " ("+plural(int(c.Days), "day")+")"))
		}
		return append(out, "")
	}
	for _, b := range r.DailyBars {
		pane.rows = append(pane.rows, tuiRow{key: b.Symbol, value: b.Symbol, cells: []tuiCell{textCell(b.Symbol), numCell(fmt.Sprint(b.Days), float64(b.Days)), textCell(b.First), textCell(b.Last)}})
	}
	return pane
}

func loadActivity(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	page, err := tuiGet[domain.ActivityPage](ctx, e, "/v1/activity?limit=1", 2*time.Second)
	if err != nil {
		return tuiPane{}, err
	}
	limit := max(1, min(100, e.limit))
	after := max(0, page.Through-int64(limit))
	raw, err := e.raw(ctx, fmt.Sprintf("/v1/activity?limit=%d&after=%d&through=%d", limit, after, page.Through), tuiSlower)
	if err != nil {
		return tuiPane{}, err
	}
	v, err := decodeOrdered(raw)
	if err != nil {
		return tuiPane{}, errors.New("the service's answer could not be read")
	}
	items, _ := jsonPath(v, "items").([]any)
	return activityPane(items), nil
}

// activityPane lists the newest events first. The web app's System › Activity
// (web/src/sections/activity.ts) copies it; TestWebActivityFixture keeps the
// two the same.
func activityPane(items []any) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "When", width: 13}, {title: "Number", width: 8, right: true, optional: true}, {title: "What happened"}, {title: "About", optional: true}}, empty: "Nothing has happened yet."}
	for _, item := range slices.Backward(items) {
		number, _ := scalarText(jsonPath(item, "sequence"))
		kind, _ := scalarText(jsonPath(item, "event.kind"))
		at, _ := jsonTime(jsonPath(item, "event.at"))
		about := "—"
		for _, path := range []string{"event.exception.code", "event.case_id", "event.observation_id", "event.exception_id"} {
			if text, ok := scalarText(jsonPath(item, path)); ok && text != "—" {
				about = strings.ReplaceAll(text, "_", " ")
				break
			}
		}
		pane.rows = append(pane.rows, tuiRow{key: number, detail: func(width int) []string {
			return append([]string{titleLine(strings.ReplaceAll(kind, ".", " "))}, recordLines(jsonPath(item, "event"), width)...)
		}, cells: []tuiCell{timeCell(at), textCell(number), textCell(strings.ReplaceAll(strings.ReplaceAll(kind, ".", " "), "_", " ")), textCell(about)}})
	}
	return pane
}

// --- records -----------------------------------------------------------------

func loadRecordLists(_ context.Context, e *tuiEnv) (tuiPane, error) {
	pane := tuiPane{columns: []tuiColumn{{title: "Records", width: 42}, {title: "Service path"}}}
	for _, l := range recordlists.All() {
		pane.rows = append(pane.rows, tuiRow{key: l.Path, value: l.Path, cells: []tuiCell{textCell(l.Title), toneCell(l.Path, toneDim)}, load: func() (func(int) []string, error) {
			raw, err := e.raw(e.ctx, l.Path, tuiSlower)
			if err != nil {
				return nil, err
			}
			v, err := decodeOrdered(raw)
			if err != nil {
				return nil, errors.New("the service's answer could not be read")
			}
			return func(width int) []string { return append([]string{titleLine(l.Title)}, recordLines(v, width)...) }, nil
		}})
	}
	return pane, nil
}

// loadRecordList shows one service answer: its largest list as a table, or
// the whole answer as a page.
func loadRecordList(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	e.mu.Lock()
	path := e.path
	e.mu.Unlock()
	if path == "" {
		return tuiPane{page: func(int) []string {
			return []string{"", paint(toneDim, "Open a list from All records, or press o to open any service path.")}
		}}, nil
	}
	raw, err := e.raw(ctx, path, tuiFresh)
	if err != nil {
		return tuiPane{}, err
	}
	v, err := decodeOrdered(raw)
	if err != nil {
		return tuiPane{}, errors.New("the service's answer could not be read")
	}
	return openedPane(path, v), nil
}

// openedPane shows what the service answered at path: its largest list of
// records as a table with guessed columns, and the rest of the answer as one
// more row, or the whole answer as a page when no list has two records.
func openedPane(path string, v any) tuiPane {
	var best []any
	var rest jsonObjectValue
	name := ""
	if o, ok := v.(jsonObjectValue); ok {
		for _, f := range o {
			if list, ok := f.value.([]any); ok && len(list) > len(best) {
				if _, object := list[0].(jsonObjectValue); object {
					best, name = list, f.key
				}
			}
		}
		for _, f := range o {
			if f.key != name {
				rest = append(rest, f)
			}
		}
	}
	if len(best) < 2 {
		return tuiPane{page: func(width int) []string { return append([]string{titleLine(path)}, recordLines(v, width)...) }}
	}
	pane := recordPane(best, nil, false, "")
	pane.head = func(width int) []string {
		return []string{titleLine(path) + "  " + paint(toneDim, fieldName(name)), ""}
	}
	if len(rest) > 0 {
		pane.rows = append(pane.rows, tuiRow{key: "everything else", cells: []tuiCell{toneCell("everything else in this answer", toneDim)}, detail: func(width int) []string { return recordLines(rest, width) }})
	}
	return pane
}

func openRecords(m *tuiModel, path string) tea.Cmd {
	if !strings.HasPrefix(path, "/v1/") {
		m.say(toneBad, "A service path starts with /v1/.")
		return nil
	}
	m.env.mu.Lock()
	m.env.path = path
	m.env.mu.Unlock()
	s, _, _ := m.find("records", "list")
	st := m.state(s)
	loading := st.loading
	*st = *newSectionState()
	st.loading, st.again = loading, loading // the old path may still be loading
	return m.goTo("records", "list")
}
