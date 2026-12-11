package service

import (
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
)

func previewTestState(t *testing.T, at time.Time, pendingBuy bool) account.CappedState {
	t.Helper()
	s, err := account.NewCappedState(account.DefaultCappedConfig("preview-book", "broker", account.Cash, at))
	if err != nil {
		t.Fatal(err)
	}
	apply := func(c account.BookCommand) {
		t.Helper()
		s, err = account.ApplyCappedCommand(s, c)
		if err != nil {
			t.Fatal(c.Kind, err)
		}
	}
	buy := account.BookOrder{ID: "buy-1", Symbol: "AAPL", Quantity: "2", Limit: "101", Fee: "0.1", Side: "buy", AllocationID: "alloc", SleeveID: followSleeve, StrategyID: "strategy", At: at}
	apply(account.BookCommand{ID: buy.ID, Kind: "reserve", At: at, Order: &buy, Marks: map[string]string{"AAPL": "100"}})
	apply(account.BookCommand{ID: "bind-buy", Kind: "bind", At: at, OrderID: buy.ID, VenueOrderID: "venue-buy"})
	fill := account.BookFill{ID: "buy-fill", OrderID: buy.ID, VenueOrderID: "venue-buy", Symbol: "AAPL", Quantity: "2", Price: "100", Fee: "0.01", Side: "buy", SourceSHA256: strings.Repeat("a", 64), At: at.Add(time.Second)}
	apply(account.BookCommand{ID: fill.ID, Kind: "fill", At: at.Add(3 * time.Second), Fill: &fill, Marks: map[string]string{"AAPL": "100"}})
	if pendingBuy {
		pend := account.BookOrder{ID: "buy-2", Symbol: "AAPL", Quantity: "1", Limit: "100", Fee: "0.1", Side: "buy", AllocationID: "alloc", SleeveID: followSleeve, StrategyID: "strategy", At: at.Add(4 * time.Second)}
		apply(account.BookCommand{ID: pend.ID, Kind: "reserve", At: pend.At, Order: &pend, Marks: map[string]string{"AAPL": "100"}})
	}
	return s
}

func previewAcceptance(side string, proposed, maxExposure int64) socialwatch.FollowAcceptance {
	return socialwatch.FollowAcceptance{
		Schema: "mantik-owned-copy-follow-acceptance-v1", ID: "copy-follow-accept-test",
		ProposalID: "copy-follow-test", Symbol: "AAPL", Side: side,
		ProposedNotionalCents: proposed, MaxExposureCents: maxExposure,
		Status: "owner_accepted_pending_paper_admission",
	}
}

func TestFollowAdmissionPreviewBuyWithinAndExceeds(t *testing.T) {
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	state := previewTestState(t, at, false)
	marks := map[string]string{"AAPL": "100"}

	p := PreviewFollowAdmission(previewAcceptance("buy", 10000, 50000), state, marks, at.Add(10*time.Second))
	if !p.WithinBounds || len(p.Reasons) != 0 {
		t.Fatalf("within preview = %+v", p)
	}
	if p.CurrentExposureCents == nil || *p.CurrentExposureCents != 20000 || p.ProjectedExposureCents == nil || *p.ProjectedExposureCents != 30000 {
		t.Fatalf("exposures = %+v", p)
	}
	if p.AdmissionAvailable || p.ExecutionAvailable || p.QualificationCredit || p.SHA256 == "" {
		t.Fatalf("preview grants authority or is unhashed = %+v", p)
	}

	p = PreviewFollowAdmission(previewAcceptance("buy", 10000, 25000), state, marks, at.Add(10*time.Second))
	if p.WithinBounds || len(p.Reasons) != 1 || p.Reasons[0] != "projected_exposure_exceeds_max" {
		t.Fatalf("exceeds preview = %+v", p)
	}
}

func TestFollowAdmissionPreviewPendingSellAndMissingMark(t *testing.T) {
	at := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	marks := map[string]string{"AAPL": "100"}

	state := previewTestState(t, at, true)
	p := PreviewFollowAdmission(previewAcceptance("buy", 10000, 50000), state, marks, at.Add(10*time.Second))
	if p.PendingBuyExposureCents == nil || *p.PendingBuyExposureCents != 10000 || p.ProjectedExposureCents == nil || *p.ProjectedExposureCents != 40000 {
		t.Fatalf("pending preview = %+v", p)
	}

	// Sell of $300 against a $200 long: insufficient long position.
	p = PreviewFollowAdmission(previewAcceptance("sell", 30000, 50000), state, marks, at.Add(10*time.Second))
	if p.WithinBounds || len(p.Reasons) == 0 || p.Reasons[0] != "insufficient_long_position" {
		t.Fatalf("sell preview = %+v", p)
	}
	// Sell of $100 against the $200 long (plus $100 pending buy re-adding): within.
	p = PreviewFollowAdmission(previewAcceptance("sell", 10000, 50000), previewTestState(t, at, false), marks, at.Add(10*time.Second))
	if !p.WithinBounds || p.ProjectedExposureCents == nil || *p.ProjectedExposureCents != 10000 {
		t.Fatalf("covered sell preview = %+v", p)
	}

	p = PreviewFollowAdmission(previewAcceptance("buy", 10000, 50000), state, map[string]string{}, at.Add(10*time.Second))
	if p.WithinBounds || len(p.Reasons) != 1 || p.Reasons[0] != "mark_missing_or_invalid" || p.CurrentExposureCents != nil {
		t.Fatalf("missing-mark preview = %+v", p)
	}
}
