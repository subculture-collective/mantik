package main

import (
	"encoding/json"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/bluesky"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/secfilings"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func TestCaptureDenominators(t *testing.T) {
	at := time.Unix(1000, 0).UTC()
	p := socialwatch.PolicyRecord{SHA256: "pin", RegisteredAt: at.Add(time.Second), Command: socialwatch.PolicyCommand{Policy: socialwatch.Policy{ID: "watch", AnyStock: true}}}
	r := socialwatch.CaptureRecord{SHA256: "capture", Command: socialwatch.CaptureCommand{WatchID: "watch", PolicySHA256: "pin", ID: "id"}, Source: socialwatch.Original{Kind: "post", OccurredAt: at, ObservedAt: at.Add(time.Second), Text: "$ABC $DEF", Symbols: []string{"ABC", "DEF"}}, RetainedAt: at.Add(3 * time.Second), ResearchRequest: &socialwatch.ResearchRequest{}}
	repost := r
	repost.Source.Kind = "repost"
	repost.Command.ID = "repost"
	repost.SHA256 = "other"
	repost.ResearchRequestDuplicate = true
	edit := r
	edit.Source.Kind = "edit"
	edit.Source.Symbols = []string{"XYZ"}
	edit.Command.ID = "edit"
	edit.SHA256 = "edit"
	edit.ResearchRequest = nil
	var out report
	out.sources(socialwatch.Catalog{ResearchRequests: []socialwatch.ResearchRequest{{CaptureID: "id"}}, History: []socialwatch.Entry{{Policy: &p}, {Capture: &r}, {Capture: &repost}, {Capture: &edit}, {Capture: &socialwatch.CaptureRecord{Source: socialwatch.Original{Kind: "delete"}}}}}, map[string]bluesky.RetainedItem{"capture": {BodySHA256: "body", Kind: "post", CaptureID: "id", WatchID: "watch", OccurredAt: at, ReceivedAt: at.Add(2 * time.Second)}})
	c := out.Social
	if c.Observations != 4 || c.MultiTicker != 2 || c.Reposts != 1 || c.DuplicateRequests != 1 || c.ResearchOnly != 1 || c.TextCashtags != 4 || c.UnconfirmedTickers != 1 || c.Edits != 1 || c.Deletions != 1 || c.BeforeRegistration != 3 || c.MissingReceipt != 2 || len(c.ReceiptMS) != 1 || c.ReceiptMS[0] != 2000 || c.Economics != nil {
		t.Fatalf("%+v", c)
	}
}

func TestDelayedFiling(t *testing.T) {
	at := time.Unix(1000, 0).UTC()
	f := secfilings.MarketFiling{DocumentSHA256: "document", Accession: "a", Form: "4", AcceptedAt: at, ProcessedAt: at.Add(25 * time.Hour), Symbol: "ABC", Outcome: "case_opened", CaseID: "case"}
	f.SHA256 = workerplan.Hash(f)
	d := domain.SECMarketResearchDispatch{CaseID: "case", At: f.ProcessedAt, Command: domain.SECMarketResearchCommand{SignalID: "sec-market-" + workerplan.Digest([]byte("a"))[:32], DocumentSHA256: "document", AcceptedAt: at, Accession: "a", Symbol: "ABC"}}
	d.SHA256 = workerplan.Hash(d)
	out, err := audit(input{Cases: []domain.SECMarketResearchDispatch{d}, Filings: []secfilings.MarketFiling{f, f}})
	c := out.Form4
	if err != nil || c.Observations != 2 || c.Duplicates != 1 || c.ResearchOnly != 1 || len(c.AvailabilityMS) != 1 || c.AvailabilityMS[0] != 90000000 || c.Economics != nil {
		t.Fatal(c, err)
	}
	d.Command.Symbol = "XYZ"
	d.SHA256 = ""
	d.SHA256 = workerplan.Hash(d)
	out, err = audit(input{Cases: []domain.SECMarketResearchDispatch{d}, Filings: []secfilings.MarketFiling{f}})
	if err != nil || out.Form4.Mismatches != 1 || out.Form4.ResearchOnly != 0 {
		t.Fatal(out, err)
	}
	f.Symbol = "XYZ"
	if _, err := audit(input{Filings: []secfilings.MarketFiling{f}}); err == nil {
		t.Fatal("accepted changed filing")
	}
}

func TestClosedPairs(t *testing.T) {
	at := time.Unix(1000, 0).UTC()
	end := at.Add(time.Hour)
	p := socialwatch.FollowPlacement{ID: "p", SHA256: "pin", CaptureID: "cap", BookID: "book", Symbol: "ABC", Side: "buy", ClientOrderID: "buy", VenueOrderID: "v1", PlacedAt: at, Quantity: "1"}
	x := socialwatch.FollowExit{ID: "x", PlacementID: "p", PlacementSHA256: "pin", BookID: "book", Symbol: "ABC", ClientOrderID: "sell", VenueOrderID: "v2", PlacedAt: end}
	cat := socialwatch.Catalog{FollowPlacements: []socialwatch.FollowPlacement{p}, FollowExits: []socialwatch.FollowExit{x}}
	captures := map[string]*socialwatch.CaptureRecord{"cap": {Source: socialwatch.Original{OccurredAt: at, Activity: &socialwatch.Activity{Symbol: "ABC"}}}}
	buy := account.BookFill{ID: "1", OrderID: "buy", VenueOrderID: "v1", Symbol: "ABC", Side: "buy", Quantity: "1", Price: "99", Fee: "1", At: at}
	sell := account.BookFill{ID: "2", OrderID: "sell", VenueOrderID: "v2", Symbol: "ABC", Side: "sell", Quantity: "1", Price: "111", Fee: "1", At: end}
	run := func(marks []mark, fills ...account.BookFill) channel {
		t.Helper()
		out, err := outWithPairs(report{}, cat, captures, map[string][]account.BookFill{"book": fills}, marks)
		if err != nil {
			t.Fatal(err)
		}
		return out.Copy
	}
	c := run([]mark{{at, "100"}, {end, "105"}}, buy, sell)
	if c.ClosedPairs != 1 || c.MatchedPairs != 1 || *c.Economics.MatchedExcess != "0.050000000000" || c.Economics.PurchasesUSD != "99.000000000000000000" || c.Economics.ProceedsUSD != "111.000000000000000000" || c.Economics.NetReturn != "0.100000000000" || *c.Economics.MatchedSPYReturn != "0.050000000000" || c.Economics.FeesUSD != "2.000000000000000000" {
		t.Fatal(c)
	}
	if c := run(nil, buy, sell); c.Economics == nil || c.Economics.MatchedSPYReturn != nil {
		t.Fatal(c)
	}
	if run(nil, buy).MissingExit != 1 || run(nil, sell).MissingEntry != 1 {
		t.Fatal("missing legs")
	}
	half := sell
	half.Quantity = "0.5"
	rest := half
	rest.ID = "3"
	if c := run(nil, buy, half, rest); c.ClosedPairs != 1 || c.PartialExits != 1 || c.ExitFills != 2 || c.Economics.NetReturn != "0.090000000000" {
		t.Fatal(c)
	}
	corrected := sell
	corrected.Symbol = "XYZ"
	partial := sell
	partial.Quantity = "0.5"
	for _, fills := range [][]account.BookFill{{buy, sell, sell}, {buy, corrected}, {buy, partial}} {
		if c := run(nil, fills...); c.Mismatches != 1 || c.Economics != nil {
			t.Fatal(c)
		}
	}
	cat.FollowExits[0].PlacementSHA256 = "other"
	if c := run(nil, buy, sell); c.Mismatches != 1 || c.Economics != nil {
		t.Fatal(c)
	}
}

func TestReplayJournal(t *testing.T) {
	const owner = "receiver-abcdefghijklmnop"
	at := time.Date(2026, 10, 22, 14, 0, 0, 0, time.UTC)
	now := func() time.Time { return at }
	j, err := socialwatch.New(owner)
	if err != nil {
		t.Fatal(err)
	}
	policy := socialwatch.PolicyCommand{ID: "create-watch", ReceiverID: owner, Policy: socialwatch.Policy{ID: "watch", Provider: "recorded", AccountID: "account-a", Symbols: []string{"ABC"}, Behavior: "research", MaxObservationDelaySeconds: 60, Enabled: true}}
	j, receipt, err := socialwatch.Append(j, socialwatch.Command{Policy: &policy}, now)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(socialwatch.Original{Schema: "mantik-social-recording-v1", Source: socialwatch.SourceRef{Provider: "recorded", AccountID: "account-a", PostID: "post"}, Revision: 1, Kind: "post", OccurredAt: at, ObservedAt: at, Text: "$ABC", Symbols: []string{"ABC"}})
	if err != nil {
		t.Fatal(err)
	}
	cmd := socialwatch.CaptureCommand{ID: "capture", ReceiverID: owner, WatchID: "watch", PolicySHA256: receipt.Entry.Policy.SHA256, EvidenceClass: "recorded_social_unqualified", Original: string(raw), OriginalSHA256: workerplan.Digest(raw), RequestResearch: true}
	j, _, err = socialwatch.Append(j, socialwatch.Command{Capture: &cmd}, now)
	if err != nil {
		t.Fatal(err)
	}
	out, err := audit(input{Journal: &j})
	if err != nil || out.Social.ResearchOnly != 1 || out.Social.TextCashtags != 1 || out.Social.Economics != nil {
		t.Fatal(out, err)
	}
	j.Entries[1].Capture.Source.Symbols[0] = "XYZ"
	if _, err := audit(input{Journal: &j}); err == nil {
		t.Fatal("replayed tampered capture")
	}
}
