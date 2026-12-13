package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
	"git.subcult.tv/subculture-collective/mantik/internal/overview"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/words"
)

// homeData is what the home page and the line at the top of every page show.
// internal/overview gathers it, for this app and the web app alike; what
// follows here only lays it out.
type homeData struct {
	overview.Overview
	account brokerAccount
	units   []tuiUnit
}

func loadHome(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	e.mu.Lock()
	lookups := slices.Clone(e.lookups)
	e.mu.Unlock()
	o := overview.Gather(ctx, homeSource{e}, overview.Options{Book: e.bookID(), Extra: lookups})
	h := &homeData{Overview: o, account: brokerAccount(o.Account)}
	for _, u := range o.Services {
		h.units = append(h.units, tuiUnit(u))
	}
	return tuiPane{home: h, page: h.page}, nil
}

// homeSource feeds the overview from this app's cached reads of the service.
type homeSource struct{ e *tuiEnv }

func (s homeSource) Get(ctx context.Context, path string, out any, maxAge time.Duration) error {
	raw, err := s.e.raw(ctx, path, maxAge)
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, out) != nil {
		return errors.New("the service's answer could not be read; is it an older version?")
	}
	return nil
}

func (s homeSource) Units(ctx context.Context) ([]hostinfo.Unit, error) {
	units, err := s.e.units(ctx)
	out := make([]hostinfo.Unit, len(units))
	for i, u := range units {
		out[i] = hostinfo.Unit(u)
	}
	return out, err
}

func (s homeSource) Safety(ctx context.Context, u hostinfo.Unit) overview.Safety {
	r := s.e.safety(ctx, tuiUnit(u))
	return overview.Safety{Current: r.current, Text: r.text}
}

func (s homeSource) Investigations() ([]hostinfo.Investigation, error) { return s.e.notes() }
func (s homeSource) Watchlist() ([]string, error)                      { return s.e.watchlist() }
func (s homeSource) Disk() (hostinfo.Disk, bool)                       { return hostinfo.DiskSpace(s.e.dir) }

func (s homeSource) Cycles() ([]service.QualCycleRecord, error) {
	return collectorCycles(collectorSettings()["QUAL_JOURNAL"])
}

// toneOf is the terminal colour of an overview tone.
func toneOf(t overview.Tone) tone {
	switch t {
	case overview.Good:
		return toneGood
	case overview.Warn:
		return toneWarn
	case overview.Bad:
		return toneBad
	case overview.Dim:
		return toneDim
	}
	return toneNone
}

// quoteText is one line of the markets and largest moves cards.
func quoteText(q overview.Quote) string {
	move := math.NaN()
	if q.Move != nil {
		move = *q.Move
	}
	return clip(q.Symbol, 8) + rightText(price(q.Price), 12) + paint(moveTone(move), rightText(percent(move), 10))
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

func (h *homeData) headline(long bool) []string {
	var out []string
	if a := h.account; a.Configured && a.Failure == "" {
		text := usd(a.Status.Equity)
		if _, move := dayMove(a.Status); long && known(move) {
			text += " " + percent(move)
		}
		out = append(out, text)
		if long {
			out = append(out, marketWord(a.phase(h.At)))
		}
	}
	if n := len(h.Attention); n > 0 {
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
func until(d time.Duration) string { return words.Until(d) }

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
	if len(h.Attention) == 0 {
		return []string{"", paint(toneGood, "✓ Nothing needs your attention."), ""}
	}
	out := []string{"", titleLine("Needs your attention")}
	for _, a := range h.Attention {
		text := a.Text
		if where := a.Where.String(); where != "" {
			text += " See " + where + "."
		}
		for i, line := range wrapText(text, width-2) {
			mark := "  "
			if i == 0 {
				mark = "• "
			}
			out = append(out, paint(toneOf(a.Tone), mark+line))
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
	facts, move := accountFactList(a, time.Now())
	out := factLines(facts, width)
	out[1] = strings.Replace(out[1], facts[1][1], paint(moveTone(move), facts[1][1]), 1)
	return out
}

// accountFactList is the account's labelled facts for a readable account, and
// the day's move that colours the second. The web app's Portfolio › Holdings
// (web/src/sections/portfolio.ts) copies it; TestWebPortfolioFixture keeps the
// two the same.
func accountFactList(a brokerAccount, now time.Time) ([][2]string, float64) {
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
	return [][2]string{{"Equity", usd(s.Equity)}, {"Last move", today}, {"Cash", usd(s.Cash)}, {"Buying power", usd(s.BuyingPower)}, {"Holdings", compact(float64(len(s.Positions)))}, {"Market", a.marketState(now)}, {"Status", status}}, move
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

func (h *homeData) marketCard(int) []string {
	var lines []string
	for i, q := range h.Markets.Quotes {
		if i == 10 {
			lines = append(lines, paint(toneDim, fmt.Sprintf("and %d more in Stocks", len(h.Markets.Quotes)-i)))
			break
		}
		lines = append(lines, quoteText(q))
	}
	return card("Markets", lines)
}

func (h *homeData) moverCard(int) []string {
	n := len(h.Markets.Movers)
	if n < 10 {
		return nil
	}
	var lines []string
	for _, q := range append(slices.Clone(h.Markets.Movers[:4]), h.Markets.Movers[n-4:]...) {
		lines = append(lines, quoteText(q))
	}
	return card("Largest moves", lines)
}

func rightText(s string, width int) string {
	return strings.Repeat(" ", max(0, width-ansi.StringWidth(s))) + s
}

// bookState says whether a paper book can trade.
func bookState(v account.OwnerBookView) (string, tone) {
	state, t := overview.BookState(v)
	return state, toneOf(t)
}

func (h *homeData) bookCard(width int) []string {
	if h.Book == nil {
		return nil
	}
	v, state, t := h.Book.View, h.Book.State, toneOf(h.Book.Tone)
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

// windowState says where a forward window is in its life.
func windowState(w forward.Record, all []forward.Record, now time.Time) (string, tone) {
	state, t := overview.WindowState(w, all, now)
	return state, toneOf(t)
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
	for _, w := range h.Windows {
		kind := "Window"
		if w.Rehearsal {
			kind = "Rehearsal"
		}
		lines = append(lines, kind+" "+w.ID+"  "+paint(toneOf(w.Tone), w.State))
		lines = append(lines, factLines([][2]string{{"Strategy", w.Strategy}, {"Trades", w.Start.Local().Format("2 Jan 2006") + " to " + w.EntryEnd.Local().Format("2 Jan 2006")}}, width)...)
	}
	for _, u := range h.units {
		if !u.Next.IsZero() && u.Unit == "mantik-qual-collect.timer" {
			lines = append(lines, factLines([][2]string{{"Next run", u.Next.Local().Format("Mon 2 Jan 15:04") + ", " + until(u.Next.Sub(h.At))}}, width)...)
		}
	}
	switch {
	case h.Safety.Current:
		lines = append(lines, paint(toneDim, clip("Safety", 8))+"  "+paint(toneGood, "checks pass"))
	case h.Safety.Text != "" && h.account.marketClosed(): // there are no prices to check with
		lines = append(lines, paint(toneDim, clip("Safety", 8))+"  waits for regular hours")
	case h.Safety.Text != "":
		lines = append(lines, paint(toneDim, clip("Safety", 8))+"  "+paint(toneBad, h.Safety.Text))
	}
	if c := h.LastRun; c != nil {
		lines = append(lines, factLines([][2]string{{"Last run", c.State + " at " + shortTime(c.At)}}, width)...)
	}
	return card("Trading windows", lines)
}

func (h *homeData) socialCard(width int) []string {
	if h.Posts == nil {
		return nil
	}
	lines := []string{paint(toneDim, "Following "+plural(h.Posts.Following, "account"))}
	for _, p := range h.Posts.Latest {
		lines = append(lines, truncateRunes(shortTime(p.At)+"  "+p.Account+": "+p.Text, width))
	}
	return card("Latest posts", lines)
}

func (h *homeData) feedCard(width int) []string {
	if h.Data == nil {
		return nil
	}
	var lines []string
	for _, f := range h.Data.Feeds {
		lines = append(lines, clip(f.Label, 22)+paint(toneOf(f.Tone), f.State))
	}
	if p := h.Data.Prices; p != nil {
		lines = append(lines, paint(toneDim, plural(p.Stocks, "stock")+" with daily prices, to "+p.Last))
	}
	for _, r := range h.Data.CashRates {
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
	for _, n := range h.Notes {
		lines = append(lines, truncateRunes(shortTime(n.At)+"  "+n.Symbol+"  "+n.Text, width))
	}
	if len(lines) == 0 {
		lines = paragraph(toneDim, "None yet. Press i to investigate a stock.", width)
	}
	return card("Investigations", lines)
}

// capabilityName turns a capability into words.
func capabilityName(name string) string { return overview.CapabilityName(name) }

// watchName is how a followed account is called.
func watchName(w socialwatch.WatchView) string { return overview.WatchName(w) }

func watchNames(c socialwatch.Catalog) map[string]string {
	out := map[string]string{}
	for _, w := range c.Watches {
		out[w.Policy.Command.Policy.AccountID] = watchName(w)
	}
	return out
}
