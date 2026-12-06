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
		"rates-backfill":        "requires database-url",
		"rates-backfill --help": "",
		"rates-backfill --database-url invalid --series DTB3":           "no longer fetches FRED's DTB3",
		"rates-backfill --database-url invalid --series TB3MS":          "no reviewed availability rule",
		"rates-backfill --database-url invalid --series RIFSGFSM03_N.M": "no reviewed availability rule",
		"rates-backfill --database-url invalid --end 2025-01-10":        "flag provided but not defined",
	} {
		var out bytes.Buffer
		err := Run(context.Background(), strings.Fields(args), &out, &out)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Fatal(args, err)
		}
	}
}
