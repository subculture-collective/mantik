package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial/admit"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theorycheck"
	"git.subcult.tv/subculture-collective/mantik/internal/theoryhistory"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

func TestBasket(t *testing.T) {
	for _, symbols := range [][]string{nil, {"A", "B", "C", "D", "E", "F", "G", "A"}, {"A", "B", "C", "D", "E", "F", "G", "bad"}} {
		if _, err := submission(symbols, time.Now()); err == nil {
			t.Fatal(symbols)
		}
	}
}

// Synthetic rising prices exercise the gates without any market evidence.
func fixture(t *testing.T) (theory.Submission, theory.Set, theoryhistory.Input) {
	at := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	symbols := []string{"AAA", "BBB", "CCC", "DDD", "EEE", "FFF", "GGG", "HHH"}
	sub, err := submission(symbols, at)
	if err != nil {
		t.Fatal(err)
	}
	set, err := theorycheck.Build(sub, at)
	if err != nil || len(set.Theories) != 2 {
		t.Fatal(err)
	}
	from, last := "2025-01-02", "2026-12-11"
	none := ""
	page := alpacarecord.CorporateActionSnapshot{CaptureID: "page", Contract: alpacarecord.CorporateActionContract, Symbols: symbols, Start: from, End: last, NextPageToken: &none, PageState: "terminal_page_only", ReceivedAt: at, AvailableAt: at, Records: []alpacarecord.CorporateActionRecord{}}
	in := theoryhistory.Input{Set: set.Summarize(), Attempt: 1, Pages: []alpacarecord.CorporateActionSnapshot{page}, ReadAt: at, Last: last, Cash: "1000", StartedAt: at, Bars: map[string][]storage.DailyBar{}}
	for i, s := range symbols {
		id := "asset-" + s
		in.Assets = append(in.Assets, theoryhistory.Asset{Symbol: s, AssetID: id})
		for d, _ := time.Parse(time.DateOnly, from); d.Format(time.DateOnly) <= last; d = d.AddDate(0, 0, 1) {
			if !exchangecalendar.Session(d) {
				continue
			}
			price := fmt.Sprintf("%.2f", 50+float64(len(in.Bars[id]))*float64(i+1)/100)
			in.Bars[id] = append(in.Bars[id], storage.DailyBar{AssetID: id, Symbol: s, Date: d.Format(time.DateOnly), Open: price, High: price, Low: price, Close: price, VWAP: price, Volume: 1000000, TradeCount: 5000, PublishedAt: at, ObservedAt: at, AvailableAt: at, Revision: 1})
		}
	}
	return sub, set, in
}

func TestRecipesThroughHistoryAndAdmission(t *testing.T) {
	sub, set, in := fixture(t)
	symbols, at := sub.Proposals[0].Symbols, in.ReadAt
	for i, rule := range set.Theories {
		var def spec.Definition
		if err := json.Unmarshal(rule.Spec, &def); err != nil {
			t.Fatal(err)
		}
		compiled, err := spec.CompileFor(def, len(symbols))
		if err != nil {
			t.Fatal(err)
		}
		view, err := strategy.Build(t.Context(), compiled.Spec(), fixtureBars(in.Bars), at, symbols, strategy.Book{})
		if err != nil {
			t.Fatal(err)
		}
		decision, err := strategy.Decide(compiled, view)
		if err != nil || len(decision.Targets) != 4 {
			t.Fatalf("targets %v: %v", decision.Targets, err)
		}
		for j, target := range decision.Targets {
			if target.Asset != symbols[(1-i)*4+j] || target.Weight != "0.225000000000" {
				t.Fatalf("%s selected %+v", rule.Name, decision.Targets)
			}
		}

		in.Number = i + 1
		c, err := theoryhistory.Check(t.Context(), storage.NewMemory(), in, func() time.Time { return at.Add(time.Minute) })
		if err != nil || c.Status != theory.Lead || len(c.Inputs.Trials) != 4 {
			t.Fatalf("%s: %v %s, runs %d", rule.Name, err, c.Reason, len(c.Inputs.Trials))
		}
		lead := forwardtrial.Lead{Theory: rule, Check: c}
		if _, err := admit.Build(lead, "trial-book", "run", at.Add(48*time.Hour), at.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		lead.Check.Status = theory.Dropped
		if _, err := admit.Build(lead, "trial-book", "run", at.Add(48*time.Hour), at.Add(time.Hour)); err == nil {
			t.Fatal("admitted dropped check")
		}
	}
}

type fixtureBars map[string][]storage.DailyBar

func (f fixtureBars) AdjustedBars(_ context.Context, symbol string, at time.Time) (marketdata.Series, error) {
	series := marketdata.Series{AssetID: symbol, AsOf: at}
	for _, bar := range f["asset-"+symbol] {
		bar.AssetID = symbol
		series.Bars = append(series.Bars, marketdata.AdjustedBar{Date: bar.Date, Open: bar.Open, High: bar.High, Low: bar.Low, Close: bar.Close, Volume: "1000000", Raw: bar})
	}
	return series, nil
}

func TestOffline(t *testing.T) {
	sub, _, in := fixture(t)
	snap := snapshot{Basket: strings.Repeat("a", 64), Submission: sub, Assets: in.Assets, Bars: in.Bars, Last: in.Last, ReadAt: in.ReadAt, Pages: in.Pages}
	encode := func() ([]byte, string) {
		raw, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		return raw, fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	raw, digest := encode()
	if _, _, _, err := prepareHistory(raw, ""); err == nil {
		t.Fatal("accepted wrong digest")
	}
	for _, missing := range []bool{false, true} {
		if missing {
			snap.Pages = nil
			raw, digest = encode()
		}
		db := storage.NewMemory()
		var first *report
		for i := 0; i < 2; i++ {
			s, set, r, err := prepareHistory(raw, digest)
			if err != nil {
				t.Fatal(err)
			}
			if err := score(t.Context(), db, s, set, r); err != nil {
				t.Fatal(err)
			}
			if len(r.Checks) != 2 || (missing && len(r.Unresolved) != 2) || (!missing && len(r.Unresolved) != 0) {
				t.Fatal("wrong check count or resolution")
			}
			for _, c := range r.Checks {
				if missing && c.Status != theory.Failed || !missing && (c.Status != theory.Lead || len(c.Inputs.Trials) != 4) {
					t.Fatal(c.Reason)
				}
			}
			if first != nil && !sameJSON(first, r) {
				t.Fatal("retry changed report")
			}
			first = r
		}
	}
	snap.Submission.Proposals[0].Spec = json.RawMessage(reversal)
	if _, _, _, err := prepareHistory(encode()); err == nil {
		t.Fatal("accepted changed rule")
	}
}

func TestHistorySelection(t *testing.T) {
	input := basketFixture(t)
	b, err := freeze(input)
	if err != nil {
		t.Fatal(err)
	}
	s := snapshot{Basket: b.Digest, Last: b.Receipt.Session}
	if err = json.Unmarshal([]byte(b.Receipt.Submission), &s.Submission); err != nil {
		t.Fatal(err)
	}
	for _, symbol := range b.Receipt.Selected {
		for _, row := range b.Receipt.Universe {
			if row.Symbol == symbol {
				s.Assets = append(s.Assets, theoryhistory.Asset{Symbol: symbol, AssetID: row.AssetID})
			}
		}
	}
	if err = verifySelection(s, input); err != nil {
		t.Fatal(err)
	}
	s.ReadAt = input.Scan.ObservedAt.Add(24 * time.Hour)
	dir := t.TempDir()
	write := func(name string, v any) string {
		path := filepath.Join(dir, name)
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	hash, err := digest(s)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"--history", write("snapshot.json", s), hash, write("input.json", input)}
	var buf bytes.Buffer
	if err := run(args, &buf); err != nil {
		t.Fatal(err)
	}
	var r report
	if err := json.Unmarshal(buf.Bytes(), &r); err != nil || r.Budget != 2 || len(r.Rules) != 2 || len(r.Checks) != 0 {
		t.Fatal("bad declaration", err)
	}
	for _, budget := range []int{2, 3} {
		r.Budget = budget
		err := run(append(args, write("declaration.json", r), "0"), &buf)
		want := "invalid port"
		if budget != 2 {
			want = "saved declaration differs from this snapshot"
		}
		if err == nil || err.Error() != want {
			t.Fatalf("budget %d: %v", budget, err)
		}
	}
	for _, change := range []func(*snapshot){
		func(x *snapshot) { x.Basket = strings.Repeat("a", 64) },
		func(x *snapshot) { x.Last = "2026-12-10" },
		func(x *snapshot) { x.Submission.NoteAt = x.Submission.NoteAt.Add(time.Second) },
		func(x *snapshot) { x.Assets = x.Assets[1:] },
		func(x *snapshot) { x.Assets[0].AssetID = "foreign" },
	} {
		x := s
		change(&x)
		if verifySelection(x, input) == nil {
			t.Fatal("accepted mismatched selection")
		}
	}
}

func TestCorrectionBinding(t *testing.T) {
	sub, _, in := fixture(t)
	snap := snapshot{Basket: strings.Repeat("a", 64), Submission: sub, Assets: in.Assets, Bars: in.Bars, Last: in.Last, ReadAt: in.ReadAt, Pages: in.Pages}
	event := `{"id":"event","source_symbol":"XYZ","new_symbol":"AAA","ex_date":"2026-03-04","new_rate":0.333333333}`
	at := time.Date(2026, 3, 3, 12, 0, 0, 0, time.UTC)
	snap.Pages[0].ReceivedAt = at
	snap.Pages[0].AvailableAt = at
	snap.Pages[0].Records = []alpacarecord.CorporateActionRecord{{Kind: "spin_offs", SourceID: "event", OriginalJSON: event}}
	raw, _ := json.Marshal(snap)
	s, set, r, err := prepareHistory(raw, fmt.Sprintf("%x", sha256.Sum256(raw)))
	if err != nil {
		t.Fatal(err)
	}
	declared := *r
	db := storage.NewMemory()
	if err := score(t.Context(), db, s, set, r); err != nil {
		t.Fatal(err)
	}
	original, _ := json.Marshal(r)
	digest := fmt.Sprintf("%x", sha256.Sum256(original))
	bind := func() (correctionBinding, error) {
		return bindOriginals(set, declared, original, digest, set, r.Checks)
	}
	first, err := bind()
	if err != nil {
		t.Fatal(err, r.Checks[0].Reason, r.Checks[0].Status)
	}
	second, err := bind()
	if err != nil || !sameJSON(first, second) || len(first.Originals) != 2 {
		t.Fatal("unstable binding")
	}
	in.Number = 1
	in.Attempt = 2
	in.Pages = s.Pages
	dry, err := theoryhistory.Correction(t.Context(), db, in, nil, digest, true)
	if err != nil || !dry.DataDrop || len(dry.Inputs.Trials) != 0 {
		t.Fatal("dry run advanced", dry, err)
	}
	changed := declared
	changed.Digest = strings.Repeat("0", 64)
	if _, err := bindOriginals(set, changed, original, digest, set, r.Checks); err == nil {
		t.Fatal("accepted changed snapshot")
	}
	if port := os.Getenv("MANTIK_CORRECTION_TEST_PORT"); port != "" {
		ctx := t.Context()
		url := "postgres://postgres@127.0.0.1:" + port + "/mantik_test_correction?sslmode=disable"
		pg, err := storage.OpenPostgres(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer pg.Close()
		saved := declared
		if err := score(ctx, pg, s, set, &saved); err != nil {
			t.Fatal(err)
		}
		conn, err := pgx.Connect(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(ctx)
		hash := func() string {
			var v string
			if err := conn.QueryRow(ctx, `SELECT md5((SELECT jsonb_agg(payload ORDER BY id)::text FROM mantik_theory_sets)||(SELECT jsonb_agg(payload ORDER BY number,attempt)::text FROM mantik_theory_checks))`).Scan(&v); err != nil {
				t.Fatal(err)
			}
			return v
		}
		before := hash()
		data, _ := json.Marshal(saved)
		path := filepath.Join(t.TempDir(), "original.json")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		var a, b bytes.Buffer
		for _, dst := range []*bytes.Buffer{&a, &b} {
			if err := preflight(ctx, conn, set, declared, path, fmt.Sprintf("%x", sha256.Sum256(data)), dst); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(a.Bytes(), b.Bytes()) || hash() != before {
			t.Fatal("replay changed records or output")
		}
		var binding correctionBinding
		if err := json.Unmarshal(a.Bytes(), &binding); err != nil {
			t.Fatal(err)
		}
		req := correctionRequest{Version: "stock-correction-v1", Binding: binding}
		run := func() (string, error) {
			raw, _ := json.Marshal(req)
			if err := os.WriteFile(path+".request", raw, 0600); err != nil {
				t.Fatal(err)
			}
			var dst bytes.Buffer
			err := correct(ctx, conn, s, set, binding, path+".request", workerplan.Digest(raw), &dst)
			return dst.String(), err
		}
		exec := func(sql string) {
			if _, err := conn.Exec(ctx, sql); err != nil {
				t.Fatal(err)
			}
		}
		// Use an isolated temporary ledger to exercise a coverage stop.
		exec(`CREATE TEMP TABLE stock_correction_v1 (set_id text,slot int,request_sha256 text,payload bytea,payload_sha256 text,PRIMARY KEY(set_id,slot))`)
		stopped, err := run()
		var result correctionReport
		if err != nil || json.Unmarshal([]byte(stopped), &result) != nil || !result.CoverageStop || len(result.Evaluations) != 2 {
			t.Fatal(err, stopped)
		}
		for _, e := range result.Evaluations {
			if e.Check != nil || len(e.Trials) != 0 || e.Refusal == "" {
				t.Fatal("drop advanced")
			}
		}
		req.Proofs = map[string]backtest.DistributionProof{"event": {RowSHA256: sha256.Sum256([]byte(event)), Notice: "synthetic", AvailableAt: at, Kind: "spin_offs", Date: "2026-03-04", Source: "XYZ", New: "AAA", ExistingNewHoldersUnaffected: true}}
		if _, err := run(); err == nil {
			t.Fatal("changed request accepted")
		}
		exec("DROP TABLE pg_temp.stock_correction_v1")
		exec("ALTER TABLE stock_correction_v1 ADD CONSTRAINT interrupt CHECK(slot<2)")
		if _, err := run(); err == nil {
			t.Fatal("expected interruption")
		}
		var prior string
		if err := conn.QueryRow(ctx, "SELECT payload_sha256 FROM stock_correction_v1 WHERE slot=1").Scan(&prior); err != nil {
			t.Fatal(err)
		}
		exec("ALTER TABLE stock_correction_v1 DROP CONSTRAINT interrupt")
		got, err := run()
		if err != nil || json.Unmarshal([]byte(got), &result) != nil || result.CoverageStop {
			t.Fatal(err, got)
		}
		for _, e := range result.Evaluations {
			if e.Check == nil || e.Check.Results == nil || e.Check.Results.Deflated.Theories != 2 || len(e.Trials) != 4 {
				t.Fatal(e.Check, len(e.Trials))
			}
		}
		retry, err := run()
		var count int
		if err != nil || retry != got || hash() != before || conn.QueryRow(ctx, "SELECT count(*) FROM stock_correction_v1 WHERE slot<>1 OR payload_sha256=$1", prior).Scan(&count) != nil || count != 3 {
			t.Fatal("retry changed ledger", err)
		}

	}
	r.Checks[1].Inputs.Cash = "2000"
	if _, err := bind(); err == nil {
		t.Fatal("accepted changed cash")
	}
	r.Checks = r.Checks[:1]
	if _, err := bind(); err == nil {
		t.Fatal("accepted missing original")
	}
}
