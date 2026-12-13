package cli

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
)

// loadMarketScan shows the latest market scan: one row per stock, picks
// first, naming every list the stock is on. A row shows why the stock was
// picked, then the stock itself.
func loadMarketScan(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	scan, ok, err := e.marketScan(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	return scanPane(e, scan, ok), nil
}

// scanPane is the market scan's table. ok is false when the service has no
// scan yet. e is only read when a row is opened.
func scanPane(e *tuiEnv, scan marketscan.Scan, ok bool) tuiPane {
	pane := tuiPane{columns: []tuiColumn{
		{title: "Stock", width: 7}, {title: "Lists", width: 20}, {title: "Move", width: 8, right: true}, {title: "Gap", width: 8, right: true, optional: true},
		{title: "Volume", width: 7, right: true, optional: true}, {title: "Close", width: 10, right: true, optional: true}, {title: "Why", optional: true},
	}, empty: "No market scan yet. The service scans the market after each session's close when it runs with --market-scan."}
	if !ok {
		return pane
	}
	c := scan.Counts
	summary := fmt.Sprintf("Session %s, scanned %s: %d listed stocks, %d traded, %d passed the liquidity screen, %d ranked. %s left out of a figure for a split or similar; %s had a distribution added back to the move.",
		scan.SessionDate, shortTime(scan.ObservedAt), c.Listed, c.Priced, c.Liquid, c.Ranked, plural(c.ShareActions, "stock"), plural(c.Distributions, "stock"))
	pane.head = func(width int) []string { return paragraph(toneDim, summary, width) }
	lists := []struct {
		name string
		rows []marketscan.Row
	}{{"pick", scan.Picks}, {"mover", scan.Movers}, {"volume", scan.Volume}, {"gap", scan.Gaps}, {"52w high", scan.NewHighs}, {"52w low", scan.NewLows}}
	// A stock that leads several lists is one row: the lists hold the same
	// figures for it.
	type stock struct {
		row   marketscan.Row
		lists []string
	}
	var stocks []*stock
	seen := map[string]*stock{}
	for _, l := range lists {
		for _, r := range l.rows {
			if s := seen[r.AssetID]; s != nil {
				s.lists = append(s.lists, l.name)
				continue
			}
			s := &stock{row: r, lists: []string{l.name}}
			seen[r.AssetID] = s
			stocks = append(stocks, s)
		}
	}
	for _, s := range stocks {
		r, names := s.row, strings.Join(s.lists, ", ")
		volume := numCell("—", math.NaN())
		if r.VolumeRatio != nil {
			volume = numCell(fmt.Sprintf("%.1f×", *r.VolumeRatio), *r.VolumeRatio)
		}
		close, _ := strconv.ParseFloat(r.Close, 64)
		row := tuiRow{key: r.AssetID, value: r, cells: []tuiCell{
			toneCell(r.Symbol, toneNone), toneCell(names, toneDim), moveCell(r.MovePercent), moveCell(r.GapPercent), volume, numCell(price(close), close), textCell(r.Reason),
		}}
		row.detail = func(width int) []string { return scanRowLines(scan.SessionDate, names, r, width) }
		row.load = func() (func(int) []string, error) {
			stock, err := loadStock(e, r.Symbol, nil)
			return func(width int) []string {
				lines := scanRowLines(scan.SessionDate, names, r, width)
				if err != nil { // the scan's own figures are still worth showing
					return append(lines, paragraph(toneWarn, err.Error(), width)...)
				}
				return append(append(lines, ""), stock(width)...)
			}, nil
		}
		pane.rows = append(pane.rows, row)
	}
	return pane
}

// scanRowLines draws one stock's scan figures. lists names the lists it is on.
func scanRowLines(session, lists string, r marketscan.Row, width int) []string {
	facts := [][2]string{{"Session", session}, {"Lists", lists}, {"Close", r.Close}, {"Previous close", r.PreviousClose}, {"Open", r.Open},
		{"Move", percent(r.MovePercent)}, {"Opening gap", percent(r.GapPercent)}, {"Volume", compact(float64(r.Volume))}}
	if r.AverageVolume != nil {
		facts = append(facts, [2]string{"Usual volume", compact(*r.AverageVolume)})
	}
	if r.YearHigh != "" {
		facts = append(facts, [2]string{"52-week high", r.YearHigh}, [2]string{"52-week low", r.YearLow})
	}
	if len(r.ShareActions) > 0 {
		facts = append(facts, [2]string{"Split or similar", strings.Join(r.ShareActions, ", ") + "; figures across it are left out"})
	}
	if n := len(r.Distributions); n > 0 {
		paid := []string{}
		for _, d := range r.Distributions[max(0, n-4):] {
			paid = append(paid, d.ExDate+" $"+d.Amount)
		}
		text := strings.Join(paid, ", ")
		if n > 4 {
			text = fmt.Sprintf("%d in the year, the last %s", n, text)
		}
		facts = append(facts, [2]string{"Distributions", text + "; added back to the move and gap of the session they went ex on, and taken off earlier prices for the 52-week figures"})
	}
	out := append([]string{titleLine(r.Symbol + " in the market scan")}, paragraph(toneNone, r.Reason, width)...)
	return append(out, factLines(facts, width)...)
}
