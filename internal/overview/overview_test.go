package overview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
	"git.subcult.tv/subculture-collective/mantik/internal/risk"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategyidentity"
)

var testNow = time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)

// statusError is a failed answer from the service.
type statusError struct {
	status int
	text   string
}

func (e statusError) Error() string   { return e.text }
func (e statusError) HTTPStatus() int { return e.status }

// fake is a Source with answers for each path and for the host.
type fake struct {
	mu       sync.Mutex
	answers  map[string]any // a path without its query to a value, or to an error
	units    []hostinfo.Unit
	unitsErr error
	safety   Safety
	notes    []hostinfo.Investigation
	notesErr error
	watch    []string
	cycles   []service.QualCycleRecord
	disk     hostinfo.Disk
	diskOK   bool
	asked    map[string]int
}

func (f *fake) Get(_ context.Context, path string, out any, _ time.Duration) error {
	key, _, _ := strings.Cut(path, "?")
	f.mu.Lock()
	f.asked[key]++
	f.mu.Unlock()
	v, ok := f.answers[key]
	if !ok {
		return statusError{404, "The running Mantik service does not offer this."}
	}
	if err, isErr := v.(error); isErr {
		return err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func (f *fake) Units(context.Context) ([]hostinfo.Unit, error)    { return f.units, f.unitsErr }
func (f *fake) Safety(context.Context, hostinfo.Unit) Safety      { return f.safety }
func (f *fake) Investigations() ([]hostinfo.Investigation, error) { return f.notes, f.notesErr }
func (f *fake) Watchlist() ([]string, error)                      { return f.watch, nil }
func (f *fake) Cycles() ([]service.QualCycleRecord, error)        { return f.cycles, nil }
func (f *fake) Disk() (hostinfo.Disk, bool)                       { return f.disk, f.diskOK }

// healthy is a service and a host where nothing needs attention.
func healthy() *fake {
	policy := socialwatch.Policy{ID: "watch-someone", Provider: "bluesky", AccountID: "did:plc:someone", Enabled: true}
	post := socialwatch.Original{Source: socialwatch.SourceRef{AccountID: "did:plc:someone"}, Kind: "post", OccurredAt: testNow, Text: "what a day for $TEST"}
	return &fake{
		asked: map[string]int{},
		answers: map[string]any{
			"/v1/broker-account": alpaca.PaperAccountStatus{Status: "ACTIVE", Equity: "1010", LastEquity: "1000", MarketOpen: true, Positions: []alpaca.PaperHolding{{Symbol: "TEST"}}},
			"/v1/trading-records": storage.TradingRecords{
				Books:     []account.CappedConfig{{ID: "book-1"}, {ID: "book-2"}},
				DailyBars: []storage.DailyBarListing{{Symbol: "TEST", Last: "2026-12-11"}}, DailyBarStocks: 90,
				CashRates: []storage.CashRateListing{{Last: "2026-12-11", Percent: "4.2600"}},
			},
			"/v1/capped-books/book-1/owner-view": account.OwnerBookView{Config: account.CappedConfig{ID: "book-1"}, Equity: "2000"},
			"/v1/capped-books/book-2/owner-view": account.OwnerBookView{Config: account.CappedConfig{ID: "book-2"}, Equity: "3000"},
			"/v1/operations": domain.OperationsSnapshot{Readiness: domain.ReadinessReport{Capabilities: map[string]domain.CapabilityReadiness{
				"daily_bars": {Ready: true, Status: "ready"}, "sec_copy_intake": {Status: "not_configured"},
			}}},
			"/v1/social-history": socialwatch.Catalog{
				Watches: []socialwatch.WatchView{{Policy: socialwatch.PolicyRecord{Command: socialwatch.PolicyCommand{Policy: policy}}, ConnectorHandle: "someone.example.com"}},
				History: []socialwatch.Entry{{Capture: &socialwatch.CaptureRecord{Source: post}}},
			},
			"/v1/social-research-dispatches": map[string]any{"records": []any{}},
			"/v1/sec-market-research":        storage.SECMarketResearchCatalog{Capacity: 100},
			"/v1/market/daily-universe":      service.DailyUniverse{Symbols: []string{"XLK"}},
			"/v1/market/quotes": service.MarketQuotes{Quotes: []alpaca.StockQuote{
				{Symbol: "SPY", Price: 200, PreviousClose: 100}, {Symbol: "TEST", Price: 50, PreviousClose: 100}, {Symbol: "XLK", Price: 50},
			}},
		},
		units:  []hostinfo.Unit{{Unit: hostinfo.SupervisorUnit, Active: "active", Sub: "running"}},
		safety: Safety{Current: true},
		watch:  []string{"TEST"},
		disk:   hostinfo.Disk{Free: 500, Total: 1000}, diskOK: true,
	}
}

func gather(f *fake, opt Options) Overview {
	opt.Now = func() time.Time { return testNow }
	return Gather(context.Background(), f, opt)
}

// find returns the first item whose text holds the words.
func find(o Overview, text string) (Item, bool) {
	for _, a := range o.Attention {
		if strings.Contains(a.Text, text) {
			return a, true
		}
	}
	return Item{}, false
}

func TestGatherHealthy(t *testing.T) {
	o := gather(healthy(), Options{})
	if len(o.Attention) != 0 || len(o.Failed) != 0 {
		t.Fatalf("a healthy host needs attention: %+v, failed %+v", o.Attention, o.Failed)
	}
	if !o.At.Equal(testNow) {
		t.Errorf("at %v is not the clock %v", o.At, testNow)
	}
	if !o.Account.Configured || o.Account.Status.Equity != "1010" {
		t.Errorf("account %+v", o.Account)
	}
	if o.BookID != "book-1" || o.Book == nil || o.Book.State != "ready" || o.Book.Tone != Good || len(o.Books) != 2 {
		t.Errorf("book %q %+v of %v", o.BookID, o.Book, o.Books)
	}
	if !o.Safety.Current || len(o.Services) != 1 {
		t.Errorf("safety %+v, services %v", o.Safety, o.Services)
	}
	if o.Posts == nil || o.Posts.Following != 1 || len(o.Posts.Latest) != 1 || o.Posts.Latest[0].Account != "someone.example.com" || o.Posts.Latest[0].Text != "what a day for $TEST" {
		t.Errorf("posts %+v", o.Posts)
	}
	if o.Data == nil || o.Data.Prices == nil || o.Data.Prices.Stocks != 90 || o.Data.Prices.Last != "2026-12-11" || len(o.Data.CashRates) != 1 || len(o.Data.Feeds) != len(FeedNames) {
		t.Errorf("data %+v", o.Data)
	}
	if o.Data.Feeds[0] != (Feed{ID: "daily_bars", Label: "Daily stock prices", State: "up to date", Tone: Good}) || o.Data.Feeds[2].State != "off" {
		t.Errorf("feeds %+v", o.Data.Feeds)
	}
}

func TestGatherMarkets(t *testing.T) {
	f := healthy()
	o := gather(f, Options{Extra: []string{"XLK", "not a stock"}})
	var names []string
	for _, q := range o.Markets.Quotes {
		names = append(names, q.Symbol)
	}
	if got := strings.Join(names, ","); got != "SPY,TEST" { // QQQ has no quote
		t.Errorf("quotes %s", got)
	}
	// XLK has no previous close, so it has no move and is no mover.
	if len(o.Markets.Movers) != 2 || o.Markets.Movers[0].Symbol != "SPY" || *o.Markets.Movers[0].Move != 100 || o.Markets.Movers[1].Symbol != "TEST" || *o.Markets.Movers[1].Move != -50 {
		t.Errorf("movers %+v", o.Markets.Movers)
	}
	if raw, err := json.Marshal(o.Markets); err != nil || !strings.Contains(string(raw), `"symbol":"SPY","price":200,"move":100`) {
		t.Errorf("%s %v", raw, err)
	}
	if n := f.asked["/v1/broker-account"]; n != 1 {
		t.Errorf("the account was read %d times", n)
	}
}

func TestGatherChoosesTheBook(t *testing.T) {
	o := gather(healthy(), Options{Book: "book-2"})
	if o.BookID != "book-2" || o.Book == nil || o.Book.View.Config.ID != "book-2" {
		t.Errorf("book %q %+v", o.BookID, o.Book)
	}
}

// Every alert Home raises, with its tone and where to look.
func TestGatherAttentionRules(t *testing.T) {
	// Four fifths of the room is the point where Home warns.
	nearlyFull := make([]socialwatch.Entry, (socialwatch.MaxEntries*4+4)/5)
	for _, c := range []struct {
		name   string
		change func(*fake)
		text   string
		tone   Tone
		where  Place
	}{
		{"the account cannot be read", func(f *fake) {
			f.answers["/v1/broker-account"] = statusError{502, "the test refuses"}
		}, "Cannot read the paper account. the test refuses", Bad, Place{}},
		{"alpaca blocked trading", func(f *fake) {
			f.answers["/v1/broker-account"] = alpaca.PaperAccountStatus{Status: "ACTIVE", Blocked: true}
		}, "Alpaca has blocked trading in the paper account.", Bad, Place{}},
		{"the book is halted", func(f *fake) {
			f.answers["/v1/capped-books/book-1/owner-view"] = account.OwnerBookView{Halted: true}
		}, "The paper book book-1 is halted.", Bad, Place{"Portfolio", "Paper book"}},
		{"the book's kill switch is on", func(f *fake) {
			f.answers["/v1/capped-books/book-1/owner-view"] = account.OwnerBookView{Risk: risk.State{Kill: true}}
		}, "The paper book book-1 is stopped by its kill switch.", Bad, Place{"Portfolio", "Paper book"}},
		{"the book is paused", func(f *fake) {
			f.answers["/v1/capped-books/book-1/owner-view"] = account.OwnerBookView{Risk: risk.State{Paused: true, PauseReason: "drawdown_limit"}}
		}, "The paper book book-1 is paused (drawdown limit).", Warn, Place{"Portfolio", "Paper book"}},
		{"the book may only reduce", func(f *fake) {
			f.answers["/v1/capped-books/book-1/owner-view"] = account.OwnerBookView{Risk: risk.State{ReduceOnly: true}}
		}, "The paper book book-1 is only allowed to reduce its holdings.", Warn, Place{"Portfolio", "Paper book"}},
		{"a problem is open", func(f *fake) {
			f.answers["/v1/operations"] = domain.OperationsSnapshot{Exceptions: []domain.OperationalException{{Status: "open"}, {Status: "open"}, {Status: "closed"}}}
		}, "2 problems still open.", Bad, Place{"System", "Problems"}},
		{"a capability does not work", func(f *fake) {
			f.answers["/v1/operations"] = domain.OperationsSnapshot{Readiness: domain.ReadinessReport{Capabilities: map[string]domain.CapabilityReadiness{
				"social_bluesky_intake": {Status: "degraded", Code: "connector_unavailable"}, "market_scan": {Status: "not_configured"},
			}}}
		}, "Bluesky posts is not working (connector unavailable).", Warn, Place{"System", "Health"}},
		{"a followed account cannot be read", func(f *fake) {
			c := f.answers["/v1/social-history"].(socialwatch.Catalog)
			c.Watches[0].ConnectorError = "rate_limited"
			f.answers["/v1/social-history"] = c
		}, "Posts by someone.example.com cannot be read (rate limited).", Warn, Place{"Social", "Accounts"}},
		{"the post journal is nearly full", func(f *fake) {
			c := f.answers["/v1/social-history"].(socialwatch.Catalog)
			c.History = nearlyFull
			f.answers["/v1/social-history"] = c
		}, "The room for new posts is running out.", Warn, Place{"Social", "Limits"}},
		{"the research dispatches are nearly full", func(f *fake) {
			records := make([]any, (storage.MaxSocialResearchDispatches*4+4)/5)
			f.answers["/v1/social-research-dispatches"] = map[string]any{"records": records}
		}, "The room for new posts is running out.", Warn, Place{"Social", "Limits"}},
		{"insider research is nearly full", func(f *fake) {
			f.answers["/v1/sec-market-research"] = storage.SECMarketResearchCatalog{Capacity: 5, Records: make([]domain.SECMarketResearchDispatch, 4)}
		}, "The room for research started by insider filings is running out.", Warn, Place{"Social", "Insider filings"}},
		{"a service is down", func(f *fake) {
			f.units = append(f.units, hostinfo.Unit{Unit: "mantik-qual-collect.timer", Active: "failed", Sub: "failed"})
		}, "The background service mantik-qual-collect.timer is failed.", Bad, Place{"System", "Services"}},
		{"the collector failed", func(f *fake) {
			f.cycles = []service.QualCycleRecord{{Status: "failed", Reason: "no quotes"}, {Status: "collected"}}
		}, "The last collector run failed: no quotes", Bad, Place{"Trading", "Collector"}},
		{"the disk is nearly full", func(f *fake) { f.disk = hostinfo.Disk{Free: 20, Total: 1000} },
			"The disk is nearly full (20B free, 2%).", Warn, Place{}},
		{"the safety check does not pass", func(f *fake) { f.safety = Safety{Text: "the quotes are old"} },
			"The supervisor's safety check does not pass (the quotes are old).", Bad, Place{"System", "Services"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := healthy()
			c.change(f)
			o := gather(f, Options{})
			got, ok := find(o, c.text)
			if !ok {
				t.Fatalf("no item %q in %+v", c.text, o.Attention)
			}
			if got.Text != c.text || got.Tone != c.tone || got.Where != c.where {
				t.Errorf("got %+v, want %q %s %v", got, c.text, c.tone, c.where)
			}
			if len(o.Attention) != 1 {
				t.Errorf("more than the rule's own item: %+v", o.Attention)
			}
		})
	}
}

// Nothing to warn about is not a warning.
func TestGatherQuietCases(t *testing.T) {
	for name, change := range map[string]func(*fake){
		"no market-wide SEC intake": func(f *fake) { f.answers["/v1/sec-market-research"] = statusError{404, ""} },
		"a disk with room":          func(f *fake) { f.disk = hostinfo.Disk{Free: 40, Total: 1000} },
		"no disk reading":           func(f *fake) { f.diskOK = false },
		"a job that is not running": func(f *fake) {
			f.units = append(f.units, hostinfo.Unit{Unit: "mantik-research.service", Active: "inactive", Sub: "dead", Timed: true})
		},
		"a safety check that is waiting": func(f *fake) {
			f.safety = Safety{Text: "the quotes are old"}
			f.answers["/v1/broker-account"] = alpaca.PaperAccountStatus{Status: "ACTIVE"}
		},
		"a disabled account failing": func(f *fake) {
			c := f.answers["/v1/social-history"].(socialwatch.Catalog)
			c.Watches[0].Policy.Command.Policy.Enabled = false
			c.Watches[0].ConnectorError = "rate_limited"
			f.answers["/v1/social-history"] = c
		},
		"a collector that was early": func(f *fake) { f.cycles = []service.QualCycleRecord{{Status: "collected"}} },
	} {
		t.Run(name, func(t *testing.T) {
			f := healthy()
			change(f)
			if o := gather(f, Options{}); len(o.Attention) != 0 {
				t.Errorf("%+v", o.Attention)
			}
		})
	}
}

func TestGatherNoAccountConfigured(t *testing.T) {
	f := healthy()
	f.answers["/v1/broker-account"] = statusError{404, ""}
	f.answers["/v1/market/quotes"] = statusError{404, ""}
	o := gather(f, Options{})
	if o.Account.Configured || len(o.Attention) != 0 || len(o.Failed) != 0 {
		t.Errorf("%+v %+v", o.Account, o.Attention)
	}
}

// A part that cannot be read is named, with why, and the rest still loads.
func TestGatherFailedPartsAreReported(t *testing.T) {
	f := healthy()
	f.answers["/v1/trading-records"] = statusError{500, "The Mantik service said: boom"}
	f.answers["/v1/social-history"] = statusError{500, "The Mantik service said: boom"}
	f.answers["/v1/operations"] = statusError{500, "The Mantik service said: different"}
	f.unitsErr = errors.New("systemctl does not answer")
	o := gather(f, Options{})

	want := []Failure{
		{Parts: []string{"the followed posts", "the paper books and trading windows"}, Reason: "The Mantik service said: boom"},
		{Parts: []string{"Mantik's own checks"}, Reason: "The Mantik service said: different"},
		{Parts: []string{"the background services"}, Reason: "systemctl does not answer"},
	}
	// Failed is ordered by reason.
	if fmt.Sprint(o.Failed) != fmt.Sprint([]Failure{want[1], want[0], want[2]}) && fmt.Sprint(o.Failed) != fmt.Sprint(want) {
		t.Fatalf("failed %+v", o.Failed)
	}
	for _, text := range []string{
		"Cannot read the followed posts or the paper books and trading windows. The Mantik service said: boom",
		"Cannot read Mantik's own checks. The Mantik service said: different",
		"Cannot read the background services. systemctl does not answer",
	} {
		if got, ok := find(o, text); !ok || got.Tone != Bad {
			t.Errorf("no bad item %q in %+v", text, o.Attention)
		}
	}
	if len(o.Attention) != 3 {
		t.Errorf("%+v", o.Attention)
	}
	// The parts that could be read are there.
	if !o.Account.Configured || o.Account.Status.Equity != "1010" || len(o.Markets.Quotes) == 0 || o.Posts != nil || o.Data != nil || o.Book != nil || len(o.Windows) != 0 {
		t.Errorf("account %+v, quotes %v, posts %v, data %v, book %v", o.Account, o.Markets.Quotes, o.Posts, o.Data, o.Book)
	}
	if !o.Safety.Current && o.Safety.Text != "" {
		t.Errorf("%+v", o.Safety)
	}
}

// The whole service being down is one item, not one for every part.
func TestGatherServiceDown(t *testing.T) {
	f := healthy()
	down := statusError{0, "The Mantik service cannot be reached."}
	for path := range f.answers {
		f.answers[path] = down
	}
	o := gather(f, Options{})
	var texts []string
	for _, a := range o.Attention {
		texts = append(texts, a.Text)
	}
	if len(o.Attention) != 1 || o.Attention[0].Text != "The Mantik service cannot be reached." || o.Attention[0].Tone != Bad {
		t.Errorf("%q", texts)
	}
	if len(o.Failed) != 1 || len(o.Failed[0].Parts) < 4 {
		t.Errorf("%+v", o.Failed)
	}
	if !o.Account.Configured || o.Account.Failure == "" {
		t.Errorf("an account that cannot be read must not look absent: %+v", o.Account)
	}
}

func TestGatherOrdersAttentionBadFirst(t *testing.T) {
	f := healthy()
	f.answers["/v1/operations"] = domain.OperationsSnapshot{Exceptions: []domain.OperationalException{{Status: "open"}}, Readiness: domain.ReadinessReport{Capabilities: map[string]domain.CapabilityReadiness{
		"market_scan": {Status: "degraded", Code: "stale"}, "feed_coverage": {Status: "degraded", Code: "stale"},
	}}}
	f.answers["/v1/broker-account"] = alpaca.PaperAccountStatus{Blocked: true}
	var got []string
	for _, a := range gather(f, Options{}).Attention {
		got = append(got, string(a.Tone)+" "+a.Text)
	}
	want := []string{"bad 1 problem still open.", "bad Alpaca has blocked trading in the paper account.", "warn Live quote feed is not working (stale).", "warn Market scan is not working (stale)."}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s", strings.Join(got, "\n"))
	}
}

func TestGatherWindowsAndRuns(t *testing.T) {
	window := func(id string, start, end time.Time, at time.Time, rehearsal bool) forward.Record {
		return forward.Record{DeclaredAt: at, Declaration: forward.Declaration{ID: id, BookID: "book-1", StrategyID: id, Rehearsal: rehearsal, Spec: strategyidentity.Spec{Name: "spy\nhold"},
			WindowStart: start, WindowEnd: end, OutcomeDeadline: end.Add(14 * 24 * time.Hour), EligibilityTTLSeconds: int64(end.Sub(start) / time.Second)}}
	}
	f := healthy()
	records := f.answers["/v1/trading-records"].(storage.TradingRecords)
	records.Windows = []forward.Record{
		window("opening", testNow.Add(72*time.Hour), testNow.Add(900*time.Hour), testNow, true),
		window("running", testNow.Add(-72*time.Hour), testNow.Add(900*time.Hour), testNow, false),
		window("over", testNow.Add(-900*time.Hour), testNow.Add(-800*time.Hour), testNow, false),
	}
	f.answers["/v1/trading-records"] = records
	f.cycles = []service.QualCycleRecord{{At: testNow.Add(-time.Hour), Status: "missed", DeclarationID: "opening", Reason: "x"}}
	o := gather(f, Options{})
	if len(o.Windows) != 2 {
		t.Fatalf("a finished window is listed: %+v", o.Windows)
	}
	if w := o.Windows[0]; w.ID != "opening" || !w.Rehearsal || w.State != "opens in 3 days" || w.Tone != Warn || w.Strategy != "spy hold" || !w.Start.Equal(testNow.Add(72*time.Hour)) {
		t.Errorf("%+v", w)
	}
	if w := o.Windows[1]; w.ID != "running" || w.Rehearsal || w.State != "open" || w.Tone != Good {
		t.Errorf("%+v", w)
	}
	// A run before its window opened missed nothing.
	if r := o.LastRun; r == nil || r.State != "too early" || r.Tone != Dim || !r.At.Equal(testNow.Add(-time.Hour)) {
		t.Errorf("%+v", r)
	}
}

func TestGatherInvestigationsAndPosts(t *testing.T) {
	f := healthy()
	for i := range 6 {
		f.notes = append(f.notes, hostinfo.Investigation{Symbol: fmt.Sprint("S", i), Question: "why?\x1b[31m", At: testNow})
	}
	f.notes[0].WriteUp = &hostinfo.WriteUp{Summary: "It rose."}
	c := f.answers["/v1/social-history"].(socialwatch.Catalog)
	for i := range 7 {
		c.History = append(c.History, socialwatch.Entry{Capture: &socialwatch.CaptureRecord{Source: socialwatch.Original{Kind: "reply", Text: fmt.Sprint("post ", i), Source: socialwatch.SourceRef{AccountID: "did:plc:someone"}}}}, socialwatch.Entry{})
	}
	f.answers["/v1/social-history"] = c
	o := gather(f, Options{})
	if len(o.Notes) != LatestNotes || o.Notes[0].Text != "It rose." || o.Notes[1].Text != "why?[31m" {
		t.Errorf("%+v", o.Notes)
	}
	if len(o.Posts.Latest) != LatestPosts || o.Posts.Latest[0].Text != "(reply) post 6" || o.Posts.Latest[0].Account != "someone.example.com" {
		t.Errorf("%+v", o.Posts.Latest)
	}
}

func TestGatherJSON(t *testing.T) {
	o := gather(healthy(), Options{})
	raw, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"at", "attention", "failed", "account", "book_id", "books", "book", "windows", "safety", "markets", "posts", "data", "investigations", "services"} {
		if _, ok := back[key]; !ok {
			t.Errorf("no %q in %s", key, raw)
		}
	}
	if string(raw[:1]) != "{" || strings.Contains(string(raw), "null,") && strings.Contains(string(raw), `"attention":null`) {
		t.Errorf("a list encoded as null: %s", raw)
	}
	for _, list := range []string{"attention", "failed", "books", "windows", "investigations", "services"} {
		if _, ok := back[list].([]any); !ok {
			t.Errorf("%s is %T, not a list", list, back[list])
		}
	}
	item, _ := json.Marshal(Item{Tone: Bad, Text: "x", Where: Place{"System", "Health"}})
	if string(item) != `{"tone":"bad","text":"x","where":{"tab":"System","section":"Health"}}` {
		t.Error(string(item))
	}
	if item, _ = json.Marshal(Item{Tone: Bad, Text: "x"}); string(item) != `{"tone":"bad","text":"x"}` {
		t.Error(string(item))
	}
}

func TestSafetyWords(t *testing.T) {
	for _, c := range []struct {
		in   hostinfo.Safety
		want Safety
	}{
		{hostinfo.Safety{Current: true}, Safety{Current: true}},
		{hostinfo.Safety{Problem: hostinfo.NotRunning}, Safety{Text: "the supervisor is not running"}},
		{hostinfo.Safety{Problem: hostinfo.StateUnreadable}, Safety{Text: "the supervisor's state cannot be read"}},
		{hostinfo.Safety{Problem: hostinfo.LogUnreadable}, Safety{Text: "the supervisor's log cannot be read"}},
		{hostinfo.Safety{Problem: hostinfo.NotReported}, Safety{Text: "it has not reported yet"}},
		{hostinfo.Safety{Problem: hostinfo.Failing, Code: "book_safety_cycle_failed"}, Safety{Text: "book safety cycle failed"}},
		{hostinfo.Safety{Problem: hostinfo.Stale, Age: 6 * time.Minute}, Safety{Text: "its last report was 6m ago"}},
	} {
		if got := SafetyWords(c.in); got != c.want {
			t.Errorf("%+v: %+v", c.in, got)
		}
	}
}

func TestIsStatus(t *testing.T) {
	err := fmt.Errorf("wrapped: %w", statusError{502, "x"})
	if !IsStatus(err, 502) || IsStatus(err, 404) || IsStatus(errors.New("plain"), 502) || IsStatus(nil, 502) {
		t.Error("IsStatus")
	}
}

func TestBookSafetyAttention(t *testing.T) {
	f := healthy()
	b := domain.BookWorkerStatus{Book: "trial", Capability: "protective_monitoring", Readiness: domain.CapabilityReadiness{Status: "degraded", Code: "quote_unavailable"}, Worker: domain.WorkerHealth{UncoveredSymbols: []string{"REGN"}, LastSuccessAt: testNow.Add(-6 * time.Minute)}, DegradedSince: testNow.Add(-5 * time.Minute)}
	d := b
	d.Capability = "action_delivery"
	f.answers["/v1/operations"] = domain.OperationsSnapshot{BookWorkers: []domain.BookWorkerStatus{b, d}}
	o := gather(f, Options{})
	n := 0
	for _, a := range o.Attention {
		if strings.Contains(a.Text, "Paper safety for trial") {
			n++
			if a.Tone != Bad || a.Where.Section != "Health" || !strings.Contains(a.Text, "REGN, started 5m ago, last worked 6m ago") {
				t.Fatal(a)
			}
		}
	}
	if n != 1 {
		t.Fatal(o.Attention)
	}
}
