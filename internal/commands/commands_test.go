package commands

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestListLeavesOutAppsAndServers(t *testing.T) {
	list := List()
	if len(list) < 20 {
		t.Fatalf("only %d commands", len(list))
	}
	if !slices.IsSortedFunc(list, func(a, b Command) int { return compare(a.Name, b.Name) }) {
		t.Error("not sorted by name")
	}
	for _, name := range notOffered {
		if Offered(name) {
			t.Errorf("%s is offered", name)
		}
		if !slices.Contains(HelpNames(), name) {
			t.Errorf("the help does not list %s; drop it from notOffered", name)
		}
	}
	for _, c := range list {
		if c.About == "" || !Offered(c.Name) {
			t.Errorf("%+v", c)
		}
	}
	for _, name := range []string{"", "book --help", "../book", "Book", "-h"} {
		if Offered(name) {
			t.Errorf("%q is offered", name)
		}
	}
}

func compare(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func TestSplit(t *testing.T) {
	for in, want := range map[string][]string{"": nil, "  --a  b ": {"--a", "b"}, `--q 'two words' "x"y ""`: {"--q", "two words", "xy", ""}, `a;b $(c) | d`: {"a;b", "$(c)", "|", "d"}} {
		if got, err := Split(in); err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	if _, err := Split(`--q "open`); err == nil {
		t.Error("an open quote is accepted")
	}
}

func TestArgumentsWriteTheHomeDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	got, err := Arguments(`--input ~/in.json --other a~/b "~/two words"`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--input", filepath.Join(home, "in.json"), "--other", "a~/b", filepath.Join(home, "two words")}
	if !slices.Equal(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
}

func TestNeedsConfirmation(t *testing.T) {
	for _, c := range []struct {
		name, args string
		want       bool
	}{
		{"incubation", "--action run", true},
		{"incubation", "", true},
		{"incubation", "--action show --id book", false},
		{"incubation", "-action show", false},
		{"incubation", "--action=show", true}, // only the spaced form is known to read
		{"alpaca-paper", "--action submit", true},
		{"alpaca-paper", "--help", false},
		{"qual-collect", "--book x", true},
		{"book", "--action pause_strategy", false},
		{"version", "", false},
	} {
		args, err := Split(c.args)
		if err != nil {
			t.Fatal(err)
		}
		if got := NeedsConfirmation(c.name, args); got != c.want {
			t.Errorf("%s %s: %v", c.name, c.args, got)
		}
	}
	if ConfirmTitle("incubation") != "Run mantik incubation?" || PaperOrderWarning == "" {
		t.Error(ConfirmTitle("incubation"), PaperOrderWarning)
	}
}

func TestDefaultSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	file := filepath.Join(home, ".config", "mantik", "qual-collect.env")
	if SettingsFile() != file {
		t.Fatal(SettingsFile())
	}
	if got := DefaultSettings("--database-env DATABASE_URL"); got != "" {
		t.Errorf("a missing file is the default: %q", got)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("DATABASE_URL=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := DefaultSettings("--database-env DATABASE_URL"); got != file {
		t.Errorf("got %q", got)
	}
	if got := DefaultSettings("--format json"); got != "" {
		t.Errorf("arguments without DATABASE_URL got %q", got)
	}
}

func TestCallServiceListsOfferedCommandsInOrder(t *testing.T) {
	if !slices.IsSorted(callService) {
		t.Error("not sorted")
	}
	for _, name := range callService {
		if !Offered(name) {
			t.Errorf("%s is not offered", name)
		}
	}
	if CallsService("demo") || CallsService("version") || !CallsService("bluesky-watch") {
		t.Error("demo runs in memory without --api-url, version calls nothing, and bluesky-watch calls the service")
	}
}

func TestWithServiceNamesTheServiceUnlessTheArgumentsDo(t *testing.T) {
	const service = "http://127.0.0.1:9"
	for _, c := range []struct {
		name string
		args []string
		want []string
	}{
		{"bluesky-watch", []string{"--account", "carl.bsky.social", "--pause"}, []string{"--account", "carl.bsky.social", "--pause", "--api-url", service}},
		{"investigate", []string{"LEE", "--writer", "none"}, []string{"LEE", "--writer", "none", "--api-url", service}},
		{"cases", nil, []string{"--api-url", service}},
		{"cases", []string{"--api-url", "http://127.0.0.1:7"}, []string{"--api-url", "http://127.0.0.1:7"}},
		{"cases", []string{"-api-url", "http://127.0.0.1:7"}, []string{"-api-url", "http://127.0.0.1:7"}},
		{"cases", []string{"--api-url=http://127.0.0.1:7"}, []string{"--api-url=http://127.0.0.1:7"}},
		{"cases", []string{"-api-url=http://127.0.0.1:7", "--format", "json"}, []string{"-api-url=http://127.0.0.1:7", "--format", "json"}},
		{"cases", []string{"--format", "api-url"}, []string{"--format", "api-url", "--api-url", service}},
		{"demo", nil, nil},
		{"version", []string{"--format", "json"}, []string{"--format", "json"}},
	} {
		if got := WithService(c.name, c.args, service); !slices.Equal(got, c.want) {
			t.Errorf("%s %q: %q, want %q", c.name, c.args, got, c.want)
		}
	}
	// The arguments it was given are left as they were.
	args := make([]string, 1, 4)
	args[0] = "--pause"
	_ = WithService("bluesky-watch", args, service)
	if got := args[:cap(args)][1]; got != "" {
		t.Errorf("wrote %q into the caller's arguments", got)
	}
}
