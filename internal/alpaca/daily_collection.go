package alpaca

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// CollectDailyRead retains each successful live read by content and receipt
// time. Unlike historical checkpoints, empty or provisional pages are fetched
// again on the next cycle.
func (j *Journal) CollectDailyRead(ctx context.Context, c *Client, q Query) (Response, error) {
	res, err := c.Fetch(ctx, q)
	if err != nil {
		return Response{}, err
	}
	raw, err := json.Marshal(retainedPage{Query: q, Response: res})
	if err != nil {
		return Response{}, err
	}
	if err := j.writeOnce("daily-"+Digest(string(raw))+".json", raw); err != nil {
		return Response{}, err
	}
	return res, nil
}

// CollectDailyBars follows the same parser, paging and embargo as backfills,
// while retaining fresh responses rather than freezing a provisional result.
func (j *Journal) CollectDailyBars(ctx context.Context, c *Client, symbols []string, start, end time.Time) (DailyBars, error) {
	return c.readDailyBars(ctx, symbols, start, end, time.Now, func(ctx context.Context, q Query) (Response, error) {
		return j.CollectDailyRead(ctx, c, q)
	})
}

// DailyCalendar retains and validates one bounded exchange-calendar read.
func (j *Journal) DailyCalendar(ctx context.Context, c *Client, start, end string) ([]Session, error) {
	res, err := j.CollectDailyRead(ctx, c, Query{Capability: "market_calendar", Start: start, End: end})
	if err != nil {
		return nil, err
	}
	out := Result{}
	err = calendar(Recording{Start: start, End: end, Symbols: []string{"SPY"}, Original: res.Original, ReceivedAt: res.ReceivedAt}, &out)
	return out.Sessions, err
}

// DailyCorporateActions retains and validates fresh reads of every corporate
// action that Alpaca processes from start through end, with both dates included.
// A split processes on its ex-date and a dividend on its pay date, so end must
// run past the last ex-date of interest.
func (j *Journal) DailyCorporateActions(ctx context.Context, c *Client, symbols []string, start, end time.Time) ([]CorporateActionSnapshot, error) {
	symbols = slices.Clone(symbols)
	slices.Sort(symbols)
	out := []CorporateActionSnapshot{}
	for batch := range slices.Chunk(slices.Compact(symbols), 10) {
		for from := start; !from.After(end); from = from.AddDate(0, 0, 31) {
			to := from.AddDate(0, 0, 30)
			if to.After(end) {
				to = end
			}
			q := Query{Capability: "corporate_actions", Symbols: batch, Start: from.Format(time.DateOnly), End: to.Format(time.DateOnly)}
			for pages := 0; ; pages++ {
				if pages == MaxCorporateActionChainPages {
					return nil, errors.New("corporate actions: page bound reached")
				}
				res, err := j.CollectDailyRead(ctx, c, q)
				if err != nil {
					return nil, err
				}
				page, err := corporateActions(Recording{PageToken: q.PageToken, Currency: "USD", Schema: RecordingSchema, CaptureID: "daily-" + res.SHA256[:32], Capability: q.Capability, Feed: CorporateActionFeed, Symbols: batch, Start: q.Start, End: q.End, Revision: 1, ReceivedAt: res.ReceivedAt, EvidenceClass: "prospective_market_unqualified", RawRef: "sha256:" + res.SHA256, Original: res.Original, SHA256: res.SHA256, MaxQuoteAgeSeconds: 60})
				if err != nil {
					return nil, err
				}
				out = append(out, *page)
				if page.NextPageToken == nil || *page.NextPageToken == "" {
					break
				}
				q.PageToken = *page.NextPageToken
			}
		}
	}
	return out, nil
}
