package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// box frames an overlay's lines.
func box(lines []string, width int) string {
	for i := range lines {
		lines[i] = clip(lines[i], width-4)
	}
	return tuiOverlayStyle.Render(strings.Join(lines, "\n"))
}

// --- text ---------------------------------------------------------------------

type textOverlay struct {
	title  string
	lines  []string
	scroll int
}

func (o *textOverlay) key(m *tuiModel, msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "up", "k":
		o.scroll--
	case "down", "j":
		o.scroll++
	case "pgup":
		o.scroll -= 10
	case "pgdown", " ":
		o.scroll += 10
	default:
		m.overlay = nil
	}
	return nil
}

func (o *textOverlay) view(_ *tuiModel, width, height int) string {
	rows := max(1, height-4)
	o.scroll = max(0, min(o.scroll, len(o.lines)-rows))
	out := []string{titleLine(o.title), ""}
	out = append(out, o.lines[o.scroll:min(len(o.lines), o.scroll+rows)]...)
	return box(out, width)
}

// --- yes or no ------------------------------------------------------------------

type confirmOverlay struct {
	title string
	lines []string
	yes   func(m *tuiModel) tea.Cmd
}

func (o *confirmOverlay) key(m *tuiModel, msg tea.KeyMsg) tea.Cmd {
	m.overlay = nil
	if s := msg.String(); s == "y" || s == "Y" {
		return o.yes(m)
	}
	m.say(toneNone, "Cancelled. Nothing was changed.")
	return nil
}

func (o *confirmOverlay) view(_ *tuiModel, width, _ int) string {
	out := []string{titleLine(o.title), ""}
	for _, line := range o.lines {
		out = append(out, wrapText(line, width-4)...)
	}
	return box(append(out, "", tuiKeyStyle.Render(" y ")+" yes    "+paint(toneDim, "any other key: no")), width)
}

// --- form -----------------------------------------------------------------------

type formField struct {
	label, hint string
	choices     []string // pick one instead of typing
	choice      int
	input       textinput.Model
}

func textField(label, hint, value string) *formField {
	return &formField{label: label, hint: hint, input: tuiInput(value)}
}

func choiceField(label, hint string, choices ...string) *formField {
	return &formField{label: label, hint: hint, choices: choices, input: tuiInput("")}
}

func (f *formField) value() string {
	if f.choices != nil {
		return f.choices[f.choice]
	}
	return strings.TrimSpace(f.input.Value())
}

// formOverlay asks for a few values. submit returns an error to show in the
// form, which then stays open.
type formOverlay struct {
	title   string
	intro   string
	fields  []*formField
	focus   int
	problem string
	submit  func(m *tuiModel, values []string) (tea.Cmd, error)
}

func (m *tuiModel) ask(o *formOverlay) tea.Cmd {
	m.overlay = o
	for o.focus < len(o.fields)-1 && o.fields[o.focus].choices == nil && o.fields[o.focus].input.Value() != "" {
		o.focus++ // start at the first field that still needs an answer
	}
	return o.fields[o.focus].input.Focus()
}

func (o *formOverlay) move(by int) tea.Cmd {
	o.fields[o.focus].input.Blur()
	o.focus = (o.focus + by + len(o.fields)) % len(o.fields)
	return o.fields[o.focus].input.Focus()
}

func (o *formOverlay) key(m *tuiModel, msg tea.KeyMsg) tea.Cmd {
	f := o.fields[o.focus]
	switch name := msg.String(); name {
	case "esc", "ctrl+c":
		m.overlay = nil
	case "tab", "down":
		return o.move(1)
	case "shift+tab", "up":
		return o.move(-1)
	case "enter":
		if o.focus < len(o.fields)-1 {
			return o.move(1)
		}
		values := make([]string, len(o.fields))
		for i, f := range o.fields {
			values[i] = f.value()
		}
		cmd, err := o.submit(m, values)
		if err != nil {
			o.problem = sentence(err.Error())
			return nil
		}
		if m.overlay == tuiOverlay(o) { // unless it opened the next one
			m.overlay = nil
		}
		return cmd
	case "left", "right", " ":
		if f.choices != nil {
			step := 1
			if name == "left" {
				step = len(f.choices) - 1
			}
			f.choice = (f.choice + step) % len(f.choices)
			return nil
		}
		f.input, _ = f.input.Update(msg)
	default:
		if f.choices == nil {
			f.input, _ = f.input.Update(msg)
		}
	}
	return nil
}

// sentence writes an error the way the app writes to its reader.
func sentence(text string) string {
	text = plainText(text)
	if text == "" {
		return text
	}
	text = strings.ToUpper(text[:1]) + text[1:]
	if !strings.ContainsAny(text[len(text)-1:], ".!?") {
		text += "."
	}
	return text
}

func (o *formOverlay) view(_ *tuiModel, width, _ int) string {
	out := []string{titleLine(o.title)}
	if o.intro != "" {
		out = append(out, "")
		out = append(out, paragraph(toneDim, o.intro, width-4)...)
	}
	for i, f := range o.fields {
		label := paint(toneLabel, f.label)
		if i == o.focus {
			label = tuiKeyStyle.Render(" " + f.label + " ")
		}
		out = append(out, "", label)
		if f.choices != nil {
			var parts []string
			for j, c := range f.choices {
				if j == f.choice {
					parts = append(parts, tuiBarOnStyle.Render(" ● "+c+" "))
				} else {
					parts = append(parts, paint(toneDim, " ○ "+c+" "))
				}
			}
			out = append(out, "  "+strings.Join(parts, " "))
		} else {
			f.input.Width = width - 8
			if i == o.focus {
				out = append(out, "  "+f.input.View())
			} else {
				out = append(out, "  "+truncateRunes(f.input.Value(), width-8))
			}
		}
		if i == o.focus && f.hint != "" {
			out = append(out, paragraph(toneDim, f.hint, width-6)...)
		}
	}
	if o.problem != "" {
		out = append(out, "")
		out = append(out, paragraph(toneBad, o.problem, width-4)...)
	}
	last := "enter: next"
	if o.focus == len(o.fields)-1 {
		last = "enter: go"
	}
	return box(append(out, "", paint(toneDim, last+"   tab: other field   ←→: change a choice   esc: cancel")), width)
}

// --- do anything -----------------------------------------------------------------

type paletteItem struct {
	title, hint string
	run         func(m *tuiModel) tea.Cmd
}

type paletteOverlay struct {
	input  textinput.Model
	items  []paletteItem
	cursor int
}

func newPalette(m *tuiModel) *paletteOverlay {
	o := &paletteOverlay{input: tuiInput("")}
	_ = o.input.Focus()
	s := m.section()
	for _, a := range s.actions {
		o.items = append(o.items, paletteItem{strings.ToUpper(a.label[:1]) + a.label[1:], "this page", func(m *tuiModel) tea.Cmd { return a.run(m, m.state(s).selected()) }})
	}
	for _, r := range tuiRuns() {
		o.items = append(o.items, paletteItem{r.title, "start", r.start})
	}
	for _, t := range m.tabs {
		for _, s := range t.sections {
			title := t.title
			if len(t.sections) > 1 {
				title += " › " + s.title
			}
			o.items = append(o.items, paletteItem{title, "go to", func(m *tuiModel) tea.Cmd { return m.goTo(t.id, s.id) }})
		}
	}
	o.items = append(o.items, paletteItem{"Open a service path", "records", func(m *tuiModel) tea.Cmd { return m.askRecords() }})
	stocks, _, _ := m.find("stocks", "")
	for _, r := range m.state(stocks).pane.rows {
		o.items = append(o.items, paletteItem{r.key, "stock", func(m *tuiModel) tea.Cmd { return m.openStock(r.key) }})
	}
	for _, c := range tuiCommands() {
		o.items = append(o.items, paletteItem{"mantik " + c[0], c[1], func(m *tuiModel) tea.Cmd { return m.askCommand(c[0], "") }})
	}
	return o
}

func (o *paletteOverlay) matches() []paletteItem {
	query := strings.ToLower(strings.TrimSpace(o.input.Value()))
	lacks := func(text string) bool {
		return slices.ContainsFunc(strings.Fields(query), func(w string) bool { return !strings.Contains(text, w) })
	}
	var first, rest, hinted []paletteItem
	for _, item := range o.items {
		title := strings.ToLower(item.title)
		switch {
		case query != "" && strings.HasPrefix(title, query):
			first = append(first, item)
		case !lacks(title):
			rest = append(rest, item)
		case !lacks(title + " " + strings.ToLower(item.hint)):
			hinted = append(hinted, item)
		}
	}
	return slices.Concat(first, rest, hinted)
}

func (o *paletteOverlay) key(m *tuiModel, msg tea.KeyMsg) tea.Cmd {
	list := o.matches()
	switch msg.String() {
	case "esc", "ctrl+c":
		m.overlay = nil
	case "up", "ctrl+p":
		o.cursor = max(0, o.cursor-1)
	case "down", "ctrl+n":
		o.cursor = min(len(list)-1, o.cursor+1)
	case "pgdown":
		o.cursor = min(len(list)-1, o.cursor+10)
	case "pgup":
		o.cursor = max(0, o.cursor-10)
	case "enter":
		m.overlay = nil
		if o.cursor >= 0 && o.cursor < len(list) {
			return list[o.cursor].run(m)
		}
		if symbols, err := parseSymbols(o.input.Value()); err == nil && len(symbols) == 1 {
			return m.openStock(symbols[0])
		}
	default:
		o.input, _ = o.input.Update(msg)
		o.cursor = 0
	}
	return nil
}

func (o *paletteOverlay) view(_ *tuiModel, width, height int) string {
	list := o.matches()
	rows := max(3, min(16, height-6))
	o.input.Width = width - 8
	out := []string{titleLine("What do you want to do?"), "› " + o.input.View(), ""}
	start := max(0, min(o.cursor-rows/2, len(list)-rows))
	for i := start; i < min(len(list), start+rows); i++ {
		columns := []tuiColumn{{width: 0}, {width: min(40, width/3)}}
		out = append(out, tableLine(columns, columnWidths(columns, width-4), []tuiCell{textCell(list[i].title), toneCell(list[i].hint, toneDim)}, width-4, i == o.cursor))
	}
	if len(list) == 0 {
		out = append(out, paint(toneDim, "Nothing matches. Press enter to look up a stock with this name."))
	}
	for len(out) < rows+3 {
		out = append(out, "")
	}
	return box(append(out, "", paint(toneDim, fmt.Sprintf("%d choices   enter: go   esc: close", len(list)))), width)
}
