package storage

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
)

const recoveryBookID = "recovery-capped-book"

// recoveryBookCommands is a funded paper book's economic history: a filled
// entry, a bound protective exit with no fill yet, and an entry whose
// submission outcome is unknown. These are storage fixtures, not venue orders.
func recoveryBookCommands(at time.Time) []account.BookCommand {
	marks := map[string]string{"SPY": "100"}
	entry := account.BookOrder{ID: "recovery-entry", Symbol: "SPY", Quantity: "2", Limit: "100", Side: "buy", Fee: "0", At: at}
	exit := account.BookOrder{ID: "recovery-exit", Symbol: "SPY", Quantity: "2", Limit: "99", Side: "sell", Fee: "0", At: at.Add(2 * time.Minute)}
	unknown := account.BookOrder{ID: "recovery-unknown", Symbol: "SPY", Quantity: "1", Limit: "100", Side: "buy", Fee: "0", At: at.Add(3 * time.Minute)}
	fill := account.BookFill{ID: "recovery-fill", OrderID: entry.ID, VenueOrderID: "venue-recovery-entry", Symbol: "SPY", Quantity: "2", Price: "100", Fee: "0", Side: "buy", SourceSHA256: strings.Repeat("a", 64), At: at.Add(time.Minute)}
	return []account.BookCommand{
		{ID: "reserve-" + entry.ID, Kind: "reserve", At: at, Order: &entry, Marks: marks},
		{ID: "bind-" + entry.ID, Kind: "bind", At: at, OrderID: entry.ID, VenueOrderID: fill.VenueOrderID},
		{ID: fill.ID, Kind: "fill", At: fill.At, Fill: &fill, Marks: marks},
		{ID: "release-" + entry.ID, Kind: "release", At: fill.At, OrderID: entry.ID, VenueOrderID: fill.VenueOrderID},
		{ID: "reserve-" + exit.ID, Kind: "reserve", At: exit.At, Order: &exit, Marks: marks},
		{ID: "bind-" + exit.ID, Kind: "bind", At: exit.At, OrderID: exit.ID, VenueOrderID: "venue-recovery-exit"},
		{ID: "reserve-" + unknown.ID, Kind: "reserve", At: unknown.At, Order: &unknown, Marks: marks},
	}
}

func seedRecoveryCappedBook(t *testing.T, s *Postgres, at time.Time) {
	t.Helper()
	ctx := context.Background()
	state, err := s.CreateCappedBook(ctx, account.DefaultCappedConfig(recoveryBookID, "paper-recovery-seed", account.Cash, at))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range recoveryBookCommands(at) {
		if state, err = s.ApplyCappedBook(ctx, recoveryBookID, state.Version, c); err != nil {
			t.Fatal("capped book recovery seed", c.ID, err)
		}
	}
	assertRecoveryCappedBook(t, s)
}

// assertRecoveryCappedBook checks the seeded book's economic state, full
// history replay and exact-retry behaviour. Seed and restore both run it.
func assertRecoveryCappedBook(t *testing.T, s *Postgres) {
	t.Helper()
	ctx := context.Background()
	state, err := s.CappedBook(ctx, recoveryBookID)
	if err != nil {
		t.Fatal(err)
	}
	commands := recoveryBookCommands(state.Config.OpenedAt)
	if state.Version != int64(len(commands)) {
		t.Fatal("restored book version", state.Version)
	}
	replayed, err := ReplayCappedBookHistory(ctx, s, state.Config, state.Version)
	if err != nil {
		t.Fatal("restored book history replay", err)
	}
	stored, _ := json.Marshal(state)
	rebuilt, _ := json.Marshal(replayed)
	if string(stored) != string(rebuilt) {
		t.Fatal("restored book head differs from its history")
	}
	last := commands[len(commands)-1]
	snapshot, err := account.SnapshotCapped(state, last.Marks, last.At)
	if err != nil {
		t.Fatal(err)
	}
	pending := []string{}
	for _, o := range snapshot.Pending {
		pending = append(pending, o.ID)
	}
	if snapshot.Cash != "1800.000000000" || !reflect.DeepEqual(snapshot.Positions, map[string]string{"SPY": "2.000000000"}) || !slices.Equal(pending, []string{"recovery-exit", "recovery-unknown"}) || snapshot.Halted {
		t.Fatal("restored book lost cash, position or a pending order", snapshot)
	}
	// An exact retry under a stale version is the original; a changed one conflicts.
	retried, err := s.ApplyCappedBook(ctx, recoveryBookID, state.Version-1, last)
	if err != nil || retried.Version != state.Version {
		t.Fatal("restored exact retry appended", retried.Version, err)
	}
	changed := last
	order := *last.Order
	order.Quantity = "2"
	changed.Order = &order
	if _, err = s.ApplyCappedBook(ctx, recoveryBookID, state.Version, changed); !errors.Is(err, account.ErrBookConflict) {
		t.Fatal("restored book accepted a changed retry", err)
	}
	after, err := s.CappedBook(ctx, recoveryBookID)
	if err != nil || after.Version != state.Version {
		t.Fatal("retry changed the restored book", err)
	}
	t.Logf("capped book restore preserved version=%d head=%s", state.Version, cappedDigest(stored))
}
