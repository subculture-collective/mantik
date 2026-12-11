package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// social-delay-profile reads the service's aggregated source-delay profile
// over retained social/copy captures (including SEC filing observations).
// The service replays the journal; the CLI validates the profile hash and
// renders it without deriving causal inputs or returns.
func runSocialDelayProfile(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("social-delay-profile", flag.ContinueOnError)
	fs.SetOutput(errOut)
	base := fs.String("api-url", defaultURL, "service HTTP origin")
	format := fs.String("format", "table", "table or json")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	u, err := url.Parse(*base)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" && u.Path != "/" || fs.NArg() != 0 || *format != "table" && *format != "json" {
		return errors.New("social-delay-profile requires a loopback-style service origin, optional --format table|json, and no positional arguments")
	}
	var profile socialwatch.DelayProfile
	if err := requestBounded(ctx, *base, "/v1/social-delay-profile", nil, &profile, nil, 8<<20, true); err != nil {
		return err
	}
	hash := profile.SHA256
	profile.SHA256 = ""
	if profile.Schema != "mantik-social-delay-profile-v1" || profile.ReceiverID == "" || profile.Groups == nil || profile.QualificationCredit || hash == "" || workerplan.Hash(profile) != hash {
		return errors.New("invalid social delay profile")
	}
	profile.SHA256 = hash
	if *format == "json" {
		return emit(out, profile)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "SOCIAL_DELAY_PROFILE receiver=%s captures=%d excluded=%d qualification=false\n", strconv.Quote(profile.ReceiverID), profile.TotalCaptures, profile.ExcludedCaptures)
	for _, g := range profile.Groups {
		fmt.Fprintf(&b, "  DELAY provider=%s kind=%s activity=%s evidence=%s captures=%d accepted=%d observed_ms[min/median/mean/max]=%d/%d/%d/%d ingestion_ms=%d/%d/%d/%d available_ms=%d/%d/%d/%d\n",
			strconv.Quote(g.Provider), strconv.Quote(g.Kind), strconv.Quote(g.ActivityKind), strconv.Quote(g.EvidenceClass), g.Captures, g.Accepted,
			g.Observation.MinMS, g.Observation.MedianMS, g.Observation.MeanMS, g.Observation.MaxMS,
			g.Ingestion.MinMS, g.Ingestion.MedianMS, g.Ingestion.MeanMS, g.Ingestion.MaxMS,
			g.Availability.MinMS, g.Availability.MedianMS, g.Availability.MeanMS, g.Availability.MaxMS)
	}
	if len(profile.Groups) == 0 {
		fmt.Fprintln(&b, "  No retained social/copy captures; source timing unavailable.")
	}
	fmt.Fprintf(&b, "  PROFILE SHA256 %s (delays are retained latency evidence, not provider attestations, decision inputs or returns)\n", profile.SHA256)
	_, err = io.WriteString(out, b.String())
	return err
}
