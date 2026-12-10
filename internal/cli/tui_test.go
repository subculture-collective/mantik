package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestTUIAliasDispatch(t *testing.T) {
	// `mantik tui --help` reaches the supervise flag set; bare help lists tui.
	var out, diag bytes.Buffer
	if err := Run(context.Background(), []string{"tui", "--help"}, &out, &diag); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diag.String(), "view") {
		t.Fatalf("tui --help did not reach supervise flags: %q", diag.String())
	}
	out.Reset()
	diag.Reset()
	if err := Run(context.Background(), []string{"help"}, &out, &diag); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "tui") {
		t.Fatal("help output does not list the tui command")
	}
	// Invalid view is rejected by the shared supervise validation for both names.
	for _, name := range []string{"tui", "supervise"} {
		diag.Reset()
		if err := Run(context.Background(), []string{name, "--view", "unknown"}, &out, &diag); err == nil {
			t.Fatalf("%s --view unknown accepted", name)
		}
	}
}
