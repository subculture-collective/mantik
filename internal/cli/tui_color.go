package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
)

// Semantic coloring for the plain-text supervised readbacks. The legacy
// renderers emit aligned, quote-wrapped columns; the colorizer restyles
// whole tokens in place (preserving separators) so alignment survives.
// Runs and Portfolio are excluded: runs lines carry BubbleZone markers and
// the portfolio chart already renders its own ANSI.

var (
	tuiOkStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#34d399"))
	tuiWarnStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#fbbf24"))
	tuiErrStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#f87171"))
	tuiKeyStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#7dd3fc")).Bold(true)
)

func colorizeLines(tab string, lines []string) []string {
	if tab == "runs" || tab == "portfolio" {
		return lines
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		switch tab {
		case "overview":
			out[i] = colorizeOverviewLine(line)
		case "activity":
			out[i] = colorizeActivityLine(line)
		case "exceptions":
			out[i] = colorizeExceptionLine(line)
		default:
			out[i] = line
		}
	}
	return out
}

func colorizeOverviewLine(line string) string {
	key := line
	rest := ""
	if idx := strings.Index(line, "  "); idx >= 0 { // keys may hold one space
		key = line[:idx]
		rest = line[idx:]
	}
	value := strings.TrimSpace(rest)
	switch key {
	case "ALPACA PAPER ACCOUNT", "LATEST ORDERS", "LIVE DATA":
		return tuiKeyStyle.Render(line)
	case "UNAVAILABLE":
		return tuiErrStyle.Render(line)
	case "MODE", "CASE", "STATE", "OBSERVATIONS", "EVENTS", "ACCOUNT", "MARKET", "EQUITY", "CASH", "BUYING POWER", "POSITIONS", "ORDERS":
		styled := value
		switch {
		case key == "STATE" && strings.Contains(value, "waiting"):
			styled = tuiWarnStyle.Render(value)
		case key == "STATE" && (strings.Contains(value, "complete") || strings.Contains(value, "done") || strings.Contains(value, "resolved")):
			styled = tuiOkStyle.Render(value)
		case key == "STATE" && strings.Contains(value, "exception"):
			styled = tuiErrStyle.Render(value)
		}
		return tuiKeyStyle.Render(key) + rest[:len(rest)-len(value)] + styled
	}
	return line
}

func colorizeActivityLine(line string) string {
	fields := strings.Split(line, "  ")
	if len(fields) != 4 {
		return line
	}
	kind := fields[2]
	switch {
	case strings.Contains(kind, "exception.open"):
		kind = tuiErrStyle.Render(kind)
	case strings.Contains(kind, "resolved"):
		kind = tuiOkStyle.Render(kind)
	case strings.Contains(kind, "decision"):
		kind = tuiKeyStyle.Render(kind)
	}
	return strings.Join([]string{tuiDim.Render(fields[0]), tuiDim.Render(fields[1]), kind, fields[3]}, "  ")
}

func colorizeExceptionLine(line string) string {
	fields := strings.Split(line, "  ")
	if len(fields) != 6 {
		return line
	}
	severity := fields[2]
	switch {
	case strings.Contains(severity, "high") || strings.Contains(severity, "crit") || strings.Contains(severity, "error"):
		severity = tuiErrStyle.Render(severity)
	case strings.Contains(severity, "warn"):
		severity = tuiWarnStyle.Render(severity)
	}
	status := fields[3]
	switch {
	case strings.Contains(status, "resolved"):
		status = tuiOkStyle.Render(status)
	case strings.Contains(status, "open"):
		status = tuiWarnStyle.Render(status)
	}
	return strings.Join([]string{fields[0], fields[1], severity, status, fields[4], fields[5]}, "  ")
}

// --- sidebar ("at a glance") ------------------------------------------------

type tuiSidebarMsg struct {
	lines []string
	err   error
}

func fetchSidebar(ctx context.Context, base string) ([]string, error) {
	broker, err := fetchBrokerAccount(ctx, base)
	if err != nil {
		return nil, err
	}
	if broker.Configured {
		return brokerAccountSidebar(broker), nil
	}
	var s domain.Snapshot
	if err := request(ctx, base, "/v1/status", nil, &s); err != nil {
		return nil, err
	}
	state := s.State.Case.Status
	return []string{
		fmt.Sprintf("CASE     %s", s.State.Case.ID),
		"STATE    " + state,
		fmt.Sprintf("EVENTS   %d", len(s.Events)),
		fmt.Sprintf("OBSERVED %d", s.ObservationCount),
		"MODE     " + s.Mode,
		"UPDATED  " + time.Now().UTC().Format("15:04:05Z"),
	}, nil
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n < 1 {
		return ""
	}
	return string(r[:n-1]) + "…"
}
