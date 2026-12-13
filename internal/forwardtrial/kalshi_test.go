package forwardtrial

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
)

func TestKalshiWindowCountsSessionsAfterTheDeclarationDay(t *testing.T) {
	zone, _ := time.LoadLocation("America/New_York")
	start := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	end, deadline := KalshiWindow(start, KalshiWindowSessions)
	local := end.In(zone)
	if local.Hour() != 0 || local.Minute() != 0 || !deadline.Equal(end.Add(KalshiSettlementGrace)) {
		t.Fatal(end, deadline)
	}
	sessions := 0
	for d := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC); d.Before(time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)); d = d.AddDate(0, 0, 1) {
		if exchangecalendar.Session(d) {
			sessions++
		}
	}
	if sessions != KalshiWindowSessions {
		t.Fatal("window holds", sessions, "sessions, ends", end)
	}
}

func validKalshiTrial() KalshiTrial {
	identity := strings.Repeat("0123456789abcdef", 4)
	id, sleeve := KalshiIDs(identity)
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	end, deadline := KalshiWindow(at, 126)
	return KalshiTrial{Schema: KalshiTrialSchema, ID: id, Venue: VenueKalshi, BookID: "kalshi", SleeveID: sleeve, RecipeIdentity: identity, RecipeLabel: "kalshi-weather-maker-v1",
		Recipe: json.RawMessage(`{}`), Series: []string{"KXHIGHCHI", "KXHIGHNY"}, BudgetMicros: KalshiBudgetMicros, Policy: KalshiEventPolicy, MinimumEvents: 60, WindowSessions: 126,
		MaximumDrawdown: .3, WindowStart: at, WindowEnd: end, OutcomeDeadline: deadline, DeclaredAt: at}
}

func TestKalshiTrialValidate(t *testing.T) {
	if err := validKalshiTrial().Validate(); err != nil {
		t.Fatal(err)
	}
	if id, sleeve := KalshiIDs(strings.Repeat("0123456789abcdef", 4)); id != "kft-0123456789abcdef" || sleeve != "trial-0123456789abcdef" {
		t.Fatal(id, sleeve)
	}
	for name, change := range map[string]func(*KalshiTrial){
		"venue":            func(k *KalshiTrial) { k.Venue = VenueStock },
		"sleeve":           func(k *KalshiTrial) { k.SleeveID = "trial-other" },
		"identity":         func(k *KalshiTrial) { k.RecipeIdentity = strings.Repeat("A", 64) },
		"budget":           func(k *KalshiTrial) { k.BudgetMicros = KalshiBudgetMicros + 1 },
		"policy":           func(k *KalshiTrial) { k.Policy = "prospective-forward-only-v1" },
		"fewer events":     func(k *KalshiTrial) { k.MinimumEvents = 59 },
		"longer window":    func(k *KalshiTrial) { k.WindowSessions = 127 },
		"deeper drawdown":  func(k *KalshiTrial) { k.MaximumDrawdown = .31 },
		"unsorted series":  func(k *KalshiTrial) { k.Series = []string{"KXHIGHNY", "KXHIGHCHI"} },
		"no series":        func(k *KalshiTrial) { k.Series = nil },
		"window moved":     func(k *KalshiTrial) { k.WindowEnd = k.WindowEnd.Add(time.Hour) },
		"opens before":     func(k *KalshiTrial) { k.WindowStart = k.DeclaredAt.Add(-time.Second) },
		"check without id": func(k *KalshiTrial) { k.HistoryCheckSHA256 = strings.Repeat("a", 64) },
	} {
		k := validKalshiTrial()
		change(&k)
		if err := k.Validate(); !errors.Is(err, ErrInvalid) {
			t.Fatal(name, "admitted")
		}
	}
	k := validKalshiTrial()
	if !k.Running(k.WindowEnd) || k.Running(k.OutcomeDeadline) {
		t.Fatal("running ends at the outcome deadline")
	}
}
