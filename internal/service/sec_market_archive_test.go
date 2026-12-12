package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/routing"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func secArchiveCommand(n int, at time.Time) domain.SECMarketResearchCommand {
	acc := fmt.Sprintf("0000999999-26-%06d", n)
	return domain.SECMarketResearchCommand{SignalID: storage.SECMarketSignalID(acc), Accession: acc, IssuerCIK: "0000777777", Symbol: "EXC",
		Question: "A director bought $125K of EXC on the open market. What in the other evidence explains the purchase?", PurchaseCents: 125_000_00,
		AcceptedAt: at.Add(-time.Hour), RetainedAt: at.Add(-time.Minute), DocumentSHA256: workerplan.Digest([]byte(acc))}
}

// The retention worker moves finished insider-filing cases to the archive, and
// the service still serves them.
func TestPaperRetentionArchivesFinishedSECMarketCases(t *testing.T) {
	ctx := t.Context()
	store := storage.NewMemory()
	at := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	var opened []domain.SECMarketResearchDispatch
	for n := range 2 {
		r, err := store.OpenSECMarketResearch(ctx, secArchiveCommand(n, at), func() time.Time { return at })
		if err != nil {
			t.Fatal(err)
		}
		opened = append(opened, r.Record)
	}
	r, err := store.OpenSECMarketResearch(ctx, secArchiveCommand(2, at.Add(30*time.Hour)), func() time.Time { return at.Add(30 * time.Hour) })
	if err != nil {
		t.Fatal(err)
	}
	opened = append(opened, r.Record)
	for _, r := range opened[:2] {
		if err := store.CloseRoutingCase(ctx, r.CaseID, routing.OwnedSECMarketSource, at.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	later := at.Add(30 * time.Hour)
	state := &PaperRetentionState{}
	report, err := RunPaperRetentionCycle(ctx, store, briefClock{later}, DefaultPaperRetentionLimits, state)
	if err != nil || report.SECMarket == nil || report.SECMarket.Archived != 2 || report.SECMarket.Working != 1 || report.SECMarket.Total != 2 {
		t.Fatal(report.SECMarket, err)
	}
	// Measured again only after ten minutes, and only when something finished.
	if again, err := RunPaperRetentionCycle(ctx, store, briefClock{later.Add(time.Minute)}, DefaultPaperRetentionLimits, state); err != nil || again.SECMarket != nil {
		t.Fatal(again.SECMarket, err)
	}
	if err := store.CloseRoutingCase(ctx, opened[2].CaseID, routing.OwnedSECMarketSource, later); err != nil {
		t.Fatal(err)
	}
	if again, err := RunPaperRetentionCycle(ctx, store, briefClock{later.Add(time.Hour)}, DefaultPaperRetentionLimits, state); err != nil || again.SECMarket != nil {
		t.Fatal("a case closed today left the working list", again.SECMarket, err)
	}
	if next, err := RunPaperRetentionCycle(ctx, store, briefClock{later.Add(27 * time.Hour)}, DefaultPaperRetentionLimits, state); err != nil || next.SECMarket == nil || next.SECMarket.Total != 3 {
		t.Fatal(next.SECMarket, err)
	}

	h, err := HandlerWithOptions(store, "", briefClock{later}, ServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	var cat storage.SECMarketResearchCatalog
	if rec := get("/v1/sec-market-research"); rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &cat) != nil || len(cat.Records) != 0 || cat.Archived != 3 || cat.Capacity != storage.MaxSECMarketDispatches {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var page storage.SECMarketArchivePage
	if rec := get("/v1/sec-market-research/archive?limit=2"); rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page.Cases) != 2 || page.NextBefore != 2 || page.Archived != 3 ||
		page.Cases[0].Sequence != 3 || page.Cases[0].Dispatch.Command.Question == "" || page.Cases[0].Dispatch.Command.Accession == "" || page.Cases[0].Dispatch.Command.DocumentSHA256 == "" {
		t.Fatal(rec.Code, rec.Body.String())
	}
	page = storage.SECMarketArchivePage{}
	if rec := get("/v1/sec-market-research/archive?before=2"); rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page.Cases) != 1 || page.Cases[0].Sequence != 1 || page.NextBefore != 0 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	for _, bad := range []string{"?limit=0", "?limit=101", "?before=-1", "?before=x", "?limit=1&limit=2", "?kind=entry"} {
		if rec := get("/v1/sec-market-research/archive" + bad); rec.Code != http.StatusBadRequest {
			t.Fatal(bad, rec.Code)
		}
	}
}
