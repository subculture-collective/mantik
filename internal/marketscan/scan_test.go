package marketscan

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// series makes n consecutive daily bars ending on 2026-12-11, closing at
// close(i) with the open at the previous close and volume(i) shares.
func series(n int, close func(i int) float64, volume func(i int) int64) []Bar {
	end := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	out := make([]Bar, n)
	for i := range n {
		c, o := close(i), close(max(i-1, 0))
		price := func(v float64) string { return fmt.Sprintf("%.2f", v) }
		out[i] = Bar{Date: end.AddDate(0, 0, i-n+1).Format(time.DateOnly), Symbol: "TEST", Open: price(o), High: price(max(o, c) + 0.5), Low: price(min(o, c) - 0.5), Close: price(c), Volume: volume(i)}
	}
	return out
}

func flat(v float64) func(int) float64 { return func(int) float64 { return v } }

// exOpen opens bar i at its own close, as a stock does on its ex-date, rather
// than at the previous close.
func exOpen(bars []Bar, i int) {
	c, _ := strconv.ParseFloat(bars[i].Close, 64)
	bars[i].Open, bars[i].High, bars[i].Low = bars[i].Close, fmt.Sprintf("%.2f", c+0.5), fmt.Sprintf("%.2f", c-0.5)
}

func TestAnalyzeFigures(t *testing.T) {
	const session = "2026-12-11"
	// 260 sessions at 50 with 1,000 shares, then a 14% rise on five times
	// the volume after a 10% gap up.
	bars := series(260, flat(50), func(int) int64 { return 1000 })
	last := &bars[len(bars)-1]
	last.Open, last.High, last.Close, last.Volume = "55", "57.5", "57", 5000
	r, outcome, err := Analyze("asset-1", bars, nil, nil, session)
	if err != nil || outcome != Ranked {
		t.Fatal(outcome, err)
	}
	if r.MovePercent != 14 || r.GapPercent != 10 || r.VolumeRatio == nil || *r.VolumeRatio != 5 || *r.AverageVolume != 1000 || !r.NewHigh || r.NewLow || r.YearHigh != "50.50" {
		t.Fatalf("%+v", r)
	}
	if want := "It rose 14.0% on 5.0 times its usual volume. It opened 10.0% above the previous close. It reached a new 52-week high."; r.Reason != want {
		t.Fatalf("reason %q", r.Reason)
	}
	if !strings.HasSuffix(r.Question(), "What explains that?") {
		t.Fatal(r.Question())
	}
	// Bars after the session are ignored.
	later := append(append([]Bar{}, bars...), Bar{Date: "2026-12-14", Symbol: "TEST", Open: "1", High: "1", Low: "1", Close: "1", Volume: 1})
	if again, _, _ := Analyze("asset-1", later, nil, nil, session); again.MovePercent != 14 {
		t.Fatal("a later bar changed the session's figures")
	}
	// Fewer than 252 sessions: no 52-week figure. Fewer than 21: no usual volume.
	short, _, _ := Analyze("asset-1", bars[len(bars)-100:], nil, nil, session)
	if short.NewHigh || short.YearHigh != "" || short.VolumeRatio == nil {
		t.Fatalf("%+v", short)
	}
	shorter, _, _ := Analyze("asset-1", bars[len(bars)-20:], nil, nil, session)
	if shorter.VolumeRatio != nil || shorter.MovePercent != 14 {
		t.Fatalf("%+v", shorter)
	}
	// A stock with no bar for the session, or only one bar, is not ranked.
	if _, outcome, _ := Analyze("asset-1", bars[:len(bars)-1], nil, nil, session); outcome != NoSessionBar {
		t.Fatal(outcome)
	}
	if _, outcome, _ := Analyze("asset-1", bars[len(bars)-1:], nil, nil, session); outcome != NoPreviousClose {
		t.Fatal(outcome)
	}
	if _, _, err := Analyze("asset-1", []Bar{bars[1], bars[0]}, nil, nil, bars[1].Date); !errors.Is(err, ErrInvalid) {
		t.Fatal("bars out of order were read")
	}
}

// A split must never show as a move: each figure is left out when a
// share-basis action's ex-date falls inside its window.
func TestAnalyzeLeavesOutFiguresAcrossShareActions(t *testing.T) {
	const session = "2026-12-11"
	// A 1-for-10 reverse split on the session: the raw close jumps tenfold.
	bars := series(260, flat(5), func(int) int64 { return 10000 })
	last := &bars[len(bars)-1]
	last.Open, last.High, last.Low, last.Close, last.Volume = "50", "51", "49", "50", 1000
	if r, outcome, err := Analyze("asset-1", bars, []string{session}, nil, session); err != nil || outcome != ShareActionOnSession || r.Symbol != "" {
		t.Fatal(outcome, err)
	}
	// The same bars without the action are a 900% move.
	if r, outcome, _ := Analyze("asset-1", bars, nil, nil, session); outcome != Ranked || r.MovePercent != 900 {
		t.Fatal(outcome, r.MovePercent)
	}

	// A split ten sessions ago: the move and gap stand, the usual volume and
	// the 52-week figures do not.
	bars = series(260, func(i int) float64 {
		switch {
		case i == 259:
			return 24
		case i >= 250:
			return 25
		}
		return 50
	}, func(i int) int64 {
		if i >= 250 {
			return 2000
		}
		return 1000
	})
	ex := bars[250].Date
	r, outcome, err := Analyze("asset-1", bars, []string{ex}, nil, session)
	if err != nil || outcome != Ranked || r.VolumeRatio != nil || r.NewLow || r.YearLow != "" || len(r.ShareActions) != 1 || r.ShareActions[0] != ex {
		t.Fatalf("%+v %v %v", r, outcome, err)
	}
	// Without the action the split reads as a new 52-week low.
	if r, _, _ := Analyze("asset-1", bars, nil, nil, session); !r.NewLow {
		t.Fatal("the fixture does not exercise the 52-week rule")
	}

	// A split 100 sessions ago only removes the 52-week figures.
	ex = bars[160].Date
	r, _, _ = Analyze("asset-1", bars, []string{ex}, nil, session)
	if r.YearHigh != "" || r.VolumeRatio == nil {
		t.Fatalf("%+v", r)
	}
	// An action on the window's first bar leaves the window on one basis.
	r, _, _ = Analyze("asset-1", bars, []string{bars[len(bars)-YearSessions].Date, "2020-01-02", "2027-01-04"}, nil, session)
	if r.YearHigh == "" || len(r.ShareActions) != 0 {
		t.Fatalf("%+v", r)
	}
}

// FTGC on 2026-12-11, the first live scan's case: previous close 27.885,
// open 21, close 20.9242, and a $6.7148 distribution that went ex that day.
func ftgcBars() []Bar {
	bars := series(260, func(i int) float64 {
		if i == 100 {
			return 26.5
		}
		return 28
	}, func(int) int64 { return 1000 })
	bars[len(bars)-2].Close = "27.885"
	last := &bars[len(bars)-1]
	last.Open, last.High, last.Low, last.Close = "21", "21.2", "20.85", "20.9242"
	return bars
}

func TestAnalyzeAddsBackDistributions(t *testing.T) {
	const session = "2026-12-11"
	bars := ftgcBars()
	// The raw bars read as the first live scan reported FTGC.
	raw, _, err := Analyze("asset-1", bars, nil, nil, session)
	if err != nil || raw.Reason != "It fell 25.0%. It opened 24.7% below the previous close. It fell to a new 52-week low." {
		t.Fatal(raw.Reason, err)
	}
	paid := Distribution{ExDate: session, Amount: "6.7148", Symbol: "TEST"}
	r, outcome, err := Analyze("asset-1", bars, nil, []Distribution{paid}, session)
	if err != nil || outcome != Ranked {
		t.Fatal(outcome, err)
	}
	// (20.9242 + 6.7148) / 27.885 − 1 and (21 + 6.7148) / 27.885 − 1. Earlier
	// prices are multiplied by 1 − 6.7148 / 27.885: the year's low of 26.00
	// becomes 19.7391 and its high of 28.50 becomes 21.6371.
	if r.MovePercent != -0.8822 || r.GapPercent != -0.6104 || r.NewLow || r.NewHigh || r.YearLow != "19.7391" || r.YearHigh != "21.6371" ||
		!slices.Equal(r.Distributions, []Distribution{paid}) || r.Close != "20.9242" || r.PreviousClose != "27.885" {
		t.Fatalf("%+v", r)
	}
	if want := "It fell 0.9%. A cash distribution of $6.7148 a share went ex on the session; the move and gap add it back."; r.Reason != want {
		t.Fatal(r.Reason)
	}

	// A distribution under a ticker the stock did not trade as, one after the
	// session and one before the first bar do not apply.
	other := []Distribution{{ExDate: session, Amount: "6.7148", Symbol: "OTHR"}, {ExDate: "2026-12-14", Amount: "1", Symbol: "TEST"}, {ExDate: bars[0].Date, Amount: "1", Symbol: "TEST"}}
	if r, _, _ := Analyze("asset-1", bars, nil, other, session); r.MovePercent != raw.MovePercent || len(r.Distributions) != 0 {
		t.Fatalf("%+v", r)
	}
	// A distribution at least the close before it cannot be scaled: the
	// move still adds it back, the 52-week figures are left out.
	whole := Distribution{ExDate: session, Amount: "30", Symbol: "TEST"}
	if r, _, _ := Analyze("asset-1", bars, nil, []Distribution{whole}, session); r.MovePercent != 82.6222 || r.YearLow != "" || r.NewLow || len(r.Distributions) != 1 {
		t.Fatalf("%+v", r)
	}
	for _, amount := range []string{"x", "0", "-1", "NaN"} {
		if _, _, err := Analyze("asset-1", bars, nil, []Distribution{{ExDate: session, Amount: amount}}, session); !errors.Is(err, ErrInvalid) {
			t.Error(amount, err)
		}
	}
}

// A fund paying 2% a month falls about 22% in raw price over a year while
// its holders lose nothing. Without the adjustment any small dip would read
// as a new 52-week low; leaving out the figure for each large distribution
// would not help, because each one is small.
func TestAnalyzeAdjustsYearFiguresForRegularDistributions(t *testing.T) {
	const session = "2026-12-11"
	const n = 260
	// level is the price on the session's basis: 20, with a dip to 19.4 at
	// bar 150, and 19.9 on the session. Every 21st bar from bar 30 goes ex
	// 2% of the close before it.
	exAt := func(i int) bool { return i >= 30 && i < n-1 && (i-30)%21 == 0 }
	later := func(i int) int { // distributions after bar i
		m := 0
		for k := i + 1; k < n; k++ {
			if exAt(k) {
				m++
			}
		}
		return m
	}
	close := func(i int) float64 {
		level := 20.0
		switch i {
		case 150:
			level = 19.4
		case n - 1:
			level = 19.9
		}
		return level / math.Pow(0.98, float64(later(i)))
	}
	bars := series(n, close, func(int) int64 { return 1000 })
	paid := []Distribution{}
	for i := range n {
		if exAt(i) {
			exOpen(bars, i)
			prev, _ := strconv.ParseFloat(bars[i-1].Close, 64)
			paid = append(paid, Distribution{ExDate: bars[i].Date, Amount: fmt.Sprintf("%.4f", 0.02*prev), Symbol: "TEST"})
		}
	}
	if raw, _, _ := Analyze("asset-1", bars, nil, nil, session); !raw.NewLow {
		t.Fatal("the fixture does not exercise the 52-week rule")
	}
	r, _, err := Analyze("asset-1", bars, nil, paid, session)
	if err != nil || r.NewLow || r.NewHigh || r.YearLow == "" || len(r.Distributions) != 11 || r.MovePercent != -0.5 {
		t.Fatalf("%+v %v", r, err)
	}
	if strings.Contains(r.Reason, "distribution") {
		t.Fatal("no distribution went ex on the session:", r.Reason)
	}
}

// Regular small dividends do not hide a real new high or low.
func TestAnalyzeKeepsRealHighsAndLowsAcrossSmallDividends(t *testing.T) {
	const session = "2026-12-11"
	// A $50 stock pays $0.25 a quarter; its raw price steps down by that.
	steps := func(i int) float64 { return 50 - 0.25*float64(i/63) }
	paid := []Distribution{}
	bars := series(260, steps, func(int) int64 { return 1000 })
	for i := 63; i < 259; i += 63 {
		exOpen(bars, i)
		paid = append(paid, Distribution{ExDate: bars[i].Date, Amount: "0.25", Symbol: "TEST"})
	}
	for close, want := range map[string]string{"55": "high", "45": "low"} {
		b := slices.Clone(bars)
		last := &b[len(b)-1]
		last.Close, last.High, last.Low = close, close, close
		r, _, err := Analyze("asset-1", b, nil, paid, session)
		if err != nil || r.NewHigh != (want == "high") || r.NewLow != (want == "low") || len(r.Distributions) != 4 {
			t.Fatalf("%s: %+v %v", close, r, err)
		}
	}
}

func TestRank(t *testing.T) {
	ratio := func(v float64) *float64 { return &v }
	rows := []Row{
		{AssetID: "a", Symbol: "AAA", MovePercent: 3, GapPercent: 0.5, VolumeRatio: ratio(1.1)},
		{AssetID: "b", Symbol: "BBB", MovePercent: -12, GapPercent: -1, VolumeRatio: ratio(2), NewLow: true},
		{AssetID: "c", Symbol: "CCC", MovePercent: 8, GapPercent: 9, VolumeRatio: ratio(7), NewHigh: true},
		{AssetID: "d", Symbol: "DDD", MovePercent: 8, GapPercent: 0},
		{AssetID: "e", Symbol: "EEE", MovePercent: 1, GapPercent: -4, NewHigh: true},
	}
	movers, volume, gaps, highs, lows, picks := Rank(rows, 3)
	symbols := func(list []Row) string {
		var out []string
		for _, r := range list {
			out = append(out, r.Symbol)
		}
		return strings.Join(out, ",")
	}
	for name, c := range map[string]struct {
		list []Row
		want string
	}{
		"movers":    {movers, "BBB,CCC,DDD"}, // ties go to the symbol
		"volume":    {volume, "CCC,BBB,AAA"}, // only rows with a usual volume
		"gaps":      {gaps, "CCC,EEE,BBB"},
		"new highs": {highs, "CCC,EEE"},
		"new lows":  {lows, "BBB"},
		"picks":     {picks, "BBB,CCC,EEE"}, // movers' first, volume's first, then gaps' first not yet picked
	} {
		if got := symbols(c.list); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	if _, _, _, _, _, picks = Rank(rows, 10); symbols(picks) != "BBB,CCC,EEE,DDD,AAA" {
		t.Fatal(symbols(picks))
	}
	if _, _, _, _, _, picks = Rank(nil, 10); picks == nil || len(picks) != 0 {
		t.Fatal("an empty scan has no picks")
	}
}

// Flat prices on many times the usual volume still reach the picks, one a
// round, and do not push out the moves. A large move leads the movers, gaps
// and new highs or lows at once; when a repeat used up its list's turn, as it
// did in market-scan-v1, the five spikes here took four of the ten picks.
func TestRankGivesFlatVolumeSpikesOneTurnARound(t *testing.T) {
	ratio := func(v float64) *float64 { return &v }
	rows := []Row{}
	for i, r := range []float64{50, 40, 30, 20, 10} {
		rows = append(rows, Row{AssetID: fmt.Sprintf("s%d", i), Symbol: fmt.Sprintf("SPK%d", i), MovePercent: 0.01, VolumeRatio: ratio(r)})
	}
	for i, m := range []float64{15, -14, 13, -12, 11, -10, 9, -8, 7, -6, 5, -4, 3, -2.5, 2} {
		rows = append(rows, Row{AssetID: fmt.Sprintf("m%02d", i), Symbol: fmt.Sprintf("MOV%02d", i), MovePercent: m, GapPercent: m / 2, VolumeRatio: ratio(3), NewHigh: m > 6, NewLow: m < -5})
	}
	_, _, _, _, _, picks := Rank(rows, 10)
	spikes := 0
	for _, r := range picks {
		if strings.HasPrefix(r.Symbol, "SPK") {
			spikes++
		}
	}
	if spikes != 2 || picks[0].Symbol != "MOV00" || picks[1].Symbol != "SPK0" || picks[6].Symbol != "SPK1" {
		t.Fatal(picks)
	}
	// The eight largest moves are all picked.
	for i := range 8 {
		if !slices.ContainsFunc(picks, func(r Row) bool { return r.Symbol == fmt.Sprintf("MOV%02d", i) }) {
			t.Fatal("a move was crowded out:", picks)
		}
	}
}

func TestScanValidate(t *testing.T) {
	at := time.Date(2026, 12, 11, 21, 31, 0, 0, time.UTC)
	good := Scan{Version: Version, SessionDate: "2026-12-11", ObservedAt: at, ReferenceObservedAt: at, Config: DefaultConfig(), Picks: []Row{{AssetID: "a", Symbol: "AAA", Reason: "It rose 1.0%."}}}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Scan){
		"version":   func(s *Scan) { s.Version = "" },
		"date":      func(s *Scan) { s.SessionDate = "2026-12-1" },
		"clock":     func(s *Scan) { s.ObservedAt = time.Time{} },
		"reference": func(s *Scan) { s.ReferenceObservedAt = time.Time{} },
		"length":    func(s *Scan) { s.Config.ListLength = 0 },
		"price":     func(s *Scan) { s.Config.MinPrice = "0" },
		"long list": func(s *Scan) { s.Config.ListLength = 1; s.Movers = []Row{s.Picks[0], s.Picks[0]} },
		"symbol":    func(s *Scan) { s.Picks[0].Symbol = "aaa" },
		"reason":    func(s *Scan) { s.Picks[0].Reason = "" },
	} {
		s := good
		s.Picks = append([]Row{}, good.Picks...)
		change(&s)
		if err := s.Validate(); !errors.Is(err, ErrInvalid) {
			t.Error(name, err)
		}
	}
}
