package words

import (
	"math"
	"testing"
	"time"
)

func TestWords(t *testing.T) {
	for got, want := range map[string]string{
		Plain("a\tb\n\x1b[31mc‮  d"):    "a b [31mc d",
		Sentence("the service  failed"): "The service failed.",
		Sentence("Already ends."):       "Already ends.",
		Sentence(""):                    "",
		Compact(1234):                   "1.2K",
		Compact(12):                     "12",
		Compact(math.NaN()):             "—",
		Plural(1, "problem"):            "1 problem",
		Plural(2, "problem"):            "2 problems",
		Ago(time.Second):                "just now",
		Ago(6 * time.Minute):            "6m ago",
		Ago(72 * time.Hour):             "3 days ago",
		Until(0):                        "now",
		Until(10 * time.Minute):         "in 11 minutes",
		Until(5 * time.Hour):            "in 5 hours",
		Until(72 * time.Hour):           "in 3 days",
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
