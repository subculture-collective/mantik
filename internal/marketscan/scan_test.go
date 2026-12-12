package marketscan

import (
	"errors"
	"fmt"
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

func TestAnalyzeFigures(t *testing.T) {
	const session = "2026-12-11"
	// 260 sessions at 50 with 1,000 shares, then a 14% rise on five times
	// the volume after a 10% gap up.
	bars := series(260, flat(50), func(int) int64 { return 1000 })
	last := &bars[len(bars)-1]
	last.Open, last.High, last.Close, last.Volume = "55", "57.5", "57", 5000
	r, outcome, err := Analyze("asset-1", bars, nil, session)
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
	if again, _, _ := Analyze("asset-1", later, nil, session); again.MovePercent != 14 {
		t.Fatal("a later bar changed the session's figures")
	}
	// Fewer than 252 sessions: no 52-week figure. Fewer than 21: no usual volume.
	short, _, _ := Analyze("asset-1", bars[len(bars)-100:], nil, session)
	if short.NewHigh || short.YearHigh != "" || short.VolumeRatio == nil {
		t.Fatalf("%+v", short)
	}
	shorter, _, _ := Analyze("asset-1", bars[len(bars)-20:], nil, session)
	if shorter.VolumeRatio != nil || shorter.MovePercent != 14 {
		t.Fatalf("%+v", shorter)
	}
	// A stock with no bar for the session, or only one bar, is not ranked.
	if _, outcome, _ := Analyze("asset-1", bars[:len(bars)-1], nil, session); outcome != NoSessionBar {
		t.Fatal(outcome)
	}
	if _, outcome, _ := Analyze("asset-1", bars[len(bars)-1:], nil, session); outcome != NoPreviousClose {
		t.Fatal(outcome)
	}
	if _, _, err := Analyze("asset-1", []Bar{bars[1], bars[0]}, nil, bars[1].Date); !errors.Is(err, ErrInvalid) {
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
	if r, outcome, err := Analyze("asset-1", bars, []string{session}, session); err != nil || outcome != ShareActionOnSession || r.Symbol != "" {
		t.Fatal(outcome, err)
	}
	// The same bars without the action are a 900% move.
	if r, outcome, _ := Analyze("asset-1", bars, nil, session); outcome != Ranked || r.MovePercent != 900 {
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
	r, outcome, err := Analyze("asset-1", bars, []string{ex}, session)
	if err != nil || outcome != Ranked || r.VolumeRatio != nil || r.NewLow || r.YearLow != "" || len(r.ShareActions) != 1 || r.ShareActions[0] != ex {
		t.Fatalf("%+v %v %v", r, outcome, err)
	}
	// Without the action the split reads as a new 52-week low.
	if r, _, _ := Analyze("asset-1", bars, nil, session); !r.NewLow {
		t.Fatal("the fixture does not exercise the 52-week rule")
	}

	// A split 100 sessions ago only removes the 52-week figures.
	ex = bars[160].Date
	r, _, _ = Analyze("asset-1", bars, []string{ex}, session)
	if r.YearHigh != "" || r.VolumeRatio == nil {
		t.Fatalf("%+v", r)
	}
	// An action on the window's first bar leaves the window on one basis.
	r, _, _ = Analyze("asset-1", bars, []string{bars[len(bars)-YearSessions].Date, "2020-01-02", "2027-01-04"}, session)
	if r.YearHigh == "" || len(r.ShareActions) != 0 {
		t.Fatalf("%+v", r)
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
		"picks":     {picks, "BBB,CCC,EEE"}, // movers' first, volume's first, then gaps' second: CCC and BBB repeat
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
