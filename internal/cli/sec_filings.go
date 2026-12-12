package cli

import (
	"context"
	"errors"
	"flag"
	"io"

	"git.subcult.tv/subculture-collective/mantik/internal/secfilings"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

type secCopyFlags struct {
	journal, userAgent, origin string
	market                     bool
}

func secClient(f secCopyFlags) (*secfilings.Client, error) {
	if f.origin != "" {
		return secfilings.NewClientWithOrigins(f.origin, f.origin, f.userAgent, nil)
	}
	return secfilings.NewClient(f.userAgent)
}

// openSecCopy opens the SEC journal and its workers. The market-wide intake
// shares the copy intake's client, so EDGAR sees one paced client.
func openSecCopy(f secCopyFlags) (*service.SecCopyWorker, *service.SecMarketWorker, *secfilings.Journal, error) {
	if f.journal == "" && f.userAgent == "" && f.origin == "" && !f.market {
		return nil, nil, nil, nil
	}
	if f.journal == "" {
		return nil, nil, nil, errors.New("sec-edgar-user-agent, sec-edgar-origin and sec-market-filings require sec-copy-journal")
	}
	if f.userAgent == "" {
		return nil, nil, nil, errors.New("sec-copy-journal requires sec-edgar-user-agent in EDGAR declared form (\"Name contact@example.com\")")
	}
	client, err := secClient(f)
	if err != nil {
		return nil, nil, nil, err
	}
	journal, err := secfilings.OpenJournal(f.journal)
	if err != nil {
		return nil, nil, nil, err
	}
	worker, err := service.NewSecCopyWorker(client, journal)
	if err != nil {
		_ = journal.Close()
		return nil, nil, nil, err
	}
	var market *service.SecMarketWorker
	if f.market {
		if market, err = service.NewSecMarketWorker(client, journal); err != nil {
			_ = journal.Close()
			return nil, nil, nil, err
		}
	}
	return worker, market, journal, nil
}

func runSecCikResolve(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("sec-cik-resolve", flag.ContinueOnError)
	fs.SetOutput(errOut)
	ticker := fs.String("ticker", "", "exchange ticker to resolve to an EDGAR CIK")
	userAgent := fs.String("user-agent", "", "EDGAR declared User-Agent in the form \"Name contact@example.com\"")
	origin := fs.String("origin", "", "optional EDGAR Archives HTTP origin override (defaults to https://www.sec.gov)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *ticker == "" {
		return errors.New("sec-cik-resolve requires --ticker")
	}
	if *userAgent == "" {
		return errors.New("sec-cik-resolve requires --user-agent in EDGAR declared form")
	}
	client, err := secfilings.NewClientWithOrigins("", *origin, *userAgent, nil)
	if err != nil {
		return err
	}
	resolution, _, err := client.LookupTicker(ctx, *ticker)
	if err != nil {
		return err
	}
	return emit(out, resolution)
}
