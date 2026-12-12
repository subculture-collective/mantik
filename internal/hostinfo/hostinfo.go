// Package hostinfo reads what lives on the machine Mantik runs on: its
// background services and their logs, the supervisor's safety result, the
// private files (watchlist, investigations, briefs), the collector's journal
// and the disk space.
//
// The terminal app and the web server share it. Every reader returns plain
// data, never terminal lines or styles, so either can lay it out. Commands go
// through a [Runner] and every path is a parameter, so tests need no systemd,
// journald, Docker or home directory.
package hostinfo

import (
	"context"
	"os/exec"
)

// Runner runs one external command. Output returns its standard output;
// CombinedOutput returns standard output and standard error together.
type Runner interface {
	Output(ctx context.Context, name string, args ...string) ([]byte, error)
	CombinedOutput(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ExecRunner runs commands on this machine.
type ExecRunner struct{}

// Output runs the command and returns its standard output.
func (ExecRunner) Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

// CombinedOutput runs the command and returns what it wrote to either stream.
func (ExecRunner) CombinedOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}
