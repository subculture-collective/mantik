package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"net/url"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

// runTheoryOutcomes prints how kept theories fared, by kind, signal and
// cadence, as JSON (research loop step 6). A research desk declaration may
// carry the result as its theory_outcomes.
func runTheoryOutcomes(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("theory-outcomes", flag.ContinueOnError)
	fs.SetOutput(errOut)
	base := fs.String("api-url", defaultURL, "service HTTP origin")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	u, err := url.Parse(*base)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" && u.Path != "/" || fs.NArg() != 0 {
		return errors.New("theory-outcomes requires a loopback-style service origin and no positional arguments")
	}
	var o theory.Outcomes
	if err := requestBoundedWithTimeout(ctx, *base, "/v1/theory-outcomes", nil, &o, nil, 1<<20, true, 30*time.Second); err != nil {
		return err
	}
	if err := o.Validate(); err != nil {
		return err
	}
	return emit(out, o)
}
