package hostjob

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func wait(t *testing.T, j *Job) {
	t.Helper()
	select {
	case <-j.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the job did not end")
	}
}

func sh(t *testing.T, r *Runner, script string, env ...string) *Job {
	t.Helper()
	j, err := r.Start("Test "+script, env, "/bin/sh", "-c", script)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestStartKeepsOutputAsPlainLines(t *testing.T) {
	r := NewRunner(context.Background())
	t.Cleanup(r.StopAll)
	j := sh(t, r, `printf 'one\n\033[31mred\033[0m\ttab\n'; echo oops >&2; printf 'progress 10%%\rprogress 100%%\n'`)
	if j.ID != 1 {
		t.Fatal("the first job has ID", j.ID)
	}
	wait(t, j)
	lines, ended, err := j.State()
	if ended.IsZero() || err != nil || j.Running() {
		t.Fatal(ended, err)
	}
	want := []string{"one", "red    tab", "oops", "progress 100%"}
	if !slices.Equal(lines, want) {
		t.Fatalf("lines %q, want %q", lines, want)
	}
	if j.Title == "" || j.Started.IsZero() || ended.Before(j.Started) {
		t.Error(j.Title, j.Started, ended)
	}
}

func TestStartDoesNotUseAShell(t *testing.T) {
	r := NewRunner(context.Background())
	j, err := r.Start("Echo", nil, "/bin/echo", "$HOME; echo no")
	if err != nil {
		t.Fatal(err)
	}
	wait(t, j)
	if lines, _, _ := j.State(); !slices.Equal(lines, []string{"$HOME; echo no"}) {
		t.Fatal(lines)
	}
}

func TestStartPassesTheEnvironment(t *testing.T) {
	t.Setenv("HOSTJOB_INHERITED", "inherited")
	r := NewRunner(context.Background())
	j := sh(t, r, `echo "$HOSTJOB_INHERITED $HOSTJOB_ADDED"`, "HOSTJOB_ADDED=added")
	wait(t, j)
	if lines, _, err := j.State(); err != nil || !slices.Equal(lines, []string{"inherited added"}) {
		t.Fatal(lines, err)
	}
}

func TestStartWithoutACommand(t *testing.T) {
	r := NewRunner(context.Background())
	for _, argv := range [][]string{nil, {""}} {
		if _, err := r.Start("Nothing", nil, argv...); err == nil {
			t.Errorf("%q started", argv)
		}
	}
	if len(r.Jobs()) != 0 {
		t.Error("a job that never started is listed")
	}
}

func TestExitStatus(t *testing.T) {
	r := NewRunner(context.Background())
	ok, bad := sh(t, r, "exit 0"), sh(t, r, "echo failing >&2; exit 3")
	wait(t, ok)
	wait(t, bad)
	if _, ended, err := ok.State(); ended.IsZero() || err != nil {
		t.Error("success:", ended, err)
	}
	lines, ended, err := bad.State()
	if ended.IsZero() || err == nil || !strings.Contains(err.Error(), "exit status 3") || !slices.Equal(lines, []string{"failing"}) {
		t.Error("failure:", lines, ended, err)
	}
	missing, err := r.Start("Missing", nil, filepath.Join(t.TempDir(), "absent"))
	if err != nil {
		t.Fatal(err)
	}
	wait(t, missing)
	if _, _, err := missing.State(); err == nil {
		t.Error("a program that does not exist succeeded")
	}
}

func TestStop(t *testing.T) {
	r := NewRunner(context.Background())
	j, err := r.Start("Sleeping", nil, "/bin/sleep", "60")
	if err != nil {
		t.Fatal(err)
	}
	if !j.Running() || r.Running() != 1 {
		t.Fatal("the job is not running")
	}
	j.Stop()
	wait(t, j)
	if _, ended, err := j.State(); ended.IsZero() || err != ErrStopped || err.Error() != "stopped" {
		t.Error(ended, err)
	}
	if r.Running() != 0 {
		t.Error("a stopped job still counts as running")
	}
	j.Stop() // stopping an ended job does nothing
}

func TestStopAllAndContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := NewRunner(ctx)
	a, _ := r.Start("A", nil, "/bin/sleep", "60")
	b, _ := r.Start("B", nil, "/bin/sleep", "60")
	r.StopAll()
	for _, j := range []*Job{a, b} {
		if _, ended, err := j.State(); ended.IsZero() || err != ErrStopped {
			t.Error(j.Title, ended, err)
		}
	}
	c, _ := r.Start("C", nil, "/bin/sleep", "60")
	cancel() // ending the app's context ends its jobs
	wait(t, c)
	if _, _, err := c.State(); err != ErrStopped {
		t.Error(err)
	}
}

func TestOutputIsCapped(t *testing.T) {
	r := NewRunner(context.Background())
	j := sh(t, r, `i=0; while [ $i -lt 40 ]; do head -c 10000 /dev/zero | tr '\0' x; echo; i=$((i+1)); done; echo last`)
	wait(t, j)
	lines, _, err := j.State()
	if err != nil {
		t.Fatal(err)
	}
	if lines[len(lines)-1] != "last" {
		t.Error("the end of the output was dropped:", lines[len(lines)-1])
	}
	total := 0
	for _, l := range lines {
		total += len(l) + 1
	}
	if total > MaxOutput+1 || total < MaxOutput/2 {
		t.Errorf("kept %d bytes, want about %d", total, MaxOutput)
	}
}

func TestJobsAreListedInOrder(t *testing.T) {
	r := NewRunner(context.Background())
	var first *Job
	for i := range MaxJobs + 3 {
		j := sh(t, r, "true")
		wait(t, j)
		if i == 0 {
			first = j
		}
	}
	jobs := r.Jobs()
	if len(jobs) != MaxJobs {
		t.Fatalf("%d jobs listed, want %d", len(jobs), MaxJobs)
	}
	if !slices.IsSortedFunc(jobs, func(a, b *Job) int { return a.ID - b.ID }) || jobs[len(jobs)-1].ID != MaxJobs+3 {
		t.Error("the jobs are not oldest first")
	}
	if _, ok := r.Job(first.ID); ok {
		t.Error("the oldest job is still listed")
	}
	if j, ok := r.Job(jobs[5].ID); !ok || j != jobs[5] {
		t.Error("a listed job was not found")
	}
	// A job that still runs is never dropped.
	busy, _ := r.Start("Busy", nil, "/bin/sleep", "60")
	t.Cleanup(r.StopAll)
	for range 3 {
		wait(t, sh(t, r, "true"))
	}
	if _, ok := r.Job(busy.ID); !ok {
		t.Error("a running job was dropped")
	}
}

func TestPlainLine(t *testing.T) {
	for in, want := range map[string]string{
		"a\tb":                "a    b",
		"\x1b[1;32mok\x1b[0m": "ok",
		"bell\a\x7f\u0085!":   "bell!",
		"  keeps spacing  ":   "  keeps spacing  ",
	} {
		if got := PlainLine(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestReadEnvFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings")
	if err := os.WriteFile(path, []byte("# note\nA_NAME=value\nB='quoted value'\nnot a setting\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadEnvFile(path); err != nil || !slices.Equal(got, []string{"A_NAME=value", "B=quoted value"}) {
		t.Fatal(got, err)
	}
	if err := os.WriteFile(path, []byte("hidden words\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEnvFile(path); err == nil || strings.Contains(err.Error(), "hidden") {
		t.Fatal(err)
	}
	if got, err := ReadEnvFile(""); got != nil || err != nil {
		t.Error("an empty path reads", got, err)
	}
	if err := os.WriteFile(path, []byte("SECRET_NAME=secret-value\n"+strings.Repeat("x", maxEnvFile)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEnvFile(path); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("a file over the limit was read:", err)
	}
	if _, err := ReadEnvFile(filepath.Join(t.TempDir(), "absent")); err == nil || strings.Contains(err.Error(), "absent") {
		t.Fatal(err)
	}
}

func TestReadEnvFileInTheHomeDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, "settings.env"), []byte("HOME_SETTING=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadEnvFile("~/settings.env"); err != nil || !slices.Equal(got, []string{"HOME_SETTING=1"}) {
		t.Fatal(got, err)
	}
}
