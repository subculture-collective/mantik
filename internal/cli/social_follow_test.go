package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func TestOwnedCopyFollowProposalHTTP(t *testing.T) {
	ctx := context.Background()
	store := storage.NewMemory()
	history, err := store.SocialHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	clock := &ownedDecisionClock{at: at}
	broker := &followFakeBroker{orders: map[string]alpaca.PaperOrder{}}
	handler, err := service.HandlerWithOptions(store, "follow-fixture-token", clock, service.ServiceOptions{PaperBroker: broker})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(loopbacktest.GoClientOnly(handler))
	defer server.Close()
	request := func(method, path string, body any, want int) []byte {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req, _ := http.NewRequestWithContext(ctx, method, server.URL+path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer follow-fixture-token")
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatal(path, res.StatusCode, want, string(out))
		}
		return out
	}

	policy := socialwatch.PolicyCommand{
		ID: "follow-watch-policy", ReceiverID: history.ReceiverID,
		Policy: socialwatch.Policy{
			ID: "follow-watch", Provider: "recorded", AccountID: "account-a",
			Symbols: []string{"SPY"}, Behavior: "bounded_paper_follow",
			Follow:                     &socialwatch.FollowBounds{MaxOrderNotionalCents: 10000, MaxExposureCents: 50000, StopDistanceBPS: 500, MaxHoldingSeconds: 3600},
			MaxObservationDelaySeconds: 3600, Enabled: true,
		},
	}
	var registered socialwatch.Receipt
	if e := json.Unmarshal(request("POST", "/v1/copy-watches", policy, 201), &registered); e != nil {
		t.Fatal(e)
	}

	original := socialwatch.Original{
		Schema:     socialwatch.CopyRecordingSchema,
		Source:     socialwatch.SourceRef{Provider: "recorded", AccountID: "account-a", PostID: "activity-1"},
		Revision:   1,
		Kind:       "post",
		OccurredAt: at,
		ObservedAt: at,
		Text:       "Unverified source recording",
		Symbols:    []string{"SPY"},
		Activity: &socialwatch.Activity{
			Kind: "observed_fill", State: "reported", SourceSymbol: "SPY.US", Symbol: "SPY",
			MappingVersion: "operator-assertion-v1", Side: "buy", QuantityUnits: 5,
			QuantityUnitClaim: "shares", PriceCents: 10000, OrderRef: "order-1",
		},
	}
	raw, _ := json.Marshal(original)
	capture := socialwatch.CaptureCommand{
		ID: "follow-recording", ReceiverID: history.ReceiverID, WatchID: "follow-watch",
		PolicySHA256: registered.Entry.Policy.SHA256, EvidenceClass: "recorded_copy_unqualified",
		Original: string(raw), OriginalSHA256: workerplan.Digest(raw),
	}
	var captureReceipt socialwatch.Receipt
	if e := json.Unmarshal(request("POST", "/v1/copy-recordings", capture, 201), &captureReceipt); e != nil {
		t.Fatal(e)
	}

	cmd := socialwatch.FollowCommand{
		ID: "follow-selection", ReceiverID: history.ReceiverID,
		CaptureID: capture.ID, CaptureSHA256: captureReceipt.Entry.Capture.SHA256,
	}
	var receipt socialwatch.Receipt
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-proposals", cmd, 201), &receipt); e != nil {
		t.Fatal(e)
	}
	if receipt.Entry.Follow == nil || receipt.Entry.FollowProposalMethod != "owned-current-copy-follow-proposal-v1" {
		t.Fatalf("receipt = %+v", receipt.Entry)
	}
	proposal := receipt.Entry.Follow.Proposal
	if proposal.Status != "pending_owner_admission" || proposal.ProposedNotionalCents != 10000 || proposal.MaxExposureCents != 50000 || proposal.StopDistanceBPS != 500 || proposal.MaxHoldingSeconds != 3600 || proposal.SourceQuantityUsed || proposal.DispatchAvailable || proposal.AdmissionAvailable || proposal.ExecutionAvailable || proposal.QualificationCredit {
		t.Fatalf("proposal = %+v", proposal)
	}

	var retry socialwatch.Receipt
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-proposals", cmd, 200), &retry); e != nil || !retry.Duplicate || !reflect.DeepEqual(retry.Entry, receipt.Entry) {
		t.Fatal("exact retry", retry, e)
	}

	var readback socialwatch.FollowProposal
	if e := json.Unmarshal(request("GET", "/v1/copy-follow-proposals/"+proposal.ID, nil, 200), &readback); e != nil || !reflect.DeepEqual(readback, proposal) {
		t.Fatal(readback, e)
	}

	var catalog socialwatch.Catalog
	if e := json.Unmarshal(request("GET", "/v1/social-history", nil, 200), &catalog); e != nil || len(catalog.FollowProposals) != 1 || catalog.FollowProposals[0].ID != proposal.ID {
		t.Fatal(catalog, e)
	}

	acceptCmd := socialwatch.FollowAcceptCommand{
		ID: "follow-accept-selection", ReceiverID: history.ReceiverID,
		ProposalID: proposal.ID, ProposalSHA256: proposal.SHA256,
	}
	var acceptReceipt socialwatch.Receipt
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-acceptances", acceptCmd, 201), &acceptReceipt); e != nil {
		t.Fatal(e)
	}
	if acceptReceipt.Entry.FollowAccept == nil || acceptReceipt.Entry.FollowAcceptanceMethod != "owned-current-copy-follow-acceptance-v1" {
		t.Fatalf("accept receipt = %+v", acceptReceipt.Entry)
	}
	acceptance := acceptReceipt.Entry.FollowAccept.Acceptance
	if acceptance.Status != "owner_accepted_pending_paper_admission" || acceptance.ProposedNotionalCents != 10000 || acceptance.AdmissionAvailable || acceptance.ExecutionAvailable || acceptance.QualificationCredit {
		t.Fatalf("acceptance = %+v", acceptance)
	}
	var acceptRetry socialwatch.Receipt
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-acceptances", acceptCmd, 200), &acceptRetry); e != nil || !acceptRetry.Duplicate || !reflect.DeepEqual(acceptRetry.Entry, acceptReceipt.Entry) {
		t.Fatal("accept retry", acceptRetry, e)
	}
	var acceptanceReadback socialwatch.FollowAcceptance
	if e := json.Unmarshal(request("GET", "/v1/copy-follow-acceptances/"+acceptance.ID, nil, 200), &acceptanceReadback); e != nil || !reflect.DeepEqual(acceptanceReadback, acceptance) {
		t.Fatal(acceptanceReadback, e)
	}

	// Admission preview against a fresh capped book with no positions: the
	// proposed $100 notional is within the $500 exposure bound.
	if _, err := store.CreateCappedBook(ctx, account.DefaultCappedConfig("preview-book", "broker", account.Cash, at.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	var preview service.FollowAdmissionPreview
	previewBody := map[string]any{"book_id": "preview-book", "marks": map[string]string{"SPY": "100"}}
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-acceptances/"+acceptance.ID+"/admission-preview", previewBody, 200), &preview); e != nil {
		t.Fatal(e)
	}
	if !preview.WithinBounds || preview.ProjectedExposureCents == nil || *preview.ProjectedExposureCents != 10000 || preview.AdmissionAvailable || preview.ExecutionAvailable || preview.SHA256 == "" {
		t.Fatalf("preview = %+v", preview)
	}
	request("POST", "/v1/copy-follow-acceptances/missing-acceptance/admission-preview", previewBody, 404)
	request("POST", "/v1/copy-follow-acceptances/"+acceptance.ID+"/admission-preview", map[string]any{"book_id": "missing-book", "marks": map[string]string{"SPY": "100"}}, 404)

	admitBody := map[string]any{"id": "follow-admission-selection", "book_id": "preview-book", "marks": map[string]string{"SPY": "100"}}
	var admitReceipt socialwatch.Receipt
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-acceptances/"+acceptance.ID+"/admit", admitBody, 201), &admitReceipt); e != nil {
		t.Fatal(e)
	}
	if admitReceipt.Entry.FollowAdmission == nil || admitReceipt.Entry.FollowAdmissionMethod != "owned-current-copy-follow-admission-v1" {
		t.Fatalf("admit receipt = %+v", admitReceipt.Entry)
	}
	admission := admitReceipt.Entry.FollowAdmission.Admission
	if admission.Status != "admitted_pending_execution" || !admission.WithinBounds || admission.PreviewSHA256 != preview.SHA256 || admission.AdmissionAvailable || admission.ExecutionAvailable {
		t.Fatalf("admission = %+v preview_sha=%s", admission, preview.SHA256)
	}
	var admitRetry socialwatch.Receipt
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-acceptances/"+acceptance.ID+"/admit", admitBody, 200), &admitRetry); e != nil || !admitRetry.Duplicate || !reflect.DeepEqual(admitRetry.Entry, admitReceipt.Entry) {
		t.Fatal("admit retry", admitRetry, e)
	}

	var execution service.FollowExecutionPreview
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-admissions/"+admission.ID+"/execution-preview", map[string]any{"marks": map[string]string{"SPY": "100"}}, 200), &execution); e != nil {
		t.Fatal(e)
	}
	if !execution.ReadyForExecution || execution.Quantity != "0.999500249" || execution.LimitPriceCents == nil || *execution.LimitPriceCents != 10005 || execution.StopPriceCents == nil || *execution.StopPriceCents != 9500 || execution.ExecutionAvailable {
		t.Fatalf("execution preview = %+v", execution)
	}
	request("POST", "/v1/copy-follow-admissions/missing-admission/execution-preview", map[string]any{"marks": map[string]string{"SPY": "100"}}, 404)

	executeBody := map[string]any{"id": "follow-execution-selection", "marks": map[string]string{"SPY": "100"}}
	var executeReceipt socialwatch.Receipt
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-admissions/"+admission.ID+"/execute", executeBody, 201), &executeReceipt); e != nil {
		t.Fatal(e)
	}
	if executeReceipt.Entry.FollowExecutionIntent == nil || executeReceipt.Entry.FollowExecutionIntentMethod != "owned-current-copy-follow-execution-intent-v1" {
		t.Fatalf("execute receipt = %+v", executeReceipt.Entry)
	}
	intent := executeReceipt.Entry.FollowExecutionIntent.Intent
	if intent.Status != "execution_intent_pending_placement" || intent.Quantity != "0.999500249" || intent.LimitPriceCents != 10005 || intent.StopPriceCents == nil || *intent.StopPriceCents != 9500 || intent.ExecutionAvailable {
		t.Fatalf("intent = %+v", intent)
	}
	var executeRetry socialwatch.Receipt
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-admissions/"+admission.ID+"/execute", executeBody, 200), &executeRetry); e != nil || !executeRetry.Duplicate || !reflect.DeepEqual(executeRetry.Entry, executeReceipt.Entry) {
		t.Fatal("execute retry", executeRetry, e)
	}
	var intentReadback socialwatch.FollowExecutionIntent
	if e := json.Unmarshal(request("GET", "/v1/copy-follow-execution-intents/"+intent.ID, nil, 200), &intentReadback); e != nil || !reflect.DeepEqual(intentReadback, intent) {
		t.Fatal(intentReadback, e)
	}

	placeBody := map[string]any{"id": "follow-placement-selection", "fee": "0.05", "marks": map[string]string{"SPY": "100"}}
	var placeReceipt socialwatch.Receipt
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-execution-intents/"+intent.ID+"/place", placeBody, 201), &placeReceipt); e != nil {
		t.Fatal(e)
	}
	if placeReceipt.Entry.FollowPlacement == nil || placeReceipt.Entry.FollowPlacementMethod != "owned-current-copy-follow-placement-v1" {
		t.Fatalf("place receipt = %+v", placeReceipt.Entry)
	}
	placement := placeReceipt.Entry.FollowPlacement.Placement
	if placement.Status != "placed_pending_fill" || placement.ClientOrderID != socialwatch.FollowClientOrderID(intent.ID) || placement.VenueOrderID != "venue-"+placement.ClientOrderID || placement.ExecutionAvailable {
		t.Fatalf("placement = %+v", placement)
	}
	if broker.posts != 1 {
		t.Fatalf("broker posts = %d, want 1", broker.posts)
	}
	// Retry returns the existing placement without posting again.
	var existing socialwatch.FollowPlacement
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-execution-intents/"+intent.ID+"/place", placeBody, 200), &existing); e != nil || !reflect.DeepEqual(existing, placement) {
		t.Fatal("place retry", existing, e)
	}
	if broker.posts != 1 {
		t.Fatalf("retry posted again: %d posts", broker.posts)
	}
	var placementReadback socialwatch.FollowPlacement
	if e := json.Unmarshal(request("GET", "/v1/copy-follow-placements/"+placement.ID, nil, 200), &placementReadback); e != nil || !reflect.DeepEqual(placementReadback, placement) {
		t.Fatal(placementReadback, e)
	}

	// Sync reconciles the book against the venue (fake: no fills yet), and
	// the derived status stays pending.
	var synced service.FollowPlacementView
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-placements/"+placement.ID+"/sync", map[string]any{"marks": map[string]string{"SPY": "100"}}, 200), &synced); e != nil {
		t.Fatal(e)
	}
	if synced.DerivedStatus != "placed_pending_fill" || synced.FilledQuantity != "0.000000000" {
		t.Fatalf("synced view = %+v", synced)
	}
	// Record the venue fill in the book directly, as cappedbook sync would.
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
		ID: fill.ID, Kind: "fill", At: at, Fill: &fill, Marks: map[string]string{"SPY": "100"},
	}); err != nil {
		t.Fatal("record fill", err)
	}
	var filledView service.FollowPlacementView
	if e := json.Unmarshal(request("GET", "/v1/copy-follow-placements/"+placement.ID, nil, 200), &filledView); e != nil {
		t.Fatal(e)
	}
	if filledView.DerivedStatus != "filled" || filledView.FilledQuantity != "0.999500249" {
		t.Fatalf("filled view = %+v", filledView)
	}

	// Exit before the holding deadline is not due and posts nothing.
	exitBody := map[string]any{"id": "follow-exit-selection", "fee": "0.05", "marks": map[string]string{"SPY": "100"}}
	request("POST", "/v1/copy-follow-placements/"+placement.ID+"/exit", exitBody, 409)
	if broker.posts != 1 {
		t.Fatalf("premature exit posted: %d", broker.posts)
	}
	// After the deadline the exit places a reduce-only sell for the full
	// filled quantity; retry returns the existing exit without reposting.
	clock.at = at.Add(3700 * time.Second)
	var exitReceipt socialwatch.Receipt
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-placements/"+placement.ID+"/exit", exitBody, 201), &exitReceipt); e != nil {
		t.Fatal(e)
	}
	if exitReceipt.Entry.FollowExit == nil || exitReceipt.Entry.FollowExitMethod != "owned-current-copy-follow-exit-v1" {
		t.Fatalf("exit receipt = %+v", exitReceipt.Entry)
	}
	exit := exitReceipt.Entry.FollowExit.Exit
	if exit.Status != "exit_placed_pending_fill" || exit.Reason != "holding_deadline" || exit.Quantity != "0.999500249" || exit.LimitPriceCents != 9995 || exit.ExecutionAvailable {
		t.Fatalf("exit = %+v", exit)
	}
	if broker.posts != 2 {
		t.Fatalf("broker posts = %d, want 2", broker.posts)
	}
	var existingExit socialwatch.FollowExit
	if e := json.Unmarshal(request("POST", "/v1/copy-follow-placements/"+placement.ID+"/exit", exitBody, 200), &existingExit); e != nil || !reflect.DeepEqual(existingExit, exit) {
		t.Fatal("exit retry", existingExit, e)
	}
	if broker.posts != 2 {
		t.Fatalf("exit retry posted again: %d", broker.posts)
	}
	var exitReadback socialwatch.FollowExit
	if e := json.Unmarshal(request("GET", "/v1/copy-follow-exits/"+exit.ID, nil, 200), &exitReadback); e != nil || !reflect.DeepEqual(exitReadback, exit) {
		t.Fatal(exitReadback, e)
	}
}

type followFakeBroker struct {
	posts  int
	orders map[string]alpaca.PaperOrder
}

func (*followFakeBroker) PaperAccountID() string { return "broker" }
func (*followFakeBroker) AbortUnsubmitted(context.Context, string) error {
	return nil
}
func (b *followFakeBroker) Submit(_ context.Context, o alpaca.StockOrder) (alpaca.PaperOrder, error) {
	b.posts++
	v := alpaca.PaperOrder{ID: "venue-" + o.ClientOrderID, ClientOrderID: o.ClientOrderID, Symbol: o.Symbol, Qty: o.Qty, Side: o.Side, Type: o.Type, TimeInForce: o.TimeInForce, LimitPrice: o.LimitPrice, Status: "new", FilledQty: "0"}
	b.orders[o.ClientOrderID] = v
	return v, nil
}
func (b *followFakeBroker) Order(_ context.Context, id string) (alpaca.PaperOrder, error) {
	v, ok := b.orders[id]
	if !ok {
		return v, alpaca.ErrPaperNotSubmitted
	}
	return v, nil
}
func (*followFakeBroker) Fills(context.Context, time.Time) ([]json.RawMessage, error) {
	return nil, nil
}
