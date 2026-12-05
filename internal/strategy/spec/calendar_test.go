package spec_test

import (
	"context"
	"math/big"
	"slices"
	"strconv"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
)

var newYork = func() *time.Location {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return zone
}()

func nextSession(f string) *spec.Expr { return &spec.Expr{Op: "next_session", Field: f} }

// turnOfMonth holds the asset while the session the decision fills in is
// among the month's last `last` sessions or its first `first`.
func turnOfMonth(last, first int) *spec.Expr {
	end := op("lt", nextSession("trading_day_of_month_from_end"), constant(float64(last)+.5))
	start := op("lt", nextSession("trading_day_of_month"), constant(float64(first)+.5))
	return op("where", end, constant(1), op("where", start, constant(1), constant(0)))
}

// sessionBars is a synthetic source on real exchange sessions. Each bar is
// available at 20:15 New York on its date, as under the Tiingo and Alpaca
// publication rules, so a 16:30 decision sees bars only through the
// previous session. Session i opens at 100+i and closes at 100.5+i.
type sessionBars struct{ dates []string }

func newSessionBars(from, to string) sessionBars {
	s := sessionBars{}
	start, _ := time.Parse(time.DateOnly, from)
	for d := start; d.Format(time.DateOnly) <= to; d = d.AddDate(0, 0, 1) {
		if exchangecalendar.Session(d) {
			s.dates = append(s.dates, d.Format(time.DateOnly))
		}
	}
	return s
}

func available(date string) time.Time {
	d, _ := time.Parse(time.DateOnly, date)
	return time.Date(d.Year(), d.Month(), d.Day(), 20, 15, 0, 0, newYork)
}

func decision(date string) time.Time {
	d, _ := time.Parse(time.DateOnly, date)
	return time.Date(d.Year(), d.Month(), d.Day(), 16, 30, 0, 0, newYork)
}

func (s sessionBars) price(i int, close bool) string {
	p := 100 + float64(i)
	if close {
		p += .5
	}
	return strconv.FormatFloat(p, 'f', 1, 64)
}

func (s sessionBars) AdjustedBars(_ context.Context, a string, at time.Time) (marketdata.Series, error) {
	out := marketdata.Series{AssetID: a, AsOf: at}
	for i, date := range s.dates {
		if available(date).After(at) {
			break
		}
		o, c := s.price(i, false), s.price(i, true)
		out.Bars = append(out.Bars, marketdata.AdjustedBar{Date: date, Open: o, High: c, Low: o, Close: c, Volume: "1000", Raw: storage.DailyBar{AssetID: a, Date: date, Open: o, Close: c, AvailableAt: available(date)}})
	}
	return out, nil
}

func TestCalendarFieldsCompileAndBindTheCalendar(t *testing.T) {
	c, err := spec.CompileFor(spec.Definition{Name: "tom", Score: turnOfMonth(1, 3), Gross: 1, LongOnly: true}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if s := c.Spec(); s.Version != "typed-expr-v2-"+exchangecalendar.Version || s.Warmup != 1 || !slices.Equal(s.Data, []string{strategy.KindDailyBars}) {
		t.Fatalf("%+v", s)
	}
	for reason, e := range map[string]*spec.Expr{
		"unknown field": nextSession("close"),
		"no field":      {Op: "next_session"},
		"window":        {Op: "next_session", Field: "trading_day_of_month", Window: 1},
		"value":         {Op: "next_session", Field: "trading_day_of_month", Value: 1},
		"argument":      {Op: "next_session", Field: "trading_day_of_month", Args: []*spec.Expr{constant(1)}},
		"price field":   {Op: "field", Field: "trading_day_of_month"},
	} {
		if _, err := spec.Compile(def(e)); err == nil {
			t.Error("accepted", reason)
		}
	}
}

// The fields describe the session at whose open the decision fills, from
// the calendar alone: the same for every asset, whatever their bars say.
// Offsets count exchange sessions back from that session.
func TestCalendarFieldsReadNoBar(t *testing.T) {
	src := newSessionBars("2026-01-02", "2026-03-31")
	read := func(e *spec.Expr, date string, source strategy.BarSource) []strategy.Target {
		t.Helper()
		// Each asset's target is the field's value in hundredths.
		c, err := spec.CompileFor(spec.Definition{Name: "read", Score: e, Gross: 1, FixedWeight: .01}, 2)
		if err != nil {
			t.Fatal(err)
		}
		v, err := strategy.Build(context.Background(), c.Spec(), source, decision(date), []string{"A", "B"}, strategy.Book{})
		if err != nil {
			t.Fatal(err)
		}
		d, err := strategy.Decide(c, v)
		if err != nil {
			t.Fatal(err)
		}
		return d.Targets
	}
	weight := func(n int) []strategy.Target {
		w := new(big.Rat).SetFrac64(int64(n), 100).FloatString(12)
		return []strategy.Target{{Asset: "A", Weight: w}, {Asset: "B", Weight: w}}
	}
	lag := func(e *spec.Expr, k int) *spec.Expr { return &spec.Expr{Op: "lag", Window: k, Args: []*spec.Expr{e}} }
	for _, c := range []struct {
		date string
		e    *spec.Expr
		want int
	}{
		// Thursday 2026-01-29 fills on Friday the 30th, January's last session.
		{"2026-01-29", nextSession("trading_day_of_month_from_end"), 1},
		{"2026-01-29", nextSession("trading_day_of_month"), 20},
		{"2026-01-29", lag(nextSession("trading_day_of_month_from_end"), 1), 2},
		// Friday the 30th fills on Monday 2026-02-02, February's first.
		{"2026-01-30", nextSession("trading_day_of_month"), 1},
		{"2026-01-30", lag(nextSession("trading_day_of_month_from_end"), 1), 1},
		{"2026-02-13", nextSession("trading_day_of_month"), 11}, // over Presidents' Day
	} {
		if got := read(c.e, c.date, src); !slices.Equal(got, weight(c.want)) {
			t.Errorf("%s: %+v, want %d", c.date, got, c.want)
		}
		// A source missing the latest bar gives the same values.
		short := sessionBars{dates: src.dates[:slices.Index(src.dates, c.date)-1]}
		if got := read(c.e, c.date, short); !slices.Equal(got, weight(c.want)) {
			t.Errorf("%s without the latest bars: %+v", c.date, got)
		}
	}
}

// held runs a turn-of-month rule through the engine on a synthetic asset and
// returns the sessions whose close found it held, and the run.
func held(t *testing.T, src sessionBars, last, first int) ([]string, engine.Result) {
	t.Helper()
	c, err := spec.CompileFor(spec.Definition{Name: "tom", Score: turnOfMonth(last, first), Gross: 1, LongOnly: true}, 1)
	if err != nil {
		t.Fatal(err)
	}
	r, err := engine.Run(context.Background(), engine.Config{Strategy: c, Source: src, Assets: []string{"SPY"}, Start: decision(src.dates[0]).Add(-time.Hour), End: available(src.dates[len(src.dates)-1]).Add(time.Hour), InitialCash: "100000", Cost: engine.CostModel{Version: "free", FeeBps: "0", SlippageBps: "0"}, Account: account.Cash, Unlevered: true})
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, d := range r.Days {
		if len(d.Positions) > 0 {
			out = append(out, d.Date)
		}
	}
	return out, r
}

// A decision made at 16:30 New York on session D fills at the next
// session's open, so a target first earns that session's open-to-open
// return. Holding over the month's last session and the next month's first
// three (Lakonishok and Smidt's window, days -1 to +3) buys at the open of
// day -1 and sells at the open of day +4.
func TestTurnOfMonthHoldsTheDeclaredSessions(t *testing.T) {
	src := newSessionBars("2026-01-12", "2026-03-31")
	for _, c := range []struct {
		last, first int
		want        []string
	}{
		{1, 3, []string{"2026-01-30", "2026-02-02", "2026-02-03", "2026-02-04", "2026-02-27", "2026-03-02", "2026-03-03", "2026-03-04", "2026-03-31"}},
		{1, 2, []string{"2026-01-30", "2026-02-02", "2026-02-03", "2026-02-27", "2026-03-02", "2026-03-03", "2026-03-31"}},
		{2, 3, []string{"2026-01-29", "2026-01-30", "2026-02-02", "2026-02-03", "2026-02-04", "2026-02-26", "2026-02-27", "2026-03-02", "2026-03-03", "2026-03-04", "2026-03-30", "2026-03-31"}},
	} {
		got, _ := held(t, src, c.last, c.first)
		if !slices.Equal(got, c.want) {
			t.Errorf("last %d, first %d: held at the close of %v, want %v", c.last, c.first, got, c.want)
		}
	}
	_, r := held(t, src, 1, 3)
	type fill struct{ decided, filled, side string }
	fills := []fill{}
	for _, f := range r.Fills {
		side := "buy"
		if f.Shares[0] == '-' {
			side = "sell"
		}
		fills = append(fills, fill{f.DecidedOn, f.Date, side})
	}
	want := []fill{{"2026-01-29", "2026-01-30", "buy"}, {"2026-02-04", "2026-02-05", "sell"}, {"2026-02-26", "2026-02-27", "buy"}, {"2026-03-04", "2026-03-05", "sell"}, {"2026-03-30", "2026-03-31", "buy"}}
	if !slices.Equal(fills, want) {
		t.Fatalf("fills %+v", fills)
	}
	// Over one window the book earns the asset's open-to-open move from day
	// -1 to day +4, not Lakonishok and Smidt's close of day -2 to close of
	// day +3.
	equity := map[string]*big.Rat{}
	for _, d := range r.Days {
		equity[d.Date], _ = new(big.Rat).SetString(d.Equity)
	}
	price := func(date string, close bool) *big.Rat {
		p, _ := new(big.Rat).SetString(src.price(slices.Index(src.dates, date), close))
		return p
	}
	growth := new(big.Rat).Quo(equity["2026-02-05"], equity["2026-01-29"])
	openToOpen := new(big.Rat).Quo(price("2026-02-05", false), price("2026-01-30", false))
	closeToClose := new(big.Rat).Quo(price("2026-02-04", true), price("2026-01-29", true))
	diff, _ := new(big.Rat).Sub(growth, openToOpen).Float64()
	if diff < -1e-9 || diff > 1e-9 || growth.Cmp(closeToClose) == 0 {
		t.Fatalf("growth %s, open to open %s, close to close %s", growth.FloatString(9), openToOpen.FloatString(9), closeToClose.FloatString(9))
	}
}

// An unscheduled closure is not known before its own date. On Friday
// 2012-10-26 the calendar still expected Monday the 29th, the month's third
// session from the end, so the rule stayed out; Hurricane Sandy then closed
// the exchange for two days and the rule missed October's last session. On
// 1994-04-26 the calendar expected the 27th, closed for President Nixon's
// funeral, so a rule holding the last two sessions missed April 28. The
// funeral closure of 2007-01-02 was not known on 2006-12-29 either, but the
// next session, January 3, was still January's first, so nothing changed.
func TestUnscheduledClosuresAreNotKnownEarly(t *testing.T) {
	for _, c := range []struct {
		from, to    string
		last, first int
		want        []string
	}{
		{"2012-10-15", "2012-11-15", 1, 3, []string{"2012-11-01", "2012-11-02", "2012-11-05"}},
		{"1994-04-11", "1994-05-13", 2, 3, []string{"1994-04-29", "1994-05-02", "1994-05-03", "1994-05-04"}},
		{"2006-12-15", "2007-01-15", 1, 3, []string{"2006-12-29", "2007-01-03", "2007-01-04", "2007-01-05"}},
	} {
		if got, _ := held(t, newSessionBars(c.from, c.to), c.last, c.first); !slices.Equal(got, c.want) {
			t.Errorf("held at the close of %v, want %v", got, c.want)
		}
	}
}
