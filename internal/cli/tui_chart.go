package cli

import (
	"fmt"
	"strings"

	"github.com/NimbleMarkets/ntcharts/barchart"
)

// portfolioBarChart renders the fixture capital allocation as a bar chart
// (ntcharts) plus an exact caption. Realized PnL may be negative; ntcharts
// clamps values at zero, so the caption always carries the true figure.
func portfolioBarChart(p portfolioReadback, width int) []string {
	c := p.Capital.Capital
	if width < 32 {
		width = 32
	}
	if width > 90 {
		width = 90
	}
	dollars := func(cents int64) float64 { return float64(cents) / 100.0 }
	chart := barchart.New(width, 8)
	bars := []barchart.BarData{
		{Label: "Available", Values: []barchart.BarValue{{Name: "Available", Value: dollars(c.AvailableCashCents)}}},
		{Label: "Reserved", Values: []barchart.BarValue{{Name: "Reserved", Value: dollars(c.ReservedCashCents)}}},
		{Label: "Position", Values: []barchart.BarValue{{Name: "Position", Value: dollars(c.PositionCostCents)}}},
	}
	if c.RealizedPnLCents != 0 {
		bars = append(bars, barchart.BarData{
			Label:  "Realized",
			Values: []barchart.BarValue{{Name: "Realized", Value: dollars(c.RealizedPnLCents)}},
		})
	}
	chart.PushAll(bars)
	chart.Draw()
	lines := []string{"Capital allocation (USD):"}
	lines = append(lines, strings.Split(chart.View(), "\n")...)
	lines = append(lines, fmt.Sprintf("available $%.2f · reserved $%.2f · position $%.2f · realized $%.2f",
		dollars(c.AvailableCashCents), dollars(c.ReservedCashCents), dollars(c.PositionCostCents), dollars(c.RealizedPnLCents)), "")
	return lines
}
