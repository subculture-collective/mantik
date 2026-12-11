package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/fixturecapital"
	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func tuiTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/status":
			_, _ = w.Write([]byte(`{"mode":"paper_fixture","observation_count":3,"state":{"case":{"id":"demo-case-v1","status":"waiting"}},"events":[{"id":"e1","kind":"test.event","at":"2026-12-10T00:00:00Z"}]}`))
		case "/v1/activity":
			_, _ = w.Write([]byte(`{"mode":"paper_fixture","through":1,"next_after":1,"has_more":false,"items":[{"sequence":1,"event":{"id":"e1","kind":"test.event","at":"2026-12-10T00:00:00Z"}}]}`))
		default:
			http.NotFound(w, r)
		}
	})
	return httptest.NewServer(loopbacktest.GoClientOnly(handler))
}

// Update may return the model by value or pointer depending on the path.
func asTUI(t *testing.T, u tea.Model) tuiModel {
	t.Helper()
	switch v := u.(type) {
	case tuiModel:
		return v
	case *tuiModel:
		return *v
	default:
		t.Fatalf("Update returned %T", u)
		return tuiModel{}
	}
}

// execAll executes a cmd the way the Bubble Tea program loop does,
// unwrapping tea.Batch into its constituent messages.
func execAll(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if msg == nil {
		return nil
	}
	v := reflect.ValueOf(msg)
	if v.Kind() == reflect.Slice {
		var out []tea.Msg
		for i := 0; i < v.Len(); i++ {
			if c, ok := v.Index(i).Interface().(tea.Cmd); ok {
				out = append(out, execAll(c)...)
			}
		}
		return out
	}
	return []tea.Msg{msg}
}

func runFetchCmd(t *testing.T, m tuiModel) tuiModel {
	t.Helper()
	cmd := m.fetchCmd()
	if cmd == nil {
		t.Fatal("fetchCmd returned nil")
	}
	for _, msg := range execAll(cmd) {
		updated, _ := m.Update(msg)
		m = asTUI(t, updated)
	}
	return m
}

func TestBubbleTUIFetchAndTabs(t *testing.T) {
	s := tuiTestServer(t)
	defer s.Close()

	m := newTUIModel(s.URL, 10, 0)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = asTUI(t, updated)
	m = runFetchCmd(t, m)
	view := m.View()
	for _, want := range []string{"MANTIK", "Overview", "Runs", "paper_fixture", "test.event"} {
		if !strings.Contains(view, want) {
			t.Fatalf("overview view missing %q:\n%s", want, view)
		}
	}

	// Tab key advances to Activity; its fetch renders into the viewport.
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = asTUI(t, updated)
	if m.tabID() != "activity" {
		t.Fatalf("tab = %s, want activity", m.tabID())
	}
	if cmd == nil {
		t.Fatal("tab switch returned no fetch cmd")
	}
	for _, msg := range execAll(cmd) {
		updated, _ = m.Update(msg)
		m = asTUI(t, updated)
	}
	if !strings.Contains(m.View(), "test.event") {
		t.Fatalf("activity view missing event:\n%s", m.View())
	}

	// q quits.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if cmd == nil {
		t.Fatal("q returned no cmd")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q did not produce QuitMsg")
	}
}

func TestTUIRunArgv(t *testing.T) {
	inc := tuiRuns[5] // incubation run
	if inc.Name != "incubation run" || !inc.Mutating {
		t.Fatalf("unexpected run registry entry: %+v", inc)
	}
	argv, err := inc.argv(map[string]string{
		"id": "book-1", "input": "/tmp/in.json", "credentials-file": "/tmp/creds.json",
		"journal": "/tmp/journal", "database-env": "DATABASE_URL", "account-id": "",
	}, "http://127.0.0.1:40880")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argv, " ")
	for _, want := range []string{"incubation --action run", "-id book-1", "-input /tmp/in.json", "-credentials-file /tmp/creds.json", "-journal /tmp/journal", "-database-env DATABASE_URL"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("argv missing %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "account-id") {
		t.Fatalf("blank optional field leaked into argv: %s", joined)
	}

	ready := tuiRuns[2]
	argv, err = ready.argv(map[string]string{}, "http://127.0.0.1:40880")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(argv, " "), "--scope storage") {
		t.Fatalf("readiness default scope missing: %v", argv)
	}
}

func TestTUIRunFormConfirmFlow(t *testing.T) {
	m := newTUIModel("http://127.0.0.1:40880", 10, len(tuiTabs)-1) // runs tab
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = asTUI(t, updated)
	// Select the incubation run entry.
	for i, r := range tuiRuns {
		if r.Name == "incubation run" {
			m.runCursor = i
		}
	}
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = asTUI(t, updated)
	if m.form == nil || cmd == nil {
		t.Fatal("enter on incubation run did not open form with blink cmd")
	}
	// Required field left blank:advance must refuse and surface an error.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = asTUI(t, updated)
	if m.form == nil || m.form.err == "" {
		t.Fatalf("blank required field not rejected: %+v", m.form)
	}
	// Fill every field; the command requires all of them, account-id included.
	values := map[string]string{
		"id": "book-1", "input": "/tmp/in.json", "credentials-file": "/tmp/creds.json",
		"journal": "/tmp/journal", "database-env": "DATABASE_URL", "account-id": "paper-1",
	}
	for m.form != nil && !m.form.confirm {
		key := m.form.fields[m.form.idx].Key
		m.form.input.SetValue(values[key])
		updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		m = asTUI(t, updated)
		if m.form != nil && m.form.err != "" {
			t.Fatalf("field %s rejected: %s", key, m.form.err)
		}
	}
	if m.form == nil || !m.form.confirm {
		t.Fatalf("form did not reach confirmation: %+v", m.form)
	}
	if !strings.Contains(strings.Join(m.form.argv, " "), "-id book-1") {
		t.Fatalf("confirm argv wrong: %v", m.form.argv)
	}
	// A second Enter must not launch the mutating run.
	updated, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = asTUI(t, updated)
	if m.form == nil || !m.form.confirm || cmd != nil {
		t.Fatal("enter on the confirm screen launched or closed the run")
	}
	// y launches (cmd produced, form cleared) — the cmd itself is not run here.
	updated, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	m = asTUI(t, updated)
	if m.form != nil {
		t.Fatal("form not cleared after confirm")
	}
	if cmd == nil {
		t.Fatal("confirm produced no launch cmd")
	}
}

func TestTabIndicatorSpringSettles(t *testing.T) {
	m := newTUIModel("http://127.0.0.1:40880", 10, 0)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 32})
	m = asTUI(t, updated)
	m.tab = 5 // Decisions
	m.indFrom = m.indPos
	m.animating = true
	lo, hi := float64(tuiTabOffsets(false)[0]), float64(tuiTabOffsets(false)[5])
	for i := 0; i < 600 && m.animating; i++ {
		updated, _ = m.Update(tuiAnimMsg{})
		m = asTUI(t, updated)
		if m.indPos < lo || m.indPos > hi {
			t.Fatalf("indicator overshot range [%f,%f] at pos=%f", lo, hi, m.indPos)
		}
	}
	if m.animating {
		t.Fatalf("spring did not settle: pos=%f vel=%f", m.indPos, m.indVel)
	}
	want := float64(tuiTabOffsets(false)[5])
	if diff := m.indPos - want; diff > 0.01 || diff < -0.01 {
		t.Fatalf("indicator pos=%f, want %f", m.indPos, want)
	}
	if !strings.Contains(m.View(), "▲") {
		t.Fatalf("view missing spring indicator:\n%s", m.View())
	}
}

func TestMouseTabClick(t *testing.T) {
	m := newTUIModel("http://127.0.0.1:40880", 10, 0)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 32})
	m = asTUI(t, updated)
	defer m.zones.Close()
	click := tea.MouseMsg{
		X: tuiTabOffsets(false)[1] + 2, Y: 0,
		Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease,
	}
	// Zone registration is asynchronous; re-render until bounds are known.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_ = m.View()
		if m.zones.Get("tab-activity").InBounds(click) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !m.zones.Get("tab-activity").InBounds(click) {
		t.Fatal("tab-activity zone never registered bounds for click point")
	}
	updated, _ = m.Update(click)
	m = asTUI(t, updated)
	if m.tabID() != "activity" {
		t.Fatalf("click did not switch tab, still on %s", m.tabID())
	}
}

func TestPortfolioBarChart(t *testing.T) {
	p := portfolioReadback{
		ReceiverID: "receiver-abcdefghijklmnop",
		Capital: storage.FixtureCapitalReadback{
			Capital: fixturecapital.Snapshot{
				AvailableCashCents: 150000,
				ReservedCashCents:  5000,
				PositionCostCents:  25000,
				RealizedPnLCents:   -500,
				OpeningCashCents:   200000,
				CapitalLimitCents:  200000,
			},
		},
	}
	lines := portfolioBarChart(p, 72)
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"Capital allocation", "available $1500.00", "reserved $50.00", "position $250.00", "$-5.00"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("chart missing %q:\n%s", want, joined)
		}
	}
	if len(lines) < 6 {
		t.Fatalf("chart produced too few lines (%d)", len(lines))
	}
}

func TestSidebarLayoutAndFetch(t *testing.T) {
	s := tuiTestServer(t)
	defer s.Close()

	m := newTUIModel(s.URL, 10, 0)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 32})
	m = asTUI(t, updated)
	for _, msg := range execAll(m.sidebarCmd()) {
		updated, _ = m.Update(msg)
		m = asTUI(t, updated)
	}
	if !strings.Contains(strings.Join(m.sidebar, "\n"), "demo-case-v1") {
		t.Fatalf("sidebar missing case id: %v", m.sidebar)
	}
	if !strings.Contains(m.View(), "AT A GLANCE") {
		t.Fatalf("wide view missing sidebar:\n%s", m.View())
	}

	updated, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 32})
	m = asTUI(t, updated)
	if strings.Contains(m.View(), "AT A GLANCE") {
		t.Fatalf("narrow view still shows sidebar:\n%s", m.View())
	}
}

func TestColorizeLines(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(termenv.Ascii)

	activity := colorizeLines("activity", []string{
		`7  2026-12-10T00:00:00Z  "operations.exception.open"  "ops-1"`,
		`8  2026-12-10T00:00:01Z  "operations.exception.resolved"  "ops-2"`,
	})
	joined := strings.Join(activity, "\n")
	if !strings.Contains(joined, "\x1b[") {
		t.Fatalf("activity lines not styled:\n%q", joined)
	}
	if !strings.Contains(joined, "exception.open") || !strings.Contains(joined, "exception.resolved") {
		t.Fatalf("activity kinds lost in styling:\n%q", joined)
	}

	overview := colorizeLines("overview", []string{"STATE         waiting", "MODE          paper_fixture"})
	joined = strings.Join(overview, "\n")
	if !strings.Contains(joined, "\x1b[") || !strings.Contains(joined, "waiting") {
		t.Fatalf("overview lines not styled:\n%q", joined)
	}
}

func TestAppendBookSection(t *testing.T) {
	// No book configured: honest hint instead of fixture numbers.
	lines, err := appendBookSection(context.Background(), "http://127.0.0.1:9", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "No capped paper book configured") {
		t.Fatalf("missing hint: %v", lines)
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/capped-books/book1/owner-view" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Config":{"ID":"book1"},"Version":3,"AsOf":"2026-12-10T00:00:00Z","Cash":"2000.00","SettledCash":"2000.00","Equity":"2000.00","Positions":{},"Sleeves":[],"Deposits":[]}`))
	})
	s := httptest.NewServer(loopbacktest.GoClientOnly(handler))
	defer s.Close()
	lines, err = appendBookSection(context.Background(), s.URL, "book1")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, `CAPPED BOOK "book1"`) || !strings.Contains(joined, "CURRENT LOCAL PAPER BOOK") {
		t.Fatalf("book section not rendered:\n%s", joined)
	}
}

func TestTUIActivityShowsNewestAndFollows(t *testing.T) {
	var latest atomic.Int64
	latest.Store(250)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		page := domain.ActivityPage{Mode: "paper_fixture", Through: latest.Load(), NextAfter: after}
		for n := after + 1; n <= page.Through && len(page.Items) < limit; n++ {
			page.Items = append(page.Items, domain.ActivityEvent{Sequence: n, Event: domain.Event{ID: fmt.Sprintf("event-%d.", n), Kind: "test.event"}})
			page.NextAfter = n
		}
		page.HasMore = page.NextAfter < page.Through
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(page)
	})
	s := httptest.NewServer(loopbacktest.GoClientOnly(handler))
	defer s.Close()

	m := newTUIModel(s.URL, 10, tuiTabIndex("activity"))
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 14})
	m = runFetchCmd(t, asTUI(t, updated))
	if got := strings.Join(m.contents["activity"], "\n"); !strings.Contains(got, "event-250.") || strings.Contains(got, "event-240.") {
		t.Fatalf("activity is not the newest 10 events:\n%s", got)
	}
	latest.Store(251)
	m = runFetchCmd(t, m)
	if !strings.Contains(m.View(), "event-251.") {
		t.Fatalf("follow did not scroll to the new event:\n%s", m.View())
	}
}

func TestTUIExecKeepsOutputUntilEnter(t *testing.T) {
	var out bytes.Buffer
	in := strings.NewReader("\n")
	e := &tuiExec{exec.Command("sh", "-c", "echo child-output; exit 3")}
	e.SetStdin(in)
	e.SetStdout(&out)
	e.SetStderr(&out)
	if err := e.Run(); err == nil {
		t.Fatal("child failure lost")
	}
	for _, want := range []string{"child-output", "exit status 3", "Press Enter"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}
	if in.Len() != 0 {
		t.Fatal("returned without waiting for Enter")
	}
}

func TestTUIHeaderFits80Columns(t *testing.T) {
	m := newTUIModel("http://127.0.0.1:40880", 10, 0)
	defer m.zones.Close()
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = asTUI(t, updated)
	m.loading = true
	for i, tab := range tuiTabs {
		m.tab = i
		header, _, _ := strings.Cut(m.View(), "\n")
		if got := lipgloss.Width(header); got > 80 || !strings.Contains(header, "9 Runs") {
			t.Fatalf("%s: header is %d columns: %q", tab.id, got, header)
		}
		if tab.id == "activity" && !strings.Contains(header, "follow") {
			t.Fatalf("follow state hidden: %q", header)
		}
	}
}

func TestIsTerminalRejectsDevNull(t *testing.T) {
	f, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if isTerminal(f) {
		t.Fatal("/dev/null counted as a terminal")
	}
}
