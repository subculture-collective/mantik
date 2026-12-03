package marketdata

import (
	"cmp"
	"encoding/json"
	"maps"
	"math/big"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
)

// ActionCoverageMethod derives one asset's splits and cash dividends over a
// whole session calendar from retained Alpaca snapshots, and shows whether
// they are complete. It applies the Alpaca rules of the corporate window
// coverage method over the calendar; it does not reconcile a second source.
const ActionCoverageMethod = "alpaca-calendar-action-coverage-v1"

// MaxActionProcessLagDays bounds the declared distance between an action's
// ex-date and the process date Alpaca filters by.
const MaxActionProcessLagDays = 120

// ActionExclusion is an owner-reviewed decision to leave one retained provider
// record out, such as an in-kind distribution reported as a cash dividend.
type ActionExclusion struct {
	AssetID  string `json:"asset_id"`
	SourceID string `json:"source_id"`
	Reason   string `json:"reason"`
}

// ActionCoverage is the computed corporate-action coverage of one asset.
// Reasons lists every problem; the asset is covered only when it is empty.
type ActionCoverage struct {
	Method       string            `json:"method"`
	AssetID      string            `json:"asset_id"`
	Symbol       string            `json:"symbol"`
	ProcessStart string            `json:"process_start"`
	ProcessEnd   string            `json:"process_end"`
	Captures     []string          `json:"captures"`
	Ignored      int               `json:"ignored_captures"`
	Dividends    int               `json:"dividends"`
	Splits       int               `json:"splits"`
	Duplicates   []string          `json:"duplicates"`
	Excluded     []ActionExclusion `json:"excluded"`
	Reasons      []string          `json:"reasons"`
}

// Covered reports whether every action in the calendar is accounted for.
func (c ActionCoverage) Covered() bool { return len(c.Reasons) == 0 }

// CalendarActions returns the splits and cash dividends with an ex-date from
// first to last, inclusive, for one asset and its ticker, and their coverage.
//
// A snapshot counts only when it names the ticker, overlaps the process span,
// was acquired through the journal after its own span closed, is a single
// terminal page and was available by asOf. The counted snapshots must tile
// [first - lagDays, last + lagDays] by process date with no gap. A source ID
// keeps its latest available version, and an action repeated under another
// source ID is dropped and listed. A dividend without a pay date, any other
// action kind that names the ticker, and an unsupported cash dividend are
// reasons unless the owner excluded that record, as is a record processed
// farther from its ex-date than lagDays. An unmatched exclusion is a reason
// too.
//
// Each action is treated as known from 00:00 New York on its ex-date: the
// provider responses were fetched later, and an action is announced before it
// goes ex, so this is never earlier than the market knew it.
func CalendarActions(assetID, symbol, first, last string, lagDays int, asOf time.Time, snapshots []alpacarecord.CorporateActionSnapshot, exclusions []ActionExclusion) (ActionCoverage, []CorporateAction) {
	out := ActionCoverage{Method: ActionCoverageMethod, AssetID: assetID, Symbol: symbol, Captures: []string{}, Duplicates: []string{}, Excluded: []ActionExclusion{}, Reasons: []string{}}
	start, e1 := time.Parse(time.DateOnly, first)
	end, e2 := time.Parse(time.DateOnly, last)
	if e1 != nil || e2 != nil || end.Before(start) || lagDays < 0 || lagDays > MaxActionProcessLagDays || symbol == "" || asOf.IsZero() {
		out.Reasons = append(out.Reasons, "coverage_window_invalid")
		return out, []CorporateAction{}
	}
	processStart, processEnd := start.AddDate(0, 0, -lagDays), end.AddDate(0, 0, lagDays)
	out.ProcessStart, out.ProcessEnd = processStart.Format(time.DateOnly), processEnd.Format(time.DateOnly)
	why := map[string]bool{}

	counted := []alpacarecord.CorporateActionSnapshot{}
	for _, s := range snapshots {
		if !slices.Contains(s.Symbols, symbol) || s.Start > out.ProcessEnd || s.End < out.ProcessStart {
			continue
		}
		_, err1 := time.Parse(time.DateOnly, s.Start)
		spanEnd, err2 := time.Parse(time.DateOnly, s.End)
		if err1 != nil || err2 != nil || s.Contract != alpacarecord.CorporateActionContract || s.RequestedAt == nil || s.RequestedAt.Before(spanEnd.AddDate(0, 0, 1)) || s.PageToken != "" || s.PageState != "terminal_page_only" || s.AvailableAt.IsZero() || s.AvailableAt.After(asOf) {
			out.Ignored++
			continue
		}
		counted = append(counted, s)
	}
	slices.SortStableFunc(counted, func(a, b alpacarecord.CorporateActionSnapshot) int {
		return cmp.Or(strings.Compare(a.Start, b.Start), strings.Compare(a.CaptureID, b.CaptureID))
	})
	covered := processStart.AddDate(0, 0, -1)
	for _, s := range counted {
		out.Captures = append(out.Captures, s.CaptureID)
		from, _ := time.Parse(time.DateOnly, s.Start)
		to, _ := time.Parse(time.DateOnly, s.End)
		if next := covered.AddDate(0, 0, 1); from.After(next) {
			why["alpaca_process_span_gap:"+next.Format(time.DateOnly)+".."+from.AddDate(0, 0, -1).Format(time.DateOnly)] = true
		}
		if to.After(covered) {
			covered = to
		}
	}
	switch {
	case len(counted) == 0:
		why["alpaca_source_missing"] = true
	case covered.Before(processEnd):
		why["alpaca_process_span_incomplete:"+covered.AddDate(0, 0, 1).Format(time.DateOnly)+".."+out.ProcessEnd] = true
	}

	type version struct {
		record alpacarecord.CorporateActionRecord
		at     time.Time
	}
	latest := map[string]version{}
	for _, s := range counted {
		for _, r := range s.Records {
			old, seen := latest[r.SourceID]
			switch {
			case !seen || s.AvailableAt.After(old.at):
				latest[r.SourceID] = version{r, s.AvailableAt}
			case s.AvailableAt.Equal(old.at) && old.record.OriginalJSON != r.OriginalJSON:
				why["alpaca_conflicting_versions:"+r.SourceID] = true
			}
		}
	}
	excluded := map[string]ActionExclusion{}
	for _, x := range exclusions {
		if x.AssetID != assetID {
			continue
		}
		if strings.TrimSpace(x.Reason) == "" {
			why["exclusion_without_reason:"+x.SourceID] = true
		}
		excluded[x.SourceID] = x
	}
	used := map[string]bool{}
	actions := []CorporateAction{}
	for _, id := range slices.Sorted(maps.Keys(latest)) {
		r := latest[id].record
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(r.OriginalJSON), &fields); err != nil {
			why["alpaca_record_unparseable:"+id] = true
			continue
		}
		if r.Kind == "name_changes" || !names(fields, symbol) {
			continue
		}
		ex, process := text(fields, "ex_date"), text(fields, "process_date")
		if _, err := time.Parse(time.DateOnly, ex); err == nil {
			if ex < first || ex > last {
				continue
			}
		} else if _, err := time.Parse(time.DateOnly, process); err == nil && (process < out.ProcessStart || process > out.ProcessEnd) {
			continue
		}
		if x, ok := excluded[id]; ok {
			used[id] = true
			out.Excluded = append(out.Excluded, x)
			continue
		}
		a := CorporateAction{SourceID: id, ExDate: ex}
		switch r.Kind {
		case "cash_dividends":
			var foreign bool
			_ = json.Unmarshal(fields["foreign"], &foreign)
			_, subType := fields["sub_type"]
			if currency := text(fields, "currency"); subType || foreign || currency != "" && currency != "USD" {
				why["alpaca_unsupported_cash_dividend:"+id] = true
				continue
			}
			a.Kind, a.Amount, a.PayDate = "cash_dividend", number(fields, "rate"), text(fields, "payable_date")
			if _, err := time.Parse(time.DateOnly, a.PayDate); err != nil {
				why["dividend_without_pay_date:"+id] = true
				continue
			}
		case "forward_splits", "reverse_splits":
			a.Kind, a.From, a.To = "split", number(fields, "old_rate"), number(fields, "new_rate")
		default:
			why["alpaca_unsupported_action_kind:"+r.Kind+":"+id] = true
			continue
		}
		if day, err := time.Parse(time.DateOnly, ex); err == nil {
			a.KnownAt = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, newYork).UTC()
		}
		if _, err := parse(a); err != nil {
			why["alpaca_record_invalid:"+id] = true
			continue
		}
		// A record processed farther from its ex-date than the declared lag
		// shows the span is too short: others like it could fall outside.
		exDay, _ := time.Parse(time.DateOnly, ex)
		if at, err := time.Parse(time.DateOnly, process); err == nil && at.Sub(exDay).Abs() > time.Duration(lagDays)*24*time.Hour {
			why["process_lag_exceeded:"+id] = true
			continue
		}
		actions = append(actions, a)
	}
	for id := range excluded {
		if !used[id] {
			why["exclusion_unmatched:"+id] = true
		}
	}

	// The same economic action under a second source ID would be applied
	// twice. Keep the first ID and list the others.
	slices.SortFunc(actions, func(a, b CorporateAction) int {
		return cmp.Or(strings.Compare(a.ExDate, b.ExDate), strings.Compare(a.Kind, b.Kind), strings.Compare(a.SourceID, b.SourceID))
	})
	seen := map[string]bool{}
	kept := []CorporateAction{}
	for _, a := range actions {
		parsed, _ := parse(a)
		size := parsed.ratio
		if a.Kind == "cash_dividend" {
			size = parsed.amount
		}
		key := a.Kind + "|" + a.ExDate + "|" + new(big.Rat).Set(size).RatString()
		if seen[key] {
			out.Duplicates = append(out.Duplicates, a.SourceID)
			continue
		}
		seen[key] = true
		kept = append(kept, a)
		if a.Kind == "split" {
			out.Splits++
		} else {
			out.Dividends++
		}
	}
	slices.SortFunc(out.Excluded, func(a, b ActionExclusion) int { return strings.Compare(a.SourceID, b.SourceID) })
	out.Reasons = slices.Sorted(maps.Keys(why))
	if out.Reasons == nil {
		out.Reasons = []string{}
	}
	return out, kept
}
