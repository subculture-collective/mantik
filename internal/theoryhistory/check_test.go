package theoryhistory

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/library"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

const last = "2026-12-10"

var (
	started = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	readAt  = started.Add(-time.Minute)
)

// holdSpec always holds the stock: its score is a positive moving average.
func holdSpec(t *testing.T) (json.RawMessage, string) {
	t.Helper()
	return compile(t, spec.Definition{Name: "hold_test", Gross: 1, LongOnly: true, Cadence: "weekly", Score: &spec.Expr{Op: "mean", Window: 20, Args: []*spec.Expr{{Op: "field", Field: "close"}}}})
}

func compile(t *testing.T, def spec.Definition) (json.RawMessage, string) {
	t.Helper()
	compiled, err := spec.CompileFor(def, 1)
	if err != nil {
		t.Fatal(err)
	}
	id, err := compiled.Spec().ID()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	return raw, id
}

func testSet(t *testing.T, model string) theory.Summary {
	t.Helper()
	raw, id := holdSpec(t)
	at := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	return theory.Summary{ID: theory.SetID("TEST", at), Symbol: "TEST", NoteAt: at, RecordedAt: at.Add(time.Minute),
		Proposer: theory.Proposer{Provider: "claude", Model: model, PromptSHA256: strings.Repeat("e", 64)},
		Theories: []theory.Theory{{Number: 1, Spec: raw, Symbols: []string{"TEST"}, Reason: "It holds.", Evidence: []string{"P1"}, Status: theory.Kept, StrategyID: id, Name: "hold_test", Kind: "expression", Cadence: "weekly", Warmup: 20},
			{Number: 2, Spec: json.RawMessage(`{"name":"magic"}`), Symbols: []string{"TEST"}, Reason: "Magic.", Evidence: []string{"P1"}, Status: theory.Dropped, Dropped: "it does not compile"}}}
}

// sessions lists the exchange sessions from years before last to last.
func sessions(years int) []string {
	end, _ := time.Parse(time.DateOnly, last)
	out := []string{}
	for d := end.AddDate(-years, 0, 0); !d.After(end); d = d.AddDate(0, 0, 1) {
		if exchangecalendar.Session(d) {
			out = append(out, d.Format(time.DateOnly))
		}
	}
	return out
}

// bars draws a price that drifts by drift a session with a small wiggle.
// They carry a fetch time long after their session, as backfilled bars do.
func bars(days []string, drift float64) []storage.DailyBar {
	out := []storage.DailyBar{}
	price := func(i int) float64 { return 100 * math.Exp(drift*float64(i)+0.01*math.Sin(float64(i))) }
	for i, d := range days {
		open, close := price(i)*0.999, price(i)
		text := func(v float64) string { return strconv.FormatFloat(v, 'f', 4, 64) }
		out = append(out, storage.DailyBar{AssetID: "asset-test", Symbol: "TEST", Date: d, Open: text(open), High: text(max(open, close) * 1.01), Low: text(min(open, close) * 0.99), Close: text(close), VWAP: text((open + close) / 2),
			Volume: 1000000, TradeCount: 5000, PublishedAt: readAt.Add(-time.Hour), ObservedAt: readAt.Add(-time.Hour), AvailableAt: readAt.Add(-time.Hour), Revision: 1})
	}
	return out
}

// page is one terminal corporate-action response covering from to last.
func page(from string, records ...alpacarecord.CorporateActionRecord) alpacarecord.CorporateActionSnapshot {
	if records == nil {
		records = []alpacarecord.CorporateActionRecord{}
	}
	none := ""
	return alpacarecord.CorporateActionSnapshot{CaptureID: "page-" + from, Contract: alpacarecord.CorporateActionContract, Symbols: []string{"TEST"}, Start: from, End: last,
		NextPageToken: &none, PageState: "terminal_page_only", ReceivedAt: readAt.Add(-time.Minute), AvailableAt: readAt.Add(-time.Minute), Records: records}
}

func input(t *testing.T, model string, days []string, drift float64) Input {
	t.Helper()
	return Input{Set: testSet(t, model), Number: 1, Attempt: 1, Assets: []Asset{{Symbol: "TEST", AssetID: "asset-test"}}, Bars: map[string][]storage.DailyBar{"asset-test": bars(days, drift)},
		Pages: []alpacarecord.CorporateActionSnapshot{page(days[0])}, ReadAt: readAt, Last: last, Cash: DefaultCash, StartedAt: started, Requests: 3}
}

func check(t *testing.T, in Input) (theory.Check, *storage.Memory) {
	t.Helper()
	store := storage.NewMemory()
	c, err := Check(context.Background(), store, in, func() time.Time { return started.Add(time.Minute) })
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("%v: %+v", err, c)
	}
	return c, store
}

func TestRisingTheoryIsALead(t *testing.T) {
	in := input(t, "claude-sonnet-5-5", sessions(2), 0.001)
	in.Tallies = []theory.CheckTally{{SetID: "other", Number: 1, Sharpe: new(0.01)}, {SetID: "other", Number: 2}}
	c, store := check(t, in)
	if c.Status != theory.Lead || c.Score == nil || !strings.Contains(c.Reason, "nothing more") || !strings.Contains(c.Reason, "after the training cutoff it returned") {
		t.Fatalf("%s %s %v", c.Status, c.Reason, c.Score)
	}
	r, inputs := c.Results, c.Inputs
	if r.Base.Fills == 0 || r.Base.Sharpe == nil || r.Stress.Role != "stress" || r.Stress.SlippageBps != "20" || len(r.Neighbours) != 2 || r.Neighbours[0].Skipped != "" || r.Neighbours[1].Skipped != "" {
		t.Fatalf("runs %+v", r)
	}
	if len(inputs.Trials) != 4 || inputs.DataSHA256 == "" || inputs.Cutoff == nil || inputs.Cutoff.LastDay != "2026-06-30" || inputs.Account != "cash" || inputs.Requests != 3 {
		t.Fatalf("inputs %+v", inputs)
	}
	if a := inputs.Assets[0]; a.First != in.Bars["asset-test"][0].Date || a.Last != last || a.Bars != len(in.Bars["asset-test"]) || inputs.HistoryFrom != a.First || inputs.To != last {
		t.Fatalf("assets %+v", inputs)
	}
	// The window is read in sessions, the first decision after the warm-up.
	if inputs.Sessions != r.Base.Sessions || inputs.Sessions < MinSessions {
		t.Fatalf("sessions %d %d", inputs.Sessions, r.Base.Sessions)
	}
	if r.AfterCutoff.Sessions < AfterCutoffSessions || r.BeforeCutoff.To > "2026-06-30" || r.AfterCutoff.From <= "2026-06-30" || r.BeforeCutoff.Sessions+r.AfterCutoff.Sessions != r.Whole.Sessions {
		t.Fatalf("cutoff split %+v %+v", r.BeforeCutoff, r.AfterCutoff)
	}
	// Two years of bars less the warm-up span 2025 and 2026.
	if len(r.Years) != 2 || r.Years[0].Year != 2025 || r.Years[1].Year != 2026 || r.Years[0].Sessions+r.Years[1].Sessions != r.Whole.Sessions {
		t.Fatalf("years %+v", r.Years)
	}
	// n counts this theory and the two others; a tally without a Sharpe
	// still counts as a try.
	if r.Deflated.Theories != 3 || r.Deflated.Value == nil || *r.Deflated.Value != *c.Score || r.Deflated.TrialSharpeSD < 1/math.Sqrt(float64(r.Whole.Sessions)) {
		t.Fatalf("deflated %+v", r.Deflated)
	}
	// Every run is an unqualified historical trial in the check's family;
	// the stress run and neighbours name the base run as their parent.
	for i, id := range inputs.Trials {
		rec, err := store.StrategyTrial(context.Background(), id)
		if err != nil {
			t.Fatal(id, err)
		}
		if rec.Start.Family != Family || rec.Start.EvidenceClass != EvidenceClass || rec.Start.DataSHA256 != inputs.DataSHA256 || rec.Outcome == nil {
			t.Fatalf("trial %+v", rec)
		}
		if (i == 0) != (len(rec.Start.Parents) == 0) {
			t.Fatalf("parents of %s: %v", id, rec.Start.Parents)
		}
	}
	// The stored bars are not changed: the check copies them.
	if !in.Bars["asset-test"][0].AvailableAt.Equal(readAt.Add(-time.Hour)) {
		t.Fatal("the check rewrote a stored bar")
	}
	// The same data gives the same hash.
	again, _ := check(t, in)
	if again.Inputs.DataSHA256 != inputs.DataSHA256 {
		t.Fatal("the data hash changed")
	}
}

func TestLosingTheoryIsDropped(t *testing.T) {
	c, _ := check(t, input(t, "claude-sonnet-5-5", sessions(2), -0.001))
	if c.Status != theory.Dropped || !strings.HasPrefix(c.Reason, "it lost ") || c.Score != nil || c.DataDrop || c.Results == nil || c.Results.Stress.Role != "stress" || len(c.Results.Neighbours) != 2 {
		t.Fatalf("%s %s %+v", c.Status, c.Reason, c.Results)
	}
}

func TestUnknownCutoffCountsEverythingBefore(t *testing.T) {
	for _, model := range []string{"", "some-model"} {
		c, _ := check(t, input(t, model, sessions(2), 0.001))
		want := "cutoff unknown for " + model
		if model == "" {
			want = "cutoff unknown for the provider's default model"
		}
		if c.Status != theory.Lead || c.Inputs.Cutoff != nil || !strings.HasPrefix(c.Inputs.CutoffNote, want) || !strings.Contains(c.Reason, "cutoff is unknown") {
			t.Fatalf("%q: %s %s %s", model, c.Status, c.Reason, c.Inputs.CutoffNote)
		}
		if c.Results.AfterCutoff.Sessions != 0 || c.Results.BeforeCutoff.Sessions != c.Results.Whole.Sessions {
			t.Fatalf("%q: %+v", model, c.Results.AfterCutoff)
		}
	}
}

func TestDropsAndFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*Input)
		status string
		reason string
	}{
		"unlisted": {func(in *Input) { in.Assets[0].AssetID = "" }, theory.Dropped, "TEST is not an active, tradable US stock"},
		"short":    {func(in *Input) { in.Bars["asset-test"] = in.Bars["asset-test"][len(in.Bars["asset-test"])-100:] }, theory.Dropped, "sessions after the spec's 20-session warm-up; the check needs 126"},
		"undated dividend": {func(in *Input) {
			in.Pages = []alpacarecord.CorporateActionSnapshot{page(in.Bars["asset-test"][0].Date, alpacarecord.CorporateActionRecord{Kind: "cash_dividends", SourceID: "d",
				OriginalJSON: `{"id":"d","symbol":"TEST","rate":0.5,"ex_date":"2026-03-02"}`})}
		}, theory.Dropped, "TEST has a cash dividend on 2026-03-02 that the check cannot adjust for (dividend without pay date)"},
		"unreadable":   {func(in *Input) { in.Unreadable = "Alpaca answered 500" }, theory.Failed, "the check could not run: its data could not be read: Alpaca answered 500"},
		"no actions":   {func(in *Input) { in.Pages = nil }, theory.Failed, "do not cover every session"},
		"late actions": {func(in *Input) { in.ReadAt = readAt.Add(-time.Hour) }, theory.Failed, "do not cover every session"},
		"no bars":      {func(in *Input) { in.Bars = nil }, theory.Failed, "no stored bars for TEST"},
		"dropped":      {func(in *Input) { in.Number = 2 }, theory.Failed, "not a kept theory"},
		"wrong strategy": {func(in *Input) {
			in.Set.Theories = append([]theory.Theory(nil), in.Set.Theories...)
			in.Set.Theories[0].StrategyID = "strategy-other"
		}, theory.Failed, "compiles to another strategy"},
	} {
		t.Run(name, func(t *testing.T) {
			in := input(t, "claude-sonnet-5-5", sessions(2), 0.001)
			tc.change(&in)
			store := storage.NewMemory()
			c, err := Check(context.Background(), store, in, func() time.Time { return started })
			if err != nil {
				t.Fatal(err)
			}
			if c.Status != tc.status || !strings.Contains(c.Reason, tc.reason) || c.Score != nil {
				t.Fatalf("%s: %s", c.Status, c.Reason)
			}
			// Every drop here is for the theory's data, not its rule.
			if c.DataDrop != (tc.status == theory.Dropped) {
				t.Fatal("data drop", c.DataDrop)
			}
			if tc.status == theory.Failed && name != "dropped" {
				// A failed check before the base run started does not
				// count toward n.
				if c.BaseStarted() {
					t.Fatal("trials", c.Inputs.Trials)
				}
			}
			if name != "dropped" {
				if err := c.Validate(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestShortTargetIsDropped(t *testing.T) {
	in := input(t, "claude-sonnet-5-5", sessions(2), 0)
	// Below its moving average the score is negative: a short.
	raw, id := compile(t, spec.Definition{Name: "short_test", Gross: 1, Score: &spec.Expr{Op: "sub", Args: []*spec.Expr{{Op: "field", Field: "close"}, {Op: "mean", Window: 20, Args: []*spec.Expr{{Op: "field", Field: "close"}}}}}})
	in.Set.Theories = []theory.Theory{{Number: 1, Spec: raw, Symbols: []string{"TEST"}, Reason: "It shorts.", Evidence: []string{"P1"}, Status: theory.Kept, StrategyID: id, Name: "short_test", Kind: "expression", Cadence: "daily", Warmup: 20}}
	c, store := check(t, in)
	if c.Status != theory.Dropped || !strings.Contains(c.Reason, "short position") || c.Results != nil || len(c.Inputs.Trials) != 1 || c.DataDrop {
		t.Fatalf("%s %s %+v", c.Status, c.Reason, c.Inputs.Trials)
	}
	// The stopped run is in the registry, so it still counts as a try.
	if rec, err := store.StrategyTrial(context.Background(), c.Inputs.Trials[0]); err != nil || rec.Outcome == nil || rec.Outcome.Status != "failed" {
		t.Fatal(rec, err)
	}
}

func TestCheckStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Check(ctx, storage.NewMemory(), input(t, "claude-sonnet-5-5", sessions(2), 0.001), time.Now); err == nil {
		t.Fatal("a cancelled check returned a record")
	}
}

func TestOutcome(t *testing.T) {
	cutoff := &theory.Cutoff{Model: "m", LastDay: "2026-06-30"}
	good := theory.CheckResults{Base: theory.Run{NetReturn: "0.1"}, Stress: theory.Run{NetReturn: "0.05"}, AfterCutoff: theory.Period{Sessions: 100, NetReturn: "0.02"}}
	for name, tc := range map[string]struct {
		change func(*theory.CheckResults)
		cutoff *theory.Cutoff
		status string
		reason string
	}{
		"lead":             {func(*theory.CheckResults) {}, cutoff, theory.Lead, "after the training cutoff it returned 2.00%"},
		"flat":             {func(r *theory.CheckResults) { r.Base.NetReturn = "0" }, cutoff, theory.Dropped, "it lost 0.00% after costs"},
		"stress":           {func(r *theory.CheckResults) { r.Stress.NetReturn = "-0.01" }, cutoff, theory.Dropped, "at 20 basis points of slippage it returned -1.00%"},
		"after cutoff":     {func(r *theory.CheckResults) { r.AfterCutoff.NetReturn = "-0.02" }, cutoff, theory.Dropped, "after the proposer's training cutoff (2026-06-30) it returned -2.00% over 100 sessions"},
		"too few after":    {func(r *theory.CheckResults) { r.AfterCutoff = theory.Period{Sessions: 59, NetReturn: "-0.5"} }, cutoff, theory.Lead, "only 59 sessions come after"},
		"unknown cutoff":   {func(r *theory.CheckResults) { r.AfterCutoff = theory.Period{} }, nil, theory.Lead, "cutoff is unknown"},
		"unreadable money": {func(r *theory.CheckResults) { r.Base.NetReturn = "" }, cutoff, theory.Dropped, "it lost"},
	} {
		r := good
		tc.change(&r)
		status, reason, err := outcome(r, tc.cutoff, "1000")
		if err != nil || status != tc.status || !strings.Contains(reason, tc.reason) {
			t.Errorf("%s: %s %q %v", name, status, reason, err)
		}
	}
}

func TestDeflate(t *testing.T) {
	returns := make([]float64, 400)
	for i := range returns {
		returns[i] = 0.001 + 0.01*math.Sin(float64(i))
	}
	floor := 1 / math.Sqrt(400)
	// Alone, n is 1 and the spread is the chance floor.
	d := deflate(returns, "s", 1, nil, new(0.1))
	if d.Theories != 1 || d.TrialSharpeSD != floor || d.Value == nil || d.Observations != 400 {
		t.Fatalf("%+v", d)
	}
	// Retries of one theory count once, the latest Sharpe wins and this
	// theory's own earlier tallies are ignored.
	tallies := []theory.CheckTally{{SetID: "a", Number: 1, Sharpe: new(-1.0)}, {SetID: "a", Number: 1, Sharpe: new(1.0)}, {SetID: "a", Number: 1}, {SetID: "s", Number: 1, Sharpe: new(5.0)}, {SetID: "b", Number: 2, Sharpe: new(0.1)}}
	d = deflate(returns, "s", 1, tallies, new(0.1))
	mean := 0.4
	sd := math.Sqrt(((0.1-mean)*(0.1-mean) + (1-mean)*(1-mean) + (0.1-mean)*(0.1-mean)) / 2)
	if d.Theories != 3 || math.Abs(d.TrialSharpeSD-sd) > 1e-12 {
		t.Fatalf("%+v want sd %v", d, sd)
	}
	// More tries lower the score.
	many := []theory.CheckTally{}
	for i := range 50 {
		many = append(many, theory.CheckTally{SetID: "x" + strconv.Itoa(i), Number: 1, Sharpe: new(0.0)})
	}
	if lower := deflate(returns, "s", 1, many, new(0.1)); lower.Value == nil || *lower.Value >= *deflate(returns, "s", 1, nil, new(0.1)).Value {
		t.Fatalf("%+v", lower)
	}
	// Too few returns leave it unavailable.
	if d := deflate(returns[:1], "s", 1, nil, nil); d.Value != nil || d.Unavailable == "" {
		t.Fatalf("%+v", d)
	}
}

func TestNeighbours(t *testing.T) {
	expr := spec.Definition{Name: "e", Gross: 1, Score: &spec.Expr{Op: "sub", Args: []*spec.Expr{
		{Op: "mean", Window: 2, Args: []*spec.Expr{{Op: "field", Field: "close"}}},
		{Op: "lag", Window: 200, Args: []*spec.Expr{{Op: "return", Window: 1, Args: []*spec.Expr{{Op: "field", Field: "close"}}}}},
	}}}
	got := neighbours(expr)
	if len(got) != 2 || got[0].role != "half" || got[1].role != "double" {
		t.Fatalf("%+v", got)
	}
	windows := func(d spec.Definition) []int {
		return []int{d.Score.Args[0].Window, d.Score.Args[1].Window, d.Score.Args[1].Args[0].Window}
	}
	// Halved and doubled within each operator's range: mean at least 2,
	// lag and return at least 1, every window at most 252.
	if w := windows(got[0].def); w[0] != 2 || w[1] != 100 || w[2] != 1 {
		t.Fatalf("half %v", w)
	}
	if w := windows(got[1].def); w[0] != 4 || w[1] != 252 || w[2] != 2 {
		t.Fatalf("double %v", w)
	}
	// The theory's own spec is not changed.
	if w := windows(expr); w[0] != 2 || w[1] != 200 || w[2] != 1 {
		t.Fatalf("original %v", w)
	}
	cfg := library.Config{Kind: library.Momentum, Lookbacks: []int{1, 2, 200}, VolWindow: 63, Count: 5, Cadence: "monthly", Gross: .7, Turnover: .25}
	got = neighbours(spec.Definition{Name: "l", Library: &cfg})
	if l := got[0].def.Library; jsonOf(l.Lookbacks) != "[1,100]" || l.VolWindow != 31 {
		t.Fatalf("half %+v", l)
	}
	if l := got[1].def.Library; jsonOf(l.Lookbacks) != "[2,4,252]" || l.VolWindow != 126 {
		t.Fatalf("double %+v", l)
	}
	if jsonOf(cfg.Lookbacks) != "[1,2,200]" {
		t.Fatal("the theory's lookbacks changed")
	}
}

func jsonOf(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestHistoryMergerReceipt(t *testing.T) {
	days := sessions(2)
	in := input(t, "claude-sonnet-5-5", days, 0.001)
	in.Pages[0].Records = []alpacarecord.CorporateActionRecord{{Kind: "cash_mergers", SourceID: "m", OriginalJSON: `{"id":"m","acquirer_symbol":"TEST","acquiree_symbol":"ABC","effective_date":"` + days[1] + `","rate":14}`}}
	if c, _ := check(t, in); c.Status != theory.Dropped || !strings.Contains(c.Reason, "cash merger") {
		t.Fatal(c.Reason)
	}
	at, _ := time.Parse(time.DateOnly, days[0])
	in.Pages[0].AvailableAt, in.Pages[0].ReceivedAt = at, at
	if c, _ := check(t, in); c.Status != theory.Lead {
		t.Fatal(c.Reason)
	}
}
