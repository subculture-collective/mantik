package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/harmonica"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/term"
	zone "github.com/lrstanley/bubblezone"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/experiment"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// Interactive Bubble Tea TUI (`mantik tui`, and bare `mantik` on a TTY).
// The line-based `supervise` command remains as the fallback when stdin or
// stdout is not a terminal, preserving scripted/piped behaviour.
//
// Tabs reuse the supervised readbacks (rendered into a viewport). The Runs
// tab launches existing CLI commands as subprocesses via tea.Exec: the TUI
// releases the terminal while a run executes, keeps its output on screen until
// Enter, then records a result line in the pane's run log.

// short is the title used when the full tab bar would not fit.
type tuiTab struct{ id, title, short string }

var tuiTabs = []tuiTab{
	{"overview", "Overview", "Home"},
	{"activity", "Activity", "Activity"},
	{"cases", "Cases", "Cases"},
	{"exceptions", "Exceptions", "Alerts"},
	{"portfolio", "Portfolio", "Book"},
	{"decisions", "Decisions", "Decide"},
	{"news", "News", "News"},
	{"library", "Library", "Lib"},
	{"runs", "Runs", "Runs"},
}

func tuiTabIndex(id string) int {
	for i, t := range tuiTabs {
		if t.id == id {
			return i
		}
	}
	return -1
}

// --- launchable runs -------------------------------------------------------

type tuiRunField struct {
	Key      string
	Prompt   string
	Required bool
	Default  string
}

type tuiRun struct {
	Name     string
	Desc     string
	Mutating bool
	Fields   []tuiRunField
	argv     func(vals map[string]string, base string) ([]string, error)
}

func flagArg(vals map[string]string, key, flag string, args []string) []string {
	if v := strings.TrimSpace(vals[key]); v != "" {
		return append(args, flag, v)
	}
	return args
}

func incubationArgv(action string, vals map[string]string, _ string) ([]string, error) {
	args := []string{"incubation", "--action", action}
	args = flagArg(vals, "id", "-id", args)
	args = flagArg(vals, "input", "-input", args)
	args = flagArg(vals, "credentials-file", "-credentials-file", args)
	args = flagArg(vals, "journal", "-journal", args)
	args = flagArg(vals, "database-env", "-database-env", args)
	args = flagArg(vals, "account-id", "-account-id", args)
	return args, nil
}

var tuiRuns = []tuiRun{
	{
		Name: "status", Desc: "Service status snapshot (read-only)",
		argv: func(_ map[string]string, base string) ([]string, error) {
			return []string{"status", "--api-url", base}, nil
		},
	},
	{
		Name: "operations", Desc: "Operations, exceptions and recovery attempts (read-only)",
		argv: func(_ map[string]string, base string) ([]string, error) {
			return []string{"operations", "--api-url", base}, nil
		},
	},
	{
		Name: "readiness", Desc: "Readiness for one capability scope (read-only)",
		Fields: []tuiRunField{{Key: "scope", Prompt: "scope", Default: "storage"}},
		argv: func(vals map[string]string, base string) ([]string, error) {
			scope := strings.TrimSpace(vals["scope"])
			if scope == "" {
				scope = "storage"
			}
			return []string{"readiness", "--api-url", base, "--scope", scope}, nil
		},
	},
	{
		Name: "cases", Desc: "Case catalogue (read-only)",
		argv: func(_ map[string]string, base string) ([]string, error) {
			return []string{"cases", "--api-url", base}, nil
		},
	},
	{
		Name: "incubation show", Desc: "Show incubation state for a book (read-only)",
		Fields: []tuiRunField{
			{Key: "database-env", Prompt: "database-env (env var name holding PostgreSQL URL)", Required: true},
			{Key: "id", Prompt: "book/gate id", Required: true},
		},
		argv: func(vals map[string]string, base string) ([]string, error) {
			return incubationArgv("show", vals, base)
		},
	},
	{
		Name: "incubation run", Desc: "Run one gated incubation cycle (paper orders; confirmation required)",
		Mutating: true,
		Fields: []tuiRunField{
			{Key: "id", Prompt: "book/gate id", Required: true},
			{Key: "input", Prompt: "reviewed incubation input JSON path", Required: true},
			{Key: "credentials-file", Prompt: "mode-0600 paper credentials JSON path", Required: true},
			{Key: "journal", Prompt: "absolute private paper adapter journal dir", Required: true},
			{Key: "database-env", Prompt: "database-env (env var name holding PostgreSQL URL)", Required: true},
			{Key: "account-id", Prompt: "expected paper account ID", Required: true},
		},
		argv: func(vals map[string]string, base string) ([]string, error) {
			return incubationArgv("run", vals, base)
		},
	},
	{
		Name: "demo", Desc: "Synthetic lifecycle demo (no service needed)",
		argv: func(_ map[string]string, _ string) ([]string, error) {
			return []string{"demo"}, nil
		},
	},
}

// --- messages --------------------------------------------------------------

type tuiFetchMsg struct {
	tab   string
	lines []string
	err   error
}

type tuiTickMsg time.Time

type tuiRunDoneMsg struct {
	name string
	err  error
}

// tuiAnimMsg drives the Harmonica spring one frame (~60fps) while the tab
// indicator is settling.
type tuiAnimMsg struct{}

// --- form (run parameters) -------------------------------------------------

type tuiForm struct {
	run     tuiRun
	fields  []tuiRunField
	idx     int
	input   textinput.Model
	values  map[string]string
	confirm bool
	argv    []string
	err     string
}

func newTUIForm(run tuiRun) *tuiForm {
	ti := textinput.New()
	ti.CharLimit = 512
	f := &tuiForm{run: run, fields: run.Fields, input: ti, values: map[string]string{}}
	if len(f.fields) > 0 {
		f.input.Placeholder = f.fields[0].Prompt
		if f.fields[0].Default != "" {
			f.input.SetValue(f.fields[0].Default)
		}
	}
	return f
}

func (f *tuiForm) focusCmd() tea.Cmd { return textinput.Blink }

func (f *tuiForm) advance() (done bool) {
	field := f.fields[f.idx]
	v := strings.TrimSpace(f.input.Value())
	if field.Required && v == "" {
		f.err = field.Key + " is required"
		return false
	}
	f.values[field.Key] = v
	f.err = ""
	f.idx++
	if f.idx >= len(f.fields) {
		return true
	}
	nf := f.fields[f.idx]
	f.input.Reset()
	f.input.Placeholder = nf.Prompt
	if nf.Default != "" {
		f.input.SetValue(nf.Default)
	}
	return false
}

// --- model -----------------------------------------------------------------

type tuiModel struct {
	base  string
	limit int

	width, height int
	tab           int

	spin     spinner.Model
	viewport viewport.Model
	loading  bool
	follow   bool
	showHelp bool
	status   string

	contents  map[string][]string
	sidebar   []string
	bookID    string
	runCursor int
	runLog    []string
	form      *tuiForm

	// Harmonica spring animating the tab indicator column. Near-critical
	// damping plus clamping to [indFrom, target] keeps it a glide, not a bounce.
	spring    harmonica.Spring
	indPos    float64
	indVel    float64
	indFrom   float64
	animating bool

	// BubbleZone mouse targets (tabs, run rows, confirm/cancel).
	zones *zone.Manager

	binary string
}

func newTUIModel(base string, limit, tab int) tuiModel {
	sp := spinner.New(spinner.WithSpinner(spinner.MiniDot))
	return tuiModel{
		base: base, limit: limit, tab: tab,
		spin: sp, viewport: viewport.New(80, 20),
		follow: true, contents: map[string][]string{},
		spring: harmonica.NewSpring(harmonica.FPS(60), 10.0, 0.9),
		zones:  zone.New(),
		binary: os.Args[0],
	}
}

// renderTabLabel is the single source for tab label styling, shared by the
// header rendering and the spring indicator offset computation.
func renderTabLabel(i int, active, compact bool) string {
	style, title := tuiTabOff, tuiTabs[i].title
	if active {
		style = tuiTabOn
	}
	if compact {
		style, title = style.Padding(0), tuiTabs[i].short
	}
	return style.Render(fmt.Sprintf("%d %s", i+1, title))
}

// tuiTabOffsets returns the start column of each tab in the header line. The
// full bar starts after " MANTIK " and one space; the compact bar drops the
// brand and the label padding so every tab fits 80 columns.
func tuiTabOffsets(compact bool) []int {
	offsets := make([]int, len(tuiTabs))
	col := len(" MANTIK ") + 1
	if compact {
		col = 0
	}
	for i := range tuiTabs {
		offsets[i] = col
		col += lipgloss.Width(renderTabLabel(i, false, compact)) + 1
	}
	return offsets
}

// tuiCompact reports whether the full tab bar would be cut off at width.
func tuiCompact(width int) bool {
	last := len(tuiTabs) - 1
	return width < tuiTabOffsets(false)[last]+lipgloss.Width(renderTabLabel(last, false, false))
}

// animCmd schedules the next spring frame.
func (m tuiModel) animCmd() tea.Cmd {
	return tea.Tick(16*time.Millisecond, func(time.Time) tea.Msg { return tuiAnimMsg{} })
}

// stepSpring advances the indicator spring one frame toward the active tab.
// It reports whether the animation is still running.
func (m *tuiModel) stepSpring() bool {
	target := float64(tuiTabOffsets(tuiCompact(m.width))[m.tab])
	m.indPos, m.indVel = m.spring.Update(m.indPos, m.indVel, target)
	lo, hi := m.indFrom, target
	if lo > hi {
		lo, hi = hi, lo
	}
	if m.indPos < lo {
		m.indPos = lo
	} else if m.indPos > hi {
		m.indPos = hi
	}
	if diff := m.indPos - target; diff > -0.05 && diff < 0.05 && m.indVel > -0.05 && m.indVel < 0.05 {
		m.indPos, m.indVel, m.animating = target, 0, false
		return false
	}
	return true
}

func (m tuiModel) tabID() string { return tuiTabs[m.tab].id }

func (m tuiModel) Init() tea.Cmd {
	return tea.Batch(m.spin.Tick, m.fetchCmd(), m.sidebarCmd(), m.tickCmd())
}

// sidebarVisible reports whether the wide-terminal sidebar participates in
// layout (hidden on the Runs tab and inside run forms, where width matters).
func (m tuiModel) sidebarVisible() bool {
	return m.width >= 110 && m.form == nil && m.tabID() != "runs"
}

func (m tuiModel) sidebarCmd() tea.Cmd {
	base := m.base
	return func() tea.Msg {
		lines, err := fetchSidebar(context.Background(), base)
		return tuiSidebarMsg{lines: lines, err: err}
	}
}

func (m tuiModel) tickCmd() tea.Cmd {
	return tea.Tick(5*time.Second, func(t time.Time) tea.Msg { return tuiTickMsg(t) })
}

func (m tuiModel) fetchCmd() tea.Cmd {
	tab := m.tabID()
	if tab == "runs" {
		return nil
	}
	base, limit, width, bookID := m.base, m.limit, m.width, m.bookID
	return func() tea.Msg {
		lines, err := fetchTUITab(context.Background(), base, limit, width, bookID, tab)
		return tuiFetchMsg{tab: tab, lines: lines, err: err}
	}
}

// appendBookSection renders the capped paper book owner view below the
// fixture-capital readback when a book is configured (--book/MANTIK_BOOK_ID).
// Without a book it explains what is missing instead of pretending the
// synthetic fixture portfolio is the real one.
func appendBookSection(ctx context.Context, base, bookID string) ([]string, error) {
	if strings.TrimSpace(bookID) == "" {
		return []string{
			"",
			"No capped paper book configured in this TUI.",
			"Point it at one with: mantik tui --book <book-id>  (or env MANTIK_BOOK_ID)",
			"Create/bind the book first (mantik book / incubation init); see docs/reference/owner-book-controls.md.",
		}, nil
	}
	var v account.OwnerBookView
	if err := ownerBookRequest(ctx, base, "/v1/capped-books/"+bookID+"/owner-view", nil, &v); err != nil {
		return []string{"", fmt.Sprintf("CAPPED BOOK %q: unavailable (%s)", bookID, err.Error())}, nil
	}
	if v.Config.ID != bookID {
		return []string{"", fmt.Sprintf("CAPPED BOOK %q: readback identity differs", bookID)}, nil
	}
	var buf bytes.Buffer
	if err := outputOwnerBook(&buf, v, "terminal"); err != nil {
		return nil, err
	}
	lines := []string{"", fmt.Sprintf("CAPPED BOOK %q:", bookID)}
	return append(lines, strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")...), nil
}

// fetchActivityTail returns the newest limit events. The API only pages
// forward, so one read finds the current history boundary and a second reads
// the window that ends there. The window is the API's page maximum, which
// leaves room for gaps in the event sequence.
func fetchActivityTail(ctx context.Context, base string, limit int) (domain.ActivityPage, error) {
	read := func(q storage.ActivityQuery) (domain.ActivityPage, error) {
		v := url.Values{"after": {strconv.FormatInt(q.After, 10)}, "limit": {strconv.Itoa(q.Limit)}}
		if q.Through != nil {
			v.Set("through", strconv.FormatInt(*q.Through, 10))
		}
		var page domain.ActivityPage
		if err := requestWithQuery(ctx, base, "/v1/activity", nil, &page, v, 8<<20); err != nil {
			return page, err
		}
		return page, validateActivityPage(page, q)
	}
	head, err := read(storage.ActivityQuery{Limit: 1})
	if err != nil {
		return head, err
	}
	const window = 100
	page, err := read(storage.ActivityQuery{After: max(0, head.Through-window), Through: &head.Through, Limit: window})
	if err == nil && len(page.Items) > limit {
		page.Items = page.Items[len(page.Items)-limit:]
	}
	return page, err
}

// fetchTUITab renders one supervised readback to plain lines.
func fetchTUITab(ctx context.Context, base string, limit, width int, bookID, tab string) ([]string, error) {
	var buf bytes.Buffer
	render := func(err error) ([]string, error) {
		if err != nil {
			return nil, err
		}
		return strings.Split(strings.TrimRight(buf.String(), "\n"), "\n"), nil
	}
	switch tab {
	case "overview":
		broker, err := fetchBrokerAccount(ctx, base)
		if err != nil {
			return render(err)
		}
		if broker.Configured {
			feeds, err := liveFeedLines(ctx, base)
			if err != nil {
				return render(err)
			}
			return append(brokerAccountLines(broker), feeds...), nil
		}
		var s domain.Snapshot
		if err := request(ctx, base, "/v1/status", nil, &s); err != nil {
			return render(err)
		}
		fmt.Fprintf(&buf, "MODE          %s\nCASE          %s\nSTATE         %s\nOBSERVATIONS  %d\nEVENTS        %d\n", s.Mode, s.State.Case.ID, s.State.Case.Status, s.ObservationCount, len(s.Events))
		start := len(s.Events) - 10
		if start < 0 {
			start = 0
		}
		for _, e := range s.Events[start:] {
			fmt.Fprintf(&buf, "%s  %s  %s\n", e.At.Format(time.RFC3339), e.Kind, e.ID)
		}
		return render(nil)
	case "activity":
		page, err := fetchActivityTail(ctx, base, limit)
		if err != nil {
			return render(err)
		}
		return render(renderActivity(&buf, page))
	case "cases":
		var c domain.CaseCatalog
		if err := request(ctx, base, "/v1/cases", nil, &c); err != nil {
			return render(err)
		}
		return render(renderCasePage(&buf, c, 0, limit, false))
	case "exceptions":
		v := url.Values{"limit": {strconv.Itoa(limit)}}
		var page domain.ExceptionPage
		if err := requestWithQuery(ctx, base, "/v1/exceptions", nil, &page, v, 8<<20); err != nil {
			return render(err)
		}
		return render(renderExceptionPage(&buf, page))
	case "portfolio":
		broker, err := fetchBrokerAccount(ctx, base)
		if err != nil {
			return render(err)
		}
		p, err := fetchPortfolio(ctx, base)
		if err != nil {
			return render(err)
		}
		bookLines, _ := appendBookSection(ctx, base, bookID)
		if broker.Configured && p.Unbound { // the fixture portfolio is not in use
			return append(brokerAccountLines(broker), bookLines...), nil
		}
		if err := renderPortfolio(&buf, p, 0, limit, false); err != nil {
			return render(err)
		}
		chartLines := portfolioBarChart(p, width-8)
		textLines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
		lines := append(append(chartLines, textLines...), bookLines...)
		if broker.Configured {
			lines = append(append(brokerAccountLines(broker), ""), lines...)
		}
		return lines, nil
	case "decisions":
		var c storage.PaperDecisionCatalog
		if err := requestBounded(ctx, base, "/v1/paper-decisions", nil, &c, nil, 1<<20, true); err != nil {
			return render(err)
		}
		fmt.Fprintf(&buf, "receiver %s · %d finalized decisions\n", c.ReceiverID, len(c.Records))
		for _, r := range c.Records {
			fmt.Fprintf(&buf, "%s  strategy=%s  action=%s  reason=%s  at=%s\n",
				r.Command.ID, r.Command.StrategyID, r.Evaluation.Action, r.Evaluation.ReasonCode, r.FinalizedAt.Format(time.RFC3339))
		}
		return render(nil)
	case "news":
		c, err := fetchNewsCatalog(ctx, base)
		if err != nil {
			return render(err)
		}
		return render(renderNewsPage(&buf, c, 0, limit, false))
	case "library":
		var c experiment.Catalog
		if err := request(ctx, base, "/v1/library", nil, &c); err != nil {
			return render(err)
		}
		return render(renderMethodCatalog(&buf, c))
	}
	return render(errors.New("unknown tab " + tab))
}

func (m *tuiModel) applyContent() {
	lines := colorizeLines(m.tabID(), m.contents[m.tabID()])
	m.viewport.SetContent(strings.Join(lines, "\n"))
	if m.tabID() == "activity" && m.follow {
		m.viewport.GotoBottom()
	}
}

func (m *tuiModel) runsLines() []string {
	lines := []string{"RUNS — ↑↓ select, Enter to start. Mutating runs ask for confirmation.", ""}
	for i, r := range tuiRuns {
		cursor := "  "
		if i == m.runCursor {
			cursor = "▸ "
		}
		tag := ""
		if r.Mutating {
			tag = " [confirm]"
		}
		line := fmt.Sprintf("%s%-18s %s%s", cursor, r.Name, r.Desc, tag)
		if m.zones != nil {
			line = m.zones.Mark(fmt.Sprintf("run-%d", i), line)
		}
		lines = append(lines, line)
	}
	if len(m.runLog) > 0 {
		lines = append(lines, "", "Recent runs:")
		lines = append(lines, m.runLog...)
	}
	return lines
}

func (m *tuiModel) launchCmd(argv []string, name string) tea.Cmd {
	bin := m.binary
	if bin == "" {
		bin = "mantik"
	}
	return tea.Exec(&tuiExec{exec.Command(bin, argv...)}, func(err error) tea.Msg {
		return tuiRunDoneMsg{name: name, err: err}
	})
}

// tuiExec runs a child on the released terminal and waits for Enter, because
// the alt screen covers the child's output as soon as Run returns.
type tuiExec struct{ *exec.Cmd }

func (e *tuiExec) SetStdin(r io.Reader)  { e.Stdin = r }
func (e *tuiExec) SetStdout(w io.Writer) { e.Stdout = w }
func (e *tuiExec) SetStderr(w io.Writer) { e.Stderr = w }

func (e *tuiExec) Run() error {
	err := e.Cmd.Run()
	if err != nil {
		_, _ = fmt.Fprintln(e.Stderr, "run failed:", err)
	}
	_, _ = fmt.Fprint(e.Stdout, "\nPress Enter to return to the TUI. ")
	_, _ = bufio.NewReader(e.Stdin).ReadString('\n')
	return err
}

// startFormOrLaunch begins the parameter form for the selected run, or
// launches immediately when the run has no fields and is read-only.
func (m *tuiModel) startFormOrLaunch() tea.Cmd {
	run := tuiRuns[m.runCursor]
	if len(run.Fields) == 0 && !run.Mutating {
		argv, err := run.argv(map[string]string{}, m.base)
		if err != nil {
			m.status = err.Error()
			return nil
		}
		m.status = "running: " + strings.Join(argv, " ")
		return m.launchCmd(argv, run.Name)
	}
	m.form = newTUIForm(run)
	if len(run.Fields) == 0 {
		// Mutating without fields: go straight to confirmation.
		argv, err := run.argv(map[string]string{}, m.base)
		if err != nil {
			m.status = err.Error()
			m.form = nil
			return nil
		}
		m.form.argv = argv
		m.form.confirm = true
		return nil
	}
	return textinput.Blink
}

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.indPos = float64(tuiTabOffsets(tuiCompact(m.width))[m.tab])
		m.indFrom, m.indVel, m.animating = m.indPos, 0, false
		m.resizeViewport()
		return m, nil
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case tuiTickMsg:
		if m.form == nil {
			if m.tabID() == "activity" && !m.follow {
				return m, tea.Batch(m.sidebarCmd(), m.tickCmd()) // paused: keep these events
			}
			m.loading = true
			return m, tea.Batch(m.fetchCmd(), m.sidebarCmd(), m.tickCmd())
		}
		return m, m.tickCmd()
	case tuiSidebarMsg:
		if msg.err != nil {
			m.sidebar = []string{"unavailable"}
		} else {
			m.sidebar = msg.lines
		}
		return m, nil
	case tuiFetchMsg:
		m.loading = false
		if msg.err != nil {
			m.status = "STALE: " + msg.tab + " read failed: " + msg.err.Error()
			return m, nil
		}
		isCurrent := msg.tab == m.tabID()
		m.contents[msg.tab] = msg.lines
		m.status = ""
		if isCurrent {
			m.applyContent()
		}
		return m, nil
	case tuiRunDoneMsg:
		outcome := "ok"
		if msg.err != nil {
			outcome = "error: " + msg.err.Error()
		}
		line := fmt.Sprintf("%s  %-18s %s", time.Now().Format("15:04:05"), msg.name, outcome)
		m.runLog = append([]string{line}, m.runLog...)
		if len(m.runLog) > 10 {
			m.runLog = m.runLog[:10]
		}
		m.status = "run finished: " + line
		m.contents["runs"] = m.runsLines()
		if m.tabID() == "runs" {
			m.applyContent()
		}
		return m, m.fetchCmd()
	case tuiAnimMsg:
		if m.animating && m.stepSpring() {
			return m, m.animCmd()
		}
		return m, nil
	case tea.MouseMsg:
		if cmd, handled := m.handleMouse(msg); handled {
			return m, cmd
		}
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(msg)
		return m, cmd
	case tea.KeyMsg:
		if m.form != nil {
			return m.updateForm(msg)
		}
		return m.updateKeys(msg)
	}
	// Everything else (mouse wheel etc.) goes to the viewport.
	var cmd tea.Cmd
	m.viewport, cmd = m.viewport.Update(msg)
	return m, cmd
}

func (m *tuiModel) resizeViewport() {
	w := m.width - 4
	if m.sidebarVisible() {
		w -= 34 // sidebar box (28 content + padding/border) plus gap
	}
	h := m.height - 7
	if m.showHelp {
		h--
	}
	if w < 10 {
		w = 10
	}
	if h < 3 {
		h = 3
	}
	m.viewport.Width = w
	m.viewport.Height = h
}

// handleMouse routes left-clicks on BubbleZone targets: tabs switch views,
// run rows select (click again launches), confirm/cancel buttons act on the
// form. Everything else (wheel etc.) falls through to the viewport.
func (m *tuiModel) handleMouse(msg tea.MouseMsg) (tea.Cmd, bool) {
	if m.zones == nil || msg.Button != tea.MouseButtonLeft || msg.Action != tea.MouseActionRelease {
		return nil, false
	}
	if m.form != nil && m.form.confirm {
		f := m.form
		if m.zones.Get("form-confirm").InBounds(msg) {
			m.form = nil
			m.status = "running: " + strings.Join(f.argv, " ")
			return m.launchCmd(f.argv, f.run.Name), true
		}
		if m.zones.Get("form-cancel").InBounds(msg) {
			m.form = nil
			m.status = "run cancelled"
			return nil, true
		}
		return nil, false
	}
	if m.form != nil {
		return nil, false
	}
	for i, t := range tuiTabs {
		if m.zones.Get("tab-" + t.id).InBounds(msg) {
			m.tab = i
			return m.onTabChange(), true
		}
	}
	if m.tabID() == "runs" {
		for i := range tuiRuns {
			if m.zones.Get(fmt.Sprintf("run-%d", i)).InBounds(msg) {
				if m.runCursor != i {
					m.runCursor = i
					m.contents["runs"] = m.runsLines()
					m.applyContent()
					return nil, true
				}
				return m.startFormOrLaunch(), true
			}
		}
	}
	return nil, false
}

func (m *tuiModel) updateKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "q":
		if m.zones != nil {
			m.zones.Close()
		}
		return m, tea.Quit
	case "tab", "right":
		m.tab = (m.tab + 1) % len(tuiTabs)
		return m, m.onTabChange()
	case "shift+tab", "left":
		m.tab = (m.tab - 1 + len(tuiTabs)) % len(tuiTabs)
		return m, m.onTabChange()
	case "r":
		m.loading = true
		if m.tabID() == "runs" {
			m.contents["runs"] = m.runsLines()
			m.applyContent()
			return m, nil
		}
		return m, m.fetchCmd()
	case "f":
		m.follow = !m.follow
		if m.follow && m.tabID() == "activity" {
			m.viewport.GotoBottom()
			return m, m.fetchCmd()
		}
		return m, nil
	case "?":
		m.showHelp = !m.showHelp
		m.resizeViewport()
		return m, nil
	case "up", "k":
		if m.tabID() == "runs" {
			if m.runCursor > 0 {
				m.runCursor--
			}
			m.contents["runs"] = m.runsLines()
			m.applyContent()
			return m, nil
		}
	case "down", "j":
		if m.tabID() == "runs" {
			if m.runCursor < len(tuiRuns)-1 {
				m.runCursor++
			}
			m.contents["runs"] = m.runsLines()
			m.applyContent()
			return m, nil
		}
	case "enter":
		if m.tabID() == "runs" {
			return m, m.startFormOrLaunch()
		}
		return m, nil
	default:
		if n, err := strconv.Atoi(msg.String()); err == nil && n >= 1 && n <= len(tuiTabs) {
			m.tab = n - 1
			return m, m.onTabChange()
		}
	}
	var cmd tea.Cmd
	m.viewport, cmd = m.viewport.Update(msg)
	return m, cmd
}

func (m *tuiModel) onTabChange() tea.Cmd {
	if m.tabID() == "runs" {
		m.contents["runs"] = m.runsLines()
	}
	m.applyContent()
	m.indFrom = m.indPos
	m.animating = true
	if m.tabID() == "runs" {
		return m.animCmd()
	}
	m.viewport.GotoTop()
	m.loading = true
	return tea.Batch(m.fetchCmd(), m.sidebarCmd(), m.animCmd())
}

func (m *tuiModel) updateForm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := m.form
	if f.confirm {
		switch msg.String() {
		case "esc", "n":
			m.form = nil
			m.status = "run cancelled"
			return m, nil
		case "y": // not Enter: a double Enter on the last field must not launch
			m.form = nil
			m.status = "running: " + strings.Join(f.argv, " ")
			return m, m.launchCmd(f.argv, f.run.Name)
		}
		return m, nil
	}
	switch msg.String() {
	case "esc", "ctrl+c":
		m.form = nil
		m.status = "run cancelled"
		return m, nil
	case "enter":
		if f.advance() {
			argv, err := f.run.argv(f.values, m.base)
			if err != nil {
				m.status = err.Error()
				m.form = nil
				return m, nil
			}
			fm := m.form
			if fm.run.Mutating {
				fm.argv = argv
				fm.confirm = true
				return m, nil
			}
			m.form = nil
			m.status = "running: " + strings.Join(argv, " ")
			return m, m.launchCmd(argv, fm.run.Name)
		}
		return m, textinput.Blink
	}
	var cmd tea.Cmd
	f.input, cmd = f.input.Update(msg)
	m.form = f
	return m, cmd
}

// --- styling + view --------------------------------------------------------

var (
	tuiAccent  = lipgloss.NewStyle().Foreground(lipgloss.Color("#f472b6")).Bold(true)
	tuiDim     = lipgloss.NewStyle().Foreground(lipgloss.Color("#94a3b8"))
	tuiErr     = lipgloss.NewStyle().Foreground(lipgloss.Color("#f87171"))
	tuiOk      = lipgloss.NewStyle().Foreground(lipgloss.Color("#34d399"))
	tuiWarn    = lipgloss.NewStyle().Foreground(lipgloss.Color("#fbbf24"))
	tuiTabOn   = lipgloss.NewStyle().Foreground(lipgloss.Color("#ffffff")).Background(lipgloss.Color("#6366f1")).Bold(true).Padding(0, 1)
	tuiTabOff  = lipgloss.NewStyle().Foreground(lipgloss.Color("#c7d2fe")).Background(lipgloss.Color("#312e81")).Padding(0, 1)
	tuiHeadBg  = lipgloss.NewStyle().Background(lipgloss.Color("#312e81"))
	tuiBox     = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("#4c4f6e")).Padding(0, 1)
	tuiCursorL = lipgloss.NewStyle().Foreground(lipgloss.Color("#f472b6")).Bold(true)
	tuiKeyCap  = lipgloss.NewStyle().Foreground(lipgloss.Color("#e0e7ff")).Background(lipgloss.Color("#4338ca")).Padding(0, 1).Bold(true)
)

func (m tuiModel) View() string {
	if m.width < 40 || m.height < 10 {
		return fmt.Sprintf("terminal too small (%dx%d); resize to at least 40x10", m.width, m.height)
	}
	var b strings.Builder

	// Header bar: title, tabs, right-aligned status cluster — all on the
	// same indigo background so the bar reads as one strip.
	var left strings.Builder
	compact := tuiCompact(m.width)
	if !compact {
		left.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("#f9a8d4")).Background(lipgloss.Color("#312e81")).Bold(true).Render(" MANTIK "))
		left.WriteString(tuiHeadBg.Render(" "))
	}
	for i, t := range tuiTabs {
		rendered := renderTabLabel(i, i == m.tab, compact)
		if m.zones != nil {
			rendered = m.zones.Mark("tab-"+t.id, rendered)
		}
		left.WriteString(rendered)
		left.WriteString(tuiHeadBg.Render(" "))
	}
	var rightParts []string
	followPill := ""
	if m.loading {
		rightParts = append(rightParts, tuiHeadBg.Render(m.spin.View()))
	}
	if m.tabID() == "activity" {
		state, bg := "follow", "#34d399"
		if !m.follow {
			state, bg = "paused", "#fbbf24"
		}
		pill := lipgloss.NewStyle().Foreground(lipgloss.Color("#312e81")).Background(lipgloss.Color(bg)).Bold(true)
		followPill = pill.Render(" " + state + " ")
		rightParts = append(rightParts, followPill)
	}
	host := strings.TrimPrefix(m.base, "http://")
	rightParts = append(rightParts, tuiHeadBg.Render(" "+host+" · "+time.Now().Format("15:04:05")+" "))
	right := strings.Join(rightParts, tuiHeadBg.Render(" "))
	if lipgloss.Width(left.String())+1+lipgloss.Width(right) > m.width {
		right = followPill // the footer already names the host
	}
	spacer := m.width - lipgloss.Width(left.String()) - lipgloss.Width(right)
	if spacer < 1 {
		spacer = 1
	}
	b.WriteString(left.String() + tuiHeadBg.Render(strings.Repeat(" ", spacer)) + right + "\n")
	// Spring-animated indicator under the active tab.
	if pad := int(m.indPos); pad > 0 {
		b.WriteString(strings.Repeat(" ", pad))
	} else if m.indPos > 0 {
		b.WriteString(" ")
	}
	b.WriteString(tuiAccent.Render("▲") + "\n")

	// Body.
	if m.form != nil {
		b.WriteString(m.formView())
	} else if m.sidebarVisible() {
		b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, tuiBox.Render(m.viewport.View()), m.sidebarView()))
	} else {
		b.WriteString(tuiBox.Render(m.viewport.View()))
	}
	b.WriteString("\n")

	if m.showHelp {
		b.WriteString(tuiDim.Render("tab/shift+tab or 1-9 switch view · r refresh · f toggle follow (activity) · ↑↓ select run · enter start run · click tabs/runs · esc cancel · q quit") + "\n")
	}
	// Footer: semantic status on the left, key-cap hints on the right.
	status := m.status
	switch {
	case status == "":
		status = tuiDim.Render(strings.TrimPrefix(m.base, "http://"))
	case strings.HasPrefix(status, "STALE"):
		status = tuiErr.Render(status)
	case strings.HasPrefix(status, "running:"):
		status = tuiWarn.Render(status)
	case strings.HasPrefix(status, "run finished"):
		status = tuiOk.Render(status)
	default:
		status = tuiDim.Render(status)
	}
	hints := tuiKeyCap.Render("tab") + tuiDim.Render(" switch · ") +
		tuiKeyCap.Render("r") + tuiDim.Render(" refresh · ") +
		tuiKeyCap.Render("f") + tuiDim.Render(" follow · ") +
		tuiKeyCap.Render("?") + tuiDim.Render(" help · ") +
		tuiKeyCap.Render("q") + tuiDim.Render(" quit")
	fspacer := m.width - lipgloss.Width(status) - lipgloss.Width(hints)
	if fspacer < 1 {
		fspacer = 1
	}
	b.WriteString(status + strings.Repeat(" ", fspacer) + hints)
	if m.zones != nil {
		return m.zones.Scan(b.String())
	}
	return b.String()
}

// sidebarView renders the "at a glance" panel from the last /v1/status
// snapshot, padded to the main viewport height.
func (m tuiModel) sidebarView() string {
	lines := []string{tuiAccent.Render("AT A GLANCE"), ""}
	src := m.sidebar
	if len(src) == 0 {
		src = []string{"loading…"}
	}
	for _, l := range src {
		lines = append(lines, colorizeOverviewLine(truncateRunes(l, 28)))
	}
	for len(lines) < m.viewport.Height {
		lines = append(lines, "")
	}
	content := lipgloss.NewStyle().Width(28).Render(strings.Join(lines, "\n"))
	return tuiBox.Render(content)
}

func (m tuiModel) formView() string {
	f := m.form
	var b strings.Builder
	if f.confirm {
		b.WriteString(tuiAccent.Render(f.run.Name+" — confirm run") + "\n\n")
		b.WriteString("  mantik " + strings.Join(f.argv, " ") + "\n\n")
		confirm := "  [ y ] run"
		cancel := "  [ esc ] cancel"
		if m.zones != nil {
			confirm = m.zones.Mark("form-confirm", confirm)
			cancel = m.zones.Mark("form-cancel", cancel)
		}
		b.WriteString(confirm + "   " + cancel + "\n")
		return tuiBox.Render(b.String())
	}
	b.WriteString(tuiAccent.Render(f.run.Name) + tuiDim.Render(fmt.Sprintf("  (field %d/%d) ", f.idx+1, len(f.fields))) + "\n\n")
	if f.err != "" {
		b.WriteString(tuiErr.Render(f.err) + "\n\n")
	}
	b.WriteString("  " + f.input.View() + "\n\n")
	b.WriteString(tuiDim.Render("Enter: next · esc: cancel") + "\n")
	return tuiBox.Render(b.String())
}

// --- entry point -----------------------------------------------------------

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(f.Fd()) // /dev/null is a character device too
}

func runBubbleTUI(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("tui", flag.ContinueOnError)
	fs.SetOutput(errOut)
	base := fs.String("api-url", defaultURL, "service HTTP origin")
	limit := fs.Int("limit", 10, "items per page, 1..100")
	view := fs.String("view", "overview", "overview, activity, cases, news, portfolio, decisions, exceptions, library or runs")
	book := fs.String("book", os.Getenv("MANTIK_BOOK_ID"), "capped paper book ID shown on the Portfolio tab (or env MANTIK_BOOK_ID)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	u, err := url.Parse(*base)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
		return errors.New("api-url must be an HTTP origin without credentials or a path")
	}
	tab := tuiTabIndex(*view)
	if fs.NArg() != 0 || tab < 0 {
		return errors.New("unexpected tui arguments")
	}
	if *book != "" && !ownerBookID.MatchString(*book) {
		return errors.New("invalid book ID")
	}
	if err := (storage.ActivityQuery{Limit: *limit}).Validate(); err != nil {
		return err
	}
	// Non-interactive use (pipes, tests, scripts) keeps the line-based UI.
	if !isTerminal(out) || !isTerminal(os.Stdin) {
		legacy := *view
		if legacy == "overview" || legacy == "runs" {
			legacy = "activity"
		}
		return runSupervise(ctx, []string{"--api-url", *base, "--limit", strconv.Itoa(*limit), "--view", legacy}, out, errOut)
	}
	model := newTUIModel(*base, *limit, tab)
	model.bookID = *book
	p := tea.NewProgram(model, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithContext(ctx))
	if _, err := p.Run(); err != nil {
		if errors.Is(err, tea.ErrInterrupted) || errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	return nil
}
