package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
)

// The web app (web/) copies the terminal app's tabs. web/src/tabs.json names
// every tab and section in the terminal app's order, and web/src/sections.json
// lists the sections the web app has built, with their refresh interval and
// action keys. These tests keep both files in step with tuiTabs().

// webPending is what the terminal app has and the web app does not yet: a
// section as "tab/section", an action as "tab/section key". Remove an entry
// when its section or action is added to web/src/sections.json.
var webPending = []string{
	"home/home",
	"stocks/stocks", "stocks/stocks i", "stocks/stocks w", "stocks/stocks t",
	"stocks/scan", "stocks/scan i", "stocks/scan w", "stocks/scan t",
	"stocks/all", "stocks/all i", "stocks/all w", "stocks/all t",
	"portfolio/account", "portfolio/account i", "portfolio/account w", "portfolio/account t",
	"portfolio/orders", "portfolio/orders i", "portfolio/orders w", "portfolio/orders t",
	"portfolio/book", "portfolio/book p", "portfolio/book u", "portfolio/book x", "portfolio/book c", "portfolio/book d", "portfolio/book n",
	"portfolio/fills",
	"portfolio/deposits",
	"social/accounts", "social/accounts b", "social/accounts e", "social/accounts a", "social/accounts p",
	"social/posts", "social/posts i", "social/posts o",
	"social/research",
	"social/insider",
	"social/limits",
	"trading/windows",
	"trading/forward-trials",
	"trading/trial-admissions",
	"trading/collector", "trading/collector a", "trading/collector v",
	"trading/strategies",
	"trading/ideas",
	"trading/decisions",
	"research/notes", "research/notes n", "research/notes o",
	"research/theories",
	"research/theory-outcomes",
	"research/briefs",
	"research/cases",
	"research/news",
	"research/questions",
	"research/trials",
	"research/methods",
	"system/problems", "system/problems x",
	"system/services", "system/services a", "system/services t", "system/services x",
	"system/data", "system/data i", "system/data w", "system/data t",
	"system/activity",
	"runs/start", "runs/start enter",
	"runs/jobs", "runs/jobs x",
	"runs/commands", "runs/commands a",
	"records/lists", "records/lists enter", "records/lists o",
	"records/list", "records/list o",
}

type webTab struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Sections []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	} `json:"sections"`
}

type webSection struct {
	Tab          string   `json:"tab"`
	Section      string   `json:"section"`
	EverySeconds float64  `json:"everySeconds"`
	Actions      []string `json:"actions"`
}

func readWebJSON(t *testing.T, name string, v any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "src", name))
	if err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		t.Fatalf("web/src/%s: %v", name, err)
	}
}

func TestWebTabsMatchTerminal(t *testing.T) {
	var web []webTab
	readWebJSON(t, "tabs.json", &web)
	var want, got []string
	for _, tab := range tuiTabs() {
		want = append(want, "tab "+tab.id+" "+tab.title)
		for _, s := range tab.sections {
			want = append(want, "  section "+s.id+" "+s.title)
		}
	}
	for _, tab := range web {
		got = append(got, "tab "+tab.ID+" "+tab.Title)
		for _, s := range tab.Sections {
			got = append(got, "  section "+s.ID+" "+s.Title)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("web/src/tabs.json does not list the terminal app's tabs and sections in its order.\nwant:\n%s\ngot:\n%s", strings.Join(want, "\n"), strings.Join(got, "\n"))
	}
}

func TestWebSectionsManifest(t *testing.T) {
	var manifest []webSection
	readWebJSON(t, "sections.json", &manifest)

	type terminalSection struct {
		every   time.Duration
		actions []string
	}
	terminal := map[string]terminalSection{}
	var order []string // every section and action, in the terminal app's order
	for _, tab := range tuiTabs() {
		for _, s := range tab.sections {
			id := tab.id + "/" + s.id
			ts := terminalSection{every: s.every}
			order = append(order, id)
			for _, a := range s.actions {
				ts.actions = append(ts.actions, a.key)
				order = append(order, id+" "+a.key)
			}
			terminal[id] = ts
		}
	}

	listed := map[string]bool{}
	for _, m := range manifest {
		id := m.Tab + "/" + m.Section
		ts, ok := terminal[id]
		if !ok {
			t.Errorf("web/src/sections.json lists %s, which the terminal app does not have", id)
			continue
		}
		if listed[id] {
			t.Errorf("web/src/sections.json lists %s twice", id)
		}
		listed[id] = true
		if want := ts.every.Seconds(); m.EverySeconds != want {
			t.Errorf("web/src/sections.json gives %s everySeconds %v; the terminal app refreshes it every %v", id, m.EverySeconds, want)
		}
		if m.Actions == nil {
			t.Errorf("web/src/sections.json gives %s no actions list; write [] when it has none", id)
		}
		for _, key := range m.Actions {
			if !slices.Contains(ts.actions, key) {
				t.Errorf("web/src/sections.json gives %s the action %q, which the terminal app does not have there", id, key)
			}
			if listed[id+" "+key] {
				t.Errorf("web/src/sections.json gives %s the action %q twice", id, key)
			}
			listed[id+" "+key] = true
		}
	}

	pending := map[string]bool{}
	for _, p := range webPending {
		if pending[p] {
			t.Errorf("webPending lists %q twice", p)
		}
		pending[p] = true
		if !slices.Contains(order, p) {
			t.Errorf("webPending lists %q, which the terminal app does not have", p)
		}
		if listed[p] {
			t.Errorf("webPending lists %q, which web/src/sections.json already has; remove it from webPending", p)
		}
	}
	var missing []string
	for _, id := range order {
		if !listed[id] && !pending[id] {
			missing = append(missing, fmt.Sprintf("%q", id))
		}
	}
	if len(missing) > 0 {
		t.Errorf("the terminal app has these, but neither web/src/sections.json nor webPending lists them:\n%s", strings.Join(missing, ", "))
	}
}

// TestWebHealthFixture writes a snapshot from /v1/operations and what
// healthPane makes of it, during regular hours and outside them. The web app's
// tests read both files and expect its own System › Health to give the same
// rows, order and tones. Run with UPDATE_WEB_FIXTURES=1 to rewrite them.
func TestWebHealthFixture(t *testing.T) {
	at := time.Date(2026, 12, 12, 20, 44, 0, 0, time.UTC)
	ready := domain.CapabilityReadiness{Ready: true, Status: "ready", Code: "ready", EvidenceRefs: []string{}}
	ops := domain.OperationsSnapshot{
		Readiness: domain.ReadinessReport{Scope: "service", Status: "degraded", At: at, Mode: "paper", Capabilities: map[string]domain.CapabilityReadiness{
			"storage":               ready,
			"daily_bars":            {Status: "stale", Code: "daily_bars_stale", EvidenceRefs: []string{"daily-bars:SPY:2026-12-11"}},
			"social_bluesky_intake": {Status: "degraded", Code: "connector_unavailable", EvidenceRefs: nil},
			"market_scan":           ready,
			"sec_copy_intake":       {Status: "not_configured", Code: "not_configured", EvidenceRefs: []string{}},
			"protective_monitoring": ready,
			"theory_check":          {Status: "not_configured", Code: "not_configured", EvidenceRefs: []string{}},
			"feed_coverage":         ready,
		}},
		Workers: map[string]domain.WorkerHealth{
			"daily_bars":            {Capability: "daily_bars", WorkerID: "service", At: at, LastSuccessAt: at.Add(-26 * time.Hour), IntervalMillis: 60000, FailureCount: 3, ErrorCode: "alpaca_unavailable", EvidenceRefs: []string{"alpaca:timeout"}},
			"protective_monitoring": {Capability: "protective_monitoring", WorkerID: "service", At: at, LastSuccessAt: at.Add(-30 * time.Second), IntervalMillis: 60000},
			"market_scan":           {Capability: "market_scan", WorkerID: "service", At: at, LastSuccessAt: at.Add(-4 * time.Hour), IntervalMillis: 3600000},
			"social_bluesky_intake": {Capability: "social_bluesky_intake", WorkerID: "service", At: at, IntervalMillis: 600000, Stopped: true},
		},
		BookWorkers: []domain.BookWorkerStatus{
			{Book: "evidence25-book-2", Capability: "protective_monitoring", Readiness: domain.CapabilityReadiness{Status: "degraded", Code: "quote_stale", EvidenceRefs: []string{"quote:SPY"}}, Worker: domain.WorkerHealth{Capability: "protective_monitoring", WorkerID: "supervisor", Book: "evidence25-book-2", At: at, LastSuccessAt: at.Add(-5 * time.Hour), IntervalMillis: 60000, FailureCount: 1, ErrorCode: "quote_stale"}},
			{Book: "evidence25-book-2", Capability: "action_delivery", Readiness: ready, Worker: domain.WorkerHealth{Capability: "action_delivery", WorkerID: "supervisor", Book: "evidence25-book-2", At: at, LastSuccessAt: at.Add(-time.Minute), IntervalMillis: 60000}},
			{Book: "trial-book", Capability: "protective_monitoring", Readiness: domain.CapabilityReadiness{Status: "stopped", Code: "worker_stopped", EvidenceRefs: []string{}}, Worker: domain.WorkerHealth{Capability: "protective_monitoring", WorkerID: "trial-supervisor", Book: "trial-book", At: at, LastSuccessAt: at.Add(-50 * time.Hour), IntervalMillis: 60000, Stopped: true}},
		},
	}

	toneName := map[tone]string{toneNone: "none", toneDim: "dim", toneGood: "good", toneBad: "bad", toneWarn: "warn"}
	type cell struct {
		Text string   `json:"text"`
		Tone string   `json:"tone"`
		Num  *float64 `json:"num,omitempty"`
	}
	type row struct {
		Key   string `json:"key"`
		Cells []cell `json:"cells"`
	}
	rows := func(phase exchangecalendar.Phase) []row {
		var out []row
		for _, r := range healthPane(ops, phase).rows {
			got := row{Key: r.key}
			for i, c := range r.cells {
				if i == 3 { // times are written by the browser in its own zone
					c.text = ""
				}
				out := cell{Text: c.text, Tone: toneName[c.tone]}
				if c.numeric {
					out.Num = &c.num
				}
				got.Cells = append(got.Cells, out)
			}
			out = append(out, got)
		}
		return out
	}
	expected := map[string][]row{"regular": rows(exchangecalendar.Regular), "closed": rows(exchangecalendar.Closed)}

	for name, value := range map[string]any{"operations.json": ops, "health.json": expected} {
		want, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, '\n')
		path := filepath.Join("..", "..", "web", "src", "sections", "testdata", name)
		if os.Getenv("UPDATE_WEB_FIXTURES") != "" {
			if err := os.WriteFile(path, want, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("web/src/sections/testdata/%s is out of date; run UPDATE_WEB_FIXTURES=1 go test -run TestWebHealthFixture ./internal/cli", name)
		}
	}
}
