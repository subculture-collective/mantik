package alpaca

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

type retainedPage struct {
	Query    Query    `json:"query"`
	Response Response `json:"response"`
}

// RetainedRead checkpoints an immutable historical page before its caller uses
// it. A journal's process lock serializes collectors. On restart, successful
// pages are revalidated and replayed without a provider request. Use a dedicated
// journal for one historical acquisition, not for refreshes of current data.
func (j *Journal) RetainedRead(ctx context.Context, c *Client, q Query) (Response, error) {
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	if q.Capability != "daily_bars" && q.Capability != "option_contracts" && q.Capability != "option_bars" && q.Capability != "option_trades" {
		return Response{}, errors.New("unsupported historical read")
	}
	if _, err := c.target(q, time.Now().UTC()); err != nil {
		return Response{}, err
	}
	key, err := json.Marshal(q)
	if err != nil {
		return Response{}, err
	}
	name := "history-" + Digest(string(key)) + ".json"
	raw, err := j.read(name, maxJournalFile)
	if err == nil {
		var page retainedPage
		if json.Unmarshal(raw, &page) != nil {
			return Response{}, ErrArchiveIntegrity
		}
		bound, err := json.Marshal(page.Query)
		res := page.Response
		if err != nil || string(bound) != string(key) || res.ReceivedAt.IsZero() || res.SHA256 != Digest(res.Original) || len(res.Original) > MaxBytes {
			return Response{}, ErrArchiveIntegrity
		}
		return res, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return Response{}, err
	}
	res, err := c.Fetch(ctx, q)
	if err != nil {
		return Response{}, err
	}
	raw, err = json.Marshal(retainedPage{Query: q, Response: res})
	if err != nil {
		return Response{}, err
	}
	if err := j.writeOnce(name, raw); err != nil {
		return Response{}, err
	}
	return res, nil
}

// BackfillDailyBars follows the ordinary bar parser, embargo and pagination
// contract, retaining each page so even an interrupted symbol can resume.
func (j *Journal) BackfillDailyBars(ctx context.Context, c *Client, symbol string, start, end time.Time) (DailyBars, error) {
	return c.readDailyBars(ctx, []string{symbol}, start, end, time.Now, func(ctx context.Context, q Query) (Response, error) {
		return j.RetainedRead(ctx, c, q)
	})
}

// BackfillCorporateActions retains every corporate-action page for symbols with
// a process date in [start, end). It queries windows of 31 dates and follows each
// window's continuation tokens to a terminal page. Retained pages are reused
// without a request. A failed or interrupted collection stays as evidence; a
// later run requests that page under the next identity, at most three per page.
func (j *Journal) BackfillCorporateActions(ctx context.Context, c *Client, symbols []string, accessRef string, start, end time.Time, progress io.Writer) error {
	for from := start; from.Before(end); from = from.AddDate(0, 0, 31) {
		last := from.AddDate(0, 0, 30)
		if !last.Before(end) {
			last = end.AddDate(0, 0, -1)
		}
		spec := CollectionSpec{Capability: "corporate_actions", Feed: c.feed, Symbols: symbols, Start: from.Format(time.DateOnly), End: last.Format(time.DateOnly), AccessRef: accessRef, MaxQuoteAgeSeconds: 60}
		pages, records := 0, 0
		for {
			if pages == MaxCorporateActionChainPages {
				return fmt.Errorf("corporate actions %s: page bound reached", spec.Start)
			}
			page, err := j.backfillActionPage(ctx, c, spec, fmt.Sprintf("ca-%s-%s-p%02d", from.Format("20060102"), last.Format("20060102"), pages+1))
			if err != nil {
				return fmt.Errorf("corporate actions %s: %w", spec.Start, err)
			}
			pages++
			records += len(page.Records)
			if page.NextPageToken == nil || *page.NextPageToken == "" {
				break
			}
			spec.PageToken = *page.NextPageToken
		}
		if _, err := fmt.Fprintf(progress, "corporate_actions start=%s end=%s pages=%d records=%d\n", spec.Start, spec.End, pages, records); err != nil {
			return err
		}
	}
	return nil
}

func (j *Journal) backfillActionPage(ctx context.Context, c *Client, spec CollectionSpec, identity string) (*CorporateActionSnapshot, error) {
	for attempt := 1; attempt <= 3; attempt++ {
		spec.ID = fmt.Sprintf("%s-a%d", identity, attempt)
		old, err := j.Collection(spec.ID)
		if err == nil && old.State != "retained" {
			continue
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		// Collect also refuses a retained identity whose query differs.
		if _, err := j.Collect(ctx, c, spec); err != nil {
			return nil, err
		}
		source, err := j.CorporateActionAcquiredSource(spec.ID)
		if err != nil {
			return nil, err
		}
		return corporateActions(source.Recording)
	}
	return nil, errors.New("page failed or was interrupted three times; inspect the retained attempts")
}
