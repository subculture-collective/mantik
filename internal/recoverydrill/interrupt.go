// Package recoverydrill names the points where the paper recovery drill may
// stop a process in the middle of an order or fill. With MANTIK_RECOVERY_INTERRUPT
// unset, every point does nothing. Armed, the matching point writes one JSON
// line to stderr and exits like a crash: no deferred cleanup runs.
package recoverydrill

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

// Env arms one point, optionally for one order side: "intent-retained:sell".
const Env = "MANTIK_RECOVERY_INTERRUPT"

// ExitCode identifies a drill interruption, so the drill can tell it from a
// failure.
const ExitCode = 86

const (
	// BookReserved: the book retained the reservation; the adapter has no intent.
	BookReserved = "book-reserved"
	// IntentRetained: the adapter retained its intent; the POST was not sent.
	IntentRetained = "intent-retained"
	// OrderPosted: the POST was sent; the book has not bound the venue order.
	OrderPosted = "order-posted"
	// OrderBound: the book bound the venue order.
	OrderBound = "order-bound"
	// FillsRead: sync read venue fills and has not recorded a new one.
	FillsRead = "fills-read"
	// FillRecorded: sync recorded one new fill and stopped before the rest.
	FillRecorded = "fill-recorded"
)

// Points lists every point in the order a single order and its fill reach them.
var Points = []string{BookReserved, IntentRetained, OrderPosted, OrderBound, FillsRead, FillRecorded}

// Exit is replaced by tests that simulate the crash in-process.
var Exit = os.Exit

// Armed reports the armed point and side. An unknown point or side is an
// error, so a mistyped drill fails at startup instead of never firing.
func Armed() (point, side string, err error) {
	raw := os.Getenv(Env)
	if raw == "" {
		return "", "", nil
	}
	point, side, sided := strings.Cut(raw, ":")
	if !slices.Contains(Points, point) || sided && side != "buy" && side != "sell" {
		return "", "", errors.New(Env + " must be POINT or POINT:buy|sell with a known point")
	}
	return point, side, nil
}

// Interrupt exits at point when the drill armed it for this side.
func Interrupt(point, side, clientOrderID string) {
	armed, armedSide, err := Armed()
	if err != nil || armed != point || armedSide != "" && armedSide != side {
		return
	}
	line, _ := json.Marshal(struct {
		Point         string `json:"recovery_interrupt"`
		Side          string `json:"side"`
		ClientOrderID string `json:"client_order_id"`
	}{point, side, clientOrderID})
	fmt.Fprintln(os.Stderr, string(line))
	Exit(ExitCode)
}
