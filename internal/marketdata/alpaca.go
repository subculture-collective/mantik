package marketdata

import (
	"encoding/json"
	"fmt"
	"strings"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
)

// AlpacaActions turns retained Alpaca corporate-action snapshots into the
// splits and cash dividends for one ticker. Each action is known from its
// snapshot's AvailableAt. A source ID seen in several snapshots yields one
// action per snapshot; Adjust keeps the latest version known at its clock.
//
// Name changes are skipped: they do not change prices. Any other kind that
// names the ticker, such as a spin-off, merger or stock dividend, fails with
// ErrUnsupportedAction rather than leaving prices silently unadjusted.
func AlpacaActions(snapshots []alpacarecord.CorporateActionSnapshot, symbol string) ([]CorporateAction, error) {
	reads, err := ReadAlpacaActions(snapshots, symbol)
	if err != nil {
		return nil, err
	}
	out := []CorporateAction{}
	for _, r := range reads {
		if r.Err != nil {
			return nil, r.Err
		}
		out = append(out, r.Action)
	}
	return out, nil
}

// AlpacaRead is one retained record that names the ticker. Action holds the
// split or cash dividend; when the record cannot be applied, Err says why and
// Reason names it: dividend_without_pay_date, unsupported_corporate_action,
// in_kind_distribution (a stock
// dividend, spin-off, merger or other kind that pays something other than
// cash or more of the same shares), or invalid_record. Action keeps the
// record's source ID, ex-date (effective date for a merger or unit split without
// an ex-date) and knowledge clock.
type AlpacaRead struct {
	Action       CorporateAction
	ProviderKind string
	Reason       string
	Err          error
}

// ReadAlpacaActions reads every record that names the ticker, in snapshot
// order, without stopping at a record it cannot apply. Name changes are
// skipped. It fails only on a snapshot without an availability time or a
// record that is not a JSON object.
func ReadAlpacaActions(snapshots []alpacarecord.CorporateActionSnapshot, symbol string) ([]AlpacaRead, error) {
	out := []AlpacaRead{}
	for _, s := range snapshots {
		if s.AvailableAt.IsZero() {
			return nil, fmt.Errorf("%w: snapshot %s has no availability time", ErrInvalidAction, s.CaptureID)
		}
		for _, r := range s.Records {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(r.OriginalJSON), &fields); err != nil {
				return nil, fmt.Errorf("%w: record %s is not an object", ErrInvalidAction, r.SourceID)
			}
			if r.Kind == "name_changes" || !names(fields, symbol) {
				continue
			}
			a := CorporateAction{SourceID: r.SourceID, ExDate: text(fields, "ex_date"), KnownAt: s.AvailableAt}
			read := AlpacaRead{ProviderKind: r.Kind}
			switch r.Kind {
			case "cash_mergers", "stock_mergers", "unit_splits":
				// Date the refusal so coverage can distinguish a prior event
				// from one inside the window. Never apply proceeds.
				a.Kind = r.Kind
				if _, present := fields["ex_date"]; !present {
					a.ExDate = text(fields, "effective_date")
				}
				read.Reason, read.Err = "unsupported_corporate_action", fmt.Errorf("%w: %s %s for %s", ErrUnsupportedAction, r.Kind, r.SourceID, symbol)
			case "cash_dividends":
				a.Kind, a.Amount, a.PayDate = "cash_dividend", number(fields, "rate"), text(fields, "payable_date")
			case "forward_splits", "reverse_splits":
				a.Kind, a.From, a.To = "split", number(fields, "old_rate"), number(fields, "new_rate")
			default:
				a.Kind = r.Kind
				read.Reason, read.Err = "in_kind_distribution", fmt.Errorf("%w: %s %s for %s", ErrUnsupportedAction, r.Kind, r.SourceID, symbol)
			}
			if read.Err == nil {
				if _, err := parse(a); err != nil {
					read.Reason, read.Err = "invalid_record", fmt.Errorf("record %s: %w", r.SourceID, err)
					if a.Kind == "cash_dividend" && a.PayDate == "" {
						read.Reason = "dividend_without_pay_date"
					}
				}
			}
			read.Action = a
			out = append(out, read)
		}
	}
	return out, nil
}

// names reports whether any symbol field of the record is the ticker. Alpaca
// uses symbol, and source_symbol, acquirer_symbol and similar for other kinds.
func names(fields map[string]json.RawMessage, symbol string) bool {
	for key, raw := range fields {
		var v string
		if strings.HasSuffix(key, "symbol") && json.Unmarshal(raw, &v) == nil && v == symbol {
			return true
		}
	}
	return false
}

func text(fields map[string]json.RawMessage, key string) string {
	var v string
	_ = json.Unmarshal(fields[key], &v)
	return v
}

// number keeps a JSON number's exact text. A non-number gives "", which the
// action check rejects.
func number(fields map[string]json.RawMessage, key string) string {
	var v json.Number
	if json.Unmarshal(fields[key], &v) != nil {
		return ""
	}
	return v.String()
}
