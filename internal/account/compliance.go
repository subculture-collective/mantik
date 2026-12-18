package account

import (
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
)

// ComplianceFramework selects the broker and account restrictions that apply
// before a new stock entry. It does not replace the book's own risk checks.
type ComplianceFramework string

const (
	// AlpacaIntraday applies Alpaca's current intraday-margin framework. It has
	// no legacy PDT count. Entries still use cash-only capacity.
	AlpacaIntraday ComplianceFramework = "alpaca_intraday"
	// UnleveragedMargin permits a margin account only when the requested entry
	// is fully covered by non-marginable buying power.
	UnleveragedMargin ComplianceFramework = "unleveraged_margin"
	// CashSettlement requires a separately reconciled settled-cash amount.
	CashSettlement ComplianceFramework = "cash"
	// LegacyPDT is opt-in for brokers that still enforce the former PDT rule.
	LegacyPDT ComplianceFramework = "legacy_pdt"
)

// ComplianceCode is a stable reason for refusing a new entry.
type ComplianceCode string

const (
	ComplianceAccepted       ComplianceCode = ""
	ComplianceInvalid        ComplianceCode = "compliance_invalid"
	ComplianceEvidenceStale  ComplianceCode = "broker_evidence_stale"
	ComplianceAccountBlocked ComplianceCode = "broker_account_unavailable"
	ComplianceMaintenance    ComplianceCode = "maintenance_capacity_unavailable"
	ComplianceLeverage       ComplianceCode = "leverage_not_allowed"
	ComplianceCash           ComplianceCode = "cash_unavailable"
	ComplianceSettled        ComplianceCode = "settled_cash_unavailable"
	ComplianceWindow         ComplianceCode = "legacy_pdt_window_incomplete"
	CompliancePDT            ComplianceCode = "legacy_pdt_limit"
)

// BrokerEvidence is an authenticated, point-in-time account observation. All
// amounts are non-negative decimal USD strings. The zero MaxAge is invalid.
type BrokerEvidence struct {
	Equity, MaintenanceMargin                            string
	AccountID                                            string
	Status                                               string
	Blocked, TradeSuspended                              bool
	ReadAt, At                                           time.Time
	MaxAge                                               time.Duration
	Cash, NonMarginableBuyingPower, EffectiveBuyingPower string
	SettledCash                                          string
}

// ComplianceRequest describes one intended stock action. Protective actions
// remain permitted by this evaluator. Execution must still pass native safety
// checks and the broker's own restrictions.
type ComplianceRequest struct {
	Side                 string
	Cost                 string
	Protective           bool
	PotentialSameDayExit bool
}

// DayTrade is one completed or pending broker-wide round trip. Pending trades
// use a zero ClosedAt and count conservatively if OpenedAt is in the window.
type DayTrade struct {
	OpenedAt, ClosedAt time.Time
}

// LegacyPDTWindow is complete only when it is an authenticated broker-wide
// lookback. Partial order pages and unknown pending activity cannot be used to
// admit an entry under the legacy framework.
type LegacyPDTWindow struct {
	Authenticated, Complete bool
	AccountID               string
	Start, End              time.Time
	Trades                  []DayTrade
}

// ComplianceResult is deterministic and contains no broker identifiers.
type ComplianceResult struct {
	Allowed           bool
	Code              ComplianceCode
	CountedDayTrades  int
	PotentialDayTrade bool
}

// CheckCompliance checks entry restrictions before a submission. It always
// allows a protective action because preventing a protective exit can create a
// larger loss or a broker violation. This function grants no execution right.
func CheckCompliance(framework ComplianceFramework, evidence BrokerEvidence, request ComplianceRequest, window *LegacyPDTWindow) ComplianceResult {
	if request.Protective && request.Side == "sell" {
		return ComplianceResult{Allowed: true}
	}
	if request.Protective || request.Side != "buy" || !positiveCost(request.Cost) || !validEvidence(evidence) {
		return compliance(ComplianceInvalid)
	}
	if evidence.Blocked || evidence.TradeSuspended || evidence.Status != "ACTIVE" {
		return compliance(ComplianceAccountBlocked)
	}
	if evidence.At.Sub(evidence.ReadAt) > evidence.MaxAge {
		return compliance(ComplianceEvidenceStale)
	}
	// Automated stock entries must be paid in full. Refusing every entry that
	// needs more than cash or non-marginable buying power forbids borrowed
	// margin even when a broker reports additional leveraged capacity.
	if !atLeast(evidence.Cash, request.Cost) {
		return compliance(ComplianceCash)
	}
	if !atLeast(evidence.NonMarginableBuyingPower, request.Cost) || evidence.EffectiveBuyingPower != "" && !atLeast(evidence.EffectiveBuyingPower, request.Cost) {
		return compliance(ComplianceLeverage)
	}

	switch framework {
	case AlpacaIntraday:
		equity, ee := bookRat(evidence.Equity)
		maintenance, me := bookRat(evidence.MaintenanceMargin)
		cost, _ := bookRat(request.Cost)
		// Reserve the full fee-inclusive cost against maintenance excess.
		if ee != nil || me != nil || equity.Sub(equity, maintenance).Cmp(cost) < 0 {
			return compliance(ComplianceMaintenance)
		}
		return ComplianceResult{Allowed: true}
	case UnleveragedMargin:
		return ComplianceResult{Allowed: true}
	case CashSettlement:
		if !atLeast(evidence.SettledCash, request.Cost) {
			return compliance(ComplianceSettled)
		}
		return ComplianceResult{Allowed: true}
	case LegacyPDT:
		// A new long can always be closed later in the same session. Treat it
		// as a potential round trip even if a caller did not anticipate one.
		potential := request.PotentialSameDayExit || request.Side == "buy"
		count, ok := legacyDayTrades(evidence, potential, window)
		if !ok {
			return compliance(ComplianceWindow)
		}
		if count >= 4 {
			return ComplianceResult{Code: CompliancePDT, CountedDayTrades: count, PotentialDayTrade: potential}
		}
		return ComplianceResult{Allowed: true, CountedDayTrades: count, PotentialDayTrade: potential}
	default:
		return compliance(ComplianceInvalid)
	}
}

func compliance(code ComplianceCode) ComplianceResult { return ComplianceResult{Code: code} }

func validEvidence(e BrokerEvidence) bool {
	return e.AccountID != "" && !e.ReadAt.IsZero() && !e.At.IsZero() && e.MaxAge > 0 && !e.ReadAt.After(e.At) &&
		positiveMoney(e.Cash) && positiveMoney(e.NonMarginableBuyingPower) && (e.EffectiveBuyingPower == "" || positiveMoney(e.EffectiveBuyingPower)) &&
		(e.SettledCash == "" || positiveMoney(e.SettledCash))
}

func positiveMoney(value string) bool {
	n, err := bookRat(value)
	return err == nil && n.Sign() >= 0
}

func positiveCost(value string) bool {
	n, err := bookRat(value)
	return err == nil && n.Sign() > 0
}

func atLeast(available, required string) bool {
	a, ae := bookRat(available)
	r, re := bookRat(required)
	return ae == nil && re == nil && a.Sign() >= 0 && r.Sign() > 0 && a.Cmp(r) >= 0
}

func legacyDayTrades(evidence BrokerEvidence, potential bool, window *LegacyPDTWindow) (int, bool) {
	at := evidence.At
	if window == nil || !window.Authenticated || !window.Complete || window.AccountID != evidence.AccountID || window.Start.IsZero() || window.End.IsZero() || window.Start.After(window.End) || window.End.After(at) || at.Sub(window.End) > evidence.MaxAge {
		return 0, false
	}
	start := fiveSessions(at)
	if window.Start.After(start) {
		return 0, false
	}
	count := 0
	for _, trade := range window.Trades {
		if trade.OpenedAt.IsZero() || trade.OpenedAt.After(window.End) || !trade.ClosedAt.IsZero() && (trade.ClosedAt.Before(trade.OpenedAt) || trade.ClosedAt.After(window.End)) {
			return 0, false
		}
		if trade.OpenedAt.Before(start) {
			continue
		}
		if trade.ClosedAt.IsZero() {
			if !sameNewYorkDay(trade.OpenedAt, at) {
				continue
			}
		} else if !sameNewYorkDay(trade.OpenedAt, trade.ClosedAt) {
			continue
		}
		count++
	}
	if potential {
		count++
	}
	return count, true
}

func sameNewYorkDay(a, b time.Time) bool {
	return exchangecalendar.NewYork(a).Format(time.DateOnly) == exchangecalendar.NewYork(b).Format(time.DateOnly)
}

func fiveSessions(at time.Time) time.Time {
	local := exchangecalendar.NewYork(at)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	seen := 0
	for {
		if exchangecalendar.At(at).Session(day) {
			seen++
			if seen == 5 {
				return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, local.Location())
			}
		}
		day = day.AddDate(0, 0, -1)
	}
}
