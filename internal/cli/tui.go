package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"git.subcult.tv/subculture-collective/mantik/internal/commands"
	"git.subcult.tv/subculture-collective/mantik/internal/hostjob"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// The terminal app (`mantik tui`, and bare `mantik` on a terminal) has tabs,
// each with sections. A section loads a page or a table; a table row has a
// detail that opens beside it. Anything that takes time or changes something
// runs in the background as a job, so the app never blocks.
//
// The line-based `supervise` command remains for pipes and scripts.

// tuiEnv is what loaders and actions share. Loaders run concurrently.
type tuiEnv struct {
	ctx    context.Context
	base   string
	dir    string // private state directory
	binary string // this program, for the commands the app starts
	limit  int
	// What runs in the background on this machine.
	units  func(context.Context) ([]tuiUnit, error)
	log    func(context.Context, tuiUnit) ([]string, error)
	safety func(context.Context, tuiUnit) safetyResult

	runner *hostjob.Runner // commands the app started

	mu      sync.Mutex
	book    string
	cache   map[string]tuiCached
	lookups []string // stocks opened by name
	path    string   // record list to show
}

func (e *tuiEnv) bookID() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.book
}

func (e *tuiEnv) setBook(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.book = id
}

type tuiTab struct {
	id, title string
	sections  []*tuiSection
}

type tuiSection struct {
	id, title string
	every     time.Duration // how old its data may get
	load      func(context.Context, *tuiEnv) (tuiPane, error)
	actions   []tuiAction
}

// tuiPane is what a section shows: a table when it has columns, else a page.
type tuiPane struct {
	head    func(width int) []string // above a table
	columns []tuiColumn
	rows    []tuiRow
	page    func(width int) []string
	empty   string // shown instead of a table without rows
	home    *homeData
}

type tuiAction struct {
	key, label string
	// run acts on the selected row, which is nil when there is none.
	run func(m *tuiModel, row *tuiRow) tea.Cmd
}

// sectionState is one section's data and cursor.
type sectionState struct {
	pane     tuiPane
	loadedAt time.Time
	loading  bool
	again    bool // load once more when the current load ends
	err      error

	rows   []tuiRow // after filter and sort
	cursor int
	key    string // selected row, kept across refreshes
	offset int
	filter string
	sort   int // column; -1 keeps the loaded order
	desc   bool

	open         bool // detail fills the screen
	detailScroll int
	details      map[string]*rowDetail
}

func newSectionState() *sectionState {
	return &sectionState{sort: -1, details: map[string]*rowDetail{}}
}

type rowDetail struct {
	draw    func(width int) []string
	at      time.Time
	loading bool
	err     error
}

type (
	tuiTickMsg   time.Time
	tuiLoadedMsg struct {
		section *tuiSection
		pane    tuiPane
		err     error
		at      time.Time
	}
	tuiSettledMsg struct {
		section *tuiSection
		key     string
	}
	tuiDetailMsg struct {
		section *tuiSection
		key     string
		draw    func(width int) []string
		err     error
		at      time.Time
	}
	tuiJobDoneMsg struct{ job *tuiJob }
)

// tuiOverlay is a box over the app that takes every key while it is open.
type tuiOverlay interface {
	key(m *tuiModel, msg tea.KeyMsg) tea.Cmd
	view(m *tuiModel, width, height int) string
}

// tuiHit is one clickable area of the last drawn screen.
type tuiHit struct {
	x0, x1, y0, y1 int
	act            func(m *tuiModel) tea.Cmd
}

type tuiModel struct {
	env           *tuiEnv
	tabs          []tuiTab
	tab           int
	current       []int // section per tab
	states        map[*tuiSection]*sectionState
	width, height int

	overlay   tuiOverlay
	filtering bool
	filter    textinput.Model

	notice     string
	noticeTone tone
	noticeAt   time.Time

	home  *homeData
	rest  time.Duration // how long the cursor rests before a detail loads
	hits  []tuiHit
	split int // column where the side detail starts; 0 without one
	body  int // body rows on the last screen
	now   func() time.Time
}

func newTUIModel(ctx context.Context, base, dir, book string, limit int) *tuiModel {
	m := &tuiModel{
		env: &tuiEnv{ctx: ctx, runner: hostjob.NewRunner(ctx), base: base, dir: dir, binary: commands.Binary(), book: book, limit: limit, units: serviceUnits, log: unitLog, safety: supervisorSafety}, tabs: tuiTabs(),
		states: map[*tuiSection]*sectionState{}, filter: tuiInput(""), now: time.Now, rest: 200 * time.Millisecond,
	}
	m.current = make([]int, len(m.tabs))
	return m
}

func tuiInput(value string) textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.CharLimit = 512
	ti.Cursor.SetMode(cursor.CursorStatic)
	ti.SetValue(value)
	ti.CursorEnd()
	return ti
}

func (m *tuiModel) section() *tuiSection { return m.tabs[m.tab].sections[m.current[m.tab]] }

func (m *tuiModel) state(s *tuiSection) *sectionState {
	st := m.states[s]
	if st == nil {
		st = newSectionState()
		m.states[s] = st
	}
	return st
}

func (m *tuiModel) find(tab, section string) (*tuiSection, int, int) {
	for i, t := range m.tabs {
		for j, s := range t.sections {
			if t.id == tab && (section == "" || s.id == section) {
				return s, i, j
			}
		}
	}
	return nil, -1, -1
}

// goTo opens a tab, and a section of it when one is named.
func (m *tuiModel) goTo(tab, section string) tea.Cmd {
	_, i, j := m.find(tab, section)
	if i < 0 {
		return nil
	}
	m.tab = i
	if section != "" {
		m.current[i] = j
	}
	m.stopFilter()
	return m.refresh(false)
}

func (m *tuiModel) say(t tone, text string) { m.notice, m.noticeTone, m.noticeAt = text, t, m.now() }

func (m *tuiModel) Init() tea.Cmd { return tea.Batch(m.refresh(true), m.loadHome(), tuiTick()) }

func tuiTick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tuiTickMsg(t) })
}

// refresh loads the open section when it is old, or always when forced.
func (m *tuiModel) refresh(force bool) tea.Cmd {
	s := m.section()
	st := m.state(s)
	if !force && m.now().Sub(st.loadedAt) < s.every {
		return m.settle()
	}
	if force {
		m.env.forget()
		st.again = st.loading
		for _, d := range st.details {
			d.at = time.Time{}
		}
	}
	return tea.Batch(m.loadSection(s), m.settle())
}

func (m *tuiModel) loadHome() tea.Cmd {
	s, _, _ := m.find("home", "")
	return m.loadSection(s)
}

func (m *tuiModel) loadSection(s *tuiSection) tea.Cmd {
	st, env := m.state(s), m.env
	if st.loading {
		return nil
	}
	st.loading = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(env.ctx, 40*time.Second)
		defer cancel()
		pane, err := s.load(ctx, env)
		return tuiLoadedMsg{s, pane, err, time.Now()}
	}
}

// settle loads the selected row's detail once the cursor has rested on it.
func (m *tuiModel) settle() tea.Cmd {
	s := m.section()
	st := m.state(s)
	row := st.selected()
	if row == nil || row.load == nil {
		return nil
	}
	key := row.key
	return tea.Tick(m.rest, func(time.Time) tea.Msg { return tuiSettledMsg{s, key} })
}

func (m *tuiModel) loadDetail(s *tuiSection, key string) tea.Cmd {
	st := m.state(s)
	row := st.selected()
	if s != m.section() || row == nil || row.key != key || row.load == nil || m.split == 0 && !st.open {
		return nil
	}
	d := st.details[key]
	if d == nil {
		d = &rowDetail{}
		st.details[key] = d
	}
	if d.loading || !d.at.IsZero() && m.now().Sub(d.at) < time.Minute {
		return nil
	}
	d.loading = true
	load := row.load
	return func() tea.Msg {
		draw, err := load()
		return tuiDetailMsg{s, key, draw, err, time.Now()}
	}
}

func (st *sectionState) selected() *tuiRow {
	if st.cursor < 0 || st.cursor >= len(st.rows) {
		return nil
	}
	return &st.rows[st.cursor]
}

// arrange applies the filter and the order, and keeps the selected row.
func (st *sectionState) arrange() {
	st.rows = st.rows[:0:0]
	words := strings.Fields(strings.ToLower(st.filter))
	for _, r := range st.pane.rows {
		text := r.text()
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) }) {
			st.rows = append(st.rows, r)
		}
	}
	sortRows(st.rows, st.sort, st.desc)
	for i, r := range st.rows {
		if r.key == st.key {
			st.cursor = i
			return
		}
	}
	st.move(0)
}

func (st *sectionState) move(by int) {
	st.cursor = max(0, min(len(st.rows)-1, st.cursor+by))
	if row := st.selected(); row != nil && row.key != st.key {
		st.key = row.key
		st.detailScroll = 0
	}
}

func (m *tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, m.settle()
	case tuiTickMsg:
		return m, tea.Batch(m.tick(), tuiTick())
	case tuiLoadedMsg:
		st := m.state(msg.section)
		st.loading, st.err, st.loadedAt = false, msg.err, msg.at
		if st.again { // what was loading when the reader asked again is old
			st.again = false
			return m, m.loadSection(msg.section)
		}
		if msg.err == nil || len(st.pane.rows) == 0 && st.pane.page == nil {
			st.pane = msg.pane
			st.arrange()
		}
		if msg.pane.home != nil {
			m.home = msg.pane.home
			if m.env.bookID() == "" {
				m.env.setBook(msg.pane.home.BookID)
			}
		}
		return m, m.settle()
	case tuiSettledMsg:
		return m, m.loadDetail(msg.section, msg.key)
	case tuiDetailMsg:
		d := m.state(msg.section).details[msg.key]
		if d == nil {
			return m, nil
		}
		d.loading, d.err, d.at = false, msg.err, msg.at
		if msg.err == nil {
			d.draw = msg.draw
		}
		return m, nil
	case tuiJobDoneMsg:
		return m, m.jobDone(msg.job)
	case tuiKalshiBookMsg:
		return m, m.kalshiBookDone(msg)
	case tea.MouseMsg:
		return m, m.mouse(msg)
	case tea.KeyMsg:
		return m, m.key(msg)
	}
	return m, nil
}

func (m *tuiModel) tick() tea.Cmd {
	if m.notice != "" && m.now().Sub(m.noticeAt) > 12*time.Second {
		m.notice = ""
	}
	if m.overlay != nil {
		return nil
	}
	cmds := []tea.Cmd{}
	s := m.section()
	if st := m.state(s); m.now().Sub(st.loadedAt) >= s.every {
		cmds = append(cmds, m.loadSection(s))
	}
	if h, _, _ := m.find("home", ""); m.now().Sub(m.state(h).loadedAt) >= h.every {
		cmds = append(cmds, m.loadSection(h))
	}
	if row := m.state(s).selected(); row != nil {
		cmds = append(cmds, m.loadDetail(s, row.key))
	}
	return tea.Batch(cmds...)
}

func (m *tuiModel) stopFilter() {
	m.filtering = false
	m.filter.Blur()
}

// key handles one key press: an open box first, then typing in the filter,
// then the section's own actions, then the app.
func (m *tuiModel) key(msg tea.KeyMsg) tea.Cmd {
	if m.overlay != nil {
		return m.overlay.key(m, msg)
	}
	s := m.section()
	st := m.state(s)
	name := msg.String()
	if m.filtering {
		switch name {
		case "enter", "down", "up":
			m.stopFilter()
		case "esc":
			m.stopFilter()
			m.filter.SetValue("")
			st.filter = ""
			st.arrange()
		default:
			m.filter, _ = m.filter.Update(msg)
			st.filter = m.filter.Value()
			st.arrange()
		}
		return m.settle()
	}
	for _, a := range s.actions {
		if a.key == name {
			return a.run(m, st.selected())
		}
	}
	switch name {
	case "ctrl+c", "q":
		return m.quit()
	case "tab", "shift+tab":
		step := 1
		if name == "shift+tab" {
			step = len(m.tabs) - 1
		}
		m.tab = (m.tab + step) % len(m.tabs)
		return m.refresh(false)
	case "right", "l", "]", "left", "h", "[":
		if n := len(m.tabs[m.tab].sections); n > 1 {
			step := 1
			if name == "left" || name == "h" || name == "[" {
				step = n - 1
			}
			m.current[m.tab] = (m.current[m.tab] + step) % n
			return m.refresh(false)
		}
	case "r":
		return m.refresh(true)
	case ":", "ctrl+k", "ctrl+p":
		m.overlay = newPalette(m)
	case "?":
		m.overlay = &textOverlay{title: "Keys", lines: m.helpLines()}
	case "g":
		return m.askStock("Go to a stock", func(m *tuiModel, symbol string) tea.Cmd { return m.openStock(symbol) })
	case "i":
		return m.askInvestigate("")
	case "b":
		return m.askBluesky("", nil)
	case "/":
		if len(st.pane.columns) > 0 {
			m.filtering = true
			m.filter.SetValue(st.filter)
			m.filter.CursorEnd()
			return m.filter.Focus()
		}
	case "s", "S":
		if n := len(st.pane.columns); n > 0 {
			if name == "S" {
				st.desc = !st.desc
			} else {
				st.sort++
				st.desc = false
				if st.sort >= n {
					st.sort = -1
				}
			}
			if st.sort < 0 {
				m.say(toneNone, "In the original order.")
			} else {
				m.say(toneNone, "Sorted by "+strings.ToLower(st.pane.columns[st.sort].title)+map[bool]string{false: ".", true: ", largest first."}[st.desc])
			}
			st.arrange()
			return m.settle()
		}
	case "enter":
		if row := st.selected(); row != nil && (row.detail != nil || row.load != nil) {
			st.open, st.detailScroll = true, 0
			return m.loadDetail(s, row.key)
		}
	case "esc", "backspace":
		switch {
		case st.open:
			st.open = false
		case st.filter != "":
			st.filter = ""
			st.arrange()
		}
		return m.settle()
	case "up", "k":
		return m.scroll(-1)
	case "down", "j":
		return m.scroll(1)
	case "pgup", "ctrl+u":
		return m.scroll(-max(1, m.body-2))
	case "pgdown", "ctrl+d", " ":
		return m.scroll(max(1, m.body-2))
	case "home":
		return m.scroll(-1 << 20)
	case "end", "G":
		return m.scroll(1 << 20)
	case "K", "shift+up":
		st.detailScroll = max(0, st.detailScroll-3)
	case "J", "shift+down":
		st.detailScroll += 3
	default:
		if n, err := strconv.Atoi(name); err == nil && n >= 1 && n <= len(m.tabs) {
			m.tab = n - 1
			return m.refresh(false)
		}
	}
	return nil
}

// scroll moves the table cursor, or the text when a page or detail is open.
func (m *tuiModel) scroll(by int) tea.Cmd {
	st := m.state(m.section())
	if st.open || len(st.pane.columns) == 0 {
		st.detailScroll = max(0, st.detailScroll+by) // the view bounds it
		return nil
	}
	st.move(by)
	return m.settle()
}

func (m *tuiModel) mouse(msg tea.MouseMsg) tea.Cmd {
	if m.overlay != nil {
		return nil
	}
	st := m.state(m.section())
	switch {
	case msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown:
		by := 3
		if msg.Button == tea.MouseButtonWheelUp {
			by = -3
		}
		if m.split > 0 && msg.X >= m.split {
			st.detailScroll = max(0, st.detailScroll+by)
			return nil
		}
		return m.scroll(by)
	case msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionRelease:
		for _, h := range m.hits {
			if msg.X >= h.x0 && msg.X < h.x1 && msg.Y >= h.y0 && msg.Y < h.y1 {
				return h.act(m)
			}
		}
	}
	return nil
}

func (m *tuiModel) quit() tea.Cmd {
	running := m.env.runningJobs()
	if running == 0 {
		return tea.Quit
	}
	m.overlay = &confirmOverlay{title: "Stop and quit?", lines: []string{plural(running, "run") + " still going. Quitting stops what has not finished."}, yes: func(m *tuiModel) tea.Cmd {
		m.env.stopJobs()
		return tea.Quit
	}}
	return nil
}

// --- view -------------------------------------------------------------------

func (m *tuiModel) hit(x0, x1, y0, y1 int, act func(m *tuiModel) tea.Cmd) {
	m.hits = append(m.hits, tuiHit{x0, x1, y0, y1, act})
}

func (m *tuiModel) View() string {
	if m.width < 60 || m.height < 12 {
		return fmt.Sprintf("This window is too small (%d by %d). Make it at least 60 by 12.", m.width, m.height)
	}
	m.hits = m.hits[:0]
	m.body = m.height - 4
	lines := []string{m.tabBar(), m.sectionBar()}
	if m.overlay != nil {
		m.hits = m.hits[:0]
		box := m.overlay.view(m, min(m.width-4, 110), m.body-2)
		placed := lipgloss.Place(m.width, m.body, lipgloss.Center, lipgloss.Center, box)
		lines = append(lines, strings.Split(placed, "\n")...)
	} else {
		lines = append(lines, m.bodyLines()...)
	}
	for len(lines) < m.height-2 {
		lines = append(lines, "")
	}
	lines = append(lines[:m.height-2], m.statusLine(), m.keyLine())
	for i := range lines {
		lines[i] = clip(lines[i], m.width)
	}
	return strings.Join(lines, "\n")
}

func (m *tuiModel) tabBar() string {
	draw := func(name, numbers bool) (string, []int) {
		var b strings.Builder
		ends := []int{}
		col := 0
		write := func(s lipgloss.Style, text string) {
			b.WriteString(s.Render(text))
			col += ansi.StringWidth(text)
		}
		if name {
			write(tuiBarStyle.Foreground(lipgloss.Color("#f9a8d4")).Bold(true), " MANTIK ")
		}
		for i, t := range m.tabs {
			title := " " + t.title + " "
			if numbers {
				title = fmt.Sprintf(" %d%s", i+1, title)
			}
			style := tuiBarStyle
			if i == m.tab {
				style = tuiBarOnStyle
			}
			ends = append(ends, col)
			write(style, title)
		}
		ends = append(ends, col)
		return b.String(), ends
	}
	left, ends := draw(true, true)
	if ends[len(ends)-1] > m.width {
		left, ends = draw(false, true)
	}
	if ends[len(ends)-1] > m.width {
		left, ends = draw(false, false)
	}
	for i := range m.tabs {
		m.hit(ends[i], ends[i+1], 0, 1, func(m *tuiModel) tea.Cmd {
			m.tab = i
			m.stopFilter()
			return m.refresh(false)
		})
	}
	right := ""
	for _, text := range []string{m.headline(true), m.headline(false)} {
		if ends[len(ends)-1]+ansi.StringWidth(text) < m.width {
			right = text
			break
		}
	}
	spacer := max(0, m.width-ends[len(ends)-1]-ansi.StringWidth(right))
	return left + tuiBarStyle.Render(strings.Repeat(" ", spacer)+right)
}

// headline is the account summary that stays on every screen.
func (m *tuiModel) headline(long bool) string {
	parts := []string{}
	if m.home != nil {
		parts = m.home.headline(long)
	}
	if n := m.env.runningJobs(); n > 0 {
		parts = append(parts, plural(n, "run")+" going")
	}
	if long {
		parts = append(parts, m.now().Format("15:04:05"))
	}
	return strings.Join(parts, " · ") + " "
}

func (m *tuiModel) sectionBar() string {
	var b strings.Builder
	col := 1
	b.WriteString(" ")
	sections := m.tabs[m.tab].sections
	for i, s := range sections {
		style := tuiSubStyle
		if i == m.current[m.tab] {
			style = tuiSubOnStyle
		}
		b.WriteString(style.Render(s.title))
		n := ansi.StringWidth(s.title)
		m.hit(col, col+n, 1, 2, func(m *tuiModel) tea.Cmd {
			m.current[m.tab] = i
			m.stopFilter()
			return m.refresh(false)
		})
		b.WriteString("   ")
		col += n + 3
	}
	st := m.state(m.section())
	note := ""
	switch {
	case st.filter != "":
		note = fmt.Sprintf("filter: %s (%d of %d)  ", st.filter, len(st.rows), len(st.pane.rows))
	}
	switch {
	case st.err != nil && !st.loadedAt.IsZero():
		note += paint(toneBad, "not updated")
	case st.loading && st.loadedAt.IsZero():
		note += paint(toneDim, "loading…")
	case !st.loadedAt.IsZero():
		note += paint(toneDim, "updated "+ago(m.now().Sub(st.loadedAt)))
	}
	if len(st.pane.columns) > 0 && len(st.rows) > 0 {
		note = paint(toneDim, fmt.Sprintf("%d of %d   ", st.cursor+1, len(st.rows))) + note
	}
	spacer := m.width - 1 - ansi.StringWidth(b.String()) - ansi.StringWidth(note)
	if spacer < 1 {
		return b.String()
	}
	return b.String() + strings.Repeat(" ", spacer) + note
}

func (m *tuiModel) bodyLines() []string {
	s := m.section()
	st := m.state(s)
	m.split = 0
	if len(st.pane.columns) == 0 {
		var lines []string
		switch {
		case st.pane.page != nil:
			lines = st.pane.page(m.width - 2)
		case st.err != nil:
			lines = append([]string{""}, paragraph(toneBad, plainText(st.err.Error()), m.width-4)...)
		default:
			lines = []string{"", paint(toneDim, "Loading…")}
		}
		return indentLines(m.window(st, lines, m.body), 1)
	}
	row := st.selected()
	if st.open && row != nil {
		return indentLines(m.window(st, m.detailLines(st, *row, m.width-2), m.body), 1)
	}
	st.open = false
	table := m.width
	if row != nil && (row.detail != nil || row.load != nil) && m.width >= 116 {
		table = max(64, m.width*54/100)
		m.split = table + 2
	}
	left := m.tableLines(st, table-1, 2)
	if m.split == 0 {
		return indentLines(left, 1)
	}
	right := m.window(st, m.detailLines(st, *row, m.width-m.split-1), m.body)
	rule := lipgloss.NewStyle().Foreground(tuiBorderColor).Render("│")
	out := make([]string, m.body)
	for i := range out {
		a, b := "", ""
		if i < len(left) {
			a = left[i]
		}
		if i < len(right) {
			b = right[i]
		}
		out[i] = " " + clip(a, table-1) + rule + " " + b
	}
	return out
}

func indentLines(lines []string, n int) []string {
	for i := range lines {
		lines[i] = strings.Repeat(" ", n) + lines[i]
	}
	return lines
}

// window cuts the visible part out of a long page and bounds its scroll.
func (m *tuiModel) window(st *sectionState, lines []string, height int) []string {
	st.detailScroll = max(0, min(st.detailScroll, len(lines)-height))
	shown := slices.Clone(lines[st.detailScroll:min(len(lines), st.detailScroll+height)])
	if more := len(lines) - st.detailScroll - height; more > 0 && len(shown) > 0 {
		shown[len(shown)-1] = paint(toneDim, fmt.Sprintf("… %d more lines", more+1))
	}
	return shown
}

func (m *tuiModel) detailLines(st *sectionState, row tuiRow, width int) []string {
	d := st.details[row.key]
	draw := row.detail
	if d != nil && d.draw != nil {
		draw = d.draw
	}
	var out []string
	if draw != nil {
		out = draw(width)
	}
	switch {
	case d != nil && d.err != nil:
		out = append(out, "")
		out = append(out, paragraph(toneBad, plainText(d.err.Error()), width)...)
	case row.load != nil && (d == nil || d.draw == nil):
		out = append(out, "", paint(toneDim, "Loading…"))
	}
	return out
}

func (m *tuiModel) tableLines(st *sectionState, width, top int) []string {
	var out []string
	if st.pane.head != nil {
		out = append(out, st.pane.head(width)...)
	}
	if len(st.rows) == 0 {
		out = append(out, "")
		switch {
		case st.filter != "":
			out = append(out, paint(toneDim, "Nothing matches "+st.filter+". Press esc to clear the filter."))
		case st.err != nil:
			out = append(out, paragraph(toneBad, plainText(st.err.Error()), width)...)
		default:
			out = append(out, paragraph(toneDim, st.pane.empty, width)...)
		}
		return out
	}
	widths := columnWidths(st.pane.columns, width)
	out = append(out, tableHead(st.pane.columns, widths, width, st.sort, st.desc))
	height := max(1, m.body-len(out))
	st.offset = min(st.offset, max(0, len(st.rows)-height))
	if st.cursor < st.offset {
		st.offset = st.cursor
	}
	if st.cursor >= st.offset+height {
		st.offset = st.cursor - height + 1
	}
	for i := st.offset; i < min(len(st.rows), st.offset+height); i++ {
		y := top + len(out)
		m.hit(0, width+1, y, y+1, func(m *tuiModel) tea.Cmd {
			if st.cursor == i && m.split == 0 {
				st.open = true
			}
			st.move(i - st.cursor)
			return m.settle()
		})
		out = append(out, tableLine(st.pane.columns, widths, st.rows[i].cells, width, i == st.cursor))
	}
	return out
}

func (m *tuiModel) statusLine() string {
	st := m.state(m.section())
	switch {
	case m.filtering:
		return " " + paint(toneLabel, "Show only rows with: ") + m.filter.View() + paint(toneDim, "   enter: keep   esc: clear")
	case m.notice != "":
		return " " + paint(m.noticeTone, m.notice)
	case st.err != nil && (len(st.rows) > 0 || st.pane.page != nil):
		return " " + paint(toneBad, "Showing older data: "+plainText(st.err.Error()))
	case m.home != nil && len(m.home.Attention) > 0 && m.tabs[m.tab].id != "home":
		return " " + paint(toneWarn, m.home.Attention[0].Text)
	}
	return ""
}

// keyLine names the keys that do something here.
func (m *tuiModel) keyLine() string {
	st := m.state(m.section())
	type hint struct{ key, label string }
	hints := []hint{}
	if m.overlay != nil {
		return " " + paint(toneDim, "esc closes this box")
	}
	if st.open {
		hints = append(hints, hint{"esc", "back"})
	} else if row := st.selected(); row != nil && m.split == 0 && !slices.ContainsFunc(m.section().actions, func(a tuiAction) bool { return a.key == "enter" }) && (row.detail != nil || row.load != nil) {
		hints = append(hints, hint{"enter", "open"})
	}
	for _, a := range m.section().actions {
		hints = append(hints, hint{a.key, a.label})
	}
	if len(st.pane.columns) > 0 && !st.open {
		hints = append(hints, hint{"/", "filter"}, hint{"s", "sort"})
	}
	hints = append(hints, hint{"i", "investigate"}, hint{"g", "go to stock"})
	always := []hint{{":", "do anything"}, {"?", "keys"}, {"q", "quit"}}
	size := func(h hint) int { return ansi.StringWidth(h.key) + ansi.StringWidth(h.label) + 5 }
	room := m.width - 1
	for _, h := range always {
		room -= size(h)
	}
	seen := map[string]bool{}
	shown := hints[:0:0]
	for _, h := range hints {
		if !seen[h.key] && size(h) <= room {
			seen[h.key] = true
			room -= size(h)
			shown = append(shown, h)
		}
	}
	var b strings.Builder
	b.WriteString(" ")
	for _, h := range append(shown, always...) {
		b.WriteString(tuiKeyStyle.Render(" "+h.key+" ") + paint(toneDim, " "+h.label) + "  ")
	}
	return b.String()
}

func (m *tuiModel) helpLines() []string {
	facts := [][2]string{
		{"1 to " + strconv.Itoa(len(m.tabs)), "open a tab (tab and shift+tab step through them)"},
		{"← →", "change the section of a tab"},
		{"↑ ↓  pgup pgdn", "move through a list or a page"},
		{"enter, esc", "open the selected item, go back"},
		{"J K", "scroll the detail beside a list"},
		{"/", "filter the list"},
		{"s  S", "sort by the next column, reverse the order"},
		{":", "do anything: go somewhere, start a run, change a setting"},
		{"g", "go to a stock"},
		{"i", "investigate a stock"},
		{"b", "follow a Bluesky account"},
		{"r", "read again now"},
		{"q", "quit"},
	}
	out := factLines(facts, 90)
	if actions := m.section().actions; len(actions) > 0 {
		here := [][2]string{}
		for _, a := range actions {
			here = append(here, [2]string{a.key, a.label})
		}
		out = append(out, headed("On this page", factLines(here, 90))...)
	}
	return out
}

// --- entry point -------------------------------------------------------------

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(f.Fd()) // /dev/null is a character device too
}

// tuiViews are the names --view accepts. Those before the tabs existed keep
// working.
var tuiViews = map[string][2]string{
	"overview": {"home", ""}, "home": {"home", ""}, "stocks": {"stocks", ""}, "portfolio": {"portfolio", ""}, "social": {"social", ""},
	"trading": {"trading", ""}, "research": {"research", ""}, "system": {"system", ""}, "runs": {"runs", ""}, "records": {"records", ""},
	"activity": {"system", "activity"}, "exceptions": {"system", "problems"}, "cases": {"research", "cases"}, "news": {"research", "news"},
	"library": {"research", "methods"}, "decisions": {"trading", "decisions"},
}

// installToken reads the API token that scripts/install.sh generated, so the
// app works without setting it up. It is used only for this machine's service.
func installToken(base, stateDir string) string {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() != "localhost" && !net.ParseIP(u.Hostname()).IsLoopback() {
		return ""
	}
	f, err := os.Open(filepath.Join(stateDir, ".env"))
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	values := map[string]string{"MANTIK_PORT": "40880"}
	for scanner := bufio.NewScanner(io.LimitReader(f, 64<<10)); scanner.Scan(); {
		if key, value, ok := strings.Cut(strings.TrimSpace(scanner.Text()), "="); ok {
			values[key] = strings.Trim(value, `"'`)
		}
	}
	if u.Port() != values["MANTIK_PORT"] {
		return ""
	}
	return values["MANTIK_API_TOKEN"]
}

// serviceToken finds the service token the way the terminal app does:
// MANTIK_API_TOKEN, else the token scripts/install.sh wrote for this machine.
func serviceToken(base string) string {
	if token := os.Getenv("MANTIK_API_TOKEN"); token != "" {
		return token
	}
	return installToken(base, installDir())
}

func installDir() string {
	if dir := os.Getenv("MANTIK_STATE_DIR"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "state", "mantik-deploy")
}

func runTUI(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("tui", flag.ContinueOnError)
	fs.SetOutput(errOut)
	base := fs.String("api-url", defaultURL, "service HTTP origin")
	limit := fs.Int("limit", 100, "events on the activity page, 1..100")
	view := fs.String("view", "home", "page to open first: home, stocks, portfolio, social, trading, research, system, runs or records")
	book := fs.String("book", os.Getenv("MANTIK_BOOK_ID"), "paper book to show (or env MANTIK_BOOK_ID); the first one when empty")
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
	start, ok := tuiViews[*view]
	if fs.NArg() != 0 || !ok {
		return errors.New("unexpected tui arguments")
	}
	if *book != "" && !ownerBookID.MatchString(*book) {
		return errors.New("invalid book ID")
	}
	if err := (storage.ActivityQuery{Limit: *limit}).Validate(); err != nil {
		return err
	}
	if err := adoptInstallToken(*base); err != nil {
		return err
	}
	// Non-interactive use (pipes, tests, scripts) keeps the line-based UI.
	if !isTerminal(out) || !isTerminal(os.Stdin) {
		legacy := "activity"
		if slices.Contains([]string{"cases", "exceptions", "portfolio", "decisions", "news", "library"}, *view) { // the views it has
			legacy = *view
		}
		return runSupervise(ctx, []string{"--api-url", *base, "--limit", strconv.Itoa(*limit), "--view", legacy}, out, errOut)
	}
	dir, err := mantikStateDir()
	if err != nil {
		return err
	}
	m := newTUIModel(ctx, strings.TrimSuffix(*base, "/"), dir, *book, *limit)
	_, tab, section := m.find(start[0], start[1])
	m.tab, m.current[tab] = tab, section
	defer m.env.stopJobs()
	if _, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithContext(ctx)).Run(); err != nil {
		if errors.Is(err, tea.ErrInterrupted) || errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	return nil
}
