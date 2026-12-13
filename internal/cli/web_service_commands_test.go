package cli

import (
	"bytes"
	"regexp"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/commands"
)

// TestWebKnowsWhichCommandsCallTheService checks commands.CallsService
// against each offered command's own help. A command calls the service when
// its help lists -api-url with this machine's service as the default; mantik
// web names its own service for those (commands.WithService). demo takes
// -api-url too, but without one it runs in memory, so it is not one of them.
func TestWebKnowsWhichCommandsCallTheService(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	takes := regexp.MustCompile(`-api-url string\n[^\n]*\(default "` + regexp.QuoteMeta(defaultURL) + `"\)`)
	var missing []string
	for _, c := range commands.List() {
		var help bytes.Buffer
		_ = Run(t.Context(), []string{c.Name, "-help"}, &help, &help)
		calls := takes.Match(help.Bytes())
		if calls && !commands.CallsService(c.Name) {
			missing = append(missing, c.Name)
		}
		if !calls && commands.CallsService(c.Name) {
			t.Errorf("%s does not take -api-url with the service as its default; drop it from commands.callService", c.Name)
		}
	}
	if len(missing) > 0 {
		t.Errorf("these commands call the service; add them to commands.callService: %q", missing)
	}
}
