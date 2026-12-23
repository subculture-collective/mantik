package web

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
	"git.subcult.tv/subculture-collective/mantik/internal/overview"
)

// recordingRunner stands in for systemctl, journalctl and docker. It answers
// from a table keyed by the start of the command line and records every
// command, so a test can show what was never run.
type recordingRunner struct {
	mu      sync.Mutex
	answers map[string]string
	asked   []string
}

func (r *recordingRunner) run(name string, args []string) ([]byte, error) {
	line := name + " " + strings.Join(args, " ")
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, line)
	for prefix, out := range r.answers {
		if strings.HasPrefix(line, prefix) {
			return []byte(out), nil
		}
	}
	return nil, errors.New("no answer for " + line)
}

func (r *recordingRunner) Output(_ context.Context, name string, args ...string) ([]byte, error) {
	return r.run(name, args)
}

func (r *recordingRunner) CombinedOutput(_ context.Context, name string, args ...string) ([]byte, error) {
	return r.run(name, args)
}

func (r *recordingRunner) commands() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.asked...)
}

const fakeUnits = `[
 {"unit":"mantik-supervisor.service","load":"loaded","active":"active","sub":"running","description":"Mantik supervisor"},
 {"unit":"mantik-qual-collect.service","load":"loaded","active":"inactive","sub":"dead","description":"Collector"},
 {"unit":"mantik-qual-collect.timer","load":"loaded","active":"active","sub":"waiting","description":"Collector timer"}]`

func newServicesHarness(t *testing.T, answers map[string]string) (*harness, *recordingRunner) {
	t.Helper()
	h := newHarness(t)
	run := &recordingRunner{answers: map[string]string{
		"systemctl --user --no-pager --output=json --all list-units":  fakeUnits,
		"systemctl --user --no-pager --output=json --all list-timers": `[{"next":1797000000000000,"last":1796900000000000,"unit":"mantik-qual-collect.timer"}]`,
		"docker ps": `{"Names":"mantik-dev-postgres-1","State":"running","Status":"Up 2 hours (healthy)","Image":"x"}` + "\n",
	}}
	for k, v := range answers {
		run.answers[k] = v
	}
	u, _ := url.Parse(h.service.URL)
	var err error
	host := overview.Host{Services: hostinfo.Services{Run: run, ComposeProject: "mantik-dev"}}
	h.server, err = New(Config{Service: u, Token: testToken, Secret: h.secret, Host: host, App: fstest.MapFS{}, Log: slog.New(slog.NewTextHandler(&h.log, nil)), Now: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	return h, run
}

func TestWebServicesNeedASession(t *testing.T) {
	h, run := newServicesHarness(t, nil)
	for _, target := range []string{"/api/services", "/api/services/log?unit=mantik-supervisor.service"} {
		for _, accept := range []string{"application/json", "text/html"} {
			w := h.do("GET", target, nil, map[string]string{"Accept": accept})
			var body map[string]string
			if w.Code != http.StatusUnauthorized || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != "sign_in_required" {
				t.Errorf("%s accepting %s: %d %s", target, accept, w.Code, w.Body)
			}
		}
	}
	if got := run.commands(); len(got) != 0 {
		t.Fatalf("signed-out requests ran %v", got)
	}
}

func TestWebServicesListMantiksUnits(t *testing.T) {
	h, run := newServicesHarness(t, nil)
	w := h.do("GET", "/api/services", nil, map[string]string{"Cookie": h.session()})
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v %s", w.Code, w.Header(), w.Body)
	}
	var units []hostinfo.Unit
	if err := json.Unmarshal(w.Body.Bytes(), &units); err != nil {
		t.Fatal(err, w.Body)
	}
	var names []string
	for _, u := range units {
		names = append(names, u.Unit)
	}
	if want := "mantik-qual-collect.service mantik-qual-collect.timer mantik-supervisor.service mantik-dev-postgres-1"; strings.Join(names, " ") != want {
		t.Fatalf("units %v, want %s", names, want)
	}
	timer := units[1]
	if !timer.Timed || timer.Next.IsZero() || timer.Last.IsZero() || timer.Active != "active" || timer.Sub != "waiting" {
		t.Errorf("the timer's state and times are missing: %+v", timer)
	}
	if !units[3].Docker || units[3].Sub != "Up 2 hours (healthy)" {
		t.Errorf("the container: %+v", units[3])
	}
	// A systemd unit carries what the terminal app warns before each change; a
	// container carries none.
	var rows []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	for i, row := range rows {
		warnings, has := row["warnings"].(map[string]any)
		if docker := units[i].Docker; has == docker {
			t.Errorf("%s: warnings %v", units[i].Unit, row["warnings"])
		} else if !docker {
			for _, verb := range hostinfo.Verbs {
				if warnings[verb] != units[i].Warning(verb) {
					t.Errorf("%s %s: %v, want %q", units[i].Unit, verb, warnings[verb], units[i].Warning(verb))
				}
			}
		}
	}
	// Listing reads state only: never a log, never a change.
	for _, c := range run.commands() {
		if !strings.HasPrefix(c, "systemctl --user --no-pager --output=json --all list-") && !strings.HasPrefix(c, "docker ps ") {
			t.Errorf("listing ran %q", c)
		}
	}
	if head := h.do("HEAD", "/api/services", nil, map[string]string{"Cookie": h.session()}); head.Code != http.StatusOK {
		t.Errorf("HEAD: %d", head.Code)
	}
}

func TestWebServicesListIsAnArrayWhenThereAreNone(t *testing.T) {
	h, _ := newServicesHarness(t, map[string]string{
		"systemctl --user --no-pager --output=json --all list-units": `[]`,
		"docker ps": "",
	})
	w := h.do("GET", "/api/services", nil, map[string]string{"Cookie": h.session()})
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("%d %q", w.Code, w.Body)
	}
}

func TestWebServicesReportAnUnreadableHost(t *testing.T) {
	h := newHarness(t)
	u, _ := url.Parse(h.service.URL)
	run := &recordingRunner{answers: map[string]string{"docker ps": ""}} // systemctl has no answer
	var err error
	h.server, err = New(Config{Service: u, Token: testToken, Secret: h.secret, Host: overview.Host{Services: hostinfo.Services{Run: run}}, App: fstest.MapFS{}, Now: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	w := h.do("GET", "/api/services", nil, map[string]string{"Cookie": h.session()})
	var body map[string]string
	if w.Code != http.StatusBadGateway || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != "host_unreadable" || body["error"] != "systemctl does not answer" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestWebServiceLogReadsTheNewest200Lines(t *testing.T) {
	h, run := newServicesHarness(t, map[string]string{
		"journalctl --user --no-pager --lines=200 --output=short --unit mantik-supervisor.service": "Dec 12 10:00:00 host first\nDec 12 10:01:00 host second\n",
		"docker logs --tail=200 --timestamps mantik-dev-postgres-1":                                "2026-12-12T10:00:00Z ready\n",
	})
	cookie := h.session()
	for target, want := range map[string]string{
		"/api/services/log?unit=mantik-supervisor.service": "Dec 12 10:01:00 host second,Dec 12 10:00:00 host first",
		"/api/services/log?unit=mantik-dev-postgres-1":     "2026-12-12T10:00:00Z ready",
	} {
		w := h.do("GET", target, nil, map[string]string{"Cookie": cookie})
		var got ServiceLog
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || strings.Join(got.Lines, ",") != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %s", target, w.Code, w.Body)
		}
		if !strings.Contains(target, got.Unit) {
			t.Errorf("%s answered for %q", target, got.Unit)
		}
	}
	if len(run.commands()) == 0 {
		t.Fatal("nothing ran")
	}
}

func TestWebServiceLogRefusesOtherNamesBeforeReadingAnything(t *testing.T) {
	h, run := newServicesHarness(t, nil)
	cookie := h.session()
	for _, name := range []string{
		"",
		"sshd.service",                // a real unit, not Mantik's
		"mantik-nothing.service",      // Mantik's pattern, but not listed
		"mantik-supervisor",           // no suffix
		"mantik-supervisor.socket",    // not a service or timer
		"mantik-dev-other-1",          // a container of the project that is not running
		"--follow",                    // an option, not a name
		"-f",                          //
		"../etc/passwd",               //
		"mantik-supervisor.service;x", //
		"mantik-supervisor.service --user",
		"postgres",
	} {
		before := len(run.commands())
		w := h.do("GET", "/api/services/log?unit="+url.QueryEscape(name), nil, map[string]string{"Cookie": cookie})
		var body map[string]string
		if w.Code != http.StatusNotFound || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != "unknown_unit" {
			t.Errorf("%q: %d %s", name, w.Code, w.Body)
		}
		for _, c := range run.commands()[before:] {
			if strings.HasPrefix(c, "journalctl") || strings.HasPrefix(c, "docker logs") {
				t.Errorf("%q: ran %q", name, c)
			}
		}
	}
	// A name that cannot be a Mantik unit or a container runs nothing at all.
	before := len(run.commands())
	for _, name := range []string{"", "-f", "--follow", "../etc/passwd", "a b", "mantik-supervisor.service;x"} {
		h.do("GET", "/api/services/log?unit="+url.QueryEscape(name), nil, map[string]string{"Cookie": cookie})
	}
	if got := run.commands(); len(got) != before {
		t.Errorf("malformed names ran %v", got[before:])
	}
	// Repeated or extra parameters do not select a second unit.
	w := h.do("GET", "/api/services/log?unit=sshd.service&unit=mantik-supervisor.service", nil, map[string]string{"Cookie": cookie})
	if w.Code != http.StatusNotFound {
		t.Errorf("two units: %d %s", w.Code, w.Body)
	}
	for _, c := range run.commands() {
		if strings.HasPrefix(c, "journalctl") || strings.HasPrefix(c, "docker logs") {
			t.Errorf("ran %q", c)
		}
	}
}

func TestWebServicesReadOnly(t *testing.T) {
	h, run := newServicesHarness(t, nil)
	cookie := h.session()
	for _, target := range []string{"/api/services", "/api/services/log?unit=mantik-supervisor.service"} {
		for _, method := range []string{"POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
			w := h.do(method, target, strings.NewReader("{}"), map[string]string{"Cookie": cookie, "Sec-Fetch-Site": "same-origin"})
			var body map[string]string
			if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != "method_not_allowed" {
				t.Errorf("%s %s: %d %v %s", method, target, w.Code, w.Header(), w.Body)
			}
		}
	}
	if got := run.commands(); len(got) != 0 {
		t.Errorf("refused methods ran %v", got)
	}
}

// Nothing the web app runs changes a unit: of every command a request can
// cause, the only ones that are not reads are the log readers.
func TestWebServicesNeverChangeAUnit(t *testing.T) {
	h, run := newServicesHarness(t, map[string]string{
		"journalctl":  "line\n",
		"docker logs": "line\n",
	})
	cookie := h.session()
	h.do("GET", "/api/services", nil, map[string]string{"Cookie": cookie})
	h.do("GET", "/api/services/log?unit=mantik-supervisor.service", nil, map[string]string{"Cookie": cookie})
	h.do("GET", "/api/services/log?unit=mantik-dev-postgres-1", nil, map[string]string{"Cookie": cookie})
	for _, c := range run.commands() {
		for _, verb := range []string{" start ", " stop ", " restart ", " reload ", " kill ", " enable ", " disable ", " docker rm", "docker restart", "docker stop", "docker start"} {
			if strings.Contains(" "+c+" ", verb) {
				t.Errorf("ran %q", c)
			}
		}
	}
}
