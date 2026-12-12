package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
)

// --- jobs -----------------------------------------------------------------------

// tuiJob is one command the app started. It runs beside the app.
type tuiJob struct {
	id      int
	title   string
	argv    []string
	started time.Time
	cancel  context.CancelFunc
	done    chan struct{}

	mu     sync.Mutex
	output []byte
	ended  time.Time
	err    error
}

const (
	maxJobOutput = 256 << 10
	maxJobs      = 50
)

func (j *tuiJob) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.output = append(j.output, p...)
	if over := len(j.output) - maxJobOutput; over > 0 {
		j.output = j.output[over:]
	}
	return len(p), nil
}

func (j *tuiJob) running() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.ended.IsZero()
}

func (j *tuiJob) state() (lines []string, ended time.Time, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for line := range strings.SplitSeq(strings.TrimRight(string(j.output), "\n"), "\n") {
		if i := strings.LastIndexByte(strings.TrimRight(line, "\r"), '\r'); i >= 0 {
			line = line[i+1:]
		}
		lines = append(lines, plainLine(line))
	}
	return lines, j.ended, j.err
}

// plainLine keeps a line's spacing, which plainText does not.
func plainLine(line string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if r < ' ' || r >= 0x7f && r < 0xa0 {
			return -1
		}
		return r
	}, ansi.Strip(strings.ReplaceAll(line, "\t", "    ")))
}

func (e *tuiEnv) jobList() []*tuiJob {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.jobs)
}

func (e *tuiEnv) runningJobs() int {
	n := 0
	for _, j := range e.jobList() {
		if j.running() {
			n++
		}
	}
	return n
}

func (e *tuiEnv) stopJobs() {
	for _, j := range e.jobList() {
		j.cancel()
	}
	for _, j := range e.jobList() {
		select {
		case <-j.done:
		case <-time.After(6 * time.Second):
		}
	}
}

// startMantik runs one of Mantik's own commands.
func (m *tuiModel) startMantik(title string, env []string, args ...string) tea.Cmd {
	return m.startJob(title, env, append([]string{m.env.binary}, args...)...)
}

func (m *tuiModel) startJob(title string, env []string, argv ...string) tea.Cmd {
	ctx, cancel := context.WithCancel(m.env.ctx)
	j := &tuiJob{title: title, argv: argv, started: m.now(), cancel: cancel, done: make(chan struct{})}
	m.env.mu.Lock()
	m.env.started++
	j.id = m.env.started
	if len(m.env.jobs) >= maxJobs && !m.env.jobs[0].running() {
		m.env.jobs = slices.Delete(m.env.jobs, 0, 1)
	}
	m.env.jobs = append(m.env.jobs, j)
	m.env.mu.Unlock()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = j, j
	cmd.Env = append(os.Environ(), env...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGINT) }
	cmd.WaitDelay = 5 * time.Second
	m.say(toneNone, title+"… Its output is in Runs.")
	go func() {
		defer cancel()
		err := cmd.Run()
		if ctx.Err() != nil {
			err = errors.New("stopped")
		}
		j.mu.Lock()
		j.ended, j.err = time.Now(), err
		j.mu.Unlock()
		close(j.done)
	}()
	return func() tea.Msg {
		<-j.done
		return tuiJobDoneMsg{j}
	}
}

func (m *tuiModel) jobDone(j *tuiJob) tea.Cmd {
	lines, _, err := j.state()
	said := slices.DeleteFunc(slices.Clone(lines), func(line string) bool { return strings.TrimSpace(line) == "" })
	last := ""
	if len(said) > 0 {
		last = strings.TrimSpace(strings.TrimPrefix(said[len(said)-1], "mantik: "))
	}
	switch {
	case err != nil && last != "":
		m.say(toneBad, j.title+" failed: "+truncateRunes(last, 160))
	case err != nil:
		m.say(toneBad, j.title+" failed: "+plainText(err.Error()))
	case len(said) == 1:
		m.say(toneGood, truncateRunes(last, 160))
	default:
		m.say(toneGood, j.title+" is done.")
	}
	m.env.forget()
	s := m.section()
	m.state(s).loadedAt = time.Time{}
	for _, d := range m.state(s).details {
		d.at = time.Time{}
	}
	return tea.Batch(m.loadSection(s), m.loadHome())
}

func loadJobs(_ context.Context, e *tuiEnv) (tuiPane, error) {
	pane := tuiPane{columns: []tuiColumn{{title: "Started", width: 13}, {title: "Run"}, {title: "State", width: 12}, {title: "Took", width: 8, right: true, optional: true}}, empty: "Nothing has been started from this terminal yet."}
	for _, j := range slices.Backward(e.jobList()) {
		_, ended, err := j.state()
		state, t, took := "running", toneWarn, time.Since(j.started)
		if !ended.IsZero() {
			state, t, took = "done", toneGood, ended.Sub(j.started)
			if err != nil {
				state, t = "failed", toneBad
			}
		}
		pane.rows = append(pane.rows, tuiRow{key: strconv.Itoa(j.id), value: j, cells: []tuiCell{timeCell(j.started), textCell(j.title), toneCell(state, t), numCell(took.Truncate(time.Second).String(), took.Seconds())}, detail: j.lines})
	}
	return pane, nil
}

func (j *tuiJob) lines(width int) []string {
	lines, ended, err := j.state()
	out := []string{titleLine(j.title), paint(toneDim, commandLine(j.argv))}
	if err != nil {
		out = append(out, paint(toneBad, "Failed: "+plainText(err.Error())))
	}
	out = append(out, "")
	if ended.IsZero() && len(lines) > 200 {
		lines = lines[len(lines)-200:]
	}
	for _, line := range lines {
		for ansi.StringWidth(line) > width && width > 10 {
			head := ansi.Truncate(line, width, "")
			out = append(out, head)
			line = line[len(head):]
		}
		out = append(out, line)
	}
	return out
}

// commandLine writes a command as a reader would type it.
func commandLine(argv []string) string {
	parts := slices.Clone(argv)
	parts[0] = filepath.Base(parts[0])
	for i, p := range parts {
		if p == "" || strings.ContainsAny(p, " \t'\"\\$&|;<>()*?") {
			parts[i] = strconv.Quote(p)
		}
	}
	return plainText(strings.Join(parts, " "))
}

// splitArguments splits typed arguments at spaces, except inside quotes.
func splitArguments(text string) ([]string, error) {
	var out []string
	var b strings.Builder
	quote, started := rune(0), false
	for _, r := range text {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			b.WriteRune(r)
		case r == '\'' || r == '"':
			quote, started = r, true
		case r == ' ':
			if started {
				out = append(out, b.String())
				b.Reset()
				started = false
			}
		default:
			b.WriteRune(r)
			started = true
		}
	}
	if quote != 0 {
		return nil, errors.New("a quote is not closed")
	}
	if started {
		out = append(out, b.String())
	}
	return out, nil
}

func jobActions() []tuiAction {
	return []tuiAction{{"x", "stop the run", func(m *tuiModel, row *tuiRow) tea.Cmd {
		if row == nil {
			return nil
		}
		j := row.value.(*tuiJob)
		if !j.running() {
			return nil
		}
		m.overlay = &confirmOverlay{title: "Stop this run?", lines: []string{j.title}, yes: func(*tuiModel) tea.Cmd { j.cancel(); return nil }}
		return nil
	}}}
}

// --- investigate, follow, look up ------------------------------------------------

func (m *tuiModel) askStock(title string, then func(*tuiModel, string) tea.Cmd) tea.Cmd {
	return m.ask(&formOverlay{title: title, fields: []*formField{textField("Stock", "Its symbol, for example AAPL.", "")}, submit: func(m *tuiModel, v []string) (tea.Cmd, error) {
		symbol, err := oneStock(v[0])
		if err != nil {
			return nil, err
		}
		m.overlay = nil
		return then(m, symbol), nil
	}})
}

func oneStock(text string) (string, error) {
	list, err := parseSymbols(text)
	if err != nil {
		return "", err
	}
	if len(list) != 1 {
		return "", errors.New("type one stock symbol, for example AAPL")
	}
	return list[0], nil
}

func (m *tuiModel) askInvestigate(symbol string) tea.Cmd { return m.askInvestigateAbout(symbol, "") }

// askInvestigateAbout fills the form with a stock and a question.
func (m *tuiModel) askInvestigateAbout(symbol, question string) tea.Cmd {
	return m.ask(&formOverlay{
		title: "Investigate a stock",
		intro: "Mantik collects its prices, news, corporate actions and posts, and a model can write them up. The result is a private note. It is not trading advice and cannot place an order.",
		fields: []*formField{
			textField("Stock", "Its symbol, for example AAPL.", symbol),
			textField("Question (optional)", "What you want to know, for example: why did it fall this week?", question),
			choiceField("Written up by", "This uses your own subscription. \"nobody\" collects the facts only.", "claude", "codex", "nobody"),
		},
		submit: func(m *tuiModel, v []string) (tea.Cmd, error) {
			s, err := oneStock(v[0])
			if err != nil {
				return nil, err
			}
			if len(v[1]) > 500 {
				return nil, errors.New("the question is too long")
			}
			writer := v[2]
			if writer == "nobody" {
				writer = "none"
			}
			args := []string{"investigate", s, "--api-url", m.env.base, "--writer", writer, "--dir", filepath.Join(m.env.dir, "investigations")}
			if v[1] != "" {
				args = append(args, "--question", v[1])
			}
			cmd := m.startMantik("Investigating "+s, nil, args...)
			m.say(toneNone, "Investigating "+s+"… The note will be in Research, Investigations.")
			return cmd, nil
		},
	})
}

// stocksArgs asks bluesky-watch for the listed stocks, or for any stock when
// the list is empty.
func stocksArgs(text string) ([]string, error) {
	list, err := parseSymbols(text)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return []string{"--any-stock"}, nil
	}
	return []string{"--symbols", strings.Join(list, ",")}, nil
}

const stocksHint = "Leave empty for any stock, or list up to 16, for example AAPL, SPY, NVDA."

func (m *tuiModel) askBluesky(account string, symbols []string) tea.Cmd {
	return m.ask(&formOverlay{
		title: "Follow a Bluesky account",
		intro: "Mantik keeps its posts that name a listed US stock as $SYMBOL, and starts research from them. A post never places an order.",
		fields: []*formField{
			textField("Account", "A handle such as name.bsky.social, or the address of a profile.", account),
			textField("Stocks", stocksHint, strings.Join(symbols, ", ")),
		},
		submit: func(m *tuiModel, v []string) (tea.Cmd, error) {
			actor := blueskyActor(v[0])
			if actor == "" {
				return nil, errors.New("type the account's handle")
			}
			stocks, err := stocksArgs(v[1])
			if err != nil {
				return nil, err
			}
			args := append([]string{"bluesky-watch", "--api-url", m.env.base, "--account", actor}, stocks...)
			return m.startMantik("Following "+actor, nil, append(args, "--resume")...), nil
		},
	})
}

func (m *tuiModel) askRecords() tea.Cmd {
	return m.ask(&formOverlay{title: "Open a service path", intro: "Any read-only path of the Mantik service, for example /v1/cases or /v1/paper-decisions/ID.", fields: []*formField{textField("Path", "", "")}, submit: func(m *tuiModel, v []string) (tea.Cmd, error) {
		path := v[0]
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		if !strings.HasPrefix(path, "/v1/") {
			return nil, errors.New("a service path starts with /v1/")
		}
		return openRecords(m, path), nil
	}})
}

func watchActions() []tuiAction {
	watch := func(row *tuiRow) (socialwatch.WatchView, bool) {
		if row == nil {
			return socialwatch.WatchView{}, false
		}
		w, ok := row.value.(socialwatch.WatchView)
		return w, ok && w.Policy.Command.Policy.Provider == "bluesky"
	}
	return []tuiAction{
		{"b", "add an account", func(m *tuiModel, _ *tuiRow) tea.Cmd { return m.askBluesky("", nil) }},
		{"e", "change its stocks", func(m *tuiModel, row *tuiRow) tea.Cmd {
			w, ok := watch(row)
			if !ok {
				return nil
			}
			p := w.Policy.Command.Policy
			return m.ask(&formOverlay{title: "Stocks to look for in posts by " + watchName(w), fields: []*formField{textField("Stocks", stocksHint, strings.Join(p.Symbols, ", "))}, submit: func(m *tuiModel, v []string) (tea.Cmd, error) {
				stocks, err := stocksArgs(v[0])
				if err != nil {
					return nil, err
				}
				return m.startMantik("Changing "+watchName(w), nil, append([]string{"bluesky-watch", "--api-url", m.env.base, "--account", p.AccountID}, stocks...)...), nil
			}})
		}},
		{"a", "look for any stock", func(m *tuiModel, row *tuiRow) tea.Cmd {
			w, ok := watch(row)
			if !ok {
				return nil
			}
			if w.Policy.Command.Policy.AnyStock {
				m.say(toneNone, watchName(w)+" already looks for any stock.")
				return nil
			}
			m.overlay = &confirmOverlay{title: "Look for any stock in posts by " + watchName(w) + "?", lines: []string{"Mantik will keep its posts that name any listed US stock as $SYMBOL, not only " + watchStocks(w.Policy.Command.Policy) + "."}, yes: func(m *tuiModel) tea.Cmd {
				return m.startMantik("Changing "+watchName(w), nil, "bluesky-watch", "--api-url", m.env.base, "--account", w.Policy.Command.Policy.AccountID, "--any-stock")
			}}
			return nil
		}},
		{"p", "pause or resume", func(m *tuiModel, row *tuiRow) tea.Cmd {
			w, ok := watch(row)
			if !ok {
				return nil
			}
			p := w.Policy.Command.Policy
			verb, flag := "Resume", "--resume"
			if p.Enabled {
				verb, flag = "Pause", "--pause"
			}
			m.overlay = &confirmOverlay{title: verb + " " + watchName(w) + "?", lines: []string{"Posts already kept stay."}, yes: func(m *tuiModel) tea.Cmd {
				return m.startMantik(strings.TrimSuffix(verb, "e")+"ing "+watchName(w), nil, "bluesky-watch", "--api-url", m.env.base, "--account", p.AccountID, flag)
			}}
			return nil
		}},
	}
}

func postActions() []tuiAction {
	symbols := func(row *tuiRow) []string {
		if row != nil {
			if e, ok := row.value.(socialwatch.Entry); ok && e.Capture != nil {
				return e.Capture.Source.Symbols
			}
		}
		return nil
	}
	return []tuiAction{
		{"i", "investigate its stock", func(m *tuiModel, row *tuiRow) tea.Cmd {
			symbol := ""
			if list := symbols(row); len(list) > 0 {
				symbol = list[0]
			}
			return m.askInvestigate(symbol)
		}},
		{"o", "open its stock", func(m *tuiModel, row *tuiRow) tea.Cmd {
			if list := symbols(row); len(list) > 0 {
				return m.openStock(list[0])
			}
			return nil
		}},
	}
}

func noteActions() []tuiAction {
	return []tuiAction{
		{"n", "new investigation", func(m *tuiModel, _ *tuiRow) tea.Cmd { return m.askInvestigate("") }},
		{"o", "open the stock", func(m *tuiModel, row *tuiRow) tea.Cmd {
			if row == nil {
				return nil
			}
			return m.openStock(row.value.(string))
		}},
	}
}

func recordListActions() []tuiAction {
	return []tuiAction{
		{"enter", "open the list", func(m *tuiModel, row *tuiRow) tea.Cmd {
			if row == nil {
				return nil
			}
			return openRecords(m, row.value.(string))
		}},
		{"o", "open a path", func(m *tuiModel, _ *tuiRow) tea.Cmd { return m.askRecords() }},
	}
}

func recordActions() []tuiAction {
	return []tuiAction{{"o", "open a path", func(m *tuiModel, _ *tuiRow) tea.Cmd { return m.askRecords() }}}
}

// --- the paper book --------------------------------------------------------------

// bookAction shows the exact terms of an owner action on the book they were
// read from, then sends it.
func (m *tuiModel) bookAction(book, title, warning string, terms account.OwnerBookAction, id string) tea.Cmd {
	terms.Confirmation = terms.ConfirmationPin(book, id)
	if err := terms.Validate(book, id); err != nil {
		m.say(toneBad, err.Error())
		return nil
	}
	m.overlay = &confirmOverlay{title: title + "?", lines: []string{warning, "", "Paper book " + book + ", after change " + strconv.FormatInt(terms.ExpectedVersion, 10) + ". Nothing is recorded if the book changes first."}, yes: func(m *tuiModel) tea.Cmd {
		args := []string{"book", "--api-url", m.env.base, "--id", book, "--action", terms.Action, "--action-id", id, "--expected-version", strconv.FormatInt(terms.ExpectedVersion, 10), "--confirm", terms.Confirmation}
		for _, f := range [][2]string{{"--strategy-id", terms.StrategyID}, {"--amount", terms.Amount}, {"--source", terms.Source}} {
			if f[1] != "" {
				args = append(args, f[0], f[1])
			}
		}
		if !terms.EffectiveAt.IsZero() {
			args = append(args, "--effective-at", terms.EffectiveAt.Format(time.RFC3339Nano))
		}
		return m.startMantik(title, nil, args...)
	}}
	return nil
}

// book is the paper book as last read.
func (m *tuiModel) book() *account.OwnerBookView {
	if m.home == nil || m.home.view == nil || m.home.view.Config.ID != m.env.bookID() {
		m.say(toneWarn, "The paper book has not been read yet.")
		return nil
	}
	return m.home.view
}

func ownerActionID(action string, now time.Time) string {
	return "tui-" + strings.ReplaceAll(action, "_", "-") + "-" + now.UTC().Format("20060102t150405")
}

func bookActions() []tuiAction {
	strategy := func(title, action, warning string, fits func(account.OwnerSleeveView) bool) func(*tuiModel, *tuiRow) tea.Cmd {
		return func(m *tuiModel, _ *tuiRow) tea.Cmd {
			v := m.book()
			if v == nil {
				return nil
			}
			var ids []string
			for _, s := range v.Sleeves {
				if fits(s) {
					ids = append(ids, s.Sleeve.StrategyID)
				}
			}
			if len(ids) == 0 {
				m.say(toneNone, "No strategy in this book can be "+map[string]string{"pause_strategy": "paused", "resume_strategy": "resumed", "retire_strategy": "retired"}[action]+".")
				return nil
			}
			return m.ask(&formOverlay{title: title, intro: warning, fields: []*formField{choiceField("Strategy", "Use ← and → to choose.", ids...)}, submit: func(m *tuiModel, values []string) (tea.Cmd, error) {
				return m.bookAction(v.Config.ID, title+" "+values[0], warning, account.OwnerBookAction{ExpectedVersion: v.Version, Action: action, StrategyID: values[0]}, ownerActionID(action, m.now())), nil
			}})
		}
	}
	return []tuiAction{
		{"p", "pause a strategy", strategy("Pause a strategy", "pause_strategy", "A paused strategy opens no new position. You can resume it.", func(s account.OwnerSleeveView) bool { return !s.Paused && !s.Retired })},
		{"u", "resume", strategy("Resume a strategy", "resume_strategy", "The strategy may open new positions again.", func(s account.OwnerSleeveView) bool { return s.Paused && !s.Retired })},
		{"x", "retire", strategy("Retire a strategy", "retire_strategy", "This is permanent. A retired strategy can never trade in this book again.", func(s account.OwnerSleeveView) bool { return !s.Retired })},
		{"c", "clear a halt", func(m *tuiModel, _ *tuiRow) tea.Cmd {
			v := m.book()
			switch {
			case v == nil:
			case !v.Halted:
				m.say(toneNone, "The book is not halted.")
			default:
				return m.bookAction(v.Config.ID, "Clear the halt", "Trading may start again. Find out why it halted first.", account.OwnerBookAction{ExpectedVersion: v.Version, Action: "owner_clear_halt"}, ownerActionID("owner_clear_halt", m.now()))
			}
			return nil
		}},
		{"n", "next book", func(m *tuiModel, _ *tuiRow) tea.Cmd {
			if m.home == nil || len(m.home.records.Books) < 2 {
				m.say(toneNone, "There is only one paper book.")
				return nil
			}
			books := m.home.records.Books
			i := slices.IndexFunc(books, func(b account.CappedConfig) bool { return b.ID == m.env.bookID() })
			m.env.setBook(books[(i+1)%len(books)].ID)
			return tea.Batch(m.refresh(true), m.loadHome())
		}},
		{"d", "record a deposit", func(m *tuiModel, _ *tuiRow) tea.Cmd {
			v := m.book()
			if v == nil {
				return nil
			}
			if v.Config.FundingMode != account.OwnerReceipts {
				m.say(toneNone, "This book adds its own scheduled deposits; there is nothing to record.")
				return nil
			}
			due, err := v.Config.DueDeposits(m.now())
			if err != nil {
				m.say(toneBad, err.Error())
				return nil
			}
			due = slices.DeleteFunc(due, func(d account.BookCommand) bool {
				return slices.ContainsFunc(v.Deposits, func(have account.BookCommand) bool { return have.ID == d.ID })
			})
			if len(due) == 0 {
				m.say(toneNone, "No deposit is due.")
				return nil
			}
			return m.ask(&formOverlay{title: "Record a $500 deposit", intro: "For the deposit due on " + due[0].EffectiveAt.Local().Format("2 Jan 2006") + ".", fields: []*formField{
				textField("Received at", "When the money arrived, in UTC.", m.now().UTC().Format("2006-01-02T15:04:05Z")),
				textField("Receipt", "A reference without anything secret. It is kept forever.", ""),
			}, submit: func(m *tuiModel, values []string) (tea.Cmd, error) {
				at, err := time.Parse(time.RFC3339, values[0])
				if err != nil {
					return nil, errors.New("write the time like 2026-12-11T15:04:05Z")
				}
				if values[1] == "" {
					return nil, errors.New("name the receipt")
				}
				return m.bookAction(v.Config.ID, "Record a $500 deposit", "Received "+at.Local().Format("2 Jan 2006 15:04")+", "+values[1]+".", account.OwnerBookAction{ExpectedVersion: v.Version, Action: "deposit", Amount: "500", Source: values[1], EffectiveAt: at.UTC()}, due[0].ID), nil
			}})
		}},
	}
}

// --- services and problems --------------------------------------------------------

func problemActions() []tuiAction {
	return []tuiAction{{"x", "check again", func(m *tuiModel, row *tuiRow) tea.Cmd {
		if row == nil {
			return nil
		}
		x, ok := row.value.(domain.OperationalException)
		if !ok {
			return nil
		}
		if x.Status != "open" {
			m.say(toneNone, "This problem is already over.")
			return nil
		}
		return m.startMantik("Checking "+strings.ReplaceAll(x.Code, "_", " "), nil, "recover", "--api-url", m.env.base, "--exception", x.ID, "--operation", "recheck", "--request-id", "tui-"+strconv.FormatInt(m.now().UnixNano(), 36))
	}}}
}

var mantikUnit = regexp.MustCompile(`^mantik-[A-Za-z0-9@_.-]+\.(service|timer)$`)

// systemctl changes one of Mantik's own background services after asking.
func (m *tuiModel) systemctl(verb, unit, warning string) tea.Cmd {
	if !mantikUnit.MatchString(unit) {
		return nil
	}
	m.overlay = &confirmOverlay{title: strings.ToUpper(verb[:1]) + verb[1:] + " " + unit + "?", lines: []string{warning}, yes: func(m *tuiModel) tea.Cmd {
		return m.startJob(strings.ToUpper(verb[:1])+verb[1:]+" "+unit, nil, "systemctl", "--user", verb, unit)
	}}
	return nil
}

func unitActions() []tuiAction {
	act := func(verb string) func(*tuiModel, *tuiRow) tea.Cmd {
		return func(m *tuiModel, row *tuiRow) tea.Cmd {
			if row == nil {
				return nil
			}
			u := row.value.(tuiUnit)
			if u.Docker {
				m.say(toneNone, "Containers are changed with scripts/install.sh or docker compose.")
				return nil
			}
			warning := u.Description
			switch {
			case strings.Contains(u.Unit, "supervisor") && verb != "start":
				warning = "The supervisor protects open paper positions. While it is down nothing sells them, and after a restart it first rechecks the book's whole history, which can take half an hour."
			case strings.Contains(u.Unit, "qual-collect") && verb == "start":
				warning = "This can run the collector at once. It records a real run in the open trading window."
			case strings.Contains(u.Unit, "safety-quotes") && verb != "start":
				warning = "The supervisor needs these prices to protect open paper positions."
			}
			return m.systemctl(verb, u.Unit, warning)
		}
	}
	return []tuiAction{{"a", "start", act("start")}, {"t", "restart", act("restart")}, {"x", "stop", act("stop")}}
}

const collectorUnit = "mantik-qual-collect.service"

func runCollector(m *tuiModel) tea.Cmd {
	return m.systemctl("start", collectorUnit, "The collector reads prices now and hands them to the supervisor, as it does on its schedule. It records a real run in the open trading window, and the supervisor may trade paper money from it.")
}

func collectorActions() []tuiAction {
	return []tuiAction{
		{"a", "run it now", func(m *tuiModel, _ *tuiRow) tea.Cmd { return runCollector(m) }},
		{"v", "its log", func(m *tuiModel, _ *tuiRow) tea.Cmd {
			return m.startJob("Collector log", nil, "journalctl", "--user", "--no-pager", "--lines=200", "--unit", collectorUnit)
		}},
	}
}

// --- runs ---------------------------------------------------------------------------

type tuiRun struct {
	title, about string
	start        func(m *tuiModel) tea.Cmd
}

func tuiRuns() []tuiRun {
	command := func(name, args string) func(*tuiModel) tea.Cmd {
		return func(m *tuiModel) tea.Cmd { return m.askCommand(name, args) }
	}
	return []tuiRun{
		{"Investigate a stock", "Collects prices, news, corporate actions and posts about one stock, and has a model write them up as a private note.", func(m *tuiModel) tea.Cmd { return m.askInvestigate("") }},
		{"Research what is due", "Investigates up to two stocks that your followed accounts posted about, or that you hold, watch or follow.", func(m *tuiModel) tea.Cmd {
			return m.startMantik("Researching what is due", nil, "research", "--api-url", m.env.base, "--dir", m.env.dir)
		}},
		{"Follow a Bluesky account", "Keeps its posts that name a stock, and starts research from them.", func(m *tuiModel) tea.Cmd { return m.askBluesky("", nil) }},
		{"Run the collector now", "Takes one set of prices for the open trading window, as the timer does every weekday.", runCollector},
		{"Write today's brief", "Writes the paper book's daily report and keeps it in Mantik's private files.", func(m *tuiModel) tea.Cmd {
			book := m.env.bookID()
			if book == "" {
				m.say(toneWarn, "There is no paper book yet.")
				return nil
			}
			day := m.now()
			if zone, err := time.LoadLocation("America/New_York"); err == nil {
				day = day.In(zone)
			}
			outbox := filepath.Join(m.env.dir, "briefs")
			if err := os.MkdirAll(outbox, 0o700); err != nil {
				m.say(toneBad, "Mantik's private directory cannot be created.")
				return nil
			}
			return m.startMantik("Writing today's brief", nil, "daily-brief", "--url", m.env.base, "--book", book, "--date", day.Format(time.DateOnly), "--outbox", outbox)
		}},
		{"Test a registered strategy idea", "Runs the one allowed test of a registered research question. It needs a run input file.", command("programme", "--action run --database-env DATABASE_URL --input ")},
		{"Show the registered strategy ideas", "Lists every registered research question with its sources and rules.", func(m *tuiModel) tea.Cmd { return m.startMantik("Registered strategy ideas", nil, "programme") }},
		{"Show a strategy test", "Prints one strategy test with all its checks.", command("strategy-gate", "--action show --database-env DATABASE_URL --id ")},
		{"Show the paper trading run", "Prints the paper book's strategies, positions and orders from the database.", func(m *tuiModel) tea.Cmd {
			return m.askCommand("incubation", "--action show --database-env DATABASE_URL --id "+m.env.bookID())
		}},
		{"Run the research desk", "Has several models argue about an idea in a declaration file you reviewed.", command("research-desk", "--action run --database-env DATABASE_URL --id ID --input FILE --input-sha256 HASH --journal "+filepath.Join("~", ".local", "state", "mantik", "model-journal"))},
		{"Run the model analyst", "Has a model propose advisory targets from an input file you reviewed.", command("model-analyst", "--action run --database-env DATABASE_URL --id ID --input FILE --input-sha256 HASH --journal "+filepath.Join("~", ".local", "state", "mantik", "model-journal"))},
		{"Run any other command", "Every Mantik command, with its options beside it.", func(m *tuiModel) tea.Cmd { return m.goTo("runs", "commands") }},
	}
}

func loadRuns(_ context.Context, _ *tuiEnv) (tuiPane, error) {
	pane := tuiPane{columns: []tuiColumn{{title: "Run", width: 36}, {title: "What it does"}}}
	for _, r := range tuiRuns() {
		pane.rows = append(pane.rows, tuiRow{key: r.title, value: r, cells: []tuiCell{textCell(r.title), toneCell(r.about, toneDim)}, detail: func(width int) []string { return append([]string{titleLine(r.title), ""}, wrapText(r.about, width)...) }})
	}
	return pane, nil
}

func runActions() []tuiAction {
	return []tuiAction{{"enter", "start", func(m *tuiModel, row *tuiRow) tea.Cmd {
		if row == nil {
			return nil
		}
		return row.value.(tuiRun).start(m)
	}}}
}

var helpCommand = regexp.MustCompile(`(?m)^  ([a-z][a-z0-9-]*) +(.+)$`)

// tuiCommands lists every command in the help, except the ones that would run
// this app or a server inside it.
func tuiCommands() [][2]string {
	var out [][2]string
	for _, match := range helpCommand.FindAllStringSubmatch(commandHelp, -1) {
		if !slices.Contains([]string{"tui", "web", "supervise", "serve", "supervision-mcp", "converse", "observe"}, match[1]) {
			out = append(out, [2]string{match[1], match[2]})
		}
	}
	slices.SortFunc(out, func(a, b [2]string) int { return strings.Compare(a[0], b[0]) })
	return out
}

func loadCommands(_ context.Context, e *tuiEnv) (tuiPane, error) {
	pane := tuiPane{columns: []tuiColumn{{title: "Command", width: 34}, {title: "What it does"}}}
	for _, c := range tuiCommands() {
		head := func(width int) []string {
			return append([]string{titleLine("mantik " + c[0])}, wrapText(c[1], width)...)
		}
		pane.rows = append(pane.rows, tuiRow{key: c[0], value: c[0], detail: head, cells: []tuiCell{textCell(c[0]), toneCell(c[1], toneDim)}, load: func() (func(int) []string, error) {
			ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
			defer cancel()
			raw, _ := exec.CommandContext(ctx, e.binary, c[0], "--help").CombinedOutput()
			return func(width int) []string {
				out := append(head(width), "")
				for line := range strings.SplitSeq(string(raw), "\n") {
					out = append(out, truncateRunes(plainLine(line), width))
				}
				return out
			}, nil
		}})
	}
	return pane, nil
}

func commandActions() []tuiAction {
	return []tuiAction{{"a", "run it", func(m *tuiModel, row *tuiRow) tea.Cmd {
		if row == nil {
			return nil
		}
		return m.askCommand(row.value.(string), "")
	}}}
}

// askCommand runs any Mantik command with typed arguments.
func (m *tuiModel) askCommand(name, args string) tea.Cmd {
	settings := ""
	if strings.Contains(args, "DATABASE_URL") {
		if _, err := os.Stat(collectorEnvFile()); err == nil {
			settings = collectorEnvFile()
		}
	}
	return m.ask(&formOverlay{
		title: "mantik " + name,
		intro: "This runs the command as if you typed it. Its options are listed in Runs, All commands.",
		fields: []*formField{
			textField("Settings file (optional)", "A file of NAME=value lines the command can use, for example DATABASE_URL. The collector's own is "+collectorEnvFile()+".", settings),
			textField("Arguments", "For example: --format json", args),
		},
		focus: 1,
		submit: func(m *tuiModel, v []string) (tea.Cmd, error) {
			list, err := splitArguments(v[1])
			if err != nil {
				return nil, err
			}
			home, _ := os.UserHomeDir()
			for i, a := range list {
				if strings.HasPrefix(a, "~/") {
					list[i] = filepath.Join(home, a[2:])
				}
			}
			env, err := readEnvFile(v[0])
			if err != nil {
				return nil, err
			}
			run := func(m *tuiModel) tea.Cmd {
				return tea.Batch(m.startMantik("mantik "+name, env, append([]string{name}, list...)...), m.goTo("runs", "jobs"))
			}
			reads := slices.Contains(list, "--help") || strings.Contains(strings.Join(list, " ")+" ", "-action show ")
			if slices.Contains([]string{"alpaca-paper", "incubation", "qual-collect"}, name) && !reads {
				m.overlay = &confirmOverlay{title: "Run mantik " + name + "?", lines: []string{"This command can place or cancel orders in the paper account."}, yes: run}
				return nil, nil
			}
			return run(m), nil
		},
	})
}

// readEnvFile reads NAME=value lines. Their values are never shown.
func readEnvFile(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(path, "~/") {
		path = filepath.Join(home, path[2:])
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > 64<<10 {
		return nil, errors.New("the settings file cannot be read")
	}
	var out []string
	for line := range strings.SplitSeq(string(raw), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && envName.MatchString(key) {
			out = append(out, key+"="+strings.Trim(value, `"'`))
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s holds no settings", filepath.Base(path))
	}
	return out, nil
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
