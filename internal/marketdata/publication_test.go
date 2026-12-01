package marketdata

import (
	"errors"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func TestPublicationClockFollowsNewYorkDaylightSavingAndHalfDays(t *testing.T) {
	for date, want := range map[string]string{
		"2026-03-06": "2026-03-07T01:15:00Z", // EST, Friday before DST starts
		"2026-03-09": "2026-03-10T00:15:00Z", // EDT, first session after the change
		"2026-10-30": "2026-10-31T00:15:00Z", // EDT, last session before DST ends
		"2026-11-02": "2026-11-03T01:15:00Z", // EST again
		"2026-11-27": "2026-11-28T01:15:00Z", // half day after Thanksgiving: same rule
		"2026-12-24": "2026-12-25T01:15:00Z", // half day
	} {
		got, err := PublicationClock(AlpacaSIPDaily2015NY, date)
		if err != nil || got.Format(time.RFC3339) != want {
			t.Fatal(date, got, err)
		}
	}
	if _, err := PublicationClock("alpaca-sip-daily-v0", "2026-03-06"); !errors.Is(err, ErrPublicationRule) {
		t.Fatal("unknown rule accepted", err)
	}
	if _, err := PublicationClock(AlpacaSIPDaily2015NY, "2026-3-6"); !errors.Is(err, ErrPublicationRule) {
		t.Fatal("malformed session accepted", err)
	}
}

func ruleBar(date string, receipt time.Time) storage.DailyBar {
	return storage.DailyBar{AssetID: "SPY", Symbol: "SPY", Date: date, Open: "1", High: "1", Low: "1", Close: "1", VWAP: "1", Volume: 1, TradeCount: 1, PublishedAt: receipt, ObservedAt: receipt, AvailableAt: receipt, Revision: 1}
}

func TestPublicationRuleDerivesClocksWithoutBackdatingBeforeClose(t *testing.T) {
	backfill := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	early := time.Date(2026, 11, 3, 0, 30, 0, 0, time.UTC) // 19:30 New York on Nov 2, after close
	in := []storage.DailyBar{ruleBar("2026-03-06", backfill), ruleBar("2026-03-09", backfill), ruleBar("2026-11-02", early), ruleBar("2026-11-27", backfill)}
	out, rewritten, err := ApplyPublicationRule(AlpacaSIPDaily2015NY, in)
	if err != nil || rewritten != 3 {
		t.Fatal(rewritten, err)
	}
	for i, b := range out {
		want, _ := PublicationClock(AlpacaSIPDaily2015NY, b.Date)
		if b.Date == "2026-11-02" {
			want = early
		}
		if !b.AvailableAt.Equal(want) || !b.ObservedAt.Equal(want) || !b.PublishedAt.Equal(want) {
			t.Fatal("derived clock", b)
		}
		day, _ := time.Parse(time.DateOnly, b.Date)
		closed := time.Date(day.Year(), day.Month(), day.Day(), 16, 0, 0, 0, newYork)
		if b.AvailableAt.Before(closed) {
			t.Fatal("backdated before the session close", b)
		}
		if !in[i].AvailableAt.Equal(map[bool]time.Time{true: early, false: backfill}[b.Date == "2026-11-02"]) {
			t.Fatal("retained receipt changed", in[i])
		}
	}

	intraday := ruleBar("2026-11-16", time.Date(2026, 11, 16, 16, 7, 0, 0, time.UTC)) // 11:07 New York
	// A half day closes at 13:00, but a receipt before 16:00 is still refused.
	halfDay := ruleBar("2026-11-27", time.Date(2026, 11, 27, 19, 0, 0, 0, time.UTC)) // 14:00 New York
	corrected := ruleBar("2026-11-13", backfill)
	corrected.Revision = 2
	for name, b := range map[string]storage.DailyBar{"intraday": intraday, "half day before 16:00": halfDay, "correction": corrected} {
		if _, _, err := ApplyPublicationRule(AlpacaSIPDaily2015NY, []storage.DailyBar{b}); !errors.Is(err, ErrPublicationRule) {
			t.Fatal(name, "accepted", err)
		}
	}
}

func TestCoverageRefusesGapsDuplicatesAndUndeclaredSessions(t *testing.T) {
	at := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	calendar := []string{"2026-11-10", "2026-11-11", "2026-11-12"}
	bars := func(dates ...string) []storage.DailyBar {
		out := []storage.DailyBar{}
		for _, d := range dates {
			out = append(out, ruleBar(d, at))
		}
		return out
	}
	got, err := CheckCoverage(calendar, []string{"SPY"}, map[string][]storage.DailyBar{"SPY": bars("2026-11-07", "2026-11-10", "2026-11-11", "2026-11-12", "2026-11-13")})
	if err != nil || got != (Coverage{Sessions: 3, Assets: 1, Bars: 3}) {
		t.Fatal("bars outside the range should be ignored", got, err)
	}
	for name, c := range map[string]struct {
		bars []storage.DailyBar
		want string
	}{
		"gap":        {bars("2026-11-10", "2026-11-12"), "2026-11-11 missing"},
		"duplicate":  {bars("2026-11-10", "2026-11-11", "2026-11-11", "2026-11-12"), "has 2 bars"},
		"undeclared": {bars("2026-11-10", "2026-11-11", "2026-11-12"), "undeclared session"},
		"asset":      {nil, "QQQ 2026-11-10 missing"},
	} {
		cal, assets := calendar, []string{"SPY"}
		input := map[string][]storage.DailyBar{"SPY": c.bars}
		if name == "undeclared" {
			cal = []string{"2026-11-10", "2026-11-12"}
		}
		if name == "asset" {
			assets = []string{"QQQ", "SPY"}
			input["SPY"] = bars(calendar...)
		}
		if _, err := CheckCoverage(cal, assets, input); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatal(name, err)
		}
	}
}
