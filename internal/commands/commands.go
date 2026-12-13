// Package commands holds what the terminal app and mantik web share about the
// Mantik commands they start as jobs: which commands they offer, how typed
// arguments are split, which runs need a yes first and which settings file a
// form starts with. Both apps use it, so they offer the same commands and ask
// the same question.
package commands

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
)

// Command is one command the apps offer: its name and what the help says it
// does.
type Command struct {
	Name  string `json:"name"`
	About string `json:"about"`
}

var helpCommand = regexp.MustCompile(`(?m)^  ([a-z][a-z0-9-]*) +(.+)$`)

// HelpNames lists every command name in Help, in its order.
func HelpNames() []string {
	var out []string
	for _, m := range helpCommand.FindAllStringSubmatch(Help, -1) {
		out = append(out, m[1])
	}
	return out
}

// notOffered are the commands that would run an app or a server inside the
// app that starts them.
var notOffered = []string{"tui", "web", "supervise", "serve", "supervision-mcp", "converse", "observe"}

// List is every command in the help except those in notOffered, by name.
func List() []Command {
	var out []Command
	for _, m := range helpCommand.FindAllStringSubmatch(Help, -1) {
		if !slices.Contains(notOffered, m[1]) {
			out = append(out, Command{Name: m[1], About: m[2]})
		}
	}
	slices.SortFunc(out, func(a, b Command) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Offered reports whether List has the command.
func Offered(name string) bool {
	return slices.ContainsFunc(List(), func(c Command) bool { return c.Name == name })
}

// callService are the offered commands that call the service at --api-url,
// whose default is this machine's service. A test in internal/cli checks the
// list against each command's help. demo also takes --api-url, but without
// one it runs in memory, so it is not here.
var callService = []string{
	"activity", "allocation-contribution", "allocation-history", "allocation-history-index",
	"allocation-policies", "allocation-policy", "allocation-policy-register",
	"alpaca-collector-loop", "alpaca-publish", "alpaca-run-collector", "alpaca-submit",
	"bluesky-watch", "book", "candidate-dataset", "candidate-generation-intent",
	"candidate-generation-intent-start", "candidate-generation-intents",
	"candidate-generation-outcome", "candidate-generation-outcome-report",
	"candidate-generation-outcomes", "candidate-register", "candidate-registration",
	"candidate-registrations", "candidate-worker-intent", "candidate-worker-intent-start",
	"candidate-worker-intents", "candidate-worker-outcome", "candidate-worker-outcome-report",
	"candidate-worker-outcomes", "cases", "close-routing-case", "exceptions", "feed-coverage",
	"fixture-capital", "fixture-capital-bind", "generated-candidate",
	"generated-candidate-register", "generated-candidates", "hypotheses", "hypothesis",
	"hypothesis-assessments", "hypothesis-publish", "hypothesis-research-history",
	"hypothesis-trial", "hypothesis-trial-register", "hypothesis-trials", "investigate", "library",
	"news-cases", "news-close", "news-extraction", "news-extraction-admission",
	"news-extraction-admit", "news-extraction-complete", "news-extraction-start",
	"news-extractions", "news-local-admission", "news-local-admit", "news-local-capture",
	"news-local-captures", "news-local-import", "news-record", "news-review",
	"news-review-complete", "news-review-start", "news-reviews", "news-submit",
	"news-switchyard-admission", "news-switchyard-admit", "news-switchyard-capture",
	"news-switchyard-captures", "news-switchyard-import", "operations", "paper-account",
	"paper-account-create", "paper-accounts", "paper-attribution", "paper-decision",
	"paper-decision-draft", "paper-decision-draft-reconcile", "paper-decision-finalize",
	"paper-decisions", "paper-history", "paper-ledger-record", "paper-ledger-rehearsal",
	"paper-research-loop", "paper-strategies", "paper-strategy", "paper-strategy-register",
	"readiness", "recover", "research", "route-input", "social-delay-profile", "status",
	"theory-outcomes", "trial-assessment", "trial-assessments", "trial-attempt",
	"trial-attempt-cancel", "trial-attempt-start", "trial-attempts", "trial-research-history",
	"trial-run", "trial-run-execute", "trial-run-resolve", "trial-worker", "trial-worker-attempt",
	"trial-worker-attempt-output", "trial-worker-attempt-report", "trial-worker-attempt-start",
	"trial-worker-attempts", "trial-worker-declare", "trial-worker-input", "trigger-register",
}

// CallsService reports whether the command calls the service at --api-url.
func CallsService(name string) bool { return slices.Contains(callService, name) }

// WithService adds --api-url service to a command's arguments when the
// command calls the service and the arguments name no address of their own,
// so a run calls the service the app that starts it uses rather than the
// commands' default. It goes last, after a leading argument such as
// investigate's stock.
func WithService(name string, args []string, service string) []string {
	if !CallsService(name) || namesService(args) {
		return args
	}
	return append(slices.Clip(args), "--api-url", service)
}

// namesService reports whether the arguments set --api-url, in any of the
// ways the flag package reads it.
func namesService(args []string) bool {
	for _, a := range args {
		name, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-"), "=")
		if name == "api-url" && strings.HasPrefix(a, "-") {
			return true
		}
	}
	return false
}

// Binary is the program the apps start Mantik's commands with: the running
// executable, or "mantik" on the PATH when it cannot be found.
func Binary() string {
	binary, err := os.Executable()
	if err != nil {
		return "mantik"
	}
	return binary
}

// Arguments splits typed arguments at spaces, except inside single or double
// quotes, and writes a leading "~/" of each as the home directory. No shell
// reads them.
func Arguments(text string) ([]string, error) {
	list, err := Split(text)
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	for i, a := range list {
		if strings.HasPrefix(a, "~/") {
			list[i] = filepath.Join(home, a[2:])
		}
	}
	return list, nil
}

// Split splits typed arguments at spaces, except inside quotes. A quote mark
// only groups; it is not kept.
func Split(text string) ([]string, error) {
	var out []string
	var b strings.Builder
	quote, started := rune(0), false
	for _, r := range text {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			b.WriteRune(r)
		case r == '\'' || r == '"':
			quote, started = r, true
		case r == ' ':
			if started {
				out = append(out, b.String())
				b.Reset()
				started = false
			}
		default:
			b.WriteRune(r)
			started = true
		}
	}
	if quote != 0 {
		return nil, errors.New("a quote is not closed")
	}
	if started {
		out = append(out, b.String())
	}
	return out, nil
}

// PaperOrderWarning is what both apps say before a run that can place or
// cancel paper orders.
const PaperOrderWarning = "This command can place or cancel orders in the paper account."

// ConfirmTitle is the question both apps ask before such a run.
func ConfirmTitle(name string) string { return "Run mantik " + name + "?" }

// placesOrders are the commands that can place or cancel paper orders.
var placesOrders = []string{"alpaca-paper", "incubation", "qual-collect"}

// OnlyReads reports whether the arguments ask a command only to read: its
// help, or its "show" action.
func OnlyReads(args []string) bool {
	return slices.Contains(args, "--help") || strings.Contains(strings.Join(args, " ")+" ", "-action show ")
}

// NeedsConfirmation reports whether running the command with these arguments
// needs a yes to PaperOrderWarning first.
func NeedsConfirmation(name string, args []string) bool {
	return slices.Contains(placesOrders, name) && !OnlyReads(args)
}

// SettingsFile is the collector's settings file, which a form names as an
// example. It is empty when the home directory is unknown.
func SettingsFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return hostinfo.CollectorSettingsFile(home)
}

// DefaultSettings is the settings file a form starts with: the collector's,
// when the arguments name DATABASE_URL and the file exists.
func DefaultSettings(args string) string {
	if !strings.Contains(args, "DATABASE_URL") {
		return ""
	}
	file := SettingsFile()
	if _, err := os.Stat(file); file == "" || err != nil {
		return ""
	}
	return file
}
