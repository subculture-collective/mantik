package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
)

// safetyQuotesEvery keeps quotes fresh enough to restamp a staged cycle, which
// waits ten seconds for a newer one.
const safetyQuotesEvery = 5 * time.Second

// safety-quotes keeps the quotes file that a supervisor's safety policy names
// up to date. The safety worker refuses quotes more than a minute old, and it
// must get them from a process other than its own.
func runSafetyQuotes(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("safety-quotes", flag.ContinueOnError)
	fs.SetOutput(errOut)
	configPath := fs.String("safety-config", "", "the supervisor's mode-0600 safety policy, which names the quotes file and symbols")
	credentials := fs.String("credentials-file", "", "mode-0600 Alpaca paper credentials JSON")
	journal := fs.String("journal", "", "absolute private directory for the original responses (created 0700)")
	feed := fs.String("feed", "iex", "market data feed")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *configPath == "" || *credentials == "" || !filepath.IsAbs(*journal) {
		return errors.New("safety-quotes requires safety-config, credentials-file and an absolute journal")
	}
	var cfg incubationSafetyInput
	if err := readPaperJSON(*configPath, &cfg, true); err != nil {
		return err
	}
	if !filepath.IsAbs(cfg.QuotesFile) || len(cfg.Symbols) == 0 {
		return errors.New("safety policy requires an absolute quotes file and symbols")
	}
	var creds alpaca.PaperCredentials
	if err := readPaperJSON(*credentials, &creds, true); err != nil {
		return err
	}
	client, err := alpaca.NewReadClient(creds, *feed)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(*journal, 0o700); err != nil {
		return err
	}
	s := safetyQuotes{fetch: client.Fetch, symbols: cfg.Symbols, path: cfg.QuotesFile, journal: *journal}
	// A long outage should leave two lines in the log, not thousands.
	status := ""
	for {
		next := "current"
		if err := s.refresh(ctx); err != nil {
			next = err.Error()
		}
		if ctx.Err() != nil {
			return nil
		}
		if next != status {
			if _, err := fmt.Fprintf(out, "safety quotes: %s\n", next); err != nil {
				return err
			}
			status = next
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(safetyQuotesEvery):
		}
	}
}

type safetyQuotes struct {
	fetch         quoteFetch
	symbols       []string
	path, journal string
	retained      string
}

// refresh reads every symbol's latest quote, keeps the original responses, and
// replaces the quotes file. A failed read leaves the previous file to expire.
func (s *safetyQuotes) refresh(ctx context.Context) error {
	quotes, pages, err := latestPartialQuotes(ctx, s.fetch, s.symbols)
	if err != nil {
		return err
	}
	if err = s.retain(pages); err != nil {
		return err
	}
	if len(quotes) == 0 {
		return errors.New("no usable quote records")
	}
	// Publish one atomic snapshot of this read alone. Never carry a missing
	// symbol forward from an earlier page.
	if err = replaceJSON(s.path, quotes); err != nil {
		return err
	}
	for _, symbol := range s.symbols {
		if _, ok := quotes[symbol]; !ok {
			return fmt.Errorf("partial update, no quote for %s", symbol)
		}
	}
	return nil
}

// retain appends responses that differ from the last ones kept. They are the
// source of the marks and any restamped cycle in the book.
func (s *safetyQuotes) retain(pages []alpaca.Response) error {
	hashes := make([]string, len(pages))
	for i, page := range pages {
		hashes[i] = page.SHA256
	}
	key := strings.Join(hashes, ",")
	if key == s.retained {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(s.journal, "quotes-"+pages[0].ReceivedAt.UTC().Format(time.DateOnly)+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	for _, page := range pages {
		err = errors.Join(err, enc.Encode(page))
	}
	if err = errors.Join(err, f.Close()); err == nil {
		s.retained = key
	}
	return err
}
