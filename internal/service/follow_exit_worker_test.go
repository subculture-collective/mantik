package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/cappedbook"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

type followExitFakeBroker struct {
	posts  int
	orders map[string]alpaca.PaperOrder
}

func (*followExitFakeBroker) PaperAccountID() string { return "broker" }
func (*followExitFakeBroker) AbortUnsubmitted(context.Context, string) error {
	return nil
}
func (b *followExitFakeBroker) Submit(_ context.Context, o alpaca.StockOrder) (alpaca.PaperOrder, error) {
	b.posts++
	v := alpaca.PaperOrder{ID: "venue-" + o.ClientOrderID, ClientOrderID: o.ClientOrderID, Symbol: o.Symbol, Qty: o.Qty, Side: o.Side, Type: o.Type, TimeInForce: o.TimeInForce, LimitPrice: o.LimitPrice, Status: "new", FilledQty: "0"}
	b.orders[o.ClientOrderID] = v
	return v, nil
}
func (b *followExitFakeBroker) Order(_ context.Context, id string) (alpaca.PaperOrder, error) {
	v, ok := b.orders[id]
	if !ok {
		return v, alpaca.ErrPaperNotSubmitted
	}
	return v, nil
}
func (*followExitFakeBroker) Fills(context.Context, time.Time) ([]json.RawMessage, error) {
	return nil, nil
}

type followExitFakeQuotes struct{ bid string }

func (q followExitFakeQuotes) Quotes(_ context.Context, symbols []string, at time.Time) (map[string]account.IncubationQuote, error) {
	out := make(map[string]account.IncubationQuote, len(symbols))
	for _, symbol := range symbols {
		out[symbol] = account.IncubationQuote{
			Symbol: symbol, Bid: q.bid, Ask: q.bid, BidQuantity: "100", AskQuantity: "100",
			SourceSHA256: strings.Repeat("d", 64), EvidenceClass: "prospective_market_unqualified",
			OccurredAt: at, ReceivedAt: at,
		}
	}
	return out, nil
}

// followExitFixture builds the retained chain (policy -> capture -> proposal
// -> acceptance -> admission -> intent -> placement -> fill) directly against
// a memory store, mirroring the HTTP flow in the cli follow test.
func followExitFixture(t *testing.T) (*storage.Memory, *followExitFakeBroker, time.Time) {
	t.Helper()
	ctx := context.Background()
	store := storage.NewMemory()
	history, err := store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	apply := func(cmd socialwatch.Command) socialwatch.Receipt {
		t.Helper()
		receipt, err := store.ApplySocialCommand(ctx, cmd, func() time.Time { return at })
		if err != nil {
			t.Fatalf("apply %T: %v", cmd, err)
		}
		return receipt
	}
	policyReceipt := apply(socialwatch.Command{Policy: &socialwatch.PolicyCommand{
		ID: "follow-watch-policy", ReceiverID: history.ReceiverID,
		Policy: socialwatch.Policy{
			ID: "follow-watch", Provider: "recorded", AccountID: "account-a",
			Symbols: []string{"SPY"}, Behavior: "bounded_paper_follow",
			Follow:                     &socialwatch.FollowBounds{MaxOrderNotionalCents: 5000, MaxExposureCents: 50000, StopDistanceBPS: 500, MaxHoldingSeconds: 3600},
			MaxObservationDelaySeconds: 3600, Enabled: true,
		},
	}})
	original := socialwatch.Original{
		Schema:   socialwatch.CopyRecordingSchema,
		Source:   socialwatch.SourceRef{Provider: "recorded", AccountID: "account-a", PostID: "activity-1"},
		Revision: 1, Kind: "post", OccurredAt: at, ObservedAt: at,
		Text: "Unverified source recording", Symbols: []string{"SPY"},
		Activity: &socialwatch.Activity{
			Kind: "observed_fill", State: "reported", SourceSymbol: "SPY.US", Symbol: "SPY",
			MappingVersion: "operator-assertion-v1", Side: "buy", QuantityUnits: 5,
			QuantityUnitClaim: "shares", PriceCents: 10000, OrderRef: "order-1",
		},
	}
	raw, _ := json.Marshal(original)
	captureReceipt := apply(socialwatch.Command{Capture: &socialwatch.CaptureCommand{
		ID: "follow-recording", ReceiverID: history.ReceiverID, WatchID: "follow-watch",
		PolicySHA256: policyReceipt.Entry.Policy.SHA256, EvidenceClass: "recorded_copy_unqualified",
		Original: string(raw), OriginalSHA256: workerplan.Digest(raw),
	}})
	proposalReceipt := apply(socialwatch.Command{Follow: &socialwatch.FollowCommand{
		ID: "follow-selection", ReceiverID: history.ReceiverID,
		CaptureID: "follow-recording", CaptureSHA256: captureReceipt.Entry.Capture.SHA256,
	}})
	proposal := proposalReceipt.Entry.Follow.Proposal
	acceptReceipt := apply(socialwatch.Command{FollowAccept: &socialwatch.FollowAcceptCommand{
		ID: "follow-accept-selection", ReceiverID: history.ReceiverID,
		ProposalID: proposal.ID, ProposalSHA256: proposal.SHA256,
	}})
	acceptance := acceptReceipt.Entry.FollowAccept.Acceptance

	if _, err := store.CreateCappedBook(ctx, account.DefaultCappedConfig("preview-book", "broker", account.Cash, at.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	state, err := store.CappedBook(ctx, "preview-book")
	if err != nil {
		t.Fatal(err)
	}
	marks := map[string]string{"SPY": "100"}
	preview := PreviewFollowAdmission(acceptance, state, marks, at)
	admissionReceipt := apply(socialwatch.Command{FollowAdmission: &socialwatch.FollowAdmissionCommand{
		ID: "follow-admission-selection", ReceiverID: acceptance.ReceiverID, AcceptanceID: acceptance.ID, AcceptanceSHA256: acceptance.SHA256,
		PreviewSHA256: preview.SHA256, BookID: preview.BookID, BookVersion: preview.BookVersion,
		Symbol: preview.Symbol, Side: preview.Side, MarkPrice: preview.MarkPrice, EvaluatedAt: preview.EvaluatedAt,
		CurrentExposureCents: preview.CurrentExposureCents, PendingBuyExposureCents: preview.PendingBuyExposureCents,
		ProposedNotionalCents: preview.ProposedNotionalCents, ProjectedExposureCents: preview.ProjectedExposureCents,
		MaxExposureCents: preview.MaxExposureCents, WithinBounds: preview.WithinBounds, Reasons: preview.Reasons,
	}})
	admission := admissionReceipt.Entry.FollowAdmission.Admission
	execution := DeriveFollowExecution(admission, acceptance, PreviewFollowAdmission(acceptance, state, marks, at), at)
	if !execution.ReadyForExecution {
		t.Fatalf("execution not ready: %+v", execution)
	}
	intentReceipt := apply(socialwatch.Command{FollowExecutionIntent: &socialwatch.FollowExecutionIntentCommand{
		ID: "follow-execution-selection", ReceiverID: admission.ReceiverID, AdmissionID: admission.ID, AdmissionSHA256: admission.SHA256,
		ExecutionPreviewSHA256: execution.SHA256, BookID: execution.BookID, BookVersion: execution.CurrentBookVersion,
		Symbol: execution.Symbol, Side: execution.Side, MarkPrice: execution.MarkPrice, Quantity: execution.Quantity,
		LimitPriceCents: *execution.LimitPriceCents, StopPriceCents: execution.StopPriceCents, EvaluatedAt: execution.EvaluatedAt,
	}})
	intent := intentReceipt.Entry.FollowExecutionIntent.Intent

	broker := &followExitFakeBroker{orders: map[string]alpaca.PaperOrder{}}
	limit := fmt.Sprintf("%d.%02d", intent.LimitPriceCents/100, intent.LimitPriceCents%100)
	placed, err := cappedbook.Client{Store: store, Broker: broker, BookID: intent.BookID}.SubmitReserved(ctx, account.BookOrder{
		ID: socialwatch.FollowClientOrderID(intent.ID), Symbol: intent.Symbol, Quantity: intent.Quantity, Limit: limit,
		Side: intent.Side, Fee: "0.05", AllocationID: intent.ID, SleeveID: "copy-follow", StrategyID: "copy_follow", At: at,
	}, marks)
	if err != nil {
		t.Fatal("entry submit", err)
	}
	placementReceipt := apply(socialwatch.Command{FollowPlacement: &socialwatch.FollowPlacementCommand{
		ID: "follow-placement-selection", ReceiverID: intent.ReceiverID, IntentID: intent.ID, IntentSHA256: intent.SHA256,
		ClientOrderID: socialwatch.FollowClientOrderID(intent.ID), VenueOrderID: placed.ID, VenueStatus: placed.Status, PlacedAt: at,
	}})
	placement := placementReceipt.Entry.FollowPlacement.Placement

	bookState, err := store.CappedBook(ctx, "preview-book")
	if err != nil {
		t.Fatal(err)
	}
	fill := account.BookFill{
		ID: "follow-fill-1", OrderID: placement.ClientOrderID, VenueOrderID: placement.VenueOrderID,
		Symbol: "SPY", Quantity: placement.Quantity, Price: "100.05", Fee: "0.01", Side: "buy",
		SourceSHA256: strings.Repeat("a", 64), At: at,
	}
	if _, err := store.ApplyCappedBook(ctx, "preview-book", bookState.Version, account.BookCommand{
		ID: fill.ID, Kind: "fill", At: at, Fill: &fill, Marks: marks,
	}); err != nil {
		t.Fatal("record fill", err)
	}
	return store, broker, at
}

func TestFollowExitWorkerPlacesDueExits(t *testing.T) {
	ctx := context.Background()

	t.Run("not due before deadline or stop", func(t *testing.T) {
		store, broker, at := followExitFixture(t)
		worker, err := NewFollowExitWorker(followExitFakeQuotes{bid: "100"}, broker, "0.05")
		if err != nil {
			t.Fatal(err)
		}
		if err := worker.Cycle(ctx, store, briefClock{at.Add(100 * time.Second)}); err != nil {
			t.Fatal(err)
		}
		history, err := store.SocialHistory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(history.FollowExits) != 0 || broker.posts != 1 {
			t.Fatalf("exits = %d posts = %d, want 0/1", len(history.FollowExits), broker.posts)
		}
		if ready := worker.Readiness(at.Add(100 * time.Second)); !ready.Ready || ready.Code != "follow_exit_current" {
			t.Fatalf("readiness = %+v", ready)
		}
	})

	t.Run("stop triggered before deadline", func(t *testing.T) {
		store, broker, at := followExitFixture(t)
		worker, err := NewFollowExitWorker(followExitFakeQuotes{bid: "94"}, broker, "0.05")
		if err != nil {
			t.Fatal(err)
		}
		if err := worker.Cycle(ctx, store, briefClock{at.Add(100 * time.Second)}); err != nil {
			t.Fatal(err)
		}
		history, err := store.SocialHistory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(history.FollowExits) != 1 {
			t.Fatalf("exits = %+v", history.FollowExits)
		}
		exit := history.FollowExits[0]
		if exit.Reason != "stop_triggered" || exit.Quantity != "0.499750124" || exit.LimitPriceCents != 9395 || exit.ExecutionAvailable {
			t.Fatalf("exit = %+v", exit)
		}
		if broker.posts != 2 {
			t.Fatalf("broker posts = %d, want 2", broker.posts)
		}
		// A second cycle skips the already-exited placement entirely.
		if err := worker.Cycle(ctx, store, briefClock{at.Add(200 * time.Second)}); err != nil {
			t.Fatal(err)
		}
		if broker.posts != 2 {
			t.Fatalf("second cycle reposted: posts = %d", broker.posts)
		}
	})

	t.Run("holding deadline", func(t *testing.T) {
		store, broker, at := followExitFixture(t)
		worker, err := NewFollowExitWorker(followExitFakeQuotes{bid: "100"}, broker, "0.05")
		if err != nil {
			t.Fatal(err)
		}
		if err := worker.Cycle(ctx, store, briefClock{at.Add(3700 * time.Second)}); err != nil {
			t.Fatal(err)
		}
		history, err := store.SocialHistory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(history.FollowExits) != 1 {
			t.Fatalf("exits = %+v", history.FollowExits)
		}
		exit := history.FollowExits[0]
		if exit.Reason != "holding_deadline" || exit.Quantity != "0.499750124" || exit.LimitPriceCents != 9995 {
			t.Fatalf("exit = %+v", exit)
		}
		if broker.posts != 2 {
			t.Fatalf("broker posts = %d, want 2", broker.posts)
		}
	})
}

func TestFollowExitWorkerConstructorAndReadiness(t *testing.T) {
	broker := &followExitFakeBroker{orders: map[string]alpaca.PaperOrder{}}
	if _, err := NewFollowExitWorker(nil, broker, "0.05"); err == nil {
		t.Fatal("nil source accepted")
	}
	if _, err := NewFollowExitWorker(followExitFakeQuotes{bid: "100"}, nil, "0.05"); err == nil {
		t.Fatal("nil broker accepted")
	}
	if _, err := NewFollowExitWorker(followExitFakeQuotes{bid: "100"}, broker, "free"); err == nil {
		t.Fatal("invalid fee accepted")
	}
	var nilWorker *FollowExitWorker
	if ready := nilWorker.Readiness(time.Now()); ready.Ready || ready.Code != "follow_exit_not_configured" {
		t.Fatalf("nil readiness = %+v", ready)
	}
	worker, err := NewFollowExitWorker(followExitFakeQuotes{bid: "100"}, broker, "0.05")
	if err != nil {
		t.Fatal(err)
	}
	if ready := worker.Readiness(time.Now()); ready.Ready || ready.Code != "follow_exit_stale" {
		t.Fatalf("fresh readiness = %+v", ready)
	}
}
