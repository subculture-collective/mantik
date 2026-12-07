package cappedbook

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"slices"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// RecoverySchema names the identity format compared across backup, restore
// and restart.
const RecoverySchema = "mantik-paper-recovery-identity-v1"

// RecoveryIdentity summarises one capped book and its paper adapter journal.
// Building it makes no broker or provider request. Two identities taken
// before a backup and after its restore must be equal.
type RecoveryIdentity struct {
	Schema       string `json:"schema"`
	BookID       string `json:"book_id"`
	ConfigSHA256 string `json:"config_sha256"`
	Version      int64  `json:"version"`
	// StateSHA256 is the SHA-256 of the book state JSON, the same digest the
	// book history retains for its head. Full history replay must reproduce it.
	StateSHA256 string            `json:"state_sha256"`
	Events      map[string]int    `json:"events"`
	Cash        string            `json:"cash"`
	SettledCash string            `json:"settled_cash"`
	Positions   map[string]string `json:"positions"`
	Halted      bool              `json:"halted"`
	Orders      []RecoveryOrder   `json:"orders"`
	// Pending lists the client IDs that still hold a reservation: orders not
	// yet released, rejected or completely filled.
	Pending          []string           `json:"pending"`
	FillIDs          []string           `json:"fill_ids"`
	Journal          RecoveryJournal    `json:"journal"`
	Findings         []RecoveryFinding  `json:"findings"`
	ProviderRequests int                `json:"provider_requests"`
	Replay           RecoveryReplayNote `json:"replay"`
}

// RecoveryOrder is one reservation as the book and the journal record it.
type RecoveryOrder struct {
	ClientOrderID string `json:"client_order_id"`
	Symbol        string `json:"symbol"`
	Side          string `json:"side"`
	Quantity      string `json:"quantity"`
	Limit         string `json:"limit"`
	ReduceOnly    bool   `json:"reduce_only"`
	// Book is reserved, bound, rejected or released.
	Book         string `json:"book"`
	VenueOrderID string `json:"venue_order_id,omitempty"`
	Filled       string `json:"filled"`
	// Adapter is none, intent, aborted or rejected.
	Adapter string `json:"adapter"`
}

// RecoveryJournal identifies the adapter journal without its order bodies.
type RecoveryJournal struct {
	ID              string `json:"id"`
	Files           int    `json:"files"`
	InventorySHA256 string `json:"inventory_sha256"`
	Intents         int    `json:"intents"`
	Aborts          int    `json:"aborts"`
	Rejections      int    `json:"rejections"`
	Responses       int    `json:"responses"`
}

// RecoveryFinding is a disagreement between the book and the journal that a
// restart must not paper over.
type RecoveryFinding struct {
	Code          string `json:"code"`
	ClientOrderID string `json:"client_order_id"`
	Detail        string `json:"detail"`
}

// RecoveryReplayNote records the full-history replay check.
type RecoveryReplayNote struct {
	HistoryVerified bool `json:"history_verified"`
}

// Finding codes. Each one blocks a restart until an operator explains it.
const (
	// FindingIntentWithoutReservation: the journal holds an intent the book
	// never reserved. The book is older than the journal, or another process
	// used this journal; the venue may hold an order no book protects.
	FindingIntentWithoutReservation = "intent_without_reservation"
	// FindingBoundWithoutIntent: the book bound a venue order the journal has
	// no intent for. The journal is older than the book.
	FindingBoundWithoutIntent = "bound_order_without_intent"
	// FindingReservationWithoutRecord: a pending reservation has no adapter
	// record. Either the process stopped before the intent, or the journal is
	// older than the book. The next sync asks the venue before releasing it.
	FindingReservationWithoutRecord = "reservation_without_adapter_record"
	// FindingIntentDiffers: the intent's terms differ from the reservation.
	FindingIntentDiffers = "intent_differs_from_reservation"
)

// Recovery builds the identity of a book and its journal. The caller holds
// the journal open, which takes its process lock, so no submitter is running.
func Recovery(ctx context.Context, store storage.CappedBookStore, bookID string, journal *alpaca.Journal) (RecoveryIdentity, error) {
	if store == nil || journal == nil {
		return RecoveryIdentity{}, errors.New("recovery identity requires a book store and an open journal")
	}
	state, err := store.CappedBook(ctx, bookID)
	if err != nil {
		return RecoveryIdentity{}, err
	}
	history, ok := store.(storage.CappedHistoryStore)
	if !ok {
		return RecoveryIdentity{}, errors.New("recovery identity requires book history")
	}
	replayed, err := storage.ReplayCappedBookHistory(ctx, history, state.Config, state.Version)
	if err != nil {
		return RecoveryIdentity{}, errors.Join(errors.New("book history does not replay"), err)
	}
	records, err := journal.PaperRecords()
	if err != nil {
		return RecoveryIdentity{}, err
	}
	out, err := RecoveryFromState(state, records)
	if err != nil {
		return RecoveryIdentity{}, err
	}
	again, err := digest(replayed)
	if err != nil {
		return RecoveryIdentity{}, err
	}
	if again != out.StateSHA256 {
		return RecoveryIdentity{}, errors.New("book history replays to a different state than the stored head")
	}
	out.Replay.HistoryVerified = true
	return out, nil
}

// RecoveryFromState compares one book state with one set of journal records.
func RecoveryFromState(state account.CappedState, records alpaca.PaperRecords) (RecoveryIdentity, error) {
	config, err := digest(state.Config)
	if err != nil {
		return RecoveryIdentity{}, err
	}
	head, err := digest(state)
	if err != nil {
		return RecoveryIdentity{}, err
	}
	out := RecoveryIdentity{Schema: RecoverySchema, BookID: state.Config.ID, ConfigSHA256: config, Version: state.Version, StateSHA256: head,
		Events: map[string]int{}, Positions: map[string]string{}, Orders: []RecoveryOrder{}, Pending: []string{}, FillIDs: []string{}, Findings: []RecoveryFinding{},
		Journal: RecoveryJournal{ID: records.JournalID, Files: records.Files, InventorySHA256: records.InventorySHA256, Intents: len(records.Intents), Aborts: len(records.Aborts), Rejections: len(records.Rejections), Responses: records.Responses}}
	orders := map[string]*RecoveryOrder{}
	ids := []string{}
	// Marks only let the snapshot value positions; cash, positions and
	// pending reservations do not depend on them.
	marks := map[string]string{}
	at := state.Config.OpenedAt
	for _, e := range state.Events {
		out.Events[e.Kind]++
		if e.At.After(at) {
			at = e.At
		}
		switch e.Kind {
		case "reserve", "portfolio_reserve":
			o := e.Order
			orders[o.ID] = &RecoveryOrder{ClientOrderID: o.ID, Symbol: o.Symbol, Side: o.Side, Quantity: o.Quantity, Limit: o.Limit, ReduceOnly: o.ReduceOnly, Book: "reserved", Filled: "0"}
			ids = append(ids, o.ID)
		case "bind":
			if o := orders[e.OrderID]; o != nil {
				o.Book, o.VenueOrderID = "bound", e.VenueOrderID
			}
		case "reject":
			if o := orders[e.OrderID]; o != nil {
				o.Book = "rejected"
			}
		case "release":
			if o := orders[e.OrderID]; o != nil {
				o.Book = "released"
			}
		case "fill":
			out.FillIDs = append(out.FillIDs, e.Fill.ID)
			marks[e.Fill.Symbol] = e.Fill.Price
		}
	}
	snapshot, err := account.SnapshotCapped(state, marks, at)
	if err != nil {
		return RecoveryIdentity{}, err
	}
	out.Cash, out.SettledCash, out.Positions, out.Halted = snapshot.Cash, snapshot.SettledCash, snapshot.Positions, snapshot.Halted
	for _, p := range snapshot.Pending {
		out.Pending = append(out.Pending, p.ID)
	}
	for _, e := range state.Events {
		if e.Kind == "fill" {
			if o := orders[e.Fill.OrderID]; o != nil {
				o.Filled = addDecimal(o.Filled, e.Fill.Quantity)
			}
		}
	}
	aborted := map[string]bool{}
	for _, id := range records.Aborts {
		aborted[id] = true
	}
	rejected := map[string]bool{}
	for _, id := range records.Rejections {
		rejected[id] = true
	}
	pending := map[string]bool{}
	for _, id := range out.Pending {
		pending[id] = true
	}
	finding := func(code, id, detail string) {
		out.Findings = append(out.Findings, RecoveryFinding{code, id, detail})
	}
	for _, id := range ids {
		o := orders[id]
		intent, hasIntent := records.Intents[id]
		switch {
		case hasIntent:
			o.Adapter = "intent"
			if intent.Symbol != o.Symbol || intent.Side != o.Side || !sameDecimal(intent.Qty, o.Quantity) || intent.Type != "limit" || !sameDecimal(intent.LimitPrice, o.Limit) {
				finding(FindingIntentDiffers, id, "the journal intent's terms differ from the book reservation")
			}
		case aborted[id]:
			o.Adapter = "aborted"
		default:
			o.Adapter = "none"
		}
		if rejected[id] {
			o.Adapter = "rejected"
		}
		if !hasIntent && o.VenueOrderID != "" {
			finding(FindingBoundWithoutIntent, id, "the book bound a venue order that the journal has no intent for; the journal is older than the book")
		} else if o.Adapter == "none" && pending[id] {
			finding(FindingReservationWithoutRecord, id, "no adapter record; sync releases it only after the venue reports no order under this client ID")
		}
		out.Orders = append(out.Orders, *o)
	}
	intents := []string{}
	for id := range records.Intents {
		if orders[id] == nil {
			intents = append(intents, id)
		}
	}
	slices.Sort(intents)
	for _, id := range intents {
		finding(FindingIntentWithoutReservation, id, "the journal has an intent the book never reserved; the venue may hold an order that no book protects")
	}
	return out, nil
}

func digest(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func addDecimal(a, b string) string {
	x, ok := new(big.Rat).SetString(a)
	y, ok2 := new(big.Rat).SetString(b)
	if !ok || !ok2 {
		return a
	}
	return x.Add(x, y).FloatString(9)
}
