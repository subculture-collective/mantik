package hostinfo

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Units the supervisor and its safety quotes run as. They must always run.
const (
	SupervisorUnit = "mantik-supervisor.service"
	QuotesUnit     = "mantik-safety-quotes.service"
)

// DefaultComposeProject is the compose project scripts/install.sh runs the
// service in.
const DefaultComposeProject = "mantik-dev"

// MantikUnitPattern matches the user units Mantik may show and change.
var MantikUnitPattern = regexp.MustCompile(`^mantik-[A-Za-z0-9@_.-]+\.(service|timer)$`)

// IsMantikUnit reports whether name is one of Mantik's own user units.
func IsMantikUnit(name string) bool { return MantikUnitPattern.MatchString(name) }

// Unit is one of Mantik's background services on this machine: a systemd user
// unit, or a container of Mantik's compose project.
type Unit struct {
	Unit        string    `json:"unit"`
	Load        string    `json:"load,omitempty"`
	Active      string    `json:"active"`
	Sub         string    `json:"sub"`
	Description string    `json:"description"`
	Next        time.Time `json:"next,omitzero"` // a timer's next run
	Last        time.Time `json:"last,omitzero"` // a timer's last run
	Docker      bool      `json:"docker"`
	Timed       bool      `json:"timed"` // a timer starts it
}

// Down reports whether the unit is not doing what it should. The supervisor,
// its quotes and every timer must be active; a container must be running and
// healthy; any other unit is down only when it failed.
func (u Unit) Down() bool {
	switch {
	case u.Docker:
		return u.Active != "active" || strings.Contains(u.Sub, "unhealthy")
	case u.Unit == SupervisorUnit, u.Unit == QuotesUnit, strings.HasSuffix(u.Unit, ".timer"):
		return u.Active != "active"
	}
	return u.Active == "failed"
}

// Services reads Mantik's services. The zero value runs commands on this
// machine and reads the default compose project.
type Services struct {
	Run            Runner
	ComposeProject string
	Now            func() time.Time
}

func (s Services) runner() Runner {
	if s.Run == nil {
		return ExecRunner{}
	}
	return s.Run
}

func (s Services) project() string {
	if s.ComposeProject == "" {
		return DefaultComposeProject
	}
	return s.ComposeProject
}

func (s Services) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}

// List lists everything Mantik runs in the background here: systemd units,
// then containers. A failed systemd read comes back as an error with the
// containers still listed.
func (s Services) List(ctx context.Context) ([]Unit, error) {
	units, err := s.Systemd(ctx)
	return append(units, s.Docker(ctx)...), err
}

// Systemd lists Mantik's user units. Without systemd there are none.
func (s Services) Systemd(ctx context.Context) ([]Unit, error) {
	read := func(out any, args ...string) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		raw, err := s.runner().Output(ctx, "systemctl", append([]string{"--user", "--no-pager", "--output=json", "--all"}, args...)...)
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, out)
	}
	var listed []struct{ Unit, Load, Active, Sub, Description string }
	switch err := read(&listed, "list-units", "mantik-*"); {
	case errors.Is(err, exec.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, errors.New("systemctl does not answer")
	}
	var timers []struct {
		Next, Last float64
		Unit       string
	}
	_ = read(&timers, "list-timers", "mantik-*") // only adds the next run
	units := make([]Unit, len(listed))
	for i, l := range listed {
		units[i] = Unit{Unit: l.Unit, Load: l.Load, Active: l.Active, Sub: l.Sub, Description: l.Description}
		for _, t := range timers {
			name, _ := strings.CutSuffix(t.Unit, ".timer")
			if t.Unit != units[i].Unit && name+".service" != units[i].Unit {
				continue
			}
			units[i].Timed = true
			if t.Next > 0 {
				units[i].Next = time.UnixMicro(int64(t.Next)).UTC()
			}
			if t.Last > 0 {
				units[i].Last = time.UnixMicro(int64(t.Last)).UTC()
			}
		}
	}
	slices.SortFunc(units, func(a, b Unit) int { return strings.Compare(a.Unit, b.Unit) })
	return units, nil
}

// Docker lists the containers of Mantik's compose project. Without Docker
// there are none.
func (s Services) Docker(ctx context.Context) []Unit {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := s.runner().Output(ctx, "docker", "ps", "--all", "--filter", "label=com.docker.compose.project="+s.project(), "--format", "{{json .}}")
	if err != nil {
		return nil
	}
	var out []Unit
	for line := range strings.SplitSeq(string(raw), "\n") {
		var c struct{ Names, State, Status, Image string }
		if json.Unmarshal([]byte(line), &c) == nil && c.Names != "" {
			u := Unit{Unit: c.Names, Active: c.State, Sub: c.Status, Description: "Docker container", Docker: true}
			if c.State == "running" {
				u.Active = "active"
			}
			out = append(out, u)
		}
	}
	slices.SortFunc(out, func(a, b Unit) int { return strings.Compare(a.Unit, b.Unit) })
	return out
}

// Log reads the newest 200 log lines of one service, newest first.
func (s Services) Log(ctx context.Context, u Unit) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	name, args := "journalctl", []string{"--user", "--no-pager", "--lines=200", "--output=short", "--unit", u.Unit}
	if u.Docker {
		name, args = "docker", []string{"logs", "--tail=200", "--timestamps", u.Unit}
	}
	raw, err := s.runner().CombinedOutput(ctx, name, args...)
	if err != nil {
		return nil, errors.New("the service's log cannot be read")
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	slices.Reverse(lines)
	return lines, nil
}
