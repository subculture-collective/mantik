package hostinfo

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workhealth"
)

// fakeRunner answers commands from a table keyed by the command line, and
// records what was asked.
type fakeRunner struct {
	answers map[string]fakeAnswer
	asked   []string
}

type fakeAnswer struct {
	out string
	err error
}

func (f *fakeRunner) answer(name string, args []string) ([]byte, error) {
	line := name + " " + strings.Join(args, " ")
	f.asked = append(f.asked, line)
	for prefix, a := range f.answers {
		if strings.HasPrefix(line, prefix) {
			return []byte(a.out), a.err
		}
	}
	return nil, errors.New("no answer for " + line)
}

func (f *fakeRunner) Output(_ context.Context, name string, args ...string) ([]byte, error) {
	return f.answer(name, args)
}

func (f *fakeRunner) CombinedOutput(_ context.Context, name string, args ...string) ([]byte, error) {
	return f.answer(name, args)
}

const listUnits = `[
 {"unit":"mantik-supervisor.service","load":"loaded","active":"active","sub":"running","description":"Mantik supervisor"},
 {"unit":"mantik-qual-collect.service","load":"loaded","active":"inactive","sub":"dead","description":"Collector"},
 {"unit":"mantik-qual-collect.timer","load":"loaded","active":"active","sub":"waiting","description":"Collector timer"}]`

func TestListUnitsAndContainers(t *testing.T) {
	next := time.Date(2026, 12, 14, 14, 45, 0, 0, time.UTC)
	timers := `[{"next":` + jsonNumber(next.UnixMicro()) + `,"last":0,"unit":"mantik-qual-collect.timer"}]`
	docker := `{"Names":"mantik-dev-postgres-1","State":"running","Status":"Up 2 hours (healthy)","Image":"x"}` + "\n" +
		`{"Names":"mantik-dev-mantik-1","State":"exited","Status":"Exited (1)","Image":"y"}` + "\n" + "not json\n"
	r := &fakeRunner{answers: map[string]fakeAnswer{
		"systemctl --user --no-pager --output=json --all list-units":  {out: listUnits},
		"systemctl --user --no-pager --output=json --all list-timers": {out: timers},
		"docker ps": {out: docker},
	}}
	units, err := Services{Run: r}.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, u := range units {
		names = append(names, u.Unit)
	}
	if want := []string{"mantik-qual-collect.service", "mantik-qual-collect.timer", "mantik-supervisor.service", "mantik-dev-mantik-1", "mantik-dev-postgres-1"}; !slices.Equal(names, want) {
		t.Fatalf("units are %v, want %v", names, want)
	}
	for _, u := range units[:2] { // the timer and the service it starts
		if !u.Timed || !u.Next.Equal(next) || !u.Last.IsZero() {
			t.Errorf("%s: %+v", u.Unit, u)
		}
	}
	if units[2].Timed || !units[2].Next.IsZero() {
		t.Errorf("the supervisor has no timer: %+v", units[2])
	}
	if c := units[3]; !c.Docker || c.Active != "exited" || !c.Down() {
		t.Errorf("a stopped container is down: %+v", c)
	}
	if c := units[4]; !c.Docker || c.Active != "active" || c.Down() || c.Description != "Docker container" {
		t.Errorf("a healthy container is up: %+v", c)
	}
	if !slices.ContainsFunc(r.asked, func(line string) bool {
		return strings.Contains(line, "label=com.docker.compose.project="+DefaultComposeProject)
	}) {
		t.Errorf("docker was not asked for the default project: %v", r.asked)
	}
	// The unit list is data a web server can send as it is.
	raw, err := json.Marshal(units[1])
	if err != nil || !strings.Contains(string(raw), `"unit":"mantik-qual-collect.timer"`) || !strings.Contains(string(raw), `"next":"2026-12-14T14:45:00Z"`) {
		t.Errorf("%s %v", raw, err)
	}
}

func jsonNumber(n int64) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}

func TestListWithoutTools(t *testing.T) {
	t.Run("no systemd and no docker", func(t *testing.T) {
		r := &fakeRunner{answers: map[string]fakeAnswer{
			"systemctl": {err: exec.ErrNotFound},
			"docker":    {err: exec.ErrNotFound},
		}}
		if units, err := (Services{Run: r}).List(t.Context()); err != nil || len(units) != 0 {
			t.Errorf("%v %v", units, err)
		}
	})
	t.Run("systemd that does not answer keeps the containers", func(t *testing.T) {
		r := &fakeRunner{answers: map[string]fakeAnswer{
			"systemctl": {err: errors.New("exit status 1")},
			"docker ps": {out: `{"Names":"c","State":"running","Status":"Up"}`},
		}}
		units, err := Services{Run: r, ComposeProject: "other"}.List(t.Context())
		if err == nil || err.Error() != "systemctl does not answer" || len(units) != 1 {
			t.Errorf("%v %v", units, err)
		}
		if !slices.ContainsFunc(r.asked, func(line string) bool { return strings.Contains(line, "project=other") }) {
			t.Errorf("the compose project was not used: %v", r.asked)
		}
	})
}

func TestLog(t *testing.T) {
	r := &fakeRunner{answers: map[string]fakeAnswer{
		"journalctl --user": {out: "first\nsecond\nthird\n"},
		"docker logs":       {out: "a\nb\n"},
	}}
	s := Services{Run: r}
	if lines, err := s.Log(t.Context(), Unit{Unit: "mantik-supervisor.service"}); err != nil || !slices.Equal(lines, []string{"third", "second", "first"}) {
		t.Errorf("%v %v", lines, err)
	}
	if lines, err := s.Log(t.Context(), Unit{Unit: "mantik-dev-postgres-1", Docker: true}); err != nil || !slices.Equal(lines, []string{"b", "a"}) {
		t.Errorf("%v %v", lines, err)
	}
	if want := "journalctl --user --no-pager --lines=200 --output=short --unit mantik-supervisor.service"; r.asked[0] != want {
		t.Errorf("asked %q, want %q", r.asked[0], want)
	}
	failing := Services{Run: &fakeRunner{answers: map[string]fakeAnswer{"journalctl": {err: errors.New("no")}}}}
	if _, err := failing.Log(t.Context(), Unit{Unit: "x"}); err == nil {
		t.Error("a log that cannot be read is an error")
	}
}

func TestUnitDown(t *testing.T) {
	for _, c := range []struct {
		unit   Unit
		active string
		down   bool
	}{
		{Unit{Unit: SupervisorUnit}, "active", false},
		{Unit{Unit: SupervisorUnit}, "inactive", true},
		{Unit{Unit: QuotesUnit}, "activating", true},
		{Unit{Unit: "mantik-qual-collect.service"}, "inactive", false},
		{Unit{Unit: "mantik-qual-collect.service"}, "failed", true},
		{Unit{Unit: "mantik-qual-collect.timer"}, "inactive", true},
		{Unit{Unit: "db", Docker: true}, "active", false},
		{Unit{Unit: "db", Docker: true, Sub: "Up 1 minute (unhealthy)"}, "active", true},
	} {
		c.unit.Active = c.active
		if got := c.unit.Down(); got != c.down {
			t.Errorf("%+v: down is %v", c.unit, got)
		}
	}
}

func TestIsMantikUnit(t *testing.T) {
	for name, want := range map[string]bool{
		"mantik-supervisor.service": true, "mantik-qual-collect.timer": true, "mantik-x@1.service": true,
		"ssh.service": false, "mantik-.service": false, "mantik-x.socket": false, "../mantik-x.service": false, "mantik-x.service extra": false, "": false,
	} {
		if IsMantikUnit(name) != want {
			t.Errorf("%q should be %v", name, want)
		}
	}
}

func TestReadSafety(t *testing.T) {
	now := time.Date(2025, 1, 6, 15, 0, 0, 0, time.UTC)
	event := func(code string, ready bool, at time.Time) string {
		raw, err := json.MarshalIndent(map[string]any{"Kind": "safety", "At": at, "Health": workhealth.Check{Ready: ready, Code: code, At: at}}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return string(raw) + "\n"
	}
	pass, begun := event("book_safety_workers_current", true, now), event("book_safety_cycle_in_progress", false, now)
	for name, c := range map[string]struct {
		log  string
		want Safety
	}{
		"passes":            {"half an object\n}\nStarted.\n" + begun + pass + "a warning\n" + begun, Safety{Current: true}},
		"silent":            {"Started.\n", Safety{Problem: NotReported}},
		"checking":          {begun, Safety{Problem: NotReported}},
		"failing":           {pass + event("book_safety_cycle_failed", false, now), Safety{Problem: Failing, Code: "book_safety_cycle_failed"}},
		"quotes went away":  {pass + event("independent_safety_quotes_unavailable", false, now.Add(-time.Hour)) + strings.Repeat("a warning\n", 500), Safety{Problem: Failing, Code: "independent_safety_quotes_unavailable"}},
		"stopped reporting": {event("book_safety_workers_current", true, now.Add(-6*time.Minute)), Safety{Problem: Stale, Age: 6 * time.Minute}},
		"another kind":      {strings.ReplaceAll(pass, `"safety"`, `"cycle"`), Safety{Problem: NotReported}},
	} {
		if got := ReadSafety(c.log, now); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

func TestSafetyReadsTheSupervisorsLog(t *testing.T) {
	now := time.Date(2025, 1, 6, 15, 0, 0, 0, time.UTC)
	raw, _ := json.MarshalIndent(map[string]any{"Kind": "safety", "Health": workhealth.Check{Ready: true, Code: "book_safety_workers_current", At: now}}, "", "  ")
	supervisor := Unit{Unit: SupervisorUnit, Active: "active"}
	for name, c := range map[string]struct {
		answers map[string]fakeAnswer
		unit    Unit
		want    Safety
	}{
		"not running":   {nil, Unit{Unit: SupervisorUnit, Active: "inactive"}, Safety{Problem: NotRunning}},
		"no start time": {map[string]fakeAnswer{"systemctl": {out: "n/a\n"}}, supervisor, Safety{Problem: StateUnreadable}},
		"no log":        {map[string]fakeAnswer{"systemctl": {out: "@1736175600\n"}, "journalctl": {err: errors.New("no")}}, supervisor, Safety{Problem: LogUnreadable}},
		"current":       {map[string]fakeAnswer{"systemctl": {out: "@1736175600\n"}, "journalctl": {out: string(raw) + "\n"}}, supervisor, Safety{Current: true}},
	} {
		s := Services{Run: &fakeRunner{answers: c.answers}, Now: func() time.Time { return now }}
		if got := s.Safety(t.Context(), c.unit); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}
