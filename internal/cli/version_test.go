package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

func TestVersionCommandReportsStampedBuild(t *testing.T) {
	Version, Revision = "v9.8.7", "abc123"
	defer func() { Version, Revision = "", "" }()
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"version"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"mantik v9.8.7\n", "vcs.revision=abc123\n", "vcs.modified="} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("version output missing %q: %q", want, out.String())
		}
	}
}
