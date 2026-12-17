package main

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/bluesky"
	"git.subcult.tv/subculture-collective/mantik/internal/secfilings"
)

// assemble reads frozen copies only. Never run pair attribution during export.
func assemble(in *input, bsky, sec, complete string, now time.Time) error {
	if in.Window == nil || in.Window.Complete != nil || in.Receipts != nil || in.Filings != nil {
		return invalid
	}
	if complete != "" {
		in.Window.Complete = strings.Split(complete, ",")
	}
	has := func(source string) bool { return slices.Contains(in.Window.Complete, source) }
	if has("Social") && (bsky == "" || in.Journal == nil) ||
		has("Copy") && in.Journal == nil || has("Form4") && sec == "" ||
		has("SPY") && len(in.SPY) == 0 || has("Books") && len(in.Books) == 0 {
		return invalid
	}
	if bsky != "" {
		j, err := bluesky.OpenExistingJournal(bsky)
		if err != nil {
			return invalid
		}
		defer func() { _ = j.Close() }()
		names, err := j.List("retained-")
		if err != nil {
			return invalid
		}
		for _, name := range names {
			raw, err := j.Read(name, 64<<10)
			var r bluesky.RetainedItem
			if err != nil || json.Unmarshal(raw, &r) != nil || r.JournalID != j.ID || r.Schema != "mantik-bluesky-retained-v1" {
				return invalid
			}
			in.Receipts = append(in.Receipts, r)
		}
	}
	if sec != "" {
		j, err := secfilings.OpenExistingJournal(sec)
		if err != nil {
			return invalid
		}
		defer func() { _ = j.Close() }()
		in.Filings, err = j.RecentMarketFilings(math.MaxInt)
		if err != nil {
			return invalid
		}
		for _, f := range in.Filings {
			if f.JournalID != j.ID || f.Schema != "mantik-sec-market-filing-v1" {
				return invalid
			}
		}
	}
	_, err := manifest(*in, now)
	return err
}
