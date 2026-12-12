package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/NimbleMarkets/ntcharts/canvas"
	"github.com/NimbleMarkets/ntcharts/linechart"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
)

// stockUniverse is every stock the app shows: held, watched, collected and
// looked up, in that order.
type stockUniverse struct {
	held    map[string]alpaca.PaperHolding
	watched []string
	symbols []string
}

func (e *tuiEnv) stocks(ctx context.Context) (stockUniverse, error) {
	u := stockUniverse{held: map[string]alpaca.PaperHolding{}}
	a, err := e.account(ctx)
	if err != nil {
		return u, err
	}
	for _, p := range a.Status.Positions {
		u.held[p.Symbol] = p
	}
	if u.watched, err = e.watchlist(); err != nil {
		return u, err
	}
	u.symbols = append(sortedKeys(u.held), u.watched...)
	// The reviewed universe the service collects daily prices for. The market
	// scan stores prices for the whole market; its picks have their own section.
	if v, err := tuiGet[service.DailyUniverse](ctx, e, "/v1/market/daily-universe", tuiSlower); err == nil { // the list is only shorter without them
		u.symbols = append(u.symbols, v.Symbols...)
	}
	e.mu.Lock()
	lookups := slices.Clone(e.lookups)
	e.mu.Unlock()
	u.symbols = uniqueSymbols(append(lookups, append(u.symbols, "SPY", "QQQ")...))
	return u, nil
}

func loadStocks(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	u, err := e.stocks(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	symbols, held := u.symbols, u.held
	quotes, problem := e.quotes(ctx, symbols)
	history, historyErr := e.closes(ctx, symbols)
	if problem == nil {
		problem = historyErr
	}
	pane := tuiPane{columns: []tuiColumn{
		{title: "Stock", width: 7}, {title: "Price", width: 10, right: true}, {title: "Move", width: 8, right: true}, {title: "3 months", width: 14, optional: true},
		{title: "Held", width: 8, right: true, optional: true}, {title: "1 week", width: 8, right: true, optional: true}, {title: "1 month", width: 8, right: true, optional: true},
		{title: "1 year", width: 8, right: true, optional: true}, {title: "RSI", width: 4, right: true, optional: true}, {title: "vs 200d", width: 8, right: true, optional: true},
	}, empty: "No stocks yet. Press g to look one up."}
	if problem != nil {
		pane.head = func(width int) []string { return paragraph(toneWarn, marketProblem(problem), width) }
	}
	for _, s := range symbols {
		q, hasQuote := quotes[s]
		closes := history[s]
		last, today := math.NaN(), math.NaN()
		if n := len(closes); n > 0 {
			last = closes[n-1]
		}
		if hasQuote {
			last, today = q.Price, percentMove(q.PreviousClose, q.Price)
		}
		rsi := lastRSI(closes)
		rsiText := "—"
		if known(rsi) {
			rsiText = fmt.Sprintf("%.0f", rsi)
		}
		heldCell := tuiCell{}
		if p, ok := held[s]; ok {
			heldCell = numCell("$"+compact(decimal(p.MarketValue)), decimal(p.MarketValue))
		}
		name := toneCell(s, toneNone)
		if slices.Contains(u.watched, s) {
			name.text += "*"
		}
		row := tuiRow{key: s, value: s, cells: []tuiCell{
			name, numCell(price(last), last), moveCell(today), trendCell(closes), heldCell,
			moveCell(spanMove(closes, 5)), moveCell(spanMove(closes, 21)), moveCell(spanMove(closes, 252)), numCell(rsiText, rsi), moveCell(percentMove(lastAverage(closes, 200), last)),
		}}
		var position *alpaca.PaperHolding
		if p, ok := held[s]; ok {
			position = &p
		}
		row.load = func() (func(int) []string, error) { return loadStock(e, s, position) }
		pane.rows = append(pane.rows, row)
	}
	return pane, nil
}

// trendCell draws three months of closes, sorted by how far they moved.
func trendCell(closes []float64) tuiCell {
	closes = closes[max(0, len(closes)-63):]
	c := moveCell(spanMove(closes, len(closes)-1))
	c.text = sparkline(closes, 14)
	return c
}

// marketProblem explains missing prices.
func marketProblem(err error) string {
	var failure *httpFailure
	if errors.As(err, &failure) && failure.Code == service.MarketNotConfigured {
		return "There are no prices: start the service with paper-account-credentials-file and paper-account-id."
	}
	return "Prices are missing. " + plainText(err.Error())
}

var sparks = []rune("▁▂▃▄▅▆▇█")

// sparkline draws values as one line of at most width characters.
func sparkline(values []float64, width int) string {
	if len(values) < 2 {
		return ""
	}
	low, high := slices.Min(values), slices.Max(values)
	var b strings.Builder
	n := min(width, len(values))
	for i := range n {
		v := values[i*(len(values)-1)/max(1, n-1)]
		step := 3
		if high > low {
			step = int((v - low) / (high - low) * 7.99)
		}
		b.WriteRune(sparks[max(0, min(7, step))])
	}
	return b.String()
}

// loadStock reads everything about one stock and returns how to draw it.
func loadStock(e *tuiEnv, symbol string, position *alpaca.PaperHolding) (func(int) []string, error) {
	stock, err := tuiGet[service.MarketStock](e.ctx, e, "/v1/market/stocks/"+symbol, tuiSlower)
	if err != nil {
		if isStatus(err, 404) {
			var failure *httpFailure
			if errors.As(err, &failure) && failure.Code == service.MarketNotConfigured {
				return nil, errors.New(marketProblem(err))
			}
			return nil, fmt.Errorf("no stock has the symbol %s", symbol)
		}
		return nil, err
	}
	social, _ := e.social(e.ctx)
	notes, _ := e.notes()
	notes = slices.DeleteFunc(notes, func(n stockNote) bool { return n.Symbol != symbol })
	return func(width int) []string { return stockLines(stock, position, social, notes, width) }, nil
}

func stockLines(stock service.MarketStock, position *alpaca.PaperHolding, social socialwatch.Catalog, notes []stockNote, width int) []string {
	m := measureStock(stock)
	out := []string{titleLine(stock.Symbol) + "  " + plainText(stock.Asset.Name)}
	move := percentMove(m.PreviousClose, m.Price)
	about := plainText(stock.Asset.Exchange)
	if stock.Asset.Tradable {
		about += ", tradable"
	} else {
		about += ", not tradable"
	}
	out = append(out, price(m.Price)+"  "+paint(moveTone(move), percent(move)+" today")+"  "+paint(toneDim, about))
	out = append(out, stockChart(stock, width, 12)...)
	if position != nil {
		out = append(out, headed("You hold", factLines([][2]string{
			{"Shares", trimDecimal(position.Qty)}, {"Worth", usd(position.MarketValue)}, {"Gain or loss", usd(position.UnrealizedPL)},
		}, width))...)
	}
	out = append(out, headed("Numbers", factLines(stockFacts(m, stock.Quote), width))...)
	if len(notes) > 0 {
		var lines []string
		for i, n := range notes {
			if i == 3 {
				break
			}
			text := n.Question
			if n.WriteUp != nil {
				text = n.WriteUp.Summary
			}
			lines = append(lines, bulletLines(shortTime(n.At), text, width)...)
		}
		out = append(out, headed("Investigations", lines)...)
	}
	names := watchNames(social)
	var posts []string
	for _, entry := range slices.Backward(social.History) {
		if entry.Capture == nil || !slices.Contains(entry.Capture.Source.Symbols, stock.Symbol) || len(posts) > 40 {
			continue
		}
		o := entry.Capture.Source
		posts = append(posts, bulletLines(shortTime(o.OccurredAt)+" "+names[o.Source.AccountID], plainText(o.Text), width)...)
	}
	if len(posts) > 0 {
		out = append(out, headed("Posts by accounts you follow", posts)...)
	}
	if len(stock.News) > 0 {
		var lines []string
		for i, n := range stock.News {
			if i == 12 {
				break
			}
			lines = append(lines, bulletLines(shortTime(n.At), plainText(n.Headline)+" ("+plainText(n.Source)+")", width)...)
		}
		out = append(out, headed("News", lines)...)
	}
	if len(stock.Events) > 0 {
		var lines []string
		for i, v := range stock.Events {
			if i == 10 {
				break
			}
			lines = append(lines, bulletLines(v.Date, strings.TrimSpace(plainText(strings.ReplaceAll(v.Kind, "_", " "))+" "+plainText(v.Detail)), width)...)
		}
		out = append(out, headed("Splits, dividends and other changes", lines)...)
	}
	for _, part := range sortedKeys(stock.Unavailable) {
		out = append(out, paragraph(toneWarn, "The "+part+" could not be read: "+plainText(stock.Unavailable[part]), width)...)
	}
	return out
}

// bulletLines draws a dim date and wrapped text under it.
func bulletLines(when, text string, width int) []string {
	out := []string{}
	lead := ansi.StringWidth(when) + 2
	if lead > width/3 {
		out = append(out, paint(toneDim, when))
		for _, line := range wrapText(text, max(20, width-2)) {
			out = append(out, "  "+line)
		}
		return out
	}
	for i, line := range wrapText(text, max(20, width-lead)) {
		if i == 0 {
			out = append(out, paint(toneDim, when)+"  "+line)
			continue
		}
		out = append(out, strings.Repeat(" ", lead)+line)
	}
	return out
}

// stockChart draws a year of closes, with SPY started from the same price.
func stockChart(stock service.MarketStock, width, height int) []string {
	days := stock.Days[max(0, len(stock.Days)-252):]
	if len(days) < 10 || width < 30 {
		return nil
	}
	low, high := days[0].Close, days[0].Close
	byDate := map[string]float64{}
	if stock.Symbol != "SPY" {
		for _, d := range stock.Benchmark {
			byDate[d.Date] = d.Close
		}
	}
	var market []canvas.Float64Point
	base := byDate[days[0].Date]
	for i, d := range days {
		low, high = min(low, d.Close), max(high, d.Close)
		if v := byDate[d.Date]; base > 0 && v > 0 {
			y := v / base * days[0].Close
			low, high = min(low, y), max(high, y)
			market = append(market, canvas.Float64Point{X: float64(i), Y: y})
		}
	}
	if high <= low {
		return nil
	}
	pad := (high - low) * 0.03
	label := func(_ int, v float64) string { return compactPrice(v) }
	dates := func(_ int, v float64) string {
		i := int(v + 0.5)
		if i < 0 || i >= len(days) {
			return ""
		}
		return days[i].Date[2:7]
	}
	chart := linechart.New(min(width, 120), height, 0, float64(len(days)-1), low-pad, high+pad, linechart.WithXYSteps(max(1, min(width, 120)/6), 3), linechart.WithXLabelFormatter(dates), linechart.WithYLabelFormatter(label))
	chart.AxisStyle = lipgloss.NewStyle().Foreground(tuiBorderColor)
	chart.LabelStyle = toneStyles[toneDim]
	chart.DrawXYAxisAndLabel()
	for i := 1; i < len(market); i++ {
		chart.DrawBrailleLineWithStyle(market[i-1], market[i], toneStyles[toneDim])
	}
	style := toneStyles[moveTone(percentMove(days[0].Close, days[len(days)-1].Close))]
	for i := 1; i < len(days); i++ {
		chart.DrawBrailleLineWithStyle(canvas.Float64Point{X: float64(i - 1), Y: days[i-1].Close}, canvas.Float64Point{X: float64(i), Y: days[i].Close}, style)
	}
	out := append([]string{""}, strings.Split(chart.View(), "\n")...)
	caption := "One year of closes"
	if len(market) > 0 {
		caption += "; grey is SPY from the same start"
	}
	return append(out, paint(toneDim, caption))
}

func compactPrice(v float64) string {
	if math.Abs(v) >= 1000 {
		return fmt.Sprintf("%.0f", v)
	}
	if math.Abs(v) >= 10 {
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.2f", v)
}

// openStock shows one stock full screen, listing it for this session.
func (m *tuiModel) openStock(symbol string) tea.Cmd {
	m.env.mu.Lock()
	if !slices.Contains(m.env.lookups, symbol) {
		m.env.lookups = append(m.env.lookups, symbol)
	}
	m.env.mu.Unlock()
	s, tab, section := m.find("stocks", "")
	st := m.state(s)
	st.key, st.filter, st.open, st.detailScroll = symbol, "", true, 0
	m.tab, m.current[tab] = tab, section
	m.stopFilter()
	if !slices.ContainsFunc(st.pane.rows, func(r tuiRow) bool { return r.key == symbol }) {
		// Show the stock at once; the list catches up.
		position := (*alpaca.PaperHolding)(nil)
		env := m.env
		if len(st.pane.columns) == 0 {
			st.pane.columns = []tuiColumn{{title: "Stock", width: 7}}
		}
		st.pane.rows = append(st.pane.rows, tuiRow{key: symbol, value: symbol, cells: []tuiCell{textCell(symbol)}, load: func() (func(int) []string, error) { return loadStock(env, symbol, position) }})
		st.loadedAt = m.now().Add(-tuiSlower)
	}
	st.arrange()
	st.open = true
	return tea.Batch(m.refresh(false), m.loadDetail(s, symbol))
}

func stockActions() []tuiAction {
	symbol := func(row *tuiRow) string {
		if row == nil {
			return ""
		}
		if r, ok := row.value.(marketscan.Row); ok {
			return r.Symbol
		}
		s, _ := row.value.(string)
		return s
	}
	return []tuiAction{
		{"i", "investigate", func(m *tuiModel, row *tuiRow) tea.Cmd {
			if row != nil {
				if r, ok := row.value.(marketscan.Row); ok {
					return m.askInvestigateAbout(r.Symbol, r.Question())
				}
			}
			return m.askInvestigate(symbol(row))
		}},
		{"w", "watch or unwatch", func(m *tuiModel, row *tuiRow) tea.Cmd {
			s := symbol(row)
			if s == "" {
				return nil
			}
			added, err := m.env.toggleWatch(s)
			switch {
			case err != nil:
				m.say(toneBad, err.Error())
			case added:
				m.say(toneGood, s+" is on your watchlist.")
			default:
				m.say(toneNone, s+" is off your watchlist.")
			}
			return m.refresh(true)
		}},
		{"t", "theories tried", func(m *tuiModel, row *tuiRow) tea.Cmd {
			if s := symbol(row); s != "" {
				return openRecords(m, "/v1/theory-records/stocks/"+s)
			}
			return nil
		}},
	}
}
