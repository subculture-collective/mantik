package alpaca

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// ShareActionTypes are the corporate actions that change a stock's share
// basis, so its raw prices before and after the ex-date do not compare.
var ShareActionTypes = []string{"forward_split", "reverse_split", "unit_split", "stock_dividend", "spin_off"}

// MaxShareActionPages bounds one range's chain of pages.
const MaxShareActionPages = 100

var shareActionDate = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

// ShareAction is one split, reverse split, unit split, stock dividend or
// spin-off. Kind is the provider's group, such as forward_splits. ExDate is
// the first session on the new basis: the record's ex_date, or its
// effective_date or process_date when it has none. Symbols are every ticker
// the record names, such as a spin-off's source and new symbol.
type ShareAction struct {
	Kind     string   `json:"kind"`
	SourceID string   `json:"source_id"`
	ExDate   string   `json:"ex_date"`
	Symbols  []string `json:"symbols"`
}

// ShareActions retains and reads the whole market's share-basis actions that
// Alpaca processes from start through end, both dates included and at most 31
// dates apart, following every page. It returns the actions and the number of
// responses read. Every response is kept in the journal before it is read.
func (j *Journal) ShareActions(ctx context.Context, c *Client, start, end string) ([]ShareAction, int, error) {
	return readMarketActions(ctx, j, c, Query{Capability: "share_actions", Start: start, End: end}, shareActions, func(a ShareAction) string { return a.SourceID })
}

// readMarketActions retains and reads every page of one whole-market
// corporate-action query, at most MaxShareActionPages, and keeps each source
// ID once.
func readMarketActions[T any](ctx context.Context, j *Journal, c *Client, q Query, read func(string) ([]T, string, error), id func(T) string) ([]T, int, error) {
	name := strings.ReplaceAll(q.Capability, "_", " ")
	out := []T{}
	seen, tokens := map[string]bool{}, map[string]bool{}
	for pages := 1; ; pages++ {
		if pages > MaxShareActionPages {
			return nil, pages, errors.New(name + ": page bound reached")
		}
		res, err := j.CollectDailyRead(ctx, c, q)
		if err != nil {
			return nil, pages - 1, err
		}
		actions, next, err := read(res.Original)
		if err != nil {
			return nil, pages, fmt.Errorf("%s %s to %s page %d: %w", name, q.Start, q.End, pages, err)
		}
		for _, a := range actions {
			if !seen[id(a)] {
				seen[id(a)] = true
				out = append(out, a)
			}
		}
		if next == "" {
			return out, pages, nil
		}
		if tokens[next] || !validCorporateActionPageToken(next) {
			return nil, pages, errors.New(name + " returned a repeated or invalid page token")
		}
		tokens[next] = true
		q.PageToken = next
	}
}

// shareActions reads one page. Groups other than the share-basis ones are not
// read: they were not asked for.
func shareActions(raw string) ([]ShareAction, string, error) {
	groups, next, err := corporateActionPage(raw)
	if err != nil {
		return nil, "", err
	}
	out := []ShareAction{}
	for _, kind := range slices.Sorted(maps.Keys(groups)) {
		if !slices.Contains(ShareActionTypes, strings.TrimSuffix(kind, "s")) {
			continue
		}
		for _, fields := range groups[kind] {
			a := ShareAction{Kind: kind, SourceID: textField(fields, "id"), Symbols: []string{}}
			for _, key := range []string{"ex_date", "effective_date", "process_date"} {
				if a.ExDate = textField(fields, key); a.ExDate != "" {
					break
				}
			}
			named := false // the record names some security, ticker or not
			for key := range fields {
				s := textField(fields, key)
				if !strings.HasSuffix(key, "symbol") || s == "" {
					continue
				}
				named = true
				if symbolPattern.MatchString(s) && !slices.Contains(a.Symbols, s) {
					a.Symbols = append(a.Symbols, s)
				}
			}
			slices.Sort(a.Symbols)
			// Some records name their security only by CUSIP, such as
			// "09175M606". No listed ticker matches one, so the record cannot
			// change a ranked stock's basis; it stays in the journal unread.
			if named && len(a.Symbols) == 0 {
				continue
			}
			if a.SourceID == "" || len(a.SourceID) > 128 || !shareActionDate.MatchString(a.ExDate) || len(a.Symbols) == 0 {
				return nil, "", fmt.Errorf("%s record %q lacks an ID, a date or a symbol", kind, a.SourceID)
			}
			out = append(out, a)
		}
	}
	return out, next, nil
}

// corporateActionPage reads one page's groups of records and its next page
// token, "" on the last page.
func corporateActionPage(raw string) (map[string][]map[string]json.RawMessage, string, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil || envelope == nil {
		return nil, "", errors.New("response is not one corporate-action object")
	}
	groups, token := envelope["corporate_actions"], envelope["next_page_token"]
	if !strings.HasPrefix(string(groups), "{") || token == nil {
		return nil, "", errors.New("response lacks the corporate-action envelope")
	}
	var page struct {
		Actions map[string][]map[string]json.RawMessage `json:"corporate_actions"`
		Next    *string                                 `json:"next_page_token"`
	}
	if err := json.Unmarshal([]byte(raw), &page); err != nil {
		return nil, "", errors.New("corporate-action groups are not arrays of objects")
	}
	if page.Next == nil {
		return page.Actions, "", nil
	}
	if *page.Next == "" {
		return nil, "", errors.New("empty next page token")
	}
	return page.Actions, *page.Next, nil
}

func textField(fields map[string]json.RawMessage, key string) string {
	var v string
	if json.Unmarshal(fields[key], &v) != nil {
		return ""
	}
	return v
}
