package kalshi

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func newPaperBook(t *testing.T, store *storage.Memory, initial int64) *PaperBook {
	t.Helper()
	if _, err := store.CreateKalshiBook(context.Background(), storage.KalshiBook{ID: "kalshi-paper", InitialMicros: initial}); err != nil {
		t.Fatal(err)
	}
	p, err := OpenPaperBook(context.Background(), store, "kalshi-paper")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// paperScenario runs open, order, fill, cancel, expiry, settlement, pause and
// resume through a paper book, saving twice, and the trial sleeve's calls on
// a plain NotionalBook for comparison.
func paperScenario(t *testing.T, store *storage.Memory) (*PaperBook, *NotionalBook) {
	t.Helper()
	ctx := context.Background()
	s, at, prediction, event := makerFixture()
	p := newPaperBook(t, store, 1000*dollarMicros)
	plain, _ := NewNotionalBook(200 * dollarMicros)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(p.OpenSleeve("rehearsal", storage.KalshiSleeveRehearsal, 100*dollarMicros, at))
	must(p.OpenSleeve("trial", storage.KalshiSleeveTrial, 200*dollarMicros, at))
	buy := SimOrder{ID: "buy-yes", MarketTicker: "KXTEST", Side: "yes", Action: "buy", Limit: "0.65", Contracts: 3, At: at.Add(-90 * time.Second)}
	fills, err := p.Execute(ctx, s, "trial", buy, at, event)
	if err != nil || len(fills) != 1 || fills[0].PriceMicros != 600000 {
		t.Fatal(fills, err)
	}
	if _, err := plain.Execute(ctx, s, buy, at, event); err != nil {
		t.Fatal(err)
	}
	// A limit below the book fills nothing but is still recorded.
	low := SimOrder{ID: "low", MarketTicker: "KXTEST", Side: "yes", Action: "buy", Limit: "0.10", Contracts: 3, At: at.Add(-80 * time.Second)}
	if fills, err := p.Execute(ctx, s, "trial", low, at.Add(time.Second), event); err != nil || len(fills) != 0 {
		t.Fatal(fills, err)
	}
	if _, err := plain.Execute(ctx, s, low, at.Add(time.Second), event); err != nil {
		t.Fatal(err)
	}
	must(p.Save(ctx, store))

	d, err := p.PlaceWeatherMaker(ctx, s, "rehearsal", "quote", "KXTEST", prediction, at, event, DefaultMakerPolicy())
	if err != nil || d.Intent == nil {
		t.Fatal(d, err)
	}
	no := SimOrder{ID: "buy-no", MarketTicker: "KXTEST", Side: "no", Action: "buy", Limit: "0.50", Contracts: 2, At: at.Add(-90 * time.Second)}
	if fills, err := p.Execute(ctx, s, "rehearsal", no, at.Add(time.Minute), event); err != nil || len(fills) != 1 || fills[0].PriceMicros != 450000 {
		t.Fatal(fills, err)
	}
	must(p.CancelMaker("rehearsal", "quote", at.Add(2*time.Minute)))
	if d, err := p.PlaceWeatherMaker(ctx, s, "rehearsal", "quote-2", "KXTEST", prediction, at.Add(3*time.Minute), event, DefaultMakerPolicy()); err != nil || d.Intent == nil {
		t.Fatal(d, err)
	}
	must(p.ExpireMakers("rehearsal", at.Add(10*time.Minute)))
	must(p.Pause(at.Add(11 * time.Minute)))
	if _, err := p.Execute(ctx, s, "trial", SimOrder{ID: "paused", MarketTicker: "KXTEST", Side: "yes", Action: "buy", Limit: "0.65", Contracts: 1, At: at.Add(-70 * time.Second)}, at.Add(12*time.Minute), event); !errors.Is(err, ErrPaperBookPaused) {
		t.Fatal("paused book took an order", err)
	}
	settledAt := at.Add(25 * time.Hour)
	result := settlementRows{officialResult(settledAt, true)}
	must(p.Settle(ctx, result, "trial", "KXTEST", settledAt))
	must(plain.Settle(ctx, result, "KXTEST", settledAt))
	must(p.Settle(ctx, result, "trial", "KXTEST", settledAt)) // already settled: records nothing
	must(p.Resume(settledAt))
	must(p.Save(ctx, store))
	return p, plain
}

func TestPaperBookReplayMatchesOriginalRun(t *testing.T) {
	ctx := context.Background()
	store := storage.NewMemory()
	original, plain := paperScenario(t, store)
	want := original.Report()
	if want.Version != 14 || want.Paused || want.UnallocatedMicros != 700*dollarMicros || len(want.Sleeves) != 2 || want.IncludedInSPY {
		t.Fatalf("unexpected report %+v", want)
	}
	if !reflect.DeepEqual(want.Sleeves[1].Report, plain.Report()) {
		t.Fatalf("paper sleeve differs from a plain notional book\n%+v\n%+v", want.Sleeves[1].Report, plain.Report())
	}
	rehearsal := want.Sleeves[0]
	if rehearsal.Label != storage.KalshiSleeveRehearsal || rehearsal.EarnsCredit || rehearsal.Credit != "none: a rehearsal sleeve earns no credit" || len(rehearsal.Report.MakerOrders) != 2 || rehearsal.Report.ReservedMicros != 0 {
		t.Fatalf("rehearsal sleeve %+v", rehearsal)
	}
	if !want.Sleeves[1].EarnsCredit || want.Sleeves[1].Report.PayoutMicros != 3*dollarMicros {
		t.Fatalf("trial sleeve %+v", want.Sleeves[1])
	}
	// Reload through JSON, as a store returns it, and compare.
	log, err := store.KalshiBookLog(ctx, "kalshi-paper")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(log)
	var decoded storage.KalshiBookLog
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	reloaded, err := LoadPaperBook(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Report(); !reflect.DeepEqual(got, want) {
		t.Fatalf("reloaded report differs\n%+v\n%+v", got, want)
	}
	kinds := map[string]int{}
	for _, c := range log.Commands {
		kinds[c.Kind]++
		if (c.Kind == storage.KalshiBookOrder || c.Kind == storage.KalshiBookFill || c.Kind == storage.KalshiBookSettlement) && len(c.Evidence) == 0 {
			t.Fatalf("command %d has no evidence", c.Seq)
		}
	}
	if !reflect.DeepEqual(kinds, map[string]int{"open": 2, "order": 5, "fill": 2, "cancel": 1, "expiry": 1, "settlement": 1, "pause": 1, "resume": 1}) {
		t.Fatal(kinds)
	}
	// A repeated order returns the same fills from the reloaded book.
	s, at, _, event := makerFixture()
	fills, err := reloaded.Execute(ctx, s, "trial", SimOrder{ID: "buy-yes", MarketTicker: "KXTEST", Side: "yes", Action: "buy", Limit: "0.65", Contracts: 3, At: at.Add(-90 * time.Second)}, at, event)
	if err != nil || len(fills) != 1 || len(reloaded.Pending()) != 0 {
		t.Fatal(fills, err)
	}
}

func TestPaperBookReplayRefusesTamperedLog(t *testing.T) {
	store := storage.NewMemory()
	paperScenario(t, store)
	log, err := store.KalshiBookLog(context.Background(), "kalshi-paper")
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*storage.KalshiBookLog){
		"fill evidence": func(l *storage.KalshiBookLog) { l.Commands[3].Evidence[0] = l.Commands[3].Evidence[1] },
		"fill over limit": func(l *storage.KalshiBookLog) {
			var f paperFill
			_ = json.Unmarshal(l.Commands[3].Payload, &f)
			f.Fill.PriceMicros = 700000 // above the order's limit
			l.Commands[3].Payload, _ = json.Marshal(f)
		},
		"dropped fill": func(l *storage.KalshiBookLog) {
			l.Commands = append(l.Commands[:3:3], l.Commands[4:]...)
		},
		"overdrawn sleeve": func(l *storage.KalshiBookLog) { l.Book.InitialMicros = 100 * dollarMicros },
		"wrong version":    func(l *storage.KalshiBookLog) { l.Version++ },
	} {
		t.Run(name, func(t *testing.T) {
			raw, _ := json.Marshal(log)
			var copy storage.KalshiBookLog
			if err := json.Unmarshal(raw, &copy); err != nil {
				t.Fatal(err)
			}
			change(&copy)
			if _, err := LoadPaperBook(copy); err == nil {
				t.Fatal("tampered log replayed")
			}
		})
	}
}

func TestPaperBookWriterMustNameVersionItRead(t *testing.T) {
	ctx := context.Background()
	store := storage.NewMemory()
	p := newPaperBook(t, store, 100*dollarMicros)
	_, at := simFixture()
	other, err := OpenPaperBook(ctx, store, "kalshi-paper")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.OpenSleeve("a", storage.KalshiSleeveTrial, 10*dollarMicros, at); err != nil {
		t.Fatal(err)
	}
	if err := other.OpenSleeve("b", storage.KalshiSleeveTrial, 10*dollarMicros, at); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(ctx, store); err != nil {
		t.Fatal(err)
	}
	if err := other.Save(ctx, store); !errors.Is(err, ErrPaperBookStale) {
		t.Fatal("second writer at the same version saved", err)
	}
	if err := other.Pause(at); !errors.Is(err, ErrPaperBookStale) {
		t.Fatal("stale book kept writing", err)
	}
	fresh, err := OpenPaperBook(ctx, store, "kalshi-paper")
	if err != nil || fresh.Version() != 1 || len(fresh.Report().Sleeves) != 1 || fresh.Report().Sleeves[0].ID != "a" {
		t.Fatal(fresh, err)
	}
}

func TestPaperBookConcurrentWritersOneWins(t *testing.T) {
	ctx := context.Background()
	store := storage.NewMemory()
	newPaperBook(t, store, 100*dollarMicros)
	_, at := simFixture()
	const writers = 16
	books := make([]*PaperBook, writers)
	for i := range books {
		b, err := OpenPaperBook(ctx, store, "kalshi-paper")
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Pause(at); err != nil {
			t.Fatal(err)
		}
		books[i] = b
	}
	var wg sync.WaitGroup
	results := make([]error, writers)
	for i, b := range books {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = b.Save(ctx, store)
		}()
	}
	wg.Wait()
	saved := 0
	for _, err := range results {
		if err == nil {
			saved++
		} else if !errors.Is(err, ErrPaperBookStale) {
			t.Fatal(err)
		}
	}
	log, err := store.KalshiBookLog(ctx, "kalshi-paper")
	if saved != 1 || err != nil || log.Version != 1 {
		t.Fatal("concurrent writers", saved, log.Version, err)
	}
}

func TestPaperBookSleeveRules(t *testing.T) {
	store := storage.NewMemory()
	p := newPaperBook(t, store, 100*dollarMicros)
	_, at := simFixture()
	for name, err := range map[string]error{
		"label":    p.OpenSleeve("x", "live", dollarMicros, at),
		"capital":  p.OpenSleeve("x", storage.KalshiSleeveTrial, 101*dollarMicros, at),
		"zero":     p.OpenSleeve("x", storage.KalshiSleeveTrial, 0, at),
		"resume":   p.Resume(at),
		"unopened": p.ExpireMakers("missing", at),
	} {
		if err == nil {
			t.Fatal(name, "accepted")
		}
	}
	if len(p.Pending()) != 0 {
		t.Fatal("refused changes were recorded", p.Pending())
	}
}
