// Package hostjob runs commands on this machine as background jobs.
//
// The terminal app and the web server use it to start `mantik` and
// `systemctl --user` commands, keep what they print, list them and stop them.
// A Runner holds the jobs of one app. It never starts a shell: the caller gives
// the program and its arguments, and the package runs them as given. Deciding
// which commands may run is the caller's job.
package hostjob

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"
)

const (
	// MaxOutput is how much of a job's output is kept. Older bytes are dropped.
	MaxOutput = 256 << 10
	// MaxJobs is how many jobs a Runner lists. Starting another one drops the
	// oldest, if it has ended.
	MaxJobs = 50

	// stopWait is how long StopAll waits for each job to end.
	stopWait = 6 * time.Second
	// killAfter is how long a job that was asked to stop may take before its
	// process is killed.
	killAfter = 5 * time.Second
)

// ErrStopped is the error of a job that was stopped before it ended.
var ErrStopped = errors.New("stopped")

// Runner starts jobs and keeps the most recent ones. Its methods are safe for
// concurrent use.
type Runner struct {
	ctx context.Context

	mu      sync.Mutex
	jobs    []*Job
	started int // jobs so far
}

// NewRunner returns a Runner whose jobs stop when ctx ends.
func NewRunner(ctx context.Context) *Runner { return &Runner{ctx: ctx} }

// Job is one command a Runner started. It runs beside its caller.
type Job struct {
	ID      int
	Title   string
	Argv    []string
	Started time.Time

	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.Mutex
	output []byte
	ended  time.Time
	err    error
}

// Start runs argv with env added to this process's environment and returns at
// once. The job's output is its standard output and error together.
func (r *Runner) Start(title string, env []string, argv ...string) (*Job, error) {
	if len(argv) == 0 || argv[0] == "" {
		return nil, errors.New("no command to run")
	}
	ctx, cancel := context.WithCancel(r.ctx)
	j := &Job{Title: title, Argv: slices.Clone(argv), Started: time.Now(), cancel: cancel, done: make(chan struct{})}
	r.mu.Lock()
	r.started++
	j.ID = r.started
	if len(r.jobs) >= MaxJobs && !r.jobs[0].Running() {
		r.jobs = slices.Delete(r.jobs, 0, 1)
	}
	r.jobs = append(r.jobs, j)
	r.mu.Unlock()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = j, j
	cmd.Env = append(os.Environ(), env...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGINT) }
	cmd.WaitDelay = killAfter
	go func() {
		defer cancel()
		err := cmd.Run()
		if ctx.Err() != nil {
			err = ErrStopped
		}
		j.mu.Lock()
		j.ended, j.err = time.Now(), err
		j.mu.Unlock()
		close(j.done)
	}()
	return j, nil
}

// Jobs lists the jobs, oldest first.
func (r *Runner) Jobs() []*Job {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.jobs)
}

// Job returns the job with this ID, if the Runner still lists it.
func (r *Runner) Job(id int) (*Job, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, j := range r.jobs {
		if j.ID == id {
			return j, true
		}
	}
	return nil, false
}

// Running counts the jobs that have not ended.
func (r *Runner) Running() int {
	n := 0
	for _, j := range r.Jobs() {
		if j.Running() {
			n++
		}
	}
	return n
}

// StopAll asks every job to stop and waits a few seconds for each to end.
func (r *Runner) StopAll() {
	for _, j := range r.Jobs() {
		j.Stop()
	}
	for _, j := range r.Jobs() {
		select {
		case <-j.done:
		case <-time.After(stopWait):
		}
	}
}

// Write keeps what the job prints, up to MaxOutput bytes.
func (j *Job) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.output = append(j.output, p...)
	if over := len(j.output) - MaxOutput; over > 0 {
		j.output = j.output[over:]
	}
	return len(p), nil
}

// Running reports whether the job has not ended.
func (j *Job) Running() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.ended.IsZero()
}

// Stop asks the job to stop. It does not wait; see Done. Stopping a job that
// has ended does nothing.
func (j *Job) Stop() { j.cancel() }

// Done is closed when the job has ended and its output is complete.
func (j *Job) Done() <-chan struct{} { return j.done }

// State returns the job's output as plain lines, when it ended (the zero time
// while it runs) and why it failed. A job that was stopped fails with
// ErrStopped. A carriage return rewinds a line, so a progress bar shows only
// its last state.
func (j *Job) State() (lines []string, ended time.Time, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for line := range strings.SplitSeq(strings.TrimRight(string(j.output), "\n"), "\n") {
		if i := strings.LastIndexByte(strings.TrimRight(line, "\r"), '\r'); i >= 0 {
			line = line[i+1:]
		}
		lines = append(lines, PlainLine(line))
	}
	return lines, j.ended, j.err
}

// PlainLine removes colors and control characters from one line and turns each
// tab into four spaces. It keeps the line's spacing.
func PlainLine(line string) string {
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
