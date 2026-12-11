package cli

import (
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// The terminal app draws plain cells and lines, each with one tone. Colours
// carry meaning only together with the words beside them.

type tone int

const (
	toneNone tone = iota
	toneDim
	toneGood
	toneBad
	toneWarn
	toneTitle
	toneLabel
)

var (
	toneStyles = map[tone]lipgloss.Style{
		toneNone:  lipgloss.NewStyle(),
		toneDim:   lipgloss.NewStyle().Foreground(lipgloss.Color("#94a3b8")),
		toneGood:  lipgloss.NewStyle().Foreground(lipgloss.Color("#34d399")),
		toneBad:   lipgloss.NewStyle().Foreground(lipgloss.Color("#f87171")),
		toneWarn:  lipgloss.NewStyle().Foreground(lipgloss.Color("#fbbf24")),
		toneTitle: lipgloss.NewStyle().Foreground(lipgloss.Color("#f472b6")).Bold(true),
		toneLabel: lipgloss.NewStyle().Foreground(lipgloss.Color("#7dd3fc")),
	}
	tuiBarStyle     = lipgloss.NewStyle().Background(lipgloss.Color("#312e81")).Foreground(lipgloss.Color("#c7d2fe"))
	tuiBarOnStyle   = lipgloss.NewStyle().Background(lipgloss.Color("#6366f1")).Foreground(lipgloss.Color("#ffffff")).Bold(true)
	tuiSubStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("#94a3b8"))
	tuiSubOnStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#f472b6")).Bold(true).Underline(true)
	tuiSelectedBg   = lipgloss.Color("#3730a3")
	tuiKeyStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("#e0e7ff")).Background(lipgloss.Color("#4338ca")).Bold(true)
	tuiBorderColor  = lipgloss.Color("#4c4f6e")
	tuiOverlayStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("#818cf8")).Padding(0, 1)
)

func paint(t tone, s string) string {
	if t == toneNone || s == "" {
		return s
	}
	return toneStyles[t].Render(s)
}

// moveTone colours a gain or a loss.
func moveTone(v float64) tone {
	switch {
	case !known(v) || v > -0.005 && v < 0.005:
		return toneDim
	case v > 0:
		return toneGood
	}
	return toneBad
}

// tuiCell is one value in a table. Text must already be plain.
type tuiCell struct {
	text string
	tone tone
	// num sorts the column when numeric is set.
	num     float64
	numeric bool
}

func textCell(s string) tuiCell              { return tuiCell{text: plainText(s)} }
func toneCell(s string, t tone) tuiCell      { return tuiCell{text: plainText(s), tone: t} }
func numCell(text string, v float64) tuiCell { return tuiCell{text: text, num: v, numeric: known(v)} }
func moveCell(v float64) tuiCell {
	return tuiCell{text: percent(v), tone: moveTone(v), num: v, numeric: known(v)}
}
func timeCell(t time.Time) tuiCell {
	return tuiCell{text: shortTime(t), tone: toneDim, num: float64(t.Unix()), numeric: true}
}

// shortTime is local and omits what the reader already knows.
func shortTime(t time.Time) string {
	if t.IsZero() || t.Year() < 1900 {
		return "—"
	}
	t, now := t.Local(), time.Now()
	switch {
	case t.Year() == now.Year() && t.YearDay() == now.YearDay():
		return t.Format("15:04:05")
	case t.Year() == now.Year():
		return t.Format("2 Jan 15:04")
	}
	return t.Format("2 Jan 2006")
}

// ago says how long ago something happened.
func ago(d time.Duration) string {
	switch {
	case d < 2*time.Second:
		return "just now"
	case d < time.Minute:
		return d.Truncate(time.Second).String() + " ago"
	case d < time.Hour:
		return strings.TrimSuffix(d.Truncate(time.Minute).String(), "0s") + " ago"
	case d < 48*time.Hour:
		return strings.TrimSuffix(d.Truncate(time.Hour).String(), "0m0s") + " ago"
	}
	return plural(int(d.Hours()/24), "day") + " ago"
}

func plural(n int, name string) string {
	text := compact(float64(n)) + " " + name
	if n != 1 {
		text += "s"
	}
	return text
}

// tuiColumn describes one table column. A zero width shares what is left;
// optional columns are dropped first when the table is too narrow.
type tuiColumn struct {
	title    string
	width    int
	right    bool
	optional bool
}

// tuiRow is one table row. Its detail is shown beside or instead of the table.
type tuiRow struct {
	key   string
	cells []tuiCell
	// detail draws what is known without a request. load may replace it.
	detail func(width int) []string
	load   func() (func(width int) []string, error)
	// value is what actions on this row act on.
	value any
}

func (r tuiRow) text() string {
	parts := []string{r.key}
	for _, c := range r.cells {
		parts = append(parts, c.text)
	}
	return strings.ToLower(strings.Join(parts, " "))
}

func truncateRunes(s string, n int) string {
	if n < 1 {
		return ""
	}
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// clip fits a styled line to exactly width columns.
func clip(s string, width int) string {
	if width < 1 {
		return ""
	}
	w := ansi.StringWidth(s)
	if w > width {
		return ansi.Truncate(s, width, "…")
	}
	return s + strings.Repeat(" ", width-w)
}

const columnGap = 2

// columnWidths fits columns to width. A width of zero means not shown.
func columnWidths(columns []tuiColumn, width int) []int {
	const minFlex = 16
	shown := make([]bool, len(columns))
	for i := range shown {
		shown[i] = true
	}
	for {
		total, flex := 0, 0
		for i, c := range columns {
			if !shown[i] {
				continue
			}
			total += columnGap
			if c.width == 0 {
				flex++
				total += minFlex
			} else {
				total += c.width
			}
		}
		total -= columnGap
		drop := -1
		if total > width {
			for i, c := range slices.Backward(columns) {
				if shown[i] && c.optional {
					drop = i
					break
				}
			}
		}
		if drop >= 0 {
			shown[drop] = false
			continue
		}
		out := make([]int, len(columns))
		spare := max(0, width-total)
		for i, c := range columns {
			if !shown[i] {
				continue
			}
			out[i] = c.width
			if c.width == 0 {
				share := spare / flex
				spare, flex = spare-share, flex-1
				out[i] = minFlex + share
			}
		}
		return out
	}
}

// tableLine draws one row of cells on width columns.
func tableLine(columns []tuiColumn, widths []int, cells []tuiCell, width int, selected bool) string {
	var b strings.Builder
	style := func(t tone) lipgloss.Style {
		s := toneStyles[t]
		if selected {
			s = s.Background(tuiSelectedBg)
		}
		return s
	}
	first := true
	used := 0
	for i := range columns {
		if widths[i] == 0 {
			continue
		}
		if !first {
			b.WriteString(style(toneNone).Render(strings.Repeat(" ", columnGap)))
			used += columnGap
		}
		first = false
		c := tuiCell{}
		if i < len(cells) {
			c = cells[i]
		}
		text := ansi.Truncate(c.text, widths[i], "…")
		pad := strings.Repeat(" ", max(0, widths[i]-ansi.StringWidth(text)))
		if columns[i].right {
			text = pad + text
		} else {
			text += pad
		}
		b.WriteString(style(c.tone).Render(text))
		used += widths[i]
	}
	if used < width {
		b.WriteString(style(toneNone).Render(strings.Repeat(" ", width-used)))
	}
	return clip(b.String(), width)
}

// tableHead draws the column titles, marking the sorted one.
func tableHead(columns []tuiColumn, widths []int, width, sorted int, descending bool) string {
	cells := make([]tuiCell, len(columns))
	for i, c := range columns {
		title := c.title
		if i == sorted {
			title += map[bool]string{false: "▲", true: "▼"}[descending]
		}
		cells[i] = tuiCell{text: title, tone: toneLabel}
	}
	return tableLine(columns, widths, cells, width, false)
}

// sortRows orders rows by one column; a negative column keeps the order.
// Empty numbers go last either way.
func sortRows(rows []tuiRow, column int, descending bool) {
	if column < 0 {
		return
	}
	cell := func(r tuiRow) tuiCell {
		if column < len(r.cells) {
			return r.cells[column]
		}
		return tuiCell{}
	}
	numeric := slices.ContainsFunc(rows, func(r tuiRow) bool { return cell(r).numeric })
	slices.SortStableFunc(rows, func(a, b tuiRow) int {
		x, y := cell(a), cell(b)
		order := strings.Compare(x.text, y.text)
		if numeric {
			if x.numeric != y.numeric {
				if x.numeric {
					return -1
				}
				return 1
			}
			order = 0
			if x.num < y.num {
				order = -1
			} else if x.num > y.num {
				order = 1
			}
		}
		if descending {
			return -order
		}
		return order
	})
}

// factLines draws aligned label and value pairs.
func factLines(facts [][2]string, width int) []string {
	label := 0
	for _, f := range facts {
		label = max(label, ansi.StringWidth(f[0]))
	}
	label = min(label, 24)
	var out []string
	for _, f := range facts {
		for i, part := range wrapText(f[1], max(12, width-label-2)) {
			name := ""
			if i == 0 {
				name = f[0]
			}
			out = append(out, paint(toneDim, clip(name, label))+"  "+part)
		}
	}
	return out
}

func titleLine(s string) string { return paint(toneTitle, s) }

// section starts a block of lines with a heading.
func headed(heading string, lines []string) []string {
	return append([]string{"", titleLine(heading)}, lines...)
}

// paragraph wraps text in one tone.
func paragraph(t tone, text string, width int) []string {
	out := wrapText(text, width)
	for i := range out {
		out[i] = paint(t, out[i])
	}
	return out
}

// bar draws how much of a limit is used.
func bar(used, limit float64, width int) string {
	if limit <= 0 {
		return ""
	}
	share := min(1, max(0, used/limit))
	filled := int(share*float64(width) + 0.5)
	t := toneGood
	if share >= 0.9 {
		t = toneBad
	} else if share >= 0.7 {
		t = toneWarn
	}
	return paint(t, strings.Repeat("█", filled)) + paint(toneDim, strings.Repeat("░", width-filled))
}
