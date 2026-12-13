package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/commands"
	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
	"git.subcult.tv/subculture-collective/mantik/internal/hostjob"
)

// fakeMantik stands in for the mantik binary. It prints its help with colours,
// sleeps when asked to wait, and otherwise says what it ran and whether it got
// the database setting the tests write. It never prints the setting.
const fakeMantik = `#!/bin/sh
if [ "$2" = "--help" ]; then printf 'Usage of %s:\n  -format string\n\033[1mbold\033[0m\tend\n' "$1"; exit 0; fi
for a in "$@"; do if [ "$a" = "--wait" ]; then exec sleep 60; fi; done
echo "ran $*"
if [ "$DATABASE_URL" = "postgres://mantik:` + settingValue + `@db/mantik" ]; then echo "has the database"; fi
`

// settingValue is a secret in a settings file. No answer or log may hold it.
const settingValue = "very-secret-database-password"

// fakeSystemd stands in for systemctl and journalctl, which the tests must
// never run for real on this machine: it only prints how it was called.
const fakeSystemd = "#!/bin/sh\necho \"$(basename \"$0\") $*\"\n"

// jobsHost lists two of Mantik's units and a container.
type jobsHost struct{ fakeHost }

func (jobsHost) Units(context.Context) ([]hostinfo.Unit, error) {
	return []hostinfo.Unit{
		{Unit: "mantik-qual-collect.service", Active: "inactive", Sub: "dead"},
		{Unit: hostinfo.SupervisorUnit, Active: "active", Sub: "running"},
		{Unit: "mantik-dev-mantik-1", Active: "active", Sub: "Up", Docker: true},
	}, nil
}

type jobsHarness struct {
	*harness
	jobs   *hostjob.Runner
	cookie string
	home   string
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
}

// newJobsHarness serves the job routes with fake mantik, systemctl and
// journalctl programs. Its runner stops with the test.
func newJobsHarness(t *testing.T) *jobsHarness {
	t.Helper()
	bin := t.TempDir()
	writeScript(t, filepath.Join(bin, "mantik"), fakeMantik)
	writeScript(t, filepath.Join(bin, "systemctl"), fakeSystemd)
	writeScript(t, filepath.Join(bin, "journalctl"), fakeSystemd)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	home := t.TempDir()
	t.Setenv("HOME", home)
	ctx, cancel := context.WithCancel(context.Background())
	jobs := hostjob.NewRunner(ctx)
	t.Cleanup(func() {
		cancel()
		jobs.StopAll()
	})
	h := newHarness(t)
	u, _ := url.Parse(h.service.URL)
	var err error
	h.server, err = New(Config{Service: u, Token: testToken, Secret: h.secret, Host: jobsHost{}, App: fstest.MapFS{}, Jobs: jobs, Binary: filepath.Join(bin, "mantik"), Log: slog.New(slog.NewTextHandler(&h.log, nil)), Now: func() time.Time { return h.now }})
	if err != nil {
		t.Fatal(err)
	}
	return &jobsHarness{harness: h, jobs: jobs, cookie: h.session(), home: home}
}

// call sends a signed-in request from the app's own page and checks that no
// answer or log line holds the settings value.
func (h *jobsHarness) call(method, target, body string) (int, map[string]any) {
	h.t.Helper()
	headers := map[string]string{"Cookie": h.cookie, "Sec-Fetch-Site": "same-origin", "Content-Type": "application/json"}
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	w := h.do(method, target, r, headers)
	if strings.Contains(w.Body.String(), settingValue) || strings.Contains(h.log.String(), settingValue) {
		h.t.Fatalf("%s %s: a settings value reached the answer or the log: %s", method, target, w.Body)
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (h *jobsHarness) start(body string) map[string]any {
	h.t.Helper()
	code, out := h.call("POST", "/api/jobs", body)
	if code != http.StatusCreated {
		h.t.Fatalf("%s: %d %v", body, code, out)
	}
	return out
}

// wait waits for run id to end and returns its output answer.
func (h *jobsHarness) wait(id float64) map[string]any {
	h.t.Helper()
	j, ok := h.jobs.Job(int(id))
	if !ok {
		h.t.Fatalf("no run %v", id)
	}
	select {
	case <-j.Done():
	case <-time.After(10 * time.Second):
		h.t.Fatal("the run did not end")
	}
	code, out := h.call("GET", "/api/jobs/"+formatID(id), "")
	if code != http.StatusOK {
		h.t.Fatalf("output: %d %v", code, out)
	}
	return out
}

func formatID(id float64) string { return strconv.Itoa(int(id)) }

func lines(out map[string]any) []string {
	var got []string
	for _, l := range out["lines"].([]any) {
		got = append(got, l.(string))
	}
	return got
}

func TestWebJobRoutesNeedASession(t *testing.T) {
	h := newJobsHarness(t)
	for _, c := range [][2]string{{"GET", "/api/jobs"}, {"POST", "/api/jobs"}, {"GET", "/api/jobs/1"}, {"POST", "/api/jobs/1/stop"}, {"GET", "/api/commands"}, {"GET", "/api/commands/version/help"}} {
		w := h.do(c[0], c[1], strings.NewReader(`{"kind":"mantik","command":"version"}`), map[string]string{"Content-Type": "application/json", "Sec-Fetch-Site": "same-origin"})
		var body map[string]string
		if w.Code != http.StatusUnauthorized || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != "sign_in_required" {
			t.Errorf("%s %s: %d %s", c[0], c[1], w.Code, w.Body)
		}
	}
	if len(h.jobs.Jobs()) != 0 {
		t.Fatal("a signed-out request started a run")
	}
}

func TestWebJobRoutesRefuseAnotherOrigin(t *testing.T) {
	h := newJobsHarness(t)
	id := h.start(`{"kind":"mantik","command":"version","arguments":"--wait"}`)["id"].(float64)
	for _, headers := range []map[string]string{{"Sec-Fetch-Site": "cross-site"}, {"Origin": "https://elsewhere.example"}} {
		headers["Cookie"] = h.cookie
		headers["Content-Type"] = "application/json"
		for _, target := range []string{"/api/jobs", "/api/jobs/1/stop"} {
			if w := h.do("POST", target, strings.NewReader(`{"kind":"mantik","command":"version"}`), headers); w.Code != http.StatusForbidden {
				t.Errorf("%s from %v: %d %s", target, headers, w.Code, w.Body)
			}
		}
	}
	if n := len(h.jobs.Jobs()); n != 1 {
		t.Errorf("%d runs", n)
	}
	if j, _ := h.jobs.Job(int(id)); !j.Running() {
		t.Error("a request from another origin stopped the run")
	}
}

func TestWebJobsRunAMantikCommand(t *testing.T) {
	h := newJobsHarness(t)
	started := h.start(`{"kind":"mantik","command":"version","arguments":" --format 'two words'  ~/x "}`)
	if started["id"] != 1.0 || started["title"] != "mantik version" || started["command"] != `mantik version --format "two words" `+filepath.Join(h.home, "x") || started["state"] != "running" && started["state"] != "done" {
		t.Errorf("%v", started)
	}
	out := h.wait(1)
	if got := lines(out); !slices.Equal(got, []string{"ran version --format two words " + filepath.Join(h.home, "x")}) {
		t.Errorf("lines %q", got)
	}
	if out["state"] != "done" || out["ended"] == nil || out["error"] != nil {
		t.Errorf("%v", out)
	}
	h.start(`{"kind":"mantik","command":"book","title":"Reading\tthe book"}`)
	h.wait(2)
	code, list := h.call("GET", "/api/jobs", "")
	if code != http.StatusOK {
		t.Fatal(code, list)
	}
	var titles []string
	for _, j := range list["jobs"].([]any) {
		titles = append(titles, j.(map[string]any)["title"].(string))
	}
	if !slices.Equal(titles, []string{"Reading the book", "mantik version"}) {
		t.Errorf("newest first: %q", titles)
	}
	// A failing command fails, with its exit status.
	writeScript(t, h.server.cfg.Binary, "#!/bin/sh\necho 'mantik: no such book'\nexit 3\n")
	h.start(`{"kind":"mantik","command":"book"}`)
	if out := h.wait(3); out["state"] != "failed" || out["error"] != "exit status 3" || !slices.Equal(lines(out), []string{"mantik: no such book"}) {
		t.Errorf("%v", out)
	}
}

// The Social keys start `mantik bluesky-watch` with the arguments the terminal
// app builds (internal/cli watchActions), minus --api-url, which the server
// adds: the run calls the service mantik web forwards to, unless its
// arguments name another.
func TestWebJobsRunBlueskyWatch(t *testing.T) {
	h := newJobsHarness(t)
	service := " --api-url " + strings.TrimRight(h.service.URL, "/")
	for i, c := range []struct{ arguments, want string }{
		{"--account carl.bsky.social --any-stock --resume", "ran bluesky-watch --account carl.bsky.social --any-stock --resume" + service},
		{"--account did:plc:abc --symbols AAPL,SPY", "ran bluesky-watch --account did:plc:abc --symbols AAPL,SPY" + service},
		{"--account did:plc:abc --pause", "ran bluesky-watch --account did:plc:abc --pause" + service},
		{"--account did:plc:abc --pause --api-url http://127.0.0.1:7", "ran bluesky-watch --account did:plc:abc --pause --api-url http://127.0.0.1:7"},
	} {
		body, _ := json.Marshal(map[string]string{"kind": "mantik", "command": "bluesky-watch", "arguments": c.arguments, "title": "Changing carl"})
		started := h.start(string(body))
		if started["title"] != "Changing carl" {
			t.Errorf("%v", started)
		}
		if got := lines(h.wait(float64(i + 1))); !slices.Equal(got, []string{c.want}) {
			t.Errorf("lines %q", got)
		}
	}
}

func TestWebJobsRefuseWhatIsNotAllowed(t *testing.T) {
	h := newJobsHarness(t)
	for _, body := range []string{
		`{"kind":"mantik","command":"nothing"}`,
		`{"kind":"mantik","command":"tui"}`,
		`{"kind":"mantik","command":"web"}`,
		`{"kind":"mantik","command":"serve"}`,
		`{"kind":"mantik","command":"supervise"}`,
		`{"kind":"mantik","command":""}`,
		`{"kind":"mantik","command":"version --help"}`,
		`{"kind":"mantik","command":"/bin/sh"}`,
		`{"kind":"mantik","command":"version","unit":"mantik-qual-collect.service"}`,
		`{"kind":"mantik","command":"version","arguments":"--format \"open"}`,
		`{"kind":"mantik","command":"version","settings":"/nonexistent/settings.env"}`,
		`{"kind":"mantik","command":"version","title":"` + strings.Repeat("x", 81) + `"}`,
		`{"kind":"bash","command":"version"}`,
		`{"kind":"","command":"version"}`,
		`{"kind":"systemctl","verb":"start","unit":"sshd.service"}`,
		`{"kind":"systemctl","verb":"start","unit":"--all"}`,
		`{"kind":"systemctl","verb":"start","unit":"-x"}`,
		`{"kind":"systemctl","verb":"start","unit":"/etc/systemd/user/mantik-qual-collect.service"}`,
		`{"kind":"systemctl","verb":"start","unit":"../mantik-qual-collect.service"}`,
		`{"kind":"systemctl","verb":"start","unit":"mantik-qual-collect.service --all"}`,
		`{"kind":"systemctl","verb":"start","unit":"mantik-nothing.service"}`,
		`{"kind":"systemctl","verb":"start","unit":"mantik-dev-mantik-1"}`,
		`{"kind":"systemctl","verb":"start","unit":""}`,
		`{"kind":"systemctl","verb":"enable","unit":"mantik-qual-collect.service"}`,
		`{"kind":"systemctl","verb":"--now","unit":"mantik-qual-collect.service"}`,
		`{"kind":"systemctl","verb":"","unit":"mantik-qual-collect.service"}`,
		`{"kind":"systemctl","verb":"start","unit":"mantik-qual-collect.service","arguments":"--all"}`,
		`{"kind":"systemctl","verb":"start","unit":"mantik-qual-collect.service","command":"version"}`,
		`{"kind":"journalctl","unit":"-f"}`,
		`{"kind":"journalctl","unit":"--all"}`,
		`{"kind":"journalctl","unit":"sshd.service"}`,
		`{"kind":"journalctl","verb":"start","unit":"mantik-qual-collect.service"}`,
		`{"kind":"journalctl","unit":"mantik-qual-collect.service","settings":"/etc/passwd"}`,
		`{"kind":"recheck","exception":""}`,
		`{"kind":"recheck"}`,
		`{"kind":"recheck","exception":"--operation"}`,
		`{"kind":"recheck","exception":"-x"}`,
		`{"kind":"recheck","exception":"exc-1 --api-url http://evil"}`,
		`{"kind":"recheck","exception":"a/b"}`,
		`{"kind":"recheck","exception":"../x"}`,
		`{"kind":"recheck","exception":"exc-1","command":"recover"}`,
		`{"kind":"recheck","exception":"exc-1","arguments":"--operation retry-protection"}`,
		`{"kind":"recheck","exception":"exc-1","unit":"mantik-qual-collect.service"}`,
		`{"kind":"recheck","exception":"exc-1","verb":"stop"}`,
		`{"kind":"recheck","exception":"exc-1","settings":"/etc/passwd"}`,
		`{"kind":"mantik","command":"version","exception":"exc-1"}`,
		`{"kind":"systemctl","verb":"start","unit":"mantik-qual-collect.service","exception":"exc-1"}`,
		`{"kind":"mantik","command":"version","argv":["/bin/sh","-c","id"]}`,
		`{"kind":"mantik","command":"version"} {"kind":"mantik","command":"book"}`,
		`not json`,
	} {
		code, out := h.call("POST", "/api/jobs", body)
		if code != http.StatusBadRequest || out["code"] == nil || out["error"] == nil {
			t.Errorf("%s: %d %v", body, code, out)
		}
	}
	if n := len(h.jobs.Jobs()); n != 0 {
		t.Fatalf("refused requests started %d runs", n)
	}
	w := h.do("POST", "/api/jobs", strings.NewReader(`{"kind":"mantik","command":"version"}`), map[string]string{"Cookie": h.cookie, "Content-Type": "text/plain"})
	if w.Code != http.StatusUnsupportedMediaType || len(h.jobs.Jobs()) != 0 {
		t.Errorf("text/plain: %d %s", w.Code, w.Body)
	}
}

func TestWebJobsAskBeforePaperOrders(t *testing.T) {
	h := newJobsHarness(t)
	for _, name := range []string{"alpaca-paper", "incubation", "qual-collect"} {
		code, out := h.call("POST", "/api/jobs", `{"kind":"mantik","command":"`+name+`","arguments":"--action run"}`)
		if code != http.StatusConflict || out["code"] != "confirm_required" || out["title"] != commands.ConfirmTitle(name) || out["warning"] != commands.PaperOrderWarning || out["error"] != commands.PaperOrderWarning {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	if n := len(h.jobs.Jobs()); n != 0 {
		t.Fatalf("%d runs started without a yes", n)
	}
	h.start(`{"kind":"mantik","command":"incubation","arguments":"--action run","confirmed":true}`)
	h.start(`{"kind":"mantik","command":"incubation","arguments":"--action show --id book"}`)
	h.start(`{"kind":"mantik","command":"alpaca-paper","arguments":"--help"}`)
	if got := lines(h.wait(1)); !slices.Equal(got, []string{"ran incubation --action run"}) {
		t.Error(got)
	}
	// Other commands need no yes, and a yes changes nothing for them.
	h.start(`{"kind":"mantik","command":"book","confirmed":true}`)
}

func TestWebJobsKeepSettingsValuesOnTheServer(t *testing.T) {
	h := newJobsHarness(t)
	settings := filepath.Join(h.home, "settings.env")
	if err := os.WriteFile(settings, []byte("# the database\nDATABASE_URL=\"postgres://mantik:"+settingValue+"@db/mantik\"\nOTHER="+settingValue+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	quoted, _ := json.Marshal(settings)
	out := h.wait(h.start(`{"kind":"mantik","command":"version","settings":` + string(quoted) + `}`)["id"].(float64))
	if got := lines(out); !slices.Equal(got, []string{"ran version", "has the database"}) {
		t.Errorf("the run did not get the setting: %q", got)
	}
	if strings.Contains(out["command"].(string), "DATABASE_URL") {
		t.Errorf("the command shows the setting: %v", out["command"])
	}
	// The values stay out of a 409, a 400 and every list.
	h.call("POST", "/api/jobs", `{"kind":"mantik","command":"incubation","settings":`+string(quoted)+`}`)
	h.call("POST", "/api/jobs", `{"kind":"mantik","command":"version","arguments":"'open","settings":`+string(quoted)+`}`)
	h.call("GET", "/api/jobs", "")
	h.call("GET", "/api/commands", "")
	// A file of anything else is refused without echoing a line of it.
	junk := filepath.Join(h.home, "junk.env")
	if err := os.WriteFile(junk, []byte("not a setting "+settingValue+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	quoted, _ = json.Marshal(junk)
	if code, body := h.call("POST", "/api/jobs", `{"kind":"mantik","command":"version","settings":`+string(quoted)+`}`); code != http.StatusBadRequest || body["code"] != "bad_settings" {
		t.Errorf("%d %v", code, body)
	}
}

func TestWebJobsStartAndReadMantiksUnits(t *testing.T) {
	h := newJobsHarness(t)
	for _, c := range []struct{ body, title, line string }{
		{`{"kind":"systemctl","verb":"restart","unit":"mantik-qual-collect.service"}`, "Restart mantik-qual-collect.service", "systemctl --user restart mantik-qual-collect.service"},
		{`{"kind":"systemctl","verb":"stop","unit":"mantik-supervisor.service"}`, "Stop mantik-supervisor.service", "systemctl --user stop mantik-supervisor.service"},
		{`{"kind":"journalctl","unit":"mantik-qual-collect.service"}`, "Log of mantik-qual-collect.service", "journalctl --user --no-pager --lines=200 --unit mantik-qual-collect.service"},
		{`{"kind":"journalctl","unit":"mantik-qual-collect.service","title":"Collector log"}`, "Collector log", "journalctl --user --no-pager --lines=200 --unit mantik-qual-collect.service"},
	} {
		started := h.start(c.body)
		out := h.wait(started["id"].(float64))
		if started["title"] != c.title || started["command"] != c.line || !slices.Equal(lines(out), []string{c.line}) {
			t.Errorf("%s: %v %q", c.body, started, lines(out))
		}
	}
}

func TestWebJobsRecheckAProblem(t *testing.T) {
	h := newJobsHarness(t)
	started := h.start(`{"kind":"recheck","exception":"exc-0a1B.2:3_4","title":"Checking quote stale"}`)
	out := h.wait(started["id"].(float64))
	// The server names its own service and a request identity; the browser
	// names neither.
	want := regexp.MustCompile(`^ran recover --api-url ` + regexp.QuoteMeta(h.service.URL) + ` --exception exc-0a1B\.2:3_4 --operation recheck --request-id web-[0-9a-z]+$`)
	got := lines(out)
	if started["title"] != "Checking quote stale" || len(got) != 1 || !want.MatchString(got[0]) || out["state"] != "done" {
		t.Errorf("%v %q", started, got)
	}
	// Each check is its own request, so the service does not take one for a repeat.
	h.now = h.now.Add(time.Second)
	again := h.start(`{"kind":"recheck","exception":"exc-0a1B.2:3_4"}`)
	if again["title"] != "Checking a problem" {
		t.Errorf("%v", again)
	}
	if next := lines(h.wait(again["id"].(float64))); len(next) != 1 || next[0] == got[0] {
		t.Errorf("the request identity repeated: %q %q", got, next)
	}
}

func TestWebJobsStop(t *testing.T) {
	h := newJobsHarness(t)
	h.start(`{"kind":"mantik","command":"version","arguments":"--wait"}`)
	if code, out := h.call("GET", "/api/jobs/1/stop", ""); code != http.StatusMethodNotAllowed {
		t.Errorf("GET stop: %d %v", code, out)
	}
	if code, out := h.call("POST", "/api/jobs/1/stop", ""); code != http.StatusOK || out["id"] != 1.0 {
		t.Fatalf("stop: %d %v", code, out)
	}
	out := h.wait(1)
	if out["state"] != "failed" || out["error"] != "stopped" {
		t.Errorf("%v", out)
	}
	if got := out["lines"].([]any); len(got) != 0 {
		t.Errorf("a run that printed nothing has lines %q", got)
	}
	if code, again := h.call("POST", "/api/jobs/1/stop", ""); code != http.StatusOK || again["error"] != "stopped" {
		t.Errorf("stopping an ended run: %d %v", code, again)
	}
	for _, id := range []string{"2", "0", "-1", "x", "1x"} {
		if code, out := h.call("POST", "/api/jobs/"+id+"/stop", ""); code != http.StatusNotFound || out["code"] != "unknown_job" {
			t.Errorf("stop %s: %d %v", id, code, out)
		}
		if code, out := h.call("GET", "/api/jobs/"+id, ""); code != http.StatusNotFound || out["code"] != "unknown_job" {
			t.Errorf("read %s: %d %v", id, code, out)
		}
	}
}

func TestWebJobsEndWithTheirRunner(t *testing.T) {
	h := newJobsHarness(t)
	h.start(`{"kind":"mantik","command":"version","arguments":"--wait"}`)
	h.start(`{"kind":"journalctl","unit":"mantik-qual-collect.service"}`)
	ctx, cancel := context.WithCancel(context.Background())
	runner := hostjob.NewRunner(ctx)
	h.server.cfg.Jobs = runner
	h.start(`{"kind":"mantik","command":"version","arguments":"--wait"}`)
	h.start(`{"kind":"mantik","command":"book","arguments":"--wait"}`)
	cancel() // what ends when mantik web stops
	runner.StopAll()
	for _, j := range runner.Jobs() {
		if _, ended, err := j.State(); ended.IsZero() || err == nil || err.Error() != "stopped" {
			t.Errorf("run %d: %v %v", j.ID, ended, err)
		}
	}
	if j, _ := h.jobs.Job(1); !j.Running() {
		t.Error("another runner's run stopped")
	}
}

func TestWebJobRoutesWithoutARunner(t *testing.T) {
	h := newJobsHarness(t)
	h.server.cfg.Jobs = nil
	for _, c := range [][2]string{{"GET", "/api/jobs"}, {"POST", "/api/jobs"}, {"GET", "/api/jobs/1"}, {"POST", "/api/jobs/1/stop"}} {
		if code, out := h.call(c[0], c[1], `{"kind":"mantik","command":"version"}`); code != http.StatusServiceUnavailable || out["code"] != "jobs_unavailable" {
			t.Errorf("%s %s: %d %v", c[0], c[1], code, out)
		}
	}
}

func TestWebJobRoutesMethods(t *testing.T) {
	h := newJobsHarness(t)
	for _, c := range [][2]string{{"PUT", "/api/jobs"}, {"DELETE", "/api/jobs"}, {"POST", "/api/jobs/1"}, {"DELETE", "/api/jobs/1"}, {"POST", "/api/commands"}, {"POST", "/api/commands/version/help"}} {
		if code, out := h.call(c[0], c[1], `{}`); code != http.StatusMethodNotAllowed || out["code"] != "method_not_allowed" {
			t.Errorf("%s %s: %d %v", c[0], c[1], code, out)
		}
	}
	if len(h.jobs.Jobs()) != 0 {
		t.Fatal("started a run")
	}
}

func TestWebCommands(t *testing.T) {
	h := newJobsHarness(t)
	code, out := h.call("GET", "/api/commands", "")
	if code != http.StatusOK {
		t.Fatal(code, out)
	}
	var names []string
	for _, c := range out["commands"].([]any) {
		names = append(names, c.(map[string]any)["name"].(string))
	}
	var want []string
	for _, c := range commands.List() {
		want = append(want, c.Name)
	}
	file := filepath.Join(h.home, ".config", "mantik", "qual-collect.env")
	if !slices.Equal(names, want) || out["settings_file"] != file || out["settings_found"] != false {
		t.Errorf("%v", out)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("DATABASE_URL="+settingValue+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, out := h.call("GET", "/api/commands", ""); out["settings_found"] != true {
		t.Errorf("%v", out)
	}

	code, help := h.call("GET", "/api/commands/version/help", "")
	if code != http.StatusOK || !slices.Equal(lines(help), []string{"Usage of version:", "  -format string", "bold    end"}) {
		t.Errorf("help: %d %v", code, help)
	}
	for _, name := range []string{"tui", "web", "nothing", "version%20--x", "..%2Fversion"} {
		if code, out := h.call("GET", "/api/commands/"+name+"/help", ""); code != http.StatusNotFound || out["code"] != "unknown_command" {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	writeScript(t, h.server.cfg.Binary, "#!/bin/sh\nexit 1\n")
	if code, out := h.call("GET", "/api/commands/version/help", ""); code != http.StatusBadGateway {
		t.Errorf("silent help: %d %v", code, out)
	}
	if len(h.jobs.Jobs()) != 0 {
		t.Fatal("reading help started a run")
	}
}
