package cli

import (
	"context"
	"errors"
	"flag"
	"io"

	"git.subcult.tv/subculture-collective/mantik/internal/bluesky"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

type socialBlueskyFlags struct{ journal, origin string }

func blueskyClient(origin string) (*bluesky.Client, error) {
	if origin == "" {
		return bluesky.NewClient(), nil
	}
	return bluesky.NewClientWithOrigin(origin, nil)
}

// openSocialBluesky checks any-stock posts against stocks, the market view,
// which may be nil.
func openSocialBluesky(f socialBlueskyFlags, automaticDispatch bool, stocks service.StockChecker) (*service.SocialBlueskyWorker, *bluesky.Journal, error) {
	if f.journal == "" && f.origin == "" {
		return nil, nil, nil
	}
	if f.journal == "" {
		return nil, nil, errors.New("social-bluesky-origin requires social-bluesky-journal")
	}
	client, err := blueskyClient(f.origin)
	if err != nil {
		return nil, nil, err
	}
	journal, err := bluesky.OpenJournal(f.journal)
	if err != nil {
		return nil, nil, err
	}
	worker, err := service.NewSocialBlueskyWorker(client, journal, automaticDispatch, stocks)
	if err != nil {
		_ = journal.Close()
		return nil, nil, err
	}
	return worker, journal, nil
}

func runSocialBlueskyResolve(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("social-bluesky-resolve", flag.ContinueOnError)
	fs.SetOutput(errOut)
	actor := fs.String("actor", "", "Bluesky handle or DID to resolve via the public API")
	origin := fs.String("origin", "", "optional Bluesky AppView HTTP origin override (defaults to public.api.bsky.app)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *actor == "" {
		return errors.New("social-bluesky-resolve requires --actor")
	}
	client, err := blueskyClient(*origin)
	if err != nil {
		return err
	}
	result, err := client.GetProfile(ctx, *actor)
	if err != nil {
		return err
	}
	return emit(out, result.Profile)
}
