package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRTDSMFetchValidatesBeforeOpeningStoreOrNetwork(t *testing.T) {
	t.Setenv("DATABASE_URL", "must-not-use-ambient-database")
	for args, want := range map[string]string{
		"rtdsm-fetch":                                       "requires database-url and series",
		"rtdsm-fetch --help":                                "",
		"rtdsm-fetch --series EMPLOY":                       "requires database-url and series",
		"rtdsm-fetch --database-url invalid --series RUC":   "must be EMPLOY, IPT or PCPI",
		"rtdsm-fetch --database-url invalid --series ipt":   "must be EMPLOY, IPT or PCPI",
		"rtdsm-fetch --database-url invalid --series IPT x": "requires database-url and series",
	} {
		var out bytes.Buffer
		err := Run(context.Background(), strings.Fields(args), &out, &out)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Fatal(args, err)
		}
	}
}
