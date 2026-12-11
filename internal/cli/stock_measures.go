package cli

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	talib "ta-lib.github.io/go"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

// stockMeasures describes one stock's recent trading for a reader. An
// unavailable measure is NaN. None of them is decision or qualification input.
type stockMeasures struct {
	Price, PreviousClose    float64
	High52, Low52           float64
	RSI14, SMA50, SMA200    float64
	ATRPercent, Volatility  float64 // percent of price; annualised percent
	Beta, Drawdown          float64 // against SPY; worst fall from a high, percent
	DollarVolume            float64 // average of 20 days
	Returns, BenchmarkMoves []float64
}

// measureSpans are the trading-day spans of stockMeasures.Returns.
var measureSpans = []struct {
	Name string
	Days int
}{{"1 week", 5}, {"1 month", 21}, {"3 months", 63}, {"6 months", 126}, {"1 year", 252}}

func percentMove(from, to float64) float64 {
	if from <= 0 || to <= 0 {
		return math.NaN()
	}
	return (to/from - 1) * 100
}

// spanMove is the percent move over the last n trading days.
func spanMove(closes []float64, n int) float64 {
	if n < 1 || len(closes) <= n {
		return math.NaN()
	}
	return percentMove(closes[len(closes)-1-n], closes[len(closes)-1])
}

func mean(values []float64) float64 {
	if len(values) == 0 {
		return math.NaN()
	}
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
}

func lastAverage(values []float64, n int) float64 {
	if len(values) < n {
		return math.NaN()
	}
	return mean(values[len(values)-n:])
}

func lastRSI(closes []float64) float64 {
	const period = 14
	if len(closes) <= period {
		return math.NaN()
	}
	out := make([]float64, len(closes))
	r, err := talib.NewCore().RSI(0, len(closes)-1, closes, period, out)
	if err != nil || r.NBElement < 1 {
		return math.NaN()
	}
	return out[r.NBElement-1]
}

func measureStock(s service.MarketStock) stockMeasures {
	nan := math.NaN()
	m := stockMeasures{Price: nan, PreviousClose: nan, High52: nan, Low52: nan, RSI14: nan, SMA50: nan, SMA200: nan, ATRPercent: nan, Volatility: nan, Beta: nan, Drawdown: nan, DollarVolume: nan}
	var closes, highs, lows, dollars []float64
	for _, d := range s.Days {
		closes, highs, lows = append(closes, d.Close), append(highs, d.High), append(lows, d.Low)
		dollars = append(dollars, d.Close*float64(d.Volume))
	}
	n := len(closes)
	if n > 0 {
		m.Price = closes[n-1]
	}
	if n > 1 {
		m.PreviousClose = closes[n-2]
	}
	if s.Quote != nil {
		m.Price = s.Quote.Price
		if s.Quote.PreviousClose > 0 {
			m.PreviousClose = s.Quote.PreviousClose
		}
	}
	if year := min(n, 252); year > 0 {
		m.High52, m.Low52 = highs[n-year], lows[n-year]
		peak := 0.0
		m.Drawdown = 0
		for i := n - year; i < n; i++ {
			m.High52, m.Low52 = max(m.High52, highs[i]), min(m.Low52, lows[i])
			peak = max(peak, closes[i])
			m.Drawdown = min(m.Drawdown, percentMove(peak, closes[i]))
		}
	}
	m.RSI14, m.SMA50, m.SMA200, m.DollarVolume = lastRSI(closes), lastAverage(closes, 50), lastAverage(closes, 200), lastAverage(dollars, 20)
	if n > 14 {
		out := make([]float64, n)
		if r, err := talib.NewCore().ATR(0, n-1, highs, lows, closes, 14, out); err == nil && r.NBElement > 0 {
			m.ATRPercent = out[r.NBElement-1] / closes[n-1] * 100
		}
	}
	var benchmark []float64
	byDate := map[string]float64{}
	for _, d := range s.Benchmark {
		benchmark = append(benchmark, d.Close)
		byDate[d.Date] = d.Close
	}
	for _, span := range measureSpans {
		m.Returns = append(m.Returns, spanMove(closes, span.Days))
		m.BenchmarkMoves = append(m.BenchmarkMoves, spanMove(benchmark, span.Days))
	}
	var own, market []float64
	for i := max(1, n-252); i < n; i++ {
		a, b := byDate[s.Days[i-1].Date], byDate[s.Days[i].Date]
		if a > 0 && b > 0 && closes[i-1] > 0 {
			own, market = append(own, closes[i]/closes[i-1]-1), append(market, b/a-1)
		}
	}
	if len(own) >= 60 {
		x, y := mean(market), mean(own)
		covariance, variance := 0.0, 0.0
		for i := range own {
			covariance += (market[i] - x) * (own[i] - y)
			variance += (market[i] - x) * (market[i] - x)
		}
		if variance > 0 {
			m.Beta = covariance / variance
		}
	}
	if n > 20 {
		var moves []float64
		for i := n - 20; i < n; i++ {
			moves = append(moves, closes[i]/closes[i-1]-1)
		}
		average, squares := mean(moves), 0.0
		for _, v := range moves {
			squares += (v - average) * (v - average)
		}
		m.Volatility = math.Sqrt(squares/float64(len(moves)-1)*252) * 100
	}
	return m
}

func known(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// price, percent and compact format a number for display; "—" is unknown.
func price(v float64) string {
	if !known(v) {
		return "—"
	}
	decimals := 2
	if math.Abs(v) < 1 {
		decimals = 4
	}
	text := strconv.FormatFloat(math.Abs(v), 'f', decimals, 64)
	whole, rest, _ := strings.Cut(text, ".")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if v < 0 {
		whole = "-" + whole
	}
	return whole + "." + rest
}

func percent(v float64) string {
	if !known(v) {
		return "—"
	}
	if math.Abs(v) < 0.005 {
		v = 0
	}
	return fmt.Sprintf("%+.2f%%", v)
}

func compact(v float64) string {
	if !known(v) {
		return "—"
	}
	for _, unit := range []struct {
		size float64
		name string
	}{{1e12, "T"}, {1e9, "B"}, {1e6, "M"}, {1e3, "K"}} {
		if math.Abs(v) >= unit.size {
			return strconv.FormatFloat(v/unit.size, 'f', 1, 64) + unit.name
		}
	}
	return strconv.FormatFloat(v, 'f', 0, 64)
}

// stockFacts writes the measures as labelled lines.
func stockFacts(m stockMeasures, q *alpaca.StockQuote) [][2]string {
	facts := [][2]string{{"Price", price(m.Price) + " (" + percent(percentMove(m.PreviousClose, m.Price)) + " since the last close)"}}
	if q != nil && q.Low > 0 {
		where := " on IEX"
		if q.Delayed {
			where = ""
		}
		facts = append(facts, [2]string{"Last session", price(q.Low) + " to " + price(q.High) + where})
	}
	if q != nil && q.Delayed {
		facts = append(facts, [2]string{"Price from", shortTime(q.At) + ", 15 minutes late"})
	}
	if known(m.Low52) {
		place := ""
		if m.High52 > m.Low52 {
			place = fmt.Sprintf(" (%.0f%% of the way up)", (m.Price-m.Low52)/(m.High52-m.Low52)*100)
		}
		facts = append(facts, [2]string{"52-week range", price(m.Low52) + " to " + price(m.High52) + place})
	}
	for i, span := range measureSpans {
		if i < len(m.Returns) && known(m.Returns[i]) {
			text := percent(m.Returns[i])
			if known(m.BenchmarkMoves[i]) {
				text += " (SPY " + percent(m.BenchmarkMoves[i]) + ")"
			}
			facts = append(facts, [2]string{span.Name, text})
		}
	}
	for _, f := range []struct {
		label string
		value float64
		text  string
	}{
		{"50-day average", m.SMA50, price(m.SMA50) + " (price is " + percent(percentMove(m.SMA50, m.Price)) + " from it)"},
		{"200-day average", m.SMA200, price(m.SMA200) + " (price is " + percent(percentMove(m.SMA200, m.Price)) + " from it)"},
		{"RSI (14 days)", m.RSI14, fmt.Sprintf("%.0f", m.RSI14)},
		{"Typical day's range", m.ATRPercent, fmt.Sprintf("%.1f%%", m.ATRPercent)},
		{"Volatility (yearly)", m.Volatility, fmt.Sprintf("%.0f%%", m.Volatility)},
		{"Moves with SPY", m.Beta, fmt.Sprintf("%.2f times (beta)", m.Beta)},
		{"Worst fall, 1 year", m.Drawdown, percent(m.Drawdown)},
		{"Traded per day", m.DollarVolume, "$" + compact(m.DollarVolume)},
	} {
		if known(f.value) {
			facts = append(facts, [2]string{f.label, f.text})
		}
	}
	return facts
}
