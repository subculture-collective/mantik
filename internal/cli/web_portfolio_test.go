package cli

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/risk"
)

// webPortfolioPane is a pane as the web app's tests compare it: the columns,
// the facts above the table and each row's key and cells.
type webPortfolioPane struct {
	Columns []webColumn `json:"columns"`
	Head    [][3]string `json:"head,omitempty"`
	Empty   string      `json:"empty"`
	Rows    []webRow    `json:"rows"`
}

type webColumn struct {
	Title    string `json:"title"`
	Width    int    `json:"width,omitempty"`
	Right    bool   `json:"right,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

type webCell struct {
	Text string   `json:"text"`
	Tone string   `json:"tone"`
	Num  *float64 `json:"num,omitempty"`
}

type webRow struct {
	Key   string    `json:"key"`
	Cells []webCell `json:"cells"`
}

var webToneNames = map[tone]string{toneNone: "none", toneDim: "dim", toneGood: "good", toneBad: "bad", toneWarn: "warn"}

// webPane turns a pane into its fixture form. A time cell's text is written
// in each side's own zone, so it is left out, as in TestWebHealthFixture.
func webPane(p tuiPane, timeColumn int) webPortfolioPane {
	out := webPortfolioPane{Empty: p.empty, Rows: []webRow{}, Columns: []webColumn{}}
	for _, c := range p.columns {
		out.Columns = append(out.Columns, webColumn{c.title, c.width, c.right, c.optional})
	}
	for _, r := range p.rows {
		row := webRow{Key: r.key}
		for i, c := range r.cells {
			if i == timeColumn {
				c.text = ""
			}
			cell := webCell{Text: c.text, Tone: webToneNames[c.tone]}
			if c.numeric {
				cell.Num = &c.num
			}
			row.Cells = append(row.Cells, cell)
		}
		out.Rows = append(out.Rows, row)
	}
	return out
}

// TestWebPortfolioFixture writes what the Portfolio tab's loaders read and the
// panes and page they make of it. The web app's tests read both files and
// expect web/src/sections/portfolio.ts to give the same rows, cells, facts and
// words. Run with UPDATE_WEB_FIXTURES=1 to rewrite them.
func TestWebPortfolioFixture(t *testing.T) {
	// Noon UTC keeps each date the same in every zone.
	day := func(d int) time.Time { return time.Date(2024, 3, d, 12, 0, 0, 0, time.UTC) }
	at := time.Date(2026, 12, 12, 15, 30, 0, 123456789, time.UTC)

	status := alpaca.PaperAccountStatus{
		AccountID: "8b8949b9", Status: "ACTIVE", Equity: "100234.50", LastEquity: "100300.00", Cash: "92000.1", BuyingPower: "184000.20",
		MarketOpen: true, NextOpen: at.Add(17 * time.Hour), NextClose: at.Add(2 * time.Hour), ReadAt: at,
		Positions: []alpaca.PaperHolding{
			{Symbol: "SPY", Qty: "10.50000", CurrentPrice: "612.34", MarketValue: "6429.57", UnrealizedPL: "-65.5"},
			{Symbol: "AAPL", Qty: "3", CurrentPrice: "0.5", MarketValue: "1.5", UnrealizedPL: "0.004"},
			{Symbol: "BTC/USD", Qty: "0.25", CurrentPrice: "99999.995", MarketValue: "25000", UnrealizedPL: "1234567.891"},
			{Symbol: "ODD", Qty: "", CurrentPrice: "n/a", MarketValue: "", UnrealizedPL: ""},
		},
		Orders: []alpaca.PaperOrderStatus{
			{Symbol: "SPY", Side: "buy", Qty: "1", FilledQty: "1", FilledAvgPrice: "612.34", Status: "filled", SubmittedAt: day(12)},
			{Symbol: "", Side: "sell", Qty: "2.50", FilledQty: "0", FilledAvgPrice: "", Status: "partially_filled", SubmittedAt: day(12).Add(time.Hour + 123456789)},
			{Symbol: "AAPL", Side: "buy", Qty: "5", FilledQty: "0", FilledAvgPrice: "", Status: "canceled", SubmittedAt: day(11)},
			{Symbol: "QQQ", Side: "buy", Qty: "1", FilledQty: "0", FilledAvgPrice: "", Status: "rejected", SubmittedAt: day(11)},
		},
	}
	configured := brokerAccount{Configured: true, Status: status}
	closed := status
	closed.MarketOpen, closed.Blocked, closed.Status = false, true, "ACTIVE"
	closed.Positions, closed.Orders = nil, nil
	closedAccount := brokerAccount{Configured: true, Status: closed}

	reviewAt := day(2)
	view := account.OwnerBookView{
		Execution: &account.BookExecutionAttribution{GrossBuys: "6000", GrossSells: "100.5", Fees: "0.04", Fills: []account.BookFillEconomics{
			{Fill: account.BookFill{ID: "fill-1", OrderID: "o1", Symbol: "SPY", Quantity: "5.5", Price: "600", Fee: "0.02", Side: "buy", At: day(5)}, StrategyID: "spy-hold", Gross: "3300"},
			{Fill: account.BookFill{ID: "fill-2", OrderID: "o2", Symbol: "SPY", Quantity: "5", Price: "612.34", Fee: "0.02", Side: "buy", At: day(6)}, StrategyID: "spy-hold", Gross: "3061.7"},
			{Fill: account.BookFill{ID: "fill-3", OrderID: "o3", Symbol: "QQQ", Quantity: "0.2", Price: "502.5", Fee: "", Side: "sell", At: day(7)}, StrategyID: "", Gross: "100.5"},
		}},
		Config:  account.CappedConfig{ID: "evidence25-book-2", Type: account.Cash, OpenedAt: day(1), OpeningCash: "2000", DepositAmount: "500", EveryWeeks: 2},
		Version: 1250, AsOf: at, Cash: "1900.5", SettledCash: "1800", Equity: "2012.75",
		Positions: map[string]string{"SPY": "10.50000", "QQQ": "0.2"},
		Risk:      risk.State{HighNAV: "2050.3"},
		Sleeves: []account.OwnerSleeveView{
			{Sleeve: allocation.Sleeve{ID: "s1", StrategyID: "spy-hold", Stage: "forward trial", GateID: "gate-1"}, LastAllocation: &allocation.SleeveAllocation{Budget: "1200", Status: "allocated", Reason: "within_cap"}, LastReview: &account.StrategyReview{Action: "continue", Input: account.ReviewInput{At: reviewAt}}},
			{Sleeve: allocation.Sleeve{ID: "s2", StrategyID: "dip buy", Stage: "history_check", GateID: "gate-2"}, Paused: true},
			{Sleeve: allocation.Sleeve{ID: "s3", StrategyID: "old", Stage: "retired", GateID: "gate-3"}, Paused: true, Retired: true},
		},
		Deposits: []account.BookCommand{
			{ID: "deposit-1", Amount: "500", EffectiveAt: day(8)},
			{ID: "deposit-2", Amount: "500.005", EffectiveAt: day(9), OwnerAction: &account.OwnerBookAction{Source: "bank  receipt\n123"}},
		},
	}
	paused := view
	paused.Risk = risk.State{Paused: true, PauseReason: "daily_loss_limit", HighNAV: "2100"}
	paused.Execution, paused.Sleeves, paused.Deposits = nil, nil, nil
	halted := view
	halted.Halted, halted.Equity, halted.EquityUnavailable, halted.Positions = true, "", "no_quote", nil
	halted.Risk = risk.State{Kill: true}
	halted.Config.Type, halted.Config.EveryWeeks, halted.Version = account.Margin, 1, 7
	reduceOnly := view
	reduceOnly.Risk = risk.State{ReduceOnly: true}

	// What the web app reads, as the service sends it.
	input := map[string]any{
		"account":       map[string]any{"configured": true, "status": status},
		"accountClosed": map[string]any{"configured": true, "status": closed},
		"accountOff":    map[string]any{"configured": false},
		"views":         map[string]any{"ready": view, "paused": paused, "halted": halted, "reduceOnly": reduceOnly},
	}

	pageOf := func(v account.OwnerBookView) map[string]any {
		p := bookPage(v)
		if len(p.Facts) == 8 {
			p.Facts[7][1] = "" // "As of" is written in each side's own zone
		}
		return map[string]any{"id": p.ID, "state": p.State, "tone": webToneNames[p.StateTone], "facts": p.Facts, "sections": p.Sections}
	}
	holdings := func(a brokerAccount) webPortfolioPane {
		p, err := holdingsPane(a)
		if err != nil {
			t.Fatal(err)
		}
		out := webPane(p, -1)
		if a.Configured {
			facts, move := accountFactList(a, at)
			for i, f := range facts {
				tn := "none"
				if i == 1 {
					tn = webToneNames[moveTone(move)]
				}
				if f[0] == "Market" {
					f[1] = "" // written in each side's own zone
				}
				out.Head = append(out.Head, [3]string{f[0], f[1], tn})
			}
		}
		return out
	}
	orders := func(a brokerAccount) webPortfolioPane {
		p, err := ordersPane(a)
		if err != nil {
			t.Fatal(err)
		}
		return webPane(p, 0)
	}
	expected := map[string]any{
		"holdings":       holdings(configured),
		"holdingsClosed": holdings(closedAccount),
		"holdingsOff":    holdings(brokerAccount{}),
		"orders":         orders(configured),
		"ordersOff":      orders(brokerAccount{}),
		"fills":          webPane(fillsPane(view), 0),
		"fillsNone":      webPane(fillsPane(paused), 0),
		"deposits":       webPane(depositsPane(view), 0),
		"depositsNone":   webPane(depositsPane(paused), 0),
		"book": map[string]any{
			"ready": pageOf(view), "paused": pageOf(paused), "halted": pageOf(halted), "reduceOnly": pageOf(reduceOnly),
		},
		// The numbers the formatters turn into text.
		"money": map[string]any{
			"usd":           mapStrings(usd, "0", "1", "-1", "0.5", "1234.5", "1234567.891", "-0.001", "-0", "0.005", "0.015", "99999.995", "abc", "", "1e3", "12345678901234567890.129"),
			"signedDollars": mapFloats(signedDollars, 0, 1.005, -65.5, 1234567.891, -0.004, math.NaN(), 0.125, 2.675),
			"trimDecimal":   mapStrings(trimDecimal, "10.50000", "3", "0.0", "100", "1.10", "", "a\tb  c"),
			"compact":       mapFloats(compact, 0, 7, 999, 1000, 1250, 1350, 12345, 2500000, 1e9, math.NaN()),
			"share":         mapFloats(shareText, 0.0642, 0.0005, 0.0025, 0.0075, 0.1225, 0.125, 1, 12, math.NaN()),
		},
	}

	for name, value := range map[string]any{"portfolio-input.json": input, "portfolio.json": expected} {
		want, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, '\n')
		path := filepath.Join("..", "..", "web", "src", "sections", "testdata", name)
		if os.Getenv("UPDATE_WEB_FIXTURES") != "" {
			if err := os.WriteFile(path, want, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("web/src/sections/testdata/%s is out of date; run UPDATE_WEB_FIXTURES=1 go test -run TestWebPortfolioFixture ./internal/cli", name)
		}
	}
}

func mapStrings(f func(string) string, in ...string) [][2]string {
	var out [][2]string
	for _, s := range in {
		out = append(out, [2]string{s, f(s)})
	}
	return out
}

// mapFloats pairs each number with its text. A NaN has no JSON form, so it is
// written as null.
func mapFloats(f func(float64) string, in ...float64) []any {
	var out []any
	for _, v := range in {
		var key any = v
		if math.IsNaN(v) || math.IsInf(v, 0) {
			key = nil
		}
		out = append(out, []any{key, f(v)})
	}
	return out
}

// Without a paper account Holdings and Orders both say so.
func TestPortfolioPanesWithoutAccount(t *testing.T) {
	const want = "The service was started without an Alpaca paper account."
	holdings, err := holdingsPane(brokerAccount{})
	if err != nil || holdings.empty != want {
		t.Errorf("Holdings = %q, %v; want %q", holdings.empty, err, want)
	}
	orders, err := ordersPane(brokerAccount{})
	if err != nil || orders.empty != want {
		t.Errorf("Orders = %q, %v; want %q", orders.empty, err, want)
	}
	orders, _ = ordersPane(brokerAccount{Configured: true})
	if orders.empty != "The account has no recent orders." {
		t.Errorf("Orders with an account and no orders say %q", orders.empty)
	}
}
