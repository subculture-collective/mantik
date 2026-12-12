package cli

import (
	"context"
	"fmt"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

// allStocksEvery is how often the whole-market list is read again: the closes
// change once a session.
const allStocksEvery = 10 * time.Minute

// loadAllStocks lists every stock with stored daily prices. It shows stored
// closes, not live prices, so it can cover the whole market; a stock opens to
// its live view.
func loadAllStocks(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	v, err := tuiGet[service.MarketCloses](ctx, e, "/v1/market/closes", allStocksEvery)
	if err != nil {
		return tuiPane{}, err
	}
	pane := tuiPane{columns: []tuiColumn{
		{title: "Stock", width: 7}, {title: "Close", width: 10, right: true}, {title: "Move", width: 8, right: true},
		{title: "Volume", width: 8, right: true, optional: true}, {title: "Session", width: 10, optional: true},
	}, empty: "No stored daily prices yet. The market scan stores them after each session's close."}
	if len(v.Stocks) > 0 {
		note := fmt.Sprintf("%s with stored daily prices, to the session of %s. Closes are as traded, not adjusted for splits, so a split shows as a move. Press / to find a stock and enter for its live price.",
			plural(len(v.Stocks), "stock"), v.Session)
		pane.head = func(width int) []string { return paragraph(toneDim, note, width) }
	}
	for _, c := range v.Stocks {
		closing, volume := decimal(c.Close), float64(c.Volume)
		session := toneCell(c.Date, toneNone)
		if c.Date != v.Session {
			session.tone = toneDim
		}
		row := tuiRow{key: c.AssetID, value: c.Symbol, cells: []tuiCell{
			toneCell(c.Symbol, toneNone), numCell(price(closing), closing), moveCell(percentMove(decimal(c.PreviousClose), closing)), numCell(compact(volume), volume), session,
		}}
		symbol := c.Symbol
		row.load = func() (func(int) []string, error) { return loadStock(e, symbol, nil) }
		pane.rows = append(pane.rows, row)
	}
	return pane, nil
}
