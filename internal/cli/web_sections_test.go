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
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/web"
)

// The web app (web/) copies the terminal app's tabs. web/src/tabs.json names
// every tab and section in the terminal app's order, and web/src/sections.json
// lists the sections the web app has built, with their refresh interval and
// action keys. These tests keep both files in step with tuiTabs().

// webPending is what the terminal app has and the web app does not yet: a
// section as "tab/section", an action as "tab/section key". Remove an entry
// when its section or action is added to web/src/sections.json.
var webPending = []string{
	// The Kalshi tab is built in the web app by #414.
	"kalshi/markets", "kalshi/forecasts", "kalshi/calibration", "kalshi/book", "kalshi/book p", "kalshi/book u", "kalshi/opportunities",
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

// TestWebServicesFixture writes the units the service list can hold, as
// GET /api/services sends them, and the rows unitsPane makes of them. The web
// app's tests read both files and expect its System › Services to give the
// same rows, order and tones. Run with UPDATE_WEB_FIXTURES=1 to rewrite them.
func TestWebServicesFixture(t *testing.T) {
	next := time.Date(2026, 12, 14, 14, 45, 0, 0, time.UTC)
	last := time.Date(2026, 12, 12, 14, 45, 0, 0, time.UTC)
	units := []hostinfo.Unit{
		{Unit: "mantik-supervisor.service", Load: "loaded", Active: "active", Sub: "running", Description: "Mantik supervisor"},
		{Unit: "mantik-safety-quotes.service", Load: "loaded", Active: "inactive", Sub: "dead", Description: "Mantik safety quotes"},
		{Unit: "mantik-qual-collect.timer", Load: "loaded", Active: "active", Sub: "waiting", Description: "Collector\ttimer\n  every   weekday\u200b", Next: next, Last: last, Timed: true},
		{Unit: "mantik-qual-collect.service", Load: "loaded", Active: "inactive", Sub: "dead", Description: "Collector", Next: next, Last: last, Timed: true},
		{Unit: "mantik-research.service", Load: "loaded", Active: "activating", Sub: "start", Description: "Research", Timed: true},
		{Unit: "mantik-trial-collect.timer", Load: "loaded", Active: "active", Sub: "waiting", Description: "A timer with no next run", Timed: true},
		{Unit: "mantik-trial-admit.timer", Load: "loaded", Active: "inactive", Sub: "dead", Description: "Trial admission timer", Timed: true},
		{Unit: "mantik-trial-safety.path", Load: "loaded", Active: "active", Sub: "waiting", Description: "Trial safety path"},
		{Unit: "mantik-feed-collector.service", Load: "loaded", Active: "failed", Sub: "failed", Description: "Feed collector"},
		{Unit: "mantik-follow-quotes.service", Load: "loaded", Active: "activating", Sub: "start", Description: "Follow quotes"},
		{Unit: "mantik-dev-mantik-1", Active: "active", Sub: "Up 2 hours (healthy)", Description: "Docker container", Docker: true},
		{Unit: "mantik-dev-postgres-1", Active: "active", Sub: "Up 2 hours (unhealthy)", Description: "Docker container", Docker: true},
		{Unit: "mantik-dev-migrate-1", Active: "exited", Sub: "Exited (0) 2 hours ago", Description: "Docker container", Docker: true},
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
	var rows []row
	tuiUnits := make([]tuiUnit, len(units))
	for i, u := range units {
		tuiUnits[i] = tuiUnit(u)
	}
	for _, r := range unitsPane(tuiUnits, nil).rows {
		got := row{Key: r.key}
		for i, c := range r.cells {
			switch {
			case i == 2: // times are written by the browser in its own zone
				c.text = ""
			case i == 1 && strings.HasPrefix(c.text, "next run "):
				c.text = "next run"
			}
			out := cell{Text: c.text, Tone: toneName[c.tone]}
			if c.numeric {
				out.Num = &c.num
			}
			got.Cells = append(got.Cells, out)
		}
		rows = append(rows, got)
	}

	for name, value := range map[string]any{"services.json": units, "services-rows.json": rows} {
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
			t.Errorf("web/src/sections/testdata/%s is out of date; run UPDATE_WEB_FIXTURES=1 go test -run TestWebServicesFixture ./internal/cli", name)
		}
	}
}

// TestWebCollectorFixture writes a collector journal and the windows beside
// it, as GET /api/collector sends them, and the rows collectorPane makes of
// them. The web app's tests read both files and expect its Trading › Collector
// to give the same rows, order and tones. Run with UPDATE_WEB_FIXTURES=1 to
// rewrite them.
func TestWebCollectorFixture(t *testing.T) {
	at := time.Date(2026, 12, 12, 14, 45, 0, 0, time.UTC)
	// Newest first, as hostinfo.CollectorCycles lists them.
	cycles := []service.QualCycleRecord{
		{At: at.Add(96 * time.Hour), Status: "collected", DeclarationID: "window-1", PlanID: "plan-1", CycleID: "cycle-9"},
		{At: at.Add(72 * time.Hour), Status: "failed", Reason: "the quote feed\tis  down\u200b", DeclarationID: "window-1", PlanID: "plan-1"},
		{At: at.Add(48 * time.Hour), Status: "missed", Reason: "no quote", DeclarationID: "window-1", PlanID: "plan-1"},
		{At: at.Add(24 * time.Hour), Status: "missed", Reason: "window closed", DeclarationID: "window-2", PlanID: "plan-2"},
		// A missed run before its window opened missed nothing.
		{At: at, Status: "missed", Reason: "window closed", DeclarationID: "window-1", PlanID: "plan-1"},
	}
	var opens forward.Record
	opens.Declaration.ID = "window-1"
	opens.Declaration.WindowStart = at.Add(12 * time.Hour)
	windows := []forward.Record{opens}
	const file = "/home/x/.config/mantik/qual-collect.env"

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
	pane := collectorPane(cycles, windows, true, file)
	var rows []row
	for _, r := range pane.rows {
		got := row{Key: r.key}
		for i, c := range r.cells {
			if i == 0 { // times are written by the browser in its own zone
				c.text = ""
			}
			out := cell{Text: c.text, Tone: toneName[c.tone]}
			if c.numeric {
				out.Num = &c.num
			}
			got.Cells = append(got.Cells, out)
		}
		rows = append(rows, got)
	}
	var columns []map[string]any
	for _, c := range pane.columns {
		columns = append(columns, map[string]any{"title": c.title, "width": c.width, "optional": c.optional})
	}
	expected := map[string]any{
		"columns":            columns,
		"rows":               rows,
		"empty":              pane.empty,
		"empty_unconfigured": collectorPane(nil, nil, false, file).empty,
	}

	for name, value := range map[string]any{"collector.json": web.NewCollector(cycles, windows, file, true), "collector-rows.json": expected} {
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
			t.Errorf("web/src/sections/testdata/%s is out of date; run UPDATE_WEB_FIXTURES=1 go test -run TestWebCollectorFixture ./internal/cli", name)
		}
	}
}
