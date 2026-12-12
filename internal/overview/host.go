package overview

import (
	"context"
	"path/filepath"
	"strings"

	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/words"
)

// Host reads this machine: its background services, the private files in the
// state directory and the collector's journal.
type Host struct {
	Services hostinfo.Services
	// StateDir holds the watchlist and the investigations, and is where the
	// disk space is measured.
	StateDir string
	// CollectorSettings is the collector's settings file; empty when it has none.
	CollectorSettings string
}

// Units lists Mantik's background services.
func (h Host) Units(ctx context.Context) ([]hostinfo.Unit, error) { return h.Services.List(ctx) }

// Safety reads the supervisor's newest safety result.
func (h Host) Safety(ctx context.Context, supervisor hostinfo.Unit) Safety {
	return SafetyWords(h.Services.Safety(ctx, supervisor))
}

// Investigations lists the newest saved investigations.
func (h Host) Investigations() ([]hostinfo.Investigation, error) {
	return hostinfo.LoadInvestigations(filepath.Join(h.StateDir, "investigations"), 200)
}

// Watchlist lists the stocks the owner added.
func (h Host) Watchlist() ([]string, error) { return hostinfo.Watchlist(h.StateDir) }

// Cycles lists the collector's runs, newest first.
func (h Host) Cycles() ([]service.QualCycleRecord, error) {
	return hostinfo.CollectorCycles(hostinfo.CollectorSettings(h.CollectorSettings)["QUAL_JOURNAL"])
}

// Disk reads the space where the state directory is.
func (h Host) Disk() (hostinfo.Disk, bool) { return hostinfo.DiskSpace(h.StateDir) }

// SafetyWords says in words why a safety result is not current.
func SafetyWords(s hostinfo.Safety) Safety {
	switch s.Problem {
	case "":
		return Safety{Current: s.Current}
	case hostinfo.NotRunning:
		return Safety{Text: "the supervisor is not running"}
	case hostinfo.StateUnreadable:
		return Safety{Text: "the supervisor's state cannot be read"}
	case hostinfo.LogUnreadable:
		return Safety{Text: "the supervisor's log cannot be read"}
	case hostinfo.NotReported:
		return Safety{Text: "it has not reported yet"}
	case hostinfo.Failing:
		return Safety{Text: strings.ReplaceAll(words.Plain(s.Code), "_", " ")}
	}
	return Safety{Text: "its last report was " + words.Ago(s.Age)}
}

var _ HostReader = Host{}
