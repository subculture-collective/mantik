package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

func TestTheoryOutcomesCommand(t *testing.T) {
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"theory-outcomes", "--api-url", tuiService(t, nil)}, &out, io.Discard); err != nil || !strings.Contains(out.String(), `"schema": "mantik-theory-outcomes-v1"`) || !strings.Contains(out.String(), `"leads": 1`) {
		t.Fatal(out.String(), err)
	}
	// Counts that do not add up are refused.
	bad := tuiService(t, map[string]any{"/v1/theory-outcomes": theory.Outcomes{Schema: theory.OutcomesSchema, Proposed: 3}})
	if err := Run(t.Context(), []string{"theory-outcomes", "--api-url", bad}, io.Discard, io.Discard); err == nil {
		t.Fatal("invalid counts were printed")
	}
	if err := Run(t.Context(), []string{"theory-outcomes", "extra"}, io.Discard, io.Discard); err == nil {
		t.Fatal("a positional argument was accepted")
	}
}
