package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func TestMemoryRTDSM(t *testing.T) { rtdsmContracts(t, NewMemory()) }
func TestPostgresContractsRTDSM(t *testing.T) {
	p := timerPostgres(t, "rtdsm")
	rtdsmContracts(t, p)
	ctx := context.Background()
	for name, sql := range map[string]string{
		"update value":    "UPDATE mantik_rtdsm_values SET value=1",
		"delete value":    "DELETE FROM mantik_rtdsm_values",
		"truncate values": "TRUNCATE mantik_rtdsm_values",
		"delete response": "DELETE FROM mantik_rtdsm_responses",
	} {
		if _, err := p.pool.Exec(ctx, sql); err == nil {
			t.Fatal(name, "changed retained custody")
		}
	}
	if _, err := p.pool.Exec(ctx, "INSERT INTO mantik_rtdsm_responses(sha256,series,request_url,received_at,body) VALUES($1,'EMPLOY','https://example.test',now(),'x')", workerplan.Digest([]byte("y"))); err == nil {
		t.Fatal("response with a wrong hash admitted")
	}
	if _, err := p.pool.Exec(ctx, "INSERT INTO mantik_rtdsm_responses(sha256,series,request_url,received_at,body) VALUES($1,'RUC','https://example.test',now(),'z')", workerplan.Digest([]byte("z"))); err == nil {
		t.Fatal("unaccepted series admitted")
	}
	var sha string
	if err := p.pool.QueryRow(ctx, "SELECT sha256 FROM mantik_rtdsm_responses WHERE series='EMPLOY' LIMIT 1").Scan(&sha); err != nil {
		t.Fatal(err)
	}
	for name, sql := range map[string]string{
		"own month":    "INSERT INTO mantik_rtdsm_values(series,vintage,observation,value,response_sha256) VALUES('EMPLOY','2030-01-01','2030-01-01',1,$1)",
		"later month":  "INSERT INTO mantik_rtdsm_values(series,vintage,observation,value,response_sha256) VALUES('EMPLOY','2030-01-01','2030-02-01',1,$1)",
		"other series": "INSERT INTO mantik_rtdsm_values(series,vintage,observation,value,response_sha256) VALUES('IPT','2030-01-01','2029-12-01',1,$1)",
		"not a month":  "INSERT INTO mantik_rtdsm_values(series,vintage,observation,value,response_sha256) VALUES('EMPLOY','2030-01-02','2029-12-01',1,$1)",
		"not positive": "INSERT INTO mantik_rtdsm_values(series,vintage,observation,value,response_sha256) VALUES('EMPLOY','2030-01-01','2029-12-01',0,$1)",
	} {
		if _, err := p.pool.Exec(ctx, sql, sha); err == nil {
			t.Fatal(name, "admitted")
		}
	}
}

func rtdsmResponse(series, body string, at time.Time) RTDSMResponse {
	return RTDSMResponse{Series: series, RequestURL: "https://example.test/employMvMd.xlsx", ReceivedAt: at, Body: []byte(body), SHA256: workerplan.Digest([]byte(body))}
}

func employ(vintage, observation, value string) RTDSMValue {
	return RTDSMValue{Series: "EMPLOY", Vintage: vintage, Observation: observation, Value: value}
}

func rtdsmContracts(t *testing.T, s RTDSMStore) {
	t.Helper()
	ctx := context.Background()
	first := time.Date(2026, 12, 7, 15, 0, 0, 123456789, time.UTC)
	later := first.Add(31 * 24 * time.Hour)
	if got, err := s.RTDSMVintage(ctx, "EMPLOY", "2006-11", later); err != nil || len(got) != 0 {
		t.Fatal("empty store returned values", got, err)
	}
	resp := rtdsmResponse("EMPLOY", "synthetic-1", first)
	values := []RTDSMValue{
		employ("2006-12", "2006-11", "136900.0"), employ("2006-11", "2006-10", "136700"),
		employ("2006-12", "2006-10", "136750"), employ("2006-11", "2006-09", "136600.50"),
	}
	receipt, err := s.RetainRTDSM(ctx, resp, values)
	if err != nil || receipt.Vintages != 2 || receipt.NewVintages != 2 || receipt.Inserted != 4 || receipt.Duplicate {
		t.Fatal(receipt, err)
	}
	got, err := s.RTDSMVintage(ctx, "EMPLOY", "2006-12", first)
	if err != nil || len(got) != 2 || got[0].Observation != "2006-10" || got[0].Value != "136750" || got[1].Value != "136900" ||
		got[0].ResponseSHA256 != resp.SHA256 || !got[0].ReceivedAt.Equal(first.Truncate(time.Microsecond)) {
		t.Fatal(got, err)
	}
	if got, _ = s.RTDSMVintage(ctx, "EMPLOY", "2006-11", first); len(got) != 2 || got[0].Value != "136600.5" {
		t.Fatal(got)
	}
	if got, err := s.RTDSMVintage(ctx, "EMPLOY", "2006-12", first.Add(-time.Microsecond)); err != nil || len(got) != 0 {
		t.Fatal("vintage visible before its receipt", got, err)
	}
	// The same body again is a duplicate, even later: the first receipt stays.
	if receipt, err = s.RetainRTDSM(ctx, rtdsmResponse("EMPLOY", "synthetic-1", later), values); err != nil || !receipt.Duplicate || receipt.Inserted != 0 {
		t.Fatal(receipt, err)
	}
	// A later workbook repeats old vintages exactly and adds a new one.
	next := append(values[:4:4], employ("2007-01", "2006-12", "137000"))
	if receipt, err = s.RetainRTDSM(ctx, rtdsmResponse("EMPLOY", "synthetic-2", later), next); err != nil || receipt.NewVintages != 1 || receipt.Inserted != 1 || receipt.Vintages != 3 {
		t.Fatal(receipt, err)
	}
	if got, _ = s.RTDSMVintage(ctx, "EMPLOY", "2006-12", later); len(got) != 2 || got[0].ResponseSHA256 != resp.SHA256 {
		t.Fatal("repeated vintage was rebound to the later workbook", got)
	}
	// A workbook that changes, adds to or drops from a retained vintage is refused whole.
	for name, bad := range map[string][]RTDSMValue{
		"changed": {employ("2006-12", "2006-11", "1"), employ("2006-12", "2006-10", "136750"), employ("2007-02", "2007-01", "1")},
		"added":   {employ("2006-12", "2006-11", "136900"), employ("2006-12", "2006-10", "136750"), employ("2006-12", "2006-09", "1")},
		"dropped": {employ("2006-12", "2006-11", "136900")},
	} {
		if _, err = s.RetainRTDSM(ctx, rtdsmResponse("EMPLOY", "synthetic-3-"+name, later), bad); !errors.Is(err, ErrRTDSMConflict) {
			t.Fatal(name, err)
		}
		if _, err := s.RTDSMResponse(ctx, workerplan.Digest([]byte("synthetic-3-"+name))); !errors.Is(err, ErrRTDSMNotFound) {
			t.Fatal("refused workbook was retained", name, err)
		}
	}
	if got, _ = s.RTDSMVintage(ctx, "EMPLOY", "2007-02", later); len(got) != 0 {
		t.Fatal("refused workbook was half loaded", got)
	}
	if _, err = s.RetainRTDSM(ctx, rtdsmResponse("IPT", "synthetic-1", later), nil); !errors.Is(err, ErrRTDSMConflict) {
		t.Fatal("body retained for two series", err)
	}
	if back, err := s.RTDSMResponse(ctx, resp.SHA256); err != nil || string(back.Body) != "synthetic-1" || back.Series != "EMPLOY" {
		t.Fatal(back, err)
	}
	for name, bad := range map[string]func() (RTDSMResponse, []RTDSMValue){
		"hash": func() (RTDSMResponse, []RTDSMValue) {
			r := rtdsmResponse("EMPLOY", "x", later)
			r.SHA256 = resp.SHA256
			return r, nil
		},
		"key": func() (RTDSMResponse, []RTDSMValue) {
			r := rtdsmResponse("EMPLOY", "x", later)
			r.RequestURL += "?token=abc"
			return r, nil
		},
		"unaccepted series": func() (RTDSMResponse, []RTDSMValue) { return rtdsmResponse("RUC", "x", later), nil },
		"series mismatch": func() (RTDSMResponse, []RTDSMValue) {
			return rtdsmResponse("EMPLOY", "x", later), []RTDSMValue{{Series: "IPT", Vintage: "2006-12", Observation: "2006-11", Value: "1"}}
		},
		"own month": func() (RTDSMResponse, []RTDSMValue) {
			return rtdsmResponse("EMPLOY", "x", later), []RTDSMValue{employ("2006-12", "2006-12", "1")}
		},
		"before first vintage": func() (RTDSMResponse, []RTDSMValue) {
			return rtdsmResponse("EMPLOY", "x", later), []RTDSMValue{employ("1964-11", "1964-10", "1")}
		},
		"zero": func() (RTDSMResponse, []RTDSMValue) {
			return rtdsmResponse("EMPLOY", "x", later), []RTDSMValue{employ("2006-12", "2006-11", "0.00")}
		},
		"text": func() (RTDSMResponse, []RTDSMValue) {
			return rtdsmResponse("EMPLOY", "x", later), []RTDSMValue{employ("2006-12", "2006-11", "#N/A")}
		},
		"month": func() (RTDSMResponse, []RTDSMValue) {
			return rtdsmResponse("EMPLOY", "x", later), []RTDSMValue{employ("2006-12", "2006:11", "1")}
		},
		"repeat": func() (RTDSMResponse, []RTDSMValue) {
			return rtdsmResponse("EMPLOY", "x", later), []RTDSMValue{employ("2006-12", "2006-11", "1"), employ("2006-12", "2006-11", "1")}
		},
		"received": func() (RTDSMResponse, []RTDSMValue) { return rtdsmResponse("EMPLOY", "x", time.Time{}), nil },
	} {
		r, vs := bad()
		if _, err := s.RetainRTDSM(ctx, r, vs); !errors.Is(err, ErrInvalidRTDSM) {
			t.Fatal(name, err)
		}
	}
	if _, err := s.RTDSMVintage(ctx, "RUC", "2006-12", later); !errors.Is(err, ErrInvalidRTDSM) {
		t.Fatal(err)
	}
}
