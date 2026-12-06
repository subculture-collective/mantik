package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func TestMemoryCashRates(t *testing.T) { cashRateContracts(t, NewMemory()) }
func TestPostgresContractsCashRates(t *testing.T) {
	p := timerPostgres(t, "cashrates")
	cashRateContracts(t, p)
	ctx := context.Background()
	if _, err := p.pool.Exec(ctx, "UPDATE mantik_cash_rates SET percent=1"); err == nil {
		t.Fatal("stored rate was rewritten")
	}
	if _, err := p.pool.Exec(ctx, "DELETE FROM mantik_cash_rate_responses"); err == nil {
		t.Fatal("stored response was deleted")
	}
	if _, err := p.pool.Exec(ctx, "INSERT INTO mantik_cash_rate_responses(sha256,series,request_url,received_at,body) VALUES($1,'DTB3','https://example.test',now(),'x')", workerplan.Digest([]byte("y"))); err == nil {
		t.Fatal("response with a wrong hash admitted")
	}
	// Migration 0133 widened the series and size checks and nothing else.
	for name, insert := range map[string]struct {
		series string
		size   int
	}{"series": {".B", 1}, "size": {"RIFSGFSM03_N.B", 16<<20 + 1}} {
		body := make([]byte, insert.size)
		if _, err := p.pool.Exec(ctx, "INSERT INTO mantik_cash_rate_responses(sha256,series,request_url,received_at,body) VALUES($1,$2,'https://example.test',now(),$3)", workerplan.Digest(body), insert.series, body); err == nil {
			t.Fatal(name, "admitted")
		}
	}
	// A direct insert cannot skip a revision.
	var sha string
	if err := p.pool.QueryRow(ctx, "SELECT sha256 FROM mantik_cash_rate_responses LIMIT 1").Scan(&sha); err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(ctx, "INSERT INTO mantik_cash_rates(series,rate_date,revision,percent,response_sha256) VALUES('DTB3','2025-01-02',9,1,$1)", sha); err == nil {
		t.Fatal("revision gap admitted")
	}
	if _, err := p.pool.Exec(ctx, "INSERT INTO mantik_cash_rates(series,rate_date,revision,percent,response_sha256) VALUES('TB3MS','2030-01-02',1,1,$1)", sha); err == nil {
		t.Fatal("rate bound to another series' response admitted")
	}
}

func cashRateResponse(body string, at time.Time) CashRateResponse {
	return CashRateResponse{Series: "DTB3", RequestURL: "https://example.test/graph/fredgraph.csv?id=DTB3", ReceivedAt: at, Body: []byte(body), SHA256: workerplan.Digest([]byte(body))}
}

func cashRateContracts(t *testing.T, s CashRateStore) {
	t.Helper()
	ctx := context.Background()
	first := time.Date(2025, 1, 10, 22, 0, 0, 123456789, time.UTC)
	later := first.Add(24 * time.Hour)
	if got, err := s.CashRatesAsOf(ctx, "DTB3", later); err != nil || len(got) != 0 {
		t.Fatal("empty store returned rates", got, err)
	}
	resp := cashRateResponse("synthetic-1", first)
	rates := []CashRate{{Series: "DTB3", Date: "2025-01-03", Percent: "4.20"}, {Series: "DTB3", Date: "2025-01-02", Percent: "4.220"}}
	receipt, err := s.RetainCashRates(ctx, resp, rates)
	if err != nil || receipt.Inserted != 2 || receipt.Duplicate || receipt.ResponseSHA256 != resp.SHA256 {
		t.Fatal(receipt, err)
	}
	got, err := s.CashRatesAsOf(ctx, "DTB3", first)
	if err != nil || len(got) != 2 || got[0].Date != "2025-01-02" || got[0].Percent != "4.22" || got[1].Percent != "4.2" || got[0].Revision != 1 || got[0].ResponseSHA256 != resp.SHA256 || !got[0].ReceivedAt.Equal(first.Truncate(time.Microsecond)) {
		t.Fatal(got, err)
	}
	if got, err := s.CashRatesAsOf(ctx, "DTB3", first.Add(-time.Microsecond)); err != nil || len(got) != 0 {
		t.Fatal("rate visible before its receipt", got, err)
	}
	// The same body again is a duplicate, even later: the first receipt stays.
	if receipt, err = s.RetainCashRates(ctx, cashRateResponse("synthetic-1", later), rates); err != nil || !receipt.Duplicate || receipt.Inserted != 0 {
		t.Fatal(receipt, err)
	}
	// A later response that changes one value is a correction; earlier reads keep their answer.
	changed := []CashRate{{Series: "DTB3", Date: "2025-01-02", Percent: "4.22"}, {Series: "DTB3", Date: "2025-01-03", Percent: "4.25"}, {Series: "DTB3", Date: "2025-01-06", Percent: "-0.00"}}
	if receipt, err = s.RetainCashRates(ctx, cashRateResponse("synthetic-2", later), changed); err != nil || receipt.Inserted != 1 || receipt.Corrected != 1 || receipt.Unchanged != 1 {
		t.Fatal(receipt, err)
	}
	if got, _ = s.CashRatesAsOf(ctx, "DTB3", first); len(got) != 2 || got[1].Percent != "4.2" {
		t.Fatal("correction changed an earlier read", got)
	}
	if got, _ = s.CashRatesAsOf(ctx, "DTB3", later); len(got) != 3 || got[1].Percent != "4.25" || got[1].Revision != 2 || got[2].Percent != "0" {
		t.Fatal(got)
	}
	// A correction received no later than its predecessor is refused.
	if _, err = s.RetainCashRates(ctx, cashRateResponse("synthetic-3", first), []CashRate{{Series: "DTB3", Date: "2025-01-02", Percent: "5"}}); !errors.Is(err, ErrCashRateOrder) {
		t.Fatal(err)
	}
	if back, err := s.CashRateResponse(ctx, resp.SHA256); err != nil || string(back.Body) != "synthetic-1" || back.Series != "DTB3" {
		t.Fatal(back, err)
	}
	if _, err := s.CashRateResponse(ctx, workerplan.Digest([]byte("synthetic-3"))); !errors.Is(err, ErrCashRateNotFound) {
		t.Fatal("refused response was retained", err)
	}
	// The Board's identifiers contain a dot, and its H.15 release file is
	// larger than 4 MiB (#198).
	board := make([]byte, 4_400_000)
	copy(board, "synthetic-board")
	boardResp := CashRateResponse{Series: "RIFSGFSM03_N.B", RequestURL: "https://example.test/releases/h15/data/FRB_h15_xml.zip", ReceivedAt: later, Body: board, SHA256: workerplan.Digest(board)}
	if receipt, err := s.RetainCashRates(ctx, boardResp, []CashRate{{Series: "RIFSGFSM03_N.B", Date: "2025-01-02", Percent: "4.22"}}); err != nil || receipt.Inserted != 1 {
		t.Fatal(receipt, err)
	}
	if got, err := s.CashRatesAsOf(ctx, "RIFSGFSM03_N.B", later); err != nil || len(got) != 1 || got[0].Percent != "4.22" {
		t.Fatal(got, err)
	}
	if back, err := s.CashRateResponse(ctx, boardResp.SHA256); err != nil || len(back.Body) != len(board) || back.Series != "RIFSGFSM03_N.B" {
		t.Fatal(len(back.Body), err)
	}
	for name, bad := range map[string]func() (CashRateResponse, []CashRate){
		"hash": func() (CashRateResponse, []CashRate) {
			r := cashRateResponse("x", later)
			r.SHA256 = resp.SHA256
			return r, nil
		},
		"key": func() (CashRateResponse, []CashRate) {
			r := cashRateResponse("x", later)
			r.RequestURL += "&api_key=abc"
			return r, nil
		},
		"series": func() (CashRateResponse, []CashRate) {
			return cashRateResponse("x", later), []CashRate{{Series: "TB3MS", Date: "2025-01-02", Percent: "1"}}
		},
		"percent": func() (CashRateResponse, []CashRate) {
			return cashRateResponse("x", later), []CashRate{{Series: "DTB3", Date: "2025-01-02", Percent: "."}}
		},
		"repeat": func() (CashRateResponse, []CashRate) {
			return cashRateResponse("x", later), []CashRate{{Series: "DTB3", Date: "2025-01-02", Percent: "1"}, {Series: "DTB3", Date: "2025-01-02", Percent: "1"}}
		},
		"received": func() (CashRateResponse, []CashRate) { return cashRateResponse("x", time.Time{}), nil },
		"dot first": func() (CashRateResponse, []CashRate) {
			r := cashRateResponse("x", later)
			r.Series = ".B"
			return r, nil
		},
		"size": func() (CashRateResponse, []CashRate) {
			body := make([]byte, MaxCashRateResponseBytes+1)
			r := cashRateResponse("x", later)
			r.Body, r.SHA256 = body, workerplan.Digest(body)
			return r, nil
		},
	} {
		r, rs := bad()
		if _, err := s.RetainCashRates(ctx, r, rs); !errors.Is(err, ErrInvalidCashRate) {
			t.Fatal(name, err)
		}
	}
}
