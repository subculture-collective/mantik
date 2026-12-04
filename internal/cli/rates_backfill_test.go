package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRatesBackfillValidatesBeforeOpeningStoreOrNetwork(t *testing.T) {
	t.Setenv("DATABASE_URL", "must-not-use-ambient-database")
	for args, want := range map[string]string{
		"rates-backfill":        "requires database-url and end",
		"rates-backfill --help": "",
		"rates-backfill --database-url invalid --end 2025-01-10 --series TB3MS": "no reviewed availability rule",
		"rates-backfill --database-url invalid --end 2999-01-01":                "past YYYY-MM-DD",
	} {
		var out bytes.Buffer
		err := Run(context.Background(), strings.Fields(args), &out, &out)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Fatal(args, err)
		}
	}
}
