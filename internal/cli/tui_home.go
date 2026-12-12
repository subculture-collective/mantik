package cli

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// homeData is what the home page and the line at the top of every page show.
// Each part fails on its own.
type homeData struct {
	at      time.Time
	account brokerAccount
	book    string
	view    *account.OwnerBookView
	records storage.TradingRecords
	ops     *domain.OperationsSnapshot
	social  *socialwatch.Catalog
	sent    int // research dispatches
	quotes  []quoteLine
	movers  []quoteLine // best first
	units   []tuiUnit
	safety  safetyResult
	notes   []stockNote
	cycles  []service.QualCycleRecord

	attention []tuiAlert
}

type quoteLine struct {
	symbol      string
	price, move float64
}

// tuiAlert is something the reader should look at.
type tuiAlert struct {
	tone  tone
	text  string
	where string
}

func loadHome(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	h := &homeData{at: time.Now()}
	var mu sync.Mutex
	alert := func(t tone, text, where string) {
		mu.Lock()
		defer mu.Unlock()
		h.attention = append(h.attention, tuiAlert{t, text, where})
	}
	// Several parts that fail for one reason are reported once.
	failures := map[string][]string{}
	failed := func(part string, err error) {
		mu.Lock()
		defer mu.Unlock()
		failures[err.Error()] = append(failures[err.Error()], part)
	}
	var group sync.WaitGroup
	run := func(f func()) { group.Go(f) }
	run(func() {
		a, err := e.account(ctx)
		if err != nil {
			a = brokerAccount{Configured: true, Failure: err.Error()}
		}
		h.account = a
		switch {
		case err != nil:
			failed("the paper account", err)
		case a.Failure != "":
			alert(toneBad, "Cannot read the paper account. "+a.Failure, "")
		case a.Status.Blocked:
			alert(toneBad, "Alpaca has blocked trading in the paper account.", "")
		}
	})
	run(func() {
		if err := h.readQuotes(ctx, e); err != nil && !isStatus(err, 404) { // 404: no prices are configured
			failed("the stock prices", err)
		}
	})
	run(func() {
		records, err := e.trading(ctx)
		if err != nil {
			failed("the paper books and trading windows", err)
			return
		}
		h.records = records
		if h.book = e.bookID(); h.book == "" {
			return
		}
		view, err := tuiGet[account.OwnerBookView](ctx, e, "/v1/capped-books/"+h.book+"/owner-view", tuiFresh)
		if err != nil {
			failed("the paper book "+h.book, err)
			return
		}
		h.view = &view
		if state, t := bookState(view); t != toneGood {
			alert(t, "The paper book "+h.book+" is "+state+".", "Portfolio, Paper book")
		}
	})
	run(func() {
		ops, err := e.operations(ctx)
		if err != nil {
			failed("Mantik's own checks", err)
			return
		}
		h.ops = &ops
		open := 0
		for _, x := range ops.Exceptions {
			if x.Status == "open" {
				open++
			}
		}
		if open > 0 {
			alert(toneBad, plural(open, "problem")+" still open.", "System, Problems")
		}
		for _, name := range sortedKeys(ops.Readiness.Capabilities) {
			c := ops.Readiness.Capabilities[name]
			if !c.Ready && c.Status != "not_configured" {
				alert(toneWarn, capabilityName(name)+" is not working ("+strings.ReplaceAll(c.Code, "_", " ")+").", "System, Health")
			}
		}
	})
	run(func() {
		social, err := e.social(ctx)
		if err != nil {
			failed("the followed posts", err)
			return
		}
		h.social = &social
		for _, w := range social.Watches {
			if w.Policy.Command.Policy.Enabled && w.ConnectorError != "" {
				alert(toneWarn, "Posts by "+watchName(w)+" cannot be read ("+strings.ReplaceAll(w.ConnectorError, "_", " ")+").", "Social, Accounts")
			}
		}
		sent, err := tuiGet[struct{ Records []struct{} }](ctx, e, "/v1/social-research-dispatches", tuiSlower)
		if err != nil {
			failed("the research started from posts", err)
		}
		h.sent = len(sent.Records)
		if len(social.History)*5 >= socialwatch.MaxEntries*4 || h.sent*5 >= storage.MaxSocialResearchDispatches*4 {
			alert(toneWarn, "The room for new posts is running out.", "Social, Limits")
		}
	})
	run(func() {
		// A service without market-wide SEC intake has nothing to warn about.
		opened, err := tuiGet[storage.SECMarketResearchCatalog](ctx, e, "/v1/sec-market-research", tuiSlower)
		if err == nil && opened.Capacity > 0 && len(opened.Records)*5 >= opened.Capacity*4 {
			alert(toneWarn, "The room for research started by insider filings is running out.", "Social, Insider filings")
		}
	})
	run(func() {
		var err error
		if h.units, err = e.units(ctx); err != nil {
			failed("the background services", err)
		}
		for _, u := range h.units {
			if u.Unit == supervisorUnit {
				h.safety = e.safety(ctx, u)
			}
			if u.down() {
				alert(toneBad, "The background service "+u.Unit+" is "+u.Active+".", "System, Services")
			}
		}
	})
	run(func() {
		var err error
		if h.notes, err = e.notes(); err != nil {
			failed("the investigations", err)
		}
		if h.cycles, err = collectorCycles(collectorSettings()["QUAL_JOURNAL"]); err != nil {
			failed("the collector's runs", err)
		}
		if len(h.cycles) > 0 && h.cycles[0].Status == "failed" {
			alert(toneBad, "The last collector run failed: "+h.cycles[0].Reason, "Trading, Collector")
		}
		if free, total, ok := diskSpace(e.dir); ok && free/total < 0.03 {
			alert(toneWarn, fmt.Sprintf("The disk is nearly full (%sB free, %.0f%%).", compact(free), free/total*100), "")
		}
	})
	group.Wait()
	for reason, parts := range failures {
		text := reason
		if slices.Sort(parts); len(parts) < 4 { // more than that is the whole service
			text = sentence("Cannot read " + strings.Join(parts, " or ") + ". " + reason)
		}
		alert(toneBad, text, "")
	}
	if h.safety.text != "" && !h.account.marketClosed() {
		alert(toneBad, "The supervisor's safety check does not pass ("+h.safety.text+").", "System, Services")
	}
	slices.SortStableFunc(h.attention, func(a, b tuiAlert) int {
		if (a.tone == toneBad) != (b.tone == toneBad) {
			if a.tone == toneBad {
				return -1
			}
			return 1
		}
		return strings.Compare(a.text, b.text)
	})
	return tuiPane{home: h, page: h.page}, nil
}

// readQuotes fills in the market, the holdings and watchlist, and the largest
// moves among every collected stock.
func (h *homeData) readQuotes(ctx context.Context, e *tuiEnv) error {
	u, err := e.stocks(ctx)
	if err != nil {
		return err
	}
	q, err := e.quotes(ctx, u.symbols)
	if err != nil {
		return err
	}
	line := func(s string) (quoteLine, bool) {
		v, ok := q[s]
		return quoteLine{s, v.Price, percentMove(v.PreviousClose, v.Price)}, ok
	}
	for _, s := range uniqueSymbols(append(append([]string{"SPY", "QQQ"}, sortedKeys(u.held)...), u.watched...)) {
		if l, ok := line(s); ok {
			h.quotes = append(h.quotes, l)
		}
	}
	for _, s := range u.symbols {
		if l, ok := line(s); ok && known(l.move) {
			h.movers = append(h.movers, l)
		}
	}
	slices.SortFunc(h.movers, func(a, b quoteLine) int { return cmp.Compare(b.move, a.move) })
	return nil
}

// uniqueSymbols drops repeated and unreadable names and keeps the order.
func uniqueSymbols(list []string) []string {
	var out []string
	for _, s := range list {
		if stockSymbol.MatchString(s) && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// diskSpace is the free and total bytes where Mantik keeps its files.
func diskSpace(dir string) (free, total float64, ok bool) {
	for ; ; dir = filepath.Dir(dir) {
		var s syscall.Statfs_t
		err := syscall.Statfs(dir, &s)
		if err == nil && s.Blocks > 0 {
			return float64(s.Bavail) * float64(s.Bsize), float64(s.Blocks) * float64(s.Bsize), true
		}
		if !os.IsNotExist(err) || dir == filepath.Dir(dir) {
			return 0, 0, false
		}
	}
}

func (h *homeData) headline(long bool) []string {
	var out []string
	if a := h.account; a.Configured && a.Failure == "" {
		text := usd(a.Status.Equity)
		if _, move := dayMove(a.Status); long && known(move) {
			text += " " + percent(move)
		}
		out = append(out, text)
		if long {
			out = append(out, marketWord(a.phase(h.at)))
		}
	}
	if n := len(h.attention); n > 0 {
		out = append(out, "⚠ "+compact(float64(n)))
	}
	return out
}

// marketWord is the market's state for the line at the top of every page.
func marketWord(p exchangecalendar.Phase) string {
	switch p {
	case exchangecalendar.Regular:
		return "market open"
	case exchangecalendar.Closed:
		return "market closed"
	case exchangecalendar.Overnight:
		return "overnight trading"
	}
	return string(p)
}

const localClock = "Mon 15:04"

// until says how far away a time is.
func until(d time.Duration) string {
	switch {
	case d <= 0:
		return "now"
	case d < time.Hour:
		return "in " + plural(int(d.Minutes())+1, "minute")
	case d < 48*time.Hour:
		return "in " + plural(int(d.Hours()), "hour")
	}
	return "in " + plural(int(d.Hours()/24+0.5), "day")
}

func (h *homeData) page(width int) []string {
	columns := 1
	if width >= 150 {
		columns = 3
	} else if width >= 92 {
		columns = 2
	}
	const gap = 3
	w := (width - gap*(columns-1)) / columns
	cards := [][]string{h.accountCard(w), h.marketCard(w), h.bookCard(w), h.windowCard(w), h.socialCard(w), h.moverCard(w), h.feedCard(w), h.unitCard(w), h.noteCard(w)}
	stacks := make([][]string, columns)
	for _, card := range cards {
		if len(card) == 0 {
			continue
		}
		shortest := 0
		for i := range stacks {
			if len(stacks[i]) < len(stacks[shortest]) {
				shortest = i
			}
		}
		stacks[shortest] = append(append(stacks[shortest], card...), "")
	}
	out := h.attentionLines(width)
	for i := range slices.Max([]int{len(stacks[0]), len(stacks[columns-1]), len(stacks[columns/2])}) {
		var parts []string
		for _, s := range stacks {
			line := ""
			if i < len(s) {
				line = s[i]
			}
			parts = append(parts, clip(line, w))
		}
		out = append(out, strings.Join(parts, strings.Repeat(" ", gap)))
	}
	return out
}

func (h *homeData) attentionLines(width int) []string {
	if len(h.attention) == 0 {
		return []string{"", paint(toneGood, "✓ Nothing needs your attention."), ""}
	}
	out := []string{"", titleLine("Needs your attention")}
	for _, a := range h.attention {
		text := a.text
		if a.where != "" {
			text += " See " + a.where + "."
		}
		for i, line := range wrapText(text, width-2) {
			mark := "  "
			if i == 0 {
				mark = "• "
			}
			out = append(out, paint(a.tone, mark+line))
		}
	}
	return append(out, "")
}

func card(title string, lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	return append([]string{titleLine(title)}, lines...)
}

func (h *homeData) accountCard(width int) []string {
	if !h.account.Configured {
		return card("Paper account", paragraph(toneDim, "The service was started without an Alpaca paper account.", width))
	}
	return card("Alpaca paper account", accountFacts(h.account, width))
}

func accountFacts(a brokerAccount, width int) []string {
	if a.Failure != "" {
		return paragraph(toneBad, a.Failure, width)
	}
	s := a.Status
	dollars, move := dayMove(s)
	status := strings.ToLower(s.Status)
	if s.Blocked {
		status += ", trading blocked"
	}
	today := "—"
	if known(move) {
		today = signedDollars(dollars) + " (" + percent(move) + ")"
	}
	out := factLines([][2]string{{"Equity", usd(s.Equity)}, {"Last move", today}, {"Cash", usd(s.Cash)}, {"Buying power", usd(s.BuyingPower)}, {"Holdings", compact(float64(len(s.Positions)))}, {"Market", a.marketState(time.Now())}, {"Status", status}}, width)
	out[1] = strings.Replace(out[1], today, paint(moveTone(move), today), 1)
	return out
}

func signedDollars(v float64) string {
	if !known(v) {
		return "—"
	}
	text := usd(strconv.FormatFloat(v, 'f', 2, 64))
	if v >= 0 {
		text = "+" + text
	}
	return text
}

func (q quoteLine) String() string {
	return clip(q.symbol, 8) + rightText(price(q.price), 12) + paint(moveTone(q.move), rightText(percent(q.move), 10))
}

func (h *homeData) marketCard(int) []string {
	var lines []string
	for i, q := range h.quotes {
		if i == 10 {
			lines = append(lines, paint(toneDim, fmt.Sprintf("and %d more in Stocks", len(h.quotes)-i)))
			break
		}
		lines = append(lines, q.String())
	}
	return card("Markets", lines)
}

func (h *homeData) moverCard(int) []string {
	n := len(h.movers)
	if n < 10 {
		return nil
	}
	var lines []string
	for _, q := range append(slices.Clone(h.movers[:4]), h.movers[n-4:]...) {
		lines = append(lines, q.String())
	}
	return card("Largest moves", lines)
}

func rightText(s string, width int) string {
	return strings.Repeat(" ", max(0, width-ansi.StringWidth(s))) + s
}

// bookState says whether a paper book can trade.
func bookState(v account.OwnerBookView) (string, tone) {
	switch {
	case v.Halted:
		return "halted", toneBad
	case v.Risk.Kill:
		return "stopped by its kill switch", toneBad
	case v.Risk.Paused:
		return "paused (" + strings.ReplaceAll(plainText(v.Risk.PauseReason), "_", " ") + ")", toneWarn
	case v.Risk.ReduceOnly:
		return "only allowed to reduce its holdings", toneWarn
	}
	return "ready", toneGood
}

func (h *homeData) bookCard(width int) []string {
	if h.view == nil {
		return nil
	}
	v := *h.view
	state, t := bookState(v)
	equity := usd(v.Equity)
	if v.EquityUnavailable != "" {
		equity = "unknown (" + strings.ReplaceAll(plainText(v.EquityUnavailable), "_", " ") + ")"
	}
	var holdings []string
	for _, s := range sortedKeys(v.Positions) {
		holdings = append(holdings, s+" "+trimDecimal(v.Positions[s]))
	}
	held := strings.Join(holdings, ", ")
	if held == "" {
		held = "nothing"
	}
	lines := factLines([][2]string{{"Equity", equity}, {"Cash", usd(v.Cash)}, {"Holds", held}, {"Strategies", compact(float64(len(v.Sleeves)))}}, width)
	lines = append(lines, paint(toneDim, clip("State", 10))+"  "+paint(t, state))
	return card("Paper book "+v.Config.ID, lines)
}

// trimDecimal drops the zeros a stored decimal ends with.
func trimDecimal(s string) string {
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return plainText(s)
}

// windowState says where a forward window is in its life. A later window for
// the same book, strategy and share of the book replaces it.
func windowState(w forward.Record, all []forward.Record, now time.Time) (string, tone) {
	d := w.Declaration
	switch {
	case slices.ContainsFunc(all, func(o forward.Record) bool {
		n := o.Declaration
		return n.BookID == d.BookID && n.SleeveID == d.SleeveID && n.StrategyID == d.StrategyID && o.DeclaredAt.After(w.DeclaredAt)
	}):
		return "replaced", toneDim
	case now.Before(d.WindowStart):
		return "opens " + until(d.WindowStart.Sub(now)), toneWarn
	case now.Before(windowEntryEnd(d)):
		return "open", toneGood
	case now.Before(d.OutcomeDeadline):
		return "closing its holdings", toneWarn
	}
	return "finished", toneDim
}

// windowEntryEnd is when a window stops opening new positions.
func windowEntryEnd(d forward.Declaration) time.Time { return d.EntryEnd() }

// holdingText says how long a window holds each position.
func holdingText(d forward.Declaration) string {
	if d.HoldToWindowEnd {
		return "as long as its rule says, until the window ends"
	}
	return "at most " + plural(int(d.MaxHoldingSeconds/86400), "day")
}

func (h *homeData) windowCard(width int) []string {
	var lines []string
	for _, w := range h.records.Windows {
		d := w.Declaration
		state, t := windowState(w, h.records.Windows, h.at)
		if t == toneDim {
			continue
		}
		kind := "Window"
		if d.Rehearsal {
			kind = "Rehearsal"
		}
		lines = append(lines, kind+" "+plainText(d.ID)+"  "+paint(t, state))
		lines = append(lines, factLines([][2]string{{"Strategy", plainText(d.Spec.Name)}, {"Trades", d.WindowStart.Local().Format("2 Jan 2006") + " to " + windowEntryEnd(d).Local().Format("2 Jan 2006")}}, width)...)
	}
	for _, u := range h.units {
		if !u.Next.IsZero() && u.Unit == "mantik-qual-collect.timer" {
			lines = append(lines, factLines([][2]string{{"Next run", u.Next.Local().Format("Mon 2 Jan 15:04") + ", " + until(u.Next.Sub(h.at))}}, width)...)
		}
	}
	switch {
	case h.safety.current:
		lines = append(lines, paint(toneDim, clip("Safety", 8))+"  "+paint(toneGood, "checks pass"))
	case h.safety.text != "" && h.account.marketClosed(): // there are no prices to check with
		lines = append(lines, paint(toneDim, clip("Safety", 8))+"  waits for regular hours")
	case h.safety.text != "":
		lines = append(lines, paint(toneDim, clip("Safety", 8))+"  "+paint(toneBad, h.safety.text))
	}
	if len(h.cycles) > 0 {
		c := h.cycles[0]
		state, _, _ := cycleState(c, h.records.Windows)
		lines = append(lines, factLines([][2]string{{"Last run", state + " at " + shortTime(c.At)}}, width)...)
	}
	return card("Trading windows", lines)
}

func (h *homeData) socialCard(width int) []string {
	if h.social == nil {
		return nil
	}
	following := 0
	for _, w := range h.social.Watches {
		if w.Policy.Command.Policy.Enabled {
			following++
		}
	}
	lines := []string{paint(toneDim, "Following "+plural(following, "account"))}
	names := watchNames(*h.social)
	shown := 0
	for _, entry := range slices.Backward(h.social.History) {
		if entry.Capture == nil || shown == 4 {
			continue
		}
		shown++
		o := entry.Capture.Source
		lines = append(lines, truncateRunes(shortTime(o.OccurredAt)+"  "+names[o.Source.AccountID]+": "+postText(o), width))
	}
	return card("Latest posts", lines)
}

var feedNames = [][2]string{{"daily_bars", "Daily stock prices"}, {"social_bluesky_intake", "Bluesky posts"}, {"sec_copy_intake", "SEC insider filings"}, {"sec_market_intake", "Market insider buys"}, {"market_scan", "Market scan"}, {"feed_coverage", "Live quote feed"}}

func (h *homeData) feedCard(width int) []string {
	if h.ops == nil {
		return nil
	}
	var lines []string
	for _, f := range feedNames {
		c := h.ops.Readiness.Capabilities[f[0]]
		state, t := "off", toneDim
		switch {
		case c.Ready:
			state, t = "up to date", toneGood
		case c.Status != "not_configured" && c.Status != "":
			state, t = strings.ReplaceAll(c.Status, "_", " "), toneBad
		}
		lines = append(lines, clip(f[1], 22)+paint(t, state))
	}
	last := h.records.DailyBarLast
	for _, b := range h.records.DailyBars {
		last = max(last, b.Last)
	}
	if last != "" {
		stocks := max(int(h.records.DailyBarStocks), len(h.records.DailyBars))
		lines = append(lines, paint(toneDim, plural(stocks, "stock")+" with daily prices, to "+last))
	}
	for _, r := range h.records.CashRates {
		lines = append(lines, paint(toneDim, "Cash rate "+trimDecimal(r.Percent)+"% on "+r.Last))
	}
	return card("Live data", lines)
}

func (h *homeData) unitCard(width int) []string {
	var lines []string
	for _, u := range h.units {
		state, t := u.state()
		lines = append(lines, clip(strings.TrimPrefix(u.Unit, "mantik-"), 24)+" "+paint(t, state))
	}
	return card("Background services", lines)
}

func (h *homeData) noteCard(width int) []string {
	var lines []string
	for i, n := range h.notes {
		if i == 4 {
			break
		}
		text := n.Question
		if n.WriteUp != nil {
			text = n.WriteUp.Summary
		}
		lines = append(lines, truncateRunes(shortTime(n.At)+"  "+n.Symbol+"  "+text, width))
	}
	if len(lines) == 0 {
		lines = paragraph(toneDim, "None yet. Press i to investigate a stock.", width)
	}
	return card("Investigations", lines)
}

// capabilityName turns a capability into words.
func capabilityName(name string) string {
	for _, f := range feedNames {
		if f[0] == name {
			return f[1]
		}
	}
	text := strings.ReplaceAll(plainText(name), "_", " ")
	return strings.ToUpper(text[:min(1, len(text))]) + text[min(1, len(text)):]
}

// watchName is how a followed account is called.
func watchName(w socialwatch.WatchView) string {
	if w.ConnectorHandle != "" {
		return plainText(w.ConnectorHandle)
	}
	return plainText(strings.TrimPrefix(w.Policy.Command.Policy.ID, "watch-"))
}

func watchNames(c socialwatch.Catalog) map[string]string {
	out := map[string]string{}
	for _, w := range c.Watches {
		out[w.Policy.Command.Policy.AccountID] = watchName(w)
	}
	return out
}
