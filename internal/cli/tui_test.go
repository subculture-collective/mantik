package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
	"git.subcult.tv/subculture-collective/mantik/internal/secfilings"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theoryrecord"
	"git.subcult.tv/subculture-collective/mantik/internal/workhealth"
)

func TestTUIAliasDispatch(t *testing.T) {
	var out, diag bytes.Buffer
	if err := Run(context.Background(), []string{"tui", "--help"}, &out, &diag); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diag.String(), "view") {
		t.Fatalf("tui --help lists no flags: %q", diag.String())
	}
	for _, name := range []string{"tui", "supervise"} {
		diag.Reset()
		if err := Run(context.Background(), []string{name, "--view", "unknown"}, &out, &diag); err == nil {
			t.Fatalf("%s --view unknown accepted", name)
		}
	}
}

func TestHelpListsEveryCommand(t *testing.T) {
	source, err := os.ReadFile("cli.go")
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{"help": true, "--help": true}
	for _, m := range helpCommand.FindAllStringSubmatch(commandHelp, -1) {
		listed[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`args\[0\] == "([^"]+)"`).FindAllSubmatch(source, -1) {
		if name := string(m[1]); !listed[name] {
			t.Errorf("the help does not list %s", name)
		}
	}
}

// testDays is n days of prices that end at last.
func testDays(n int, last float64) []alpaca.StockDay {
	out := []alpaca.StockDay{}
	for i := range n {
		v := last * (1 + float64(i-n+1)*0.001)
		out = append(out, alpaca.StockDay{Date: time.Date(2025, 1, 1+i, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), Open: v, High: v + 1, Low: v - 1, Close: v, Volume: 1000})
	}
	return out
}

func testStock(symbol string) service.MarketStock {
	return service.MarketStock{
		Symbol: symbol, Asset: alpaca.StockDescription{Symbol: symbol, Name: symbol + " Incorporated", Exchange: "TEST", Tradable: true},
		Quote: &alpaca.StockQuote{Symbol: symbol, Price: 101, PreviousClose: 100, Low: 99, High: 102}, Days: testDays(300, 100), Benchmark: testDays(300, 500),
		News:        []alpaca.StockNews{{ID: 1, At: time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC), Headline: "A headline about " + symbol, Source: "wire"}},
		Events:      []alpaca.StockEvent{{ID: "e", Kind: "cash_dividend", Date: "2025-05-01", Detail: "$0.25 a share"}},
		Unavailable: map[string]string{},
	}
}

// tuiService answers like a Mantik service that has some of everything.
func tuiService(t *testing.T, replace map[string]any) string {
	t.Helper()
	now := time.Now().UTC()
	symbols := []string{"TEST", "SPY", "QQQ"}
	quotes, closes := service.MarketQuotes{}, map[string][]float64{}
	for _, s := range symbols {
		quotes.Quotes = append(quotes.Quotes, alpaca.StockQuote{Symbol: s, Price: 101, PreviousClose: 100})
		for _, d := range testDays(300, 100) {
			closes[s] = append(closes[s], d.Close)
		}
	}
	policy := socialwatch.Policy{ID: "watch-someone", Provider: "bluesky", AccountID: "did:plc:someone", Symbols: []string{"TEST"}, Behavior: "research", MaxObservationDelaySeconds: 86400, Enabled: true}
	post := socialwatch.Original{Source: socialwatch.SourceRef{Provider: "bluesky", AccountID: "did:plc:someone", PostID: "at://did:plc:someone/app.bsky.feed.post/3abc"}, Kind: "post", OccurredAt: now, ObservedAt: now, Text: "what a day for $TEST", Symbols: []string{"TEST"}}
	answers := map[string]any{
		"/v1/broker-account": alpaca.PaperAccountStatus{AccountID: "account-1", Status: "ACTIVE", Equity: "100234.5", LastEquity: "100300", Cash: "99000", BuyingPower: "396000", MarketOpen: true, NextClose: now.Add(time.Hour),
			Positions: []alpaca.PaperHolding{{Symbol: "TEST", Qty: "0.5", CurrentPrice: "101", MarketValue: "50.5", UnrealizedPL: "-2"}},
			Orders:    []alpaca.PaperOrderStatus{{Symbol: "TEST", Side: "buy", Qty: "0.5", FilledQty: "0.5", FilledAvgPrice: "105", Status: "filled", SubmittedAt: now}}},
		"/v1/trading-records": storage.TradingRecords{
			Books:     []account.CappedConfig{{ID: "book-1", OpeningCash: "2000", DepositAmount: "500", EveryWeeks: 2, Type: account.Cash}},
			Gates:     []storage.GateListing{{ID: "gate-1", Family: "family-1", StrategyID: "strategy-1", Assets: []string{"TEST"}, Spec: json.RawMessage(`{"name":"test_strategy"}`), DeclaredAt: now}},
			Windows:   []forward.Record{{Declaration: forward.Declaration{ID: "window-1", WindowStart: now.Add(72 * time.Hour), WindowEnd: now.Add(900 * time.Hour), OutcomeDeadline: now.Add(1000 * time.Hour), EligibilityTTLSeconds: 900 * 3600, Rehearsal: true}}},
			Trials:    []storage.TrialListing{{Family: "family-1", Starts: 3, Last: now}},
			DailyBars: []storage.DailyBarListing{{Symbol: "TEST", Days: 300, First: "2025-01-01", Last: "2025-10-27"}},
			CashRates: []storage.CashRateListing{{Series: "RATE", Days: 10, Last: "2025-10-27", Percent: "4.2600"}},
		},
		"/v1/capped-books/book-1/owner-view": account.OwnerBookView{Config: account.CappedConfig{ID: "book-1", OpeningCash: "2000", DepositAmount: "500", EveryWeeks: 2}, Version: 7, AsOf: now, Cash: "1500", SettledCash: "1500", Equity: "2000", Positions: map[string]string{"TEST": "0.500000000"},
			Sleeves: []account.OwnerSleeveView{{Sleeve: allocation.Sleeve{ID: "sleeve-1", StrategyID: "strategy-1", Stage: "incubating"}}}},
		"/v1/operations": domain.OperationsSnapshot{Readiness: domain.ReadinessReport{Capabilities: map[string]domain.CapabilityReadiness{
			"daily_bars": {Ready: true, Status: "ready"}, "social_bluesky_intake": {Status: "degraded", Code: "connector_unavailable"}, "sec_copy_intake": {Status: "not_configured"},
		}}, Workers: map[string]domain.WorkerHealth{"daily_bars": {LastSuccessAt: now}}, BookWorkers: []domain.BookWorkerStatus{
			{Book: "book-1", Capability: "protective_monitoring", Readiness: domain.CapabilityReadiness{Status: "degraded", Code: "cycle_failed"}, Worker: domain.WorkerHealth{Capability: "protective_monitoring", WorkerID: "incubation-book-1", Book: "book-1", At: now, LastSuccessAt: now.Add(-time.Hour), ErrorCode: "cycle_failed"}},
		}},
		"/v1/social-history": socialwatch.Catalog{ReceiverID: "receiver-1", Watches: []socialwatch.WatchView{{Policy: socialwatch.PolicyRecord{Command: socialwatch.PolicyCommand{Policy: policy}, SHA256: "abc"}, ConnectorHandle: "someone.example.com", LastCheckedAt: now}},
			History: []socialwatch.Entry{{SHA256: "post-1", At: now, Capture: &socialwatch.CaptureRecord{Command: socialwatch.CaptureCommand{WatchID: "watch-someone"}, Source: post}}}},
		"/v1/social-research-dispatches": map[string]any{"records": []any{map[string]any{"at": now, "links": []any{map[string]any{"symbol": "TEST", "case_id": "case-1"}}}}},
		"/v1/sec-market-filings": service.SecMarketFilings{Configured: true, ThresholdCents: service.SecMarketPurchaseThresholdCents, MaxCasesPerDay: service.SecMarketMaxCasesPerDay, Filings: []secfilings.MarketFiling{
			{Accession: "0000999999-26-000002", Form: "4", AcceptedAt: now, ProcessedAt: now, IssuerCIK: "0000777777", IssuerName: "Test Corp", Symbol: "TEST", Owners: []secfilings.MarketOwner{{CIK: "0000888889", Name: "An Officer", Roles: []string{"officer"}, OfficerTitle: "Chief Executive Officer"}}, Sales: 2, Outcome: "sale_recorded"},
			{Accession: "0000999999-26-000001", Form: "4", AcceptedAt: now, ProcessedAt: now, IssuerCIK: "0000777777", IssuerName: "Test Corp", Symbol: "TEST", Owners: []secfilings.MarketOwner{{CIK: "0000888888", Name: "A Director", Roles: []string{"director"}}},
				PurchaseShares: 10000, PurchaseCents: 250_000_00, Outcome: "case_opened", Question: "A director bought $250K of TEST on the open market. What in the other evidence explains the purchase?", CaseID: "case-1"}}},
		"/v1/sec-market-research":   storage.SECMarketResearchCatalog{Capacity: storage.MaxSECMarketDispatches, Records: []domain.SECMarketResearchDispatch{{CaseID: "case-1", At: now, Command: domain.SECMarketResearchCommand{Symbol: "TEST"}}}},
		"/v1/market/quotes":         quotes,
		"/v1/market/daily-universe": service.DailyUniverse{Configured: true, Symbols: []string{"XLK"}},
		"/v1/market/closes": service.MarketCloses{Session: "2026-12-11", Stocks: []storage.LatestClose{
			{AssetID: "asset-test", Symbol: "TEST", Date: "2026-12-11", Close: "110", Volume: 2500000, PreviousDate: "2026-12-10", PreviousClose: "100"},
			{AssetID: "asset-zzz", Symbol: "ZZZ", Date: "2026-12-04", Close: "3.5", Volume: 900}}},
		"/v1/market/scan":                                testScan(now),
		"/v1/theories":                                   map[string]any{"sets": []theory.Summary{testTheorySet().Summarize()}},
		"/v1/theories/" + testTheorySet().ID:             testTheorySet(),
		"/v1/theory-checks":                              map[string]any{"checks": []theory.Check{testTheoryCheck()}},
		"/v1/theory-checks/" + testTheorySet().ID + "/1": testTheoryCheck(),
		"/v1/theory-records":                             service.TheoryRecords{Records: theoryrecord.Build([]theory.Set{testTheorySet()}, []theory.Check{testTheoryCheck()}, nil, nil)},
		"/v1/theory-outcomes":                            theoryrecord.Count(theoryrecord.Build([]theory.Set{testTheorySet()}, []theory.Check{testTheoryCheck()}, nil, nil), 1, false, now),
		"/v1/market/history":                             service.MarketHistory{Closes: closes},
		"/v1/market/stocks/TEST":                         testStock("TEST"),
		"/v1/market/stocks/SPY":                          testStock("SPY"),
		"/v1/cases":                                      map[string]any{"routing": []any{map[string]any{"id": "case-1", "status": "open", "owner": "someone", "updated_at": now}}},
		"/v1/exceptions":                                 domain.ExceptionPage{Items: []domain.OperationalException{{ID: "exception-1", Code: "worker_failed", Status: "open", At: now}}},
		"/v1/activity":                                   map[string]any{"through": 1, "items": []any{map[string]any{"sequence": 1, "event": map[string]any{"kind": "case.opened", "at": now, "case_id": "case-1"}}}},
		"/v1/library":                                    map[string]any{"methods": []any{map[string]any{"id": "method-1"}}},
		"/v1/paper-decisions":                            map[string]any{"records": []any{map[string]any{"id": "decision-1", "action": "enter", "at": now}}},
		"/v1/forward-trials":                             testForwardTrials(now),
		"/v1/forward-declarations/ftd-0123456789abcdef-20261214/eligibility": forward.Eligibility{EntryEligible: true, OutcomeOpen: true},
	}
	for path, v := range replace {
		answers[path] = v
	}
	s := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := answers[r.URL.Path]
		if v == nil {
			v = http.StatusNotFound
		}
		if handle, special := v.(http.HandlerFunc); special {
			handle(w, r)
			return
		}
		if status, refuse := v.(int); refuse {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"the test refuses"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(v)
	})))
	t.Cleanup(s.Close)
	return s.URL
}

// testTheorySet is one investigation of TEST with a kept and a dropped
// theory.
func testTheorySet() theory.Set {
	at := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	return theory.Set{ID: theory.SetID("TEST", at), Schema: theory.Schema, Symbol: "TEST", NoteAt: at, RecordedAt: at.Add(time.Minute),
		Proposer: theory.Proposer{Provider: "claude", Model: "claude-sonnet-5-5", PromptSHA256: strings.Repeat("e", 64)},
		Evidence: []theory.Fact{{ID: "P1", Kind: "price", At: "2026-12-10", Source: "Alpaca prices", Text: "Move: -6.0%"}},
		Theories: []theory.Theory{
			{Number: 1, Spec: json.RawMessage(`{"name":"test_fall","score":{"op":"field","field":"close"}}`), Symbols: []string{"TEST"}, Reason: "Big falls in TEST reverse within a week.",
				Evidence: []string{"P1"}, Status: theory.Kept, StrategyID: "strategy-test", Name: "test_fall", Kind: "expression", Cadence: "weekly", Warmup: 6},
			{Number: 2, Spec: json.RawMessage(`{"name":"magic"}`), Symbols: []string{"TEST"}, Reason: "Magic.", Evidence: []string{"P1"}, Status: theory.Dropped, Dropped: "its spec does not compile: unknown operator"},
		}}
}

// testTheoryCheck is a lead for testTheorySet's kept theory.
func testTheoryCheck() theory.Check {
	s := testTheorySet()
	at := s.RecordedAt.Add(time.Hour)
	cutoff, _ := theory.TrainingCutoff("claude-sonnet-5-5")
	return theory.Check{Schema: theory.CheckSchema, SetID: s.ID, Number: 1, Attempt: 1, Symbol: "TEST", StrategyID: "strategy-test", Name: "test_fall", Status: theory.Lead,
		Reason: "it returned 12.00% after costs and 9.00% at the stress cost", Score: new(0.62),
		Inputs: theory.CheckInputs{Assets: []theory.CheckAsset{{Symbol: "TEST", AssetID: "id-test", First: "2021-12-10", Last: "2026-12-10", Bars: 1256}}, From: "2022-01-10", To: "2026-12-10", Sessions: 1230, Warmup: 6, Cash: "1000", Account: "cash",
			Cutoff: &cutoff, CutoffNote: "claude-sonnet-5-5's training data ends 2026-06-30", DataSHA256: strings.Repeat("d", 64), Trials: []string{"tc-base", "tc-stress"}},
		Results: &theory.CheckResults{Base: theory.Run{Role: "base", Sessions: 1230, NetReturn: "0.12", Sharpe: new(0.031), MaxDrawdown: "0.08", Fills: 40, SlippageBps: "5"},
			Stress:     theory.Run{Role: "stress", Change: "20 basis points", Sessions: 1230, NetReturn: "0.09", Fills: 40, SlippageBps: "20"},
			Neighbours: []theory.Run{{Role: "half", Change: "every window halved", Skipped: "it does not compile: window"}},
			Years:      []theory.Year{{Year: 2025, Sessions: 250, NetReturn: "0.05"}},
			Whole:      theory.Period{From: "2022-01-10", To: "2026-12-10", Sessions: 1230, NetReturn: "0.12"}, BeforeCutoff: theory.Period{From: "2022-01-10", To: "2026-06-30", Sessions: 1115, NetReturn: "0.1"},
			AfterCutoff: theory.Period{From: "2026-07-01", To: "2026-12-10", Sessions: 115, NetReturn: "0.018"}, Deflated: theory.Deflated{Value: new(0.62), Theories: 4, TrialSharpeSD: 0.03}},
		StartedAt: at, CheckedAt: at.Add(time.Minute)}
}

// testScan has TEST as its one pick: it rose 14% on five times its volume.
func testScan(now time.Time) marketscan.Scan {
	ratio, average := 5.0, 100000.0
	r := marketscan.Row{AssetID: "id-test", Symbol: "TEST", Open: "100", Close: "114", PreviousClose: "100", MovePercent: 14, Volume: 500000, AverageVolume: &average, VolumeRatio: &ratio,
		Distributions: []marketscan.Distribution{{ExDate: "2026-12-10", Amount: "0.25", Symbol: "TEST"}}, Reason: "It rose 14.0% on 5.0 times its usual volume."}
	return marketscan.Scan{Version: marketscan.Version, SessionDate: "2026-12-10", ObservedAt: now, ReferenceObservedAt: now, Config: marketscan.DefaultConfig(),
		Counts: marketscan.Counts{Listed: 11000, Priced: 10500, Liquid: 5200, Ranked: 5100, ShareActions: 12, Distributions: 30}, Picks: []marketscan.Row{r}, Movers: []marketscan.Row{r}, Volume: []marketscan.Row{r}}
}

func testTUI(t *testing.T, base string) *tuiModel {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	m := newTUIModel(context.Background(), base, t.TempDir(), "", 100)
	m.rest, m.width, m.height = 0, 130, 40
	m.env.binary = "/bin/echo" // commands only print their arguments
	m.env.units = func(context.Context) ([]tuiUnit, error) {
		return []tuiUnit{{Unit: supervisorUnit, Active: "active", Sub: "running"}, {Unit: "mantik-qual-collect.timer", Active: "failed", Sub: "failed"}}, nil
	}
	m.env.safety = func(context.Context, tuiUnit) safetyResult { return safetyResult{current: true} }
	m.env.log = func(context.Context, tuiUnit) ([]string, error) { return []string{"the log says hello"}, nil }
	t.Cleanup(m.env.stopJobs)
	m.View()
	m.do(m.refresh(true))
	return m
}

// do runs a command and every command its message leads to.
func (m *tuiModel) do(cmd tea.Cmd) {
	for queue := []tea.Cmd{cmd}; len(queue) > 0; queue = queue[1:] {
		if queue[0] == nil {
			continue
		}
		switch msg := queue[0]().(type) {
		case nil, tuiTickMsg:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case tea.QuitMsg:
			m.notice = "quit"
		default:
			_, next := m.Update(msg)
			m.View()
			queue = append(queue, next)
		}
	}
}

// press types keys; a word that is not a key name is typed as text.
func (m *tuiModel) press(keys ...string) {
	named := map[string]tea.KeyType{"enter": tea.KeyEnter, "esc": tea.KeyEsc, "tab": tea.KeyTab, "up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight, "end": tea.KeyEnd}
	for _, k := range keys {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		if kind, ok := named[k]; ok {
			msg = tea.KeyMsg{Type: kind}
		}
		_, cmd := m.Update(msg)
		m.View()
		m.do(cmd)
	}
}

func (m *tuiModel) screen() string { return ansi.Strip(m.View()) }

func wantOnScreen(t *testing.T, m *tuiModel, want ...string) {
	t.Helper()
	text := m.screen()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("the screen lacks %q:\n%s", w, text)
		}
	}
}

func TestTUIEveryPageFitsTheScreen(t *testing.T) {
	for name, base := range map[string]string{"working": tuiService(t, nil), "unreachable": "http://127.0.0.1:1"} {
		t.Run(name, func(t *testing.T) {
			m := testTUI(t, base)
			for i, tab := range m.tabs {
				for j, s := range tab.sections {
					m.tab, m.current[i] = i, j
					m.do(m.refresh(true))
					if st := m.state(s); st.loading || name == "working" && st.err != nil && !strings.Contains(st.err.Error(), "the test refuses") {
						t.Errorf("%s/%s: %v", tab.id, s.id, st.err)
					}
					for _, size := range [][2]int{{60, 12}, {80, 24}, {130, 40}, {220, 70}} {
						m.width, m.height = size[0], size[1]
						for _, open := range []bool{false, true} {
							m.state(s).open = open
							lines := strings.Split(m.View(), "\n")
							if len(lines) != size[1] {
								t.Errorf("%s/%s at %v has %d lines", tab.id, s.id, size, len(lines))
							}
							for _, line := range lines {
								if w := ansi.StringWidth(line); w > size[0] {
									t.Errorf("%s/%s at %v has a line %d wide: %q", tab.id, s.id, size, w, ansi.Strip(line))
								}
							}
						}
					}
					m.state(s).open = false
				}
			}
		})
	}
}

func TestTUIHome(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	wantOnScreen(t, m, "$100,234.50", "-$65.50 (-0.07%)", "Paper book book-1", "Rehearsal window-1", "opens in 3 days", "what a day for $TEST", "TEST", "open until",
		"Bluesky posts is not working", "mantik-qual-collect.timer is failed", "checks pass")
	for _, demo := range []string{"demo-case", "fixture"} {
		if strings.Contains(m.screen(), demo) {
			t.Errorf("home shows the demo: %s", demo)
		}
	}

	for _, status := range []int{500, 502} {
		m = testTUI(t, tuiService(t, map[string]any{"/v1/broker-account": status}))
		wantOnScreen(t, m, "Cannot read the paper account", "the test refuses")
	}
	m = testTUI(t, tuiService(t, map[string]any{"/v1/trading-records": 500}))
	wantOnScreen(t, m, "Cannot read the paper books and trading windows")
	m = testTUI(t, tuiService(t, map[string]any{"/v1/broker-account": 404, "/v1/trading-records": 404}))
	wantOnScreen(t, m, "started without an Alpaca paper account")
	m = testTUI(t, "http://127.0.0.1:1")
	if n := strings.Count(m.screen(), "• The Mantik service cannot be reached"); n != 1 {
		t.Errorf("the unreachable service is reported %d times:\n%s", n, m.screen())
	}
	m = testTUI(t, tuiService(t, map[string]any{"/v1/operations": 401}))
	wantOnScreen(t, m, "MANTIK_API_TOKEN")
}

// A safety check that does not pass must never look healthy.
func TestTUIHomeSafety(t *testing.T) {
	load := func(replace map[string]any, safety safetyResult) *tuiModel {
		m := testTUI(t, tuiService(t, replace))
		m.env.safety = func(context.Context, tuiUnit) safetyResult { return safety }
		m.press("r")
		return m
	}
	const alarm = "safety check does not pass (the quotes are old)"
	old := safetyResult{text: "the quotes are old"}
	wantOnScreen(t, load(nil, old), alarm)
	wantOnScreen(t, load(map[string]any{"/v1/broker-account": 502}, old), alarm)
	m := load(map[string]any{"/v1/broker-account": alpaca.PaperAccountStatus{Status: "ACTIVE"}}, old)
	wantOnScreen(t, m, "waits for regular hours")
	if strings.Contains(m.screen(), alarm) {
		t.Error("an alarm while the market is closed")
	}
	m.env.units = func(context.Context) ([]tuiUnit, error) { return nil, errors.New("systemctl does not answer") }
	m.press("r")
	wantOnScreen(t, m, "Cannot read the background services. systemctl does not answer")
}

func TestReadSafety(t *testing.T) {
	now := time.Date(2025, 1, 6, 15, 0, 0, 0, time.UTC)
	event := func(code string, ready bool, at time.Time) string {
		var out bytes.Buffer
		if err := emit(&out, incubationSupervisionEvent{Kind: "safety", At: at, Health: &workhealth.Check{Ready: ready, Code: code, At: at}}); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	pass, begun := event("book_safety_workers_current", true, now), event("book_safety_cycle_in_progress", false, now)
	for name, c := range map[string]struct {
		log  string
		want string // empty when the check passes
	}{
		"passes":             {"half an object\n}\nStarted.\n" + begun + pass + "a warning\n" + begun, ""},
		"silent":             {"Started.\n", "not reported yet"},
		"checking":           {begun, "not reported yet"},
		"failing":            {pass + event("book_safety_cycle_failed", false, now), "book safety cycle failed"},
		"quotes went away":   {pass + event("independent_safety_quotes_unavailable", false, now.Add(-time.Hour)) + strings.Repeat("a warning\n", 500), "independent safety quotes unavailable"},
		"stopped reporting":  {event("book_safety_workers_current", true, now.Add(-6*time.Minute)), "its last report was 6m ago"},
		"another kind of it": {strings.ReplaceAll(pass, `"safety"`, `"cycle"`), "not reported yet"},
	} {
		got := readSafety(c.log, now)
		if got.current != (c.want == "") || !strings.Contains(got.text, c.want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := supervisorSafety(t.Context(), tuiUnit{Unit: supervisorUnit, Active: "inactive"}); got.current || got.text == "" {
		t.Error(got)
	}
}

func TestUnitDown(t *testing.T) {
	for _, c := range []struct {
		unit, active string
		down         bool
	}{{supervisorUnit, "active", false}, {supervisorUnit, "inactive", true}, {quotesUnit, "activating", true}, {collectorUnit, "inactive", false}, {collectorUnit, "failed", true}, {"mantik-qual-collect.timer", "inactive", true}} {
		if got := (tuiUnit{Unit: c.unit, Active: c.active}).down(); got != c.down {
			t.Error(c, got)
		}
	}
}

func TestTUIStocks(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	m.height = 90
	m.press("2")
	wantOnScreen(t, m, "Stock", "TEST", "101.00", "+1.00%", "TEST Incorporated", "One year of closes", "You hold", "what a day", "A headline about TEST")
	m.press("/", "spy")
	if text := m.screen(); strings.Contains(text, "TEST Incorporated") || !strings.Contains(text, "SPY Incorporated") {
		t.Errorf("the filter kept the wrong row:\n%s", text)
	}
	m.press("esc", "enter")
	if !m.state(m.section()).open {
		t.Error("enter did not open the stock")
	}
	m.press("esc", "w")
	if list, err := m.env.watchlist(); err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	m.press("w")
	if list, _ := m.env.watchlist(); len(list) != 0 {
		t.Fatal("the stock is still watched", list)
	}
	m.press("t")                                       // the theories tried on the stock
	if m.env.path != "/v1/theory-records/stocks/SPY" { // the row the filter left selected
		t.Errorf("t opened %q", m.env.path)
	}
	m.press("g", "nope", "enter") // a stock nobody has heard of
	wantOnScreen(t, m, "no stock has the symbol NOPE")
	m.press("g", "not a symbol!", "enter")
	wantOnScreen(t, m, "is not a stock symbol")
}

func TestTUITheories(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	m.width, m.height = 160, 90
	for i, tab := range m.tabs {
		for j, sec := range tab.sections {
			if sec.id == "theories" {
				m.tab, m.current[i] = i, j
			}
		}
	}
	m.do(m.refresh(true))
	wantOnScreen(t, m, "1 theory kept from 1 investigation", "kept", "test_fall (weekly)", "dropped", "its spec does not compi", "Big falls in TEST reverse",
		"Theory 1 from TEST: test_fall", "claude (claude-sonnet-5-5)", "Warm-up", "6 sessions", "SPEC", `"name": "test_fall"`, "EVIDENCE CITED", "P1 2026-12-10 Alpaca prices: Move: -6.0%",
		"lead 0.62", "HISTORY CHECK", "lead, score 0.620", "2022-01-10 to 2026-12-10, 1230 sessions after a 6-session", "base: +12.00% net over 1230 sessions, Sharpe 0.031", "worst drawdown 8.00%", "half (every window halved): skipped",
		"BASE RUN BY YEAR", "2025  +5.00% over 250 sessions", "After the cutoff, 2026-07-01 to 2026-12-10: +1.80%", "Deflated Sharpe 0.620, from 4 theories checked", "nothing more")
	// Without a check the kept theory waits.
	m = testTUI(t, tuiService(t, map[string]any{"/v1/theory-checks": map[string]any{"checks": []theory.Check{}}, "/v1/theory-checks/" + testTheorySet().ID + "/1": 404}))
	m.width, m.height = 160, 90
	for i, tab := range m.tabs {
		for j, sec := range tab.sections {
			if sec.id == "theories" {
				m.tab, m.current[i] = i, j
			}
		}
	}
	m.do(m.refresh(true))
	wantOnScreen(t, m, "waiting", "Waiting. The service checks one kept theory at a time")
	// A lead admitted to a forward trial whose outcome failed shows the whole
	// record.
	now := time.Now().UTC()
	trial := testForwardTrials(now).Trials[0]
	outcome := forwardtrial.Outcome{Schema: forwardtrial.OutcomeSchema, TrialID: trial.ID, BookID: trial.BookID, SetID: trial.SetID, Number: 1, Attempt: 1, StrategyID: trial.StrategyID, Status: "failed", Reason: "forward_only_alpha_failed", At: now}
	records := theoryrecord.Build([]theory.Set{testTheorySet()}, []theory.Check{testTheoryCheck()}, []forwardtrial.Trial{trial}, []forwardtrial.Outcome{outcome})
	m = testTUI(t, tuiService(t, map[string]any{"/v1/theory-records": service.TheoryRecords{Records: records}}))
	m.width, m.height = 160, 120
	for i, tab := range m.tabs {
		for j, sec := range tab.sections {
			if sec.id == "theories" {
				m.tab, m.current[i] = i, j
			}
		}
	}
	m.do(m.refresh(true))
	wantOnScreen(t, m, "trial failed", "RECORD", "Forward trial", "ft-0123456789abcdef on trial-book", "Outcome", "failed on "+now.Format("2006-01-02"), "Checks", "1 of 3 attempts", "dropped as a repeat")
	// The records list and a stock's action reach the records route.
	if !slices.ContainsFunc(recordLists, func(l [2]string) bool { return l[1] == "/v1/theory-records" }) {
		t.Error("the records list misses theory records")
	}
}

func TestTUITheoryOutcomes(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	m.width, m.height = 160, 60
	for i, tab := range m.tabs {
		for j, sec := range tab.sections {
			if sec.id == "theory-outcomes" {
				m.tab, m.current[i] = i, j
			}
		}
	}
	m.do(m.refresh(true))
	wantOnScreen(t, m, "From the latest 1 investigation: 2 theories proposed, 1 kept, 1 not kept", "forward evidence on paper", "all", "kept", "kind", "expression", "signal", "level", "cadence", "weekly",
		"Check dropped", "Trial passed", "No verdict: all three check")
}

func TestTUIMarketScan(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	m.height = 90
	m.tab, m.current[1] = 1, 1
	m.do(m.refresh(true))
	wantOnScreen(t, m, "Market scan", "Session 2026-12-10", "5200 passed the liquidity screen", "30 stocks had a distribution", "pick", "mover", "volume", "+14.00%", "5.0×", "It rose 14.0%", "TEST in the market scan", "Usual volume", "2026-12-10 $0.25")
	// Investigating a row asks the scan's question.
	m.press("i")
	wantOnScreen(t, m, "Investigate a stock", "What explains that?")
	m.press("enter")
	if got := m.lastRun(t); !strings.Contains(got, "investigate TEST") || !strings.Contains(got, "--question It rose 14.0% on 5.0 times its usual volume. What explains that?") {
		t.Errorf("started %q", got)
	}
	// Without a recorded scan the section says how to get one.
	m = testTUI(t, tuiService(t, map[string]any{"/v1/market/scan": 404}))
	m.tab, m.current[1] = 1, 1
	m.do(m.refresh(true))
	wantOnScreen(t, m, "No market scan yet", "--market-scan")
}

// The Stocks list has the stocks the service collects daily prices for, even
// though the market scan stored prices for thousands more.
func TestTUIStocksListsTheDailyUniverse(t *testing.T) {
	m := testTUI(t, tuiService(t, map[string]any{"/v1/trading-records": storage.TradingRecords{DailyBarStocks: 6000}}))
	m.height = 60
	m.press("2")
	wantOnScreen(t, m, "XLK", "TEST", "SPY", "QQQ")
}

func TestTUIAllStocks(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	m.width, m.height = 160, 60
	m.tab, m.current[1] = 1, 2
	m.do(m.refresh(true))
	wantOnScreen(t, m, "All stocks", "2 stocks with stored daily prices, to the session of 2026-12-11", "not adjusted for splits", "TEST", "110.00", "+10.00%", "2.5M", "ZZZ", "3.50", "2026-12-04")
	// A stock opens to its live view, and the stock actions act on it.
	m.press("/", "test", "esc", "enter")
	wantOnScreen(t, m, "TEST Incorporated")
	m.press("esc", "w")
	if list, err := m.env.watchlist(); err != nil || !slices.Equal(list, []string{"TEST"}) {
		t.Fatal(list, err)
	}
	// A failed read is shown in the section.
	m = testTUI(t, tuiService(t, map[string]any{"/v1/market/closes": 500}))
	m.tab, m.current[1] = 1, 2
	m.do(m.refresh(true))
	wantOnScreen(t, m, "the test refuses")
}

func TestTUIHealthListsBookWorkers(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	m.width, m.height = 160, 60
	m.tab, m.current[6] = 6, 0
	m.do(m.refresh(true))
	wantOnScreen(t, m, "Protective monitoring, b", "cycle failed")
	m.press("/", "book-1", "esc", "enter")
	wantOnScreen(t, m, "Protective monitoring, book-1", "incubation-book-1")
	// A failed cycle is expected while the market is closed, so it is greyed
	// then. A stopped or stale worker stays red at any hour.
	for _, c := range []struct {
		status string
		phase  exchangecalendar.Phase
		state  string
		tone   tone
	}{
		{"degraded", exchangecalendar.Regular, "degraded", toneBad},
		{"degraded", exchangecalendar.Closed, "market closed", toneDim},
		{"degraded", exchangecalendar.AfterHours, "market closed", toneDim},
		{"stopped", exchangecalendar.Closed, "stopped", toneBad},
		{"stale", exchangecalendar.Overnight, "stale", toneBad},
		{"ready", exchangecalendar.Closed, "working", toneGood},
	} {
		state, tn := bookWorkerState(domain.CapabilityReadiness{Ready: c.status == "ready", Status: c.status}, c.phase)
		if state != c.state || tn != c.tone {
			t.Fatal(c.status, c.phase, state, tn)
		}
	}
}

func TestTUIStocksWithoutPrices(t *testing.T) {
	m := testTUI(t, tuiService(t, map[string]any{"/v1/market/quotes": 502, "/v1/market/history": 502}))
	m.press("2")
	wantOnScreen(t, m, "Prices are missing", "TEST")
}

func (m *tuiModel) lastRun(t *testing.T) string {
	t.Helper()
	jobs := m.env.jobList()
	if len(jobs) == 0 {
		t.Fatalf("nothing was started:\n%s", m.screen())
	}
	lines, ended, err := jobs[len(jobs)-1].state()
	if ended.IsZero() || err != nil {
		t.Fatal(ended, err)
	}
	return strings.Join(lines, "\n")
}

func TestTUIInvestigates(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	m.press("2", "i")
	wantOnScreen(t, m, "Investigate a stock", "TEST", "not trading advice")
	m.press("what happened?", "enter", "enter")
	want := "investigate TEST --api-url " + m.env.base + " --writer claude --dir " + filepath.Join(m.env.dir, "investigations") + " --question what happened?"
	if got := m.lastRun(t); got != want {
		t.Errorf("started %q\n   want %q", got, want)
	}
	m.press("1", "i", "spy", "enter", "enter", "left", "enter")
	if got := m.lastRun(t); !strings.Contains(got, "investigate SPY") || !strings.Contains(got, "--writer none") || strings.Contains(got, "--question") {
		t.Errorf("started %q", got)
	}
	m.press("8", "right")
	wantOnScreen(t, m, "Investigating SPY", "done")
}

func TestTUIFollowsAccounts(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	m.press("b", "@someone.else.com", "enter", "enter")
	if got, want := m.lastRun(t), "bluesky-watch --api-url "+m.env.base+" --account someone.else.com --any-stock --resume"; got != want {
		t.Errorf("started %q, want %q", got, want)
	}
	m.press("b", "@someone.else.com", "enter", "$test, spy", "enter")
	if got, want := m.lastRun(t), "bluesky-watch --api-url "+m.env.base+" --account someone.else.com --symbols SPY,TEST --resume"; got != want {
		t.Errorf("started %q, want %q", got, want)
	}
	m.press("4", "e", ", qqq", "enter")
	if got := m.lastRun(t); !strings.HasSuffix(got, "--account did:plc:someone --symbols QQQ,TEST") {
		t.Errorf("started %q", got)
	}
	m.press("a", "y")
	if got := m.lastRun(t); !strings.HasSuffix(got, "--account did:plc:someone --any-stock") {
		t.Errorf("started %q", got)
	}
	m.press("p", "n")
	if n := len(m.env.jobList()); n != 4 {
		t.Fatal("a refused change was made", n)
	}
	m.press("p", "y")
	if got := m.lastRun(t); !strings.HasSuffix(got, "--account did:plc:someone --pause") {
		t.Errorf("started %q", got)
	}
}

func TestTUIShowsAnyStockWatches(t *testing.T) {
	policy := socialwatch.Policy{ID: "watch-someone", Provider: "bluesky", AccountID: "did:plc:someone", Symbols: []string{}, AnyStock: true, Behavior: "research", MaxObservationDelaySeconds: 86400, Enabled: true}
	m := testTUI(t, tuiService(t, map[string]any{"/v1/social-history": socialwatch.Catalog{ReceiverID: "receiver-1", Watches: []socialwatch.WatchView{{Policy: socialwatch.PolicyRecord{Command: socialwatch.PolicyCommand{Policy: policy}, SHA256: "abc"}, ConnectorHandle: "someone.example.com"}}, History: []socialwatch.Entry{}}}))
	m.press("4")
	wantOnScreen(t, m, "any stock", "Looks for")
	m.press("a")
	wantOnScreen(t, m, "already looks for any stock")
	if n := len(m.env.jobList()); n != 0 {
		t.Fatal("started a change that changes nothing", n)
	}
}

func TestTUIBookActionsNeedAYes(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	m.do(m.goTo("portfolio", "book"))
	wantOnScreen(t, m, "Paper book book-1", "strategy-1", "ready")
	m.press("x", "enter")
	wantOnScreen(t, m, "Retire a strategy strategy-1?", "This is permanent")
	m.press("q") // any key but y
	if len(m.env.jobList()) != 0 {
		t.Fatal("a strategy was retired without a yes")
	}
	m.press("p", "enter", "y")
	got := m.lastRun(t)
	for _, want := range []string{"book --api-url", "--id book-1", "--action pause_strategy", "--strategy-id strategy-1", "--expected-version 7", "--confirm "} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	m.env.setBook("book-2") // which has not loaded yet
	m.press("p")
	if m.overlay != nil {
		t.Fatal("an action on one book was offered for another")
	}
	m.env.setBook("book-1")
	m.press("c")
	wantOnScreen(t, m, "not halted")
	m.press("u")
	wantOnScreen(t, m, "No strategy in this book can be resumed")
}

func TestTUIPaletteAndCommands(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	m.press(":", "problems", "enter")
	if m.section().id != "problems" {
		t.Errorf("the palette opened %s", m.section().id)
	}
	m.press("x")
	if got := m.lastRun(t); !strings.Contains(got, "recover --api-url "+m.env.base+" --exception exception-1 --operation recheck") {
		t.Errorf("started %q", got)
	}
	m.press(":", "mantik version", "enter", "--format 'two words'", "enter")
	if got := m.lastRun(t); got != "version --format two words" {
		t.Errorf("started %q", got)
	}
	if m.section().id != "jobs" {
		t.Errorf("the output is not shown but %s", m.section().id)
	}
	jobs := len(m.env.jobList())
	m.press(":", "mantik incubation", "enter", "--action run", "enter")
	wantOnScreen(t, m, "Run mantik incubation?", "paper account")
	m.press("esc", ":", "mantik incubation", "enter", "--action show", "enter")
	if got := m.lastRun(t); got != "incubation --action show" || len(m.env.jobList()) != jobs+1 {
		t.Errorf("started %q", got)
	}
	m.press(":", "zzzz", "esc", "9", "enter") // the first list of records
	if m.section().id != "list" || m.env.path != "/v1/trading-records" {
		t.Error(m.section().id, m.env.path)
	}
}

func TestTUIServiceActions(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	m.do(m.goTo("system", "services"))
	wantOnScreen(t, m, "mantik-supervisor.service", "the log says hello")
	m.press("x")
	wantOnScreen(t, m, "Stop mantik-supervisor.service?", "nothing sells them")
	m.press("esc")
	if len(m.env.jobList()) != 0 {
		t.Fatal("the supervisor was stopped without a yes")
	}
}

func TestTUIQuitAsksWhileSomethingRuns(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	m.press("q")
	if m.notice != "quit" {
		t.Error("q did not quit")
	}
	m.notice = ""
	done := m.startJob("Sleeping", nil, "/bin/sleep", "60")
	m.press("q")
	wantOnScreen(t, m, "Stop and quit?")
	m.press("y")
	if m.notice != "quit" {
		t.Error("y did not quit")
	}
	m.do(done)
	if _, ended, err := m.env.jobList()[0].state(); ended.IsZero() || err == nil || err.Error() != "stopped" {
		t.Error(ended, err)
	}
}

func TestTUIMouse(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	click := func(x, y int) {
		_, cmd := m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
		m.View()
		m.do(cmd)
	}
	line := strings.Split(m.screen(), "\n")[0]
	click(strings.Index(line, "Stocks"), 0)
	if m.tabs[m.tab].id != "stocks" {
		t.Fatal("clicking a tab opened", m.tabs[m.tab].id)
	}
	first := m.state(m.section()).key
	for y, line := range strings.Split(m.screen(), "\n") {
		if strings.HasPrefix(line, " SPY") {
			click(2, y)
		}
	}
	if key := m.state(m.section()).key; key != "SPY" || key == first {
		t.Error("clicking a row selected", key)
	}
}

func TestSplitArguments(t *testing.T) {
	for in, want := range map[string][]string{"": nil, "  --a  b ": {"--a", "b"}, `--q 'two words' "x"y ""`: {"--q", "two words", "xy", ""}} {
		if got, err := splitArguments(in); err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	if _, err := splitArguments(`--q "open`); err == nil {
		t.Error("an open quote is accepted")
	}
}

func TestReadEnvFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings")
	if err := os.WriteFile(path, []byte("# note\nA_NAME=value\nB='quoted value'\nnot a setting\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := readEnvFile(path); err != nil || !slices.Equal(got, []string{"A_NAME=value", "B=quoted value"}) {
		t.Fatal(got, err)
	}
	if err := os.WriteFile(path, []byte("hidden words\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readEnvFile(path); err == nil || strings.Contains(err.Error(), "hidden") {
		t.Fatal(err)
	}
}

func TestInstallToken(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("MANTIK_PORT=40881\nMANTIK_API_TOKEN=fixture-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for base, want := range map[string]string{"http://127.0.0.1:40881": "fixture-token", "http://localhost:40881": "fixture-token", "http://127.0.0.1:40880": "", "http://example.com:40881": ""} {
		if got := installToken(base, dir); got != want {
			t.Errorf("%s: %q", base, got)
		}
	}
	if got := installToken("http://127.0.0.1:40880", t.TempDir()); got != "" {
		t.Error("a token without an install")
	}
}

func TestDecodeOrderedRecords(t *testing.T) {
	v, err := decodeOrdered([]byte(`{"z":1,"a":{"b":[{"c":"deep"}]},"at":"2025-01-02T03:04:05Z"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := jsonPath(v, "a.b.0.c"); got != "deep" {
		t.Error(got)
	}
	if got := jsonPath(v, "a.b.7.c"); got != nil {
		t.Error(got)
	}
	text := ansi.Strip(strings.Join(recordLines(v, 60), "\n"))
	if strings.Index(text, "z ") > strings.Index(text, "deep") || !strings.Contains(text, "2025") {
		t.Error(text)
	}
	if _, err := decodeOrdered([]byte(strings.Repeat("[", 100))); err == nil {
		t.Error("a bottomless record was read")
	}
}

func TestColumnWidthsFit(t *testing.T) {
	columns := []tuiColumn{{title: "a", width: 10}, {title: "b"}, {title: "c", width: 30, optional: true}, {title: "d", width: 12}}
	for _, width := range []int{45, 60, 80, 200} {
		total := -columnGap
		for _, w := range columnWidths(columns, width) {
			if w > 0 {
				total += w + columnGap
			}
		}
		if total != width {
			t.Errorf("at %d the columns take %d", width, total)
		}
	}
}

func TestSortRowsKeepsUnknownNumbersLast(t *testing.T) {
	rows := []tuiRow{{key: "b", cells: []tuiCell{numCell("2", 2)}}, {key: "none", cells: []tuiCell{{text: "—"}}}, {key: "a", cells: []tuiCell{numCell("10", 10)}}}
	for _, descending := range []bool{false, true} {
		sortRows(rows, 0, descending)
		if rows[2].key != "none" || (rows[0].key == "a") != descending {
			t.Error(descending, rows[0].key, rows[1].key, rows[2].key)
		}
	}
}

func TestReadableErrors(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{{errors.New("cannot reach Mantik service"), "cannot be reached"}, {&httpFailure{Status: 401}, "MANTIK_API_TOKEN"}, {&httpFailure{Status: 404}, "older version"}, {&httpFailure{Status: 422, Message: "a reason"}, "a reason"}, {&httpFailure{Status: 500}, "500"}} {
		if got := readable(c.err).Error(); !strings.Contains(got, c.want) {
			t.Errorf("%v: %s", c.err, got)
		}
	}
	if err := fmt.Errorf("wrapped: %w", readable(&httpFailure{Status: 404})); !isStatus(err, 404) {
		t.Error("the status is lost")
	}
}

func TestTUIShowsInsiderFilings(t *testing.T) {
	m := testTUI(t, tuiService(t, nil))
	var section *tuiSection
	for i, tab := range m.tabs {
		for j, s := range tab.sections {
			if s.id == "insider" {
				m.tab, m.current[i], section = i, j, s
			}
		}
	}
	m.do(m.refresh(true))
	wantOnScreen(t, m, "started research")
	wantOnScreen(t, m, "$250K")
	wantOnScreen(t, m, "1 of 256 cases used")
	m.state(section).open = true
	wantOnScreen(t, m, "A director bought $250K of TEST")
}

// A finished insider-filing case that has left the working list is still shown,
// with the filing's accession and document hash.
func TestTUIShowsArchivedInsiderCases(t *testing.T) {
	now := time.Now().UTC()
	cmd := domain.SECMarketResearchCommand{SignalID: storage.SECMarketSignalID("0000999999-26-000007"), Accession: "0000999999-26-000007", IssuerCIK: "0000777777", Symbol: "OLD", PurchaseCents: 125_000_00,
		Question: "A director bought $125K of OLD on the open market. What in the other evidence explains the purchase?", AcceptedAt: now.Add(-72 * time.Hour), DocumentSHA256: strings.Repeat("ab", 32)}
	finished := storage.ArchivedSECMarketCase{Sequence: 1, ArchivedAt: now, Dispatch: domain.SECMarketResearchDispatch{Command: cmd, At: now.Add(-71 * time.Hour), CaseID: "case-old"}, Case: domain.RoutingCase{ID: "case-old", Status: "closed", UpdatedAt: now.Add(-70 * time.Hour)}}
	m := testTUI(t, tuiService(t, map[string]any{
		"/v1/sec-market-research":         storage.SECMarketResearchCatalog{Capacity: storage.MaxSECMarketDispatches, Archived: 1},
		"/v1/sec-market-research/archive": storage.SECMarketArchivePage{Archived: 1, Cases: []storage.ArchivedSECMarketCase{finished}},
	}))
	var section *tuiSection
	for i, tab := range m.tabs {
		for j, s := range tab.sections {
			if s.id == "insider" {
				m.tab, m.current[i], section = i, j, s
			}
		}
	}
	m.do(m.refresh(true))
	wantOnScreen(t, m, "0 of 256 cases used. 1 finished and", "archived.", "research finished", "OLD")
	lines := strings.Join(archivedInsiderLines(finished, 100), "\n")
	for _, want := range []string{"A director bought $125K of OLD", cmd.Accession, cmd.DocumentSHA256, "case-old", "Archived"} {
		if !strings.Contains(lines, want) {
			t.Errorf("the case detail lacks %q:\n%s", want, lines)
		}
	}
	_ = section
}

// testForwardTrials is one running trial with a holding, and its admission run.
func testForwardTrials(now time.Time) service.ForwardTrialListing {
	score := 0.91
	trial := forwardtrial.Trial{Schema: forwardtrial.TrialSchema, ID: "ft-0123456789abcdef", RunID: "ftr-2026-12-11-abcdef", BookID: "trial-book", SetID: testTheorySet().ID, Number: 1, Attempt: 1,
		Symbol: "TEST", StrategyID: "strategy-" + strings.Repeat("a", 64), Name: "weekly_trend_with_a_long_name", Symbols: []string{"TEST", "SPY"}, Score: &score,
		Family: "forward-trial-0123456789abcdef", SleeveID: "trial-0123456789abcdef", GateID: "ftg-0123456789abcdef", DeclarationID: "ftd-0123456789abcdef-20261214", PlanID: "ftp-0123456789abcdef-20261214",
		WindowStart: now.Add(-48 * time.Hour), WindowEnd: now.Add(180 * 24 * time.Hour), OutcomeDeadline: now.Add(270 * 24 * time.Hour), AdmittedAt: now.Add(-49 * time.Hour)}
	decision := forwardtrial.Decision{SetID: trial.SetID, Number: 1, Attempt: 1, StrategyID: trial.StrategyID, Symbols: trial.Symbols, Score: &score, Status: forwardtrial.Admitted, Reason: forwardtrial.ReasonAdmitted, TrialID: trial.ID}
	skip := forwardtrial.Decision{SetID: trial.SetID, Number: 2, Attempt: 1, StrategyID: "strategy-" + strings.Repeat("b", 64), Symbols: []string{"QQQ"}, Status: forwardtrial.Skipped, Reason: forwardtrial.ReasonSymbols}
	run := forwardtrial.Run{Schema: forwardtrial.RunSchema, ID: trial.RunID, BookID: "trial-book", At: trial.AdmittedAt, WindowStart: trial.WindowStart, CalendarSHA256: strings.Repeat("c", 64), Leads: 2, Running: 1, Symbols: []string{"SPY", "TEST"}, Decisions: []forwardtrial.Decision{decision, skip}}
	record := account.SleeveRecord{Cycles: 2, FirstCycle: now.Add(-47 * time.Hour), LastCycle: now.Add(-23 * time.Hour), Orders: 2, Fills: 2, Holdings: map[string]string{"TEST": "4.000000000", "SPY": "1.500000000"},
		Target: &allocation.TargetDecision{Targets: []allocation.WeightTarget{{Asset: "TEST", Weight: "0.5"}, {Asset: "SPY", Weight: "0.5"}}}, Allocation: &allocation.SleeveAllocation{SleeveID: trial.SleeveID, Budget: "1000", Status: "funded"}}
	return service.ForwardTrialListing{Trials: []forwardtrial.Trial{trial}, Runs: []forwardtrial.Run{run}, Decisions: []forwardtrial.Decision{decision, skip},
		Books: map[string]service.ForwardTrialBook{"trial-book": {Sleeves: map[string]account.SleeveRecord{trial.SleeveID: record}, ObservedAt: now}}}
}

func TestTUIForwardTrialsShowPromotion(t *testing.T) {
	now := time.Now().UTC()
	listing := testForwardTrials(now)
	book := listing.Books["trial-book"]
	book.Standings = map[string]service.TrialStanding{listing.Trials[0].SleeveID: {Status: "passed", Reason: "forward_only_alpha_passed", At: now.Add(-time.Hour),
		AlphaT: "2.910", CriticalT: "2.394", ProgrammeTotal: 3, Promotion: "promoted", Review: "hold: within_budget", ReviewedAt: now.Add(-30 * time.Minute)}}
	listing.Books["trial-book"] = book
	m := testTUI(t, tuiService(t, map[string]any{"/v1/forward-trials": listing}))
	m.width, m.height = 160, 90
	for i, tab := range m.tabs {
		for j, sec := range tab.sections {
			if sec.id == "forward-trials" {
				m.tab, m.current[i] = i, j
			}
		}
	}
	m.do(m.refresh(true))
	wantOnScreen(t, m, "qualified", "Assessment", "passed (forward_only_alpha_passed)", "Forward t", "2.910, needed 2.394 with 3 trials in the programme",
		"promoted to a qualified sleeve on the trial book", "hold: within_budget", "forward evidence on paper")
}
