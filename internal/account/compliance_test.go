package account

import (
	"testing"
	"time"
)

func complianceAt() time.Time { return time.Date(2026, time.December, 18, 16, 0, 0, 0, time.UTC) }

func complianceEvidence(at time.Time) BrokerEvidence {
	return BrokerEvidence{Equity: "1100", MaintenanceMargin: "100",
		AccountID:                "paper-account",
		Status:                   "ACTIVE",
		ReadAt:                   at.Add(-time.Minute),
		At:                       at,
		MaxAge:                   2 * time.Minute,
		Cash:                     "1000",
		NonMarginableBuyingPower: "1000",
		EffectiveBuyingPower:     "1000",
		SettledCash:              "1000",
	}
}

func complianceEntry() ComplianceRequest { return ComplianceRequest{Side: "buy", Cost: "100"} }

func TestCheckComplianceModernFrameworksUseCashOnlyCapacity(t *testing.T) {
	at := complianceAt()
	for _, framework := range []ComplianceFramework{AlpacaIntraday, UnleveragedMargin} {
		got := CheckCompliance(framework, complianceEvidence(at), complianceEntry(), nil)
		if !got.Allowed || got.Code != ComplianceAccepted {
			t.Fatalf("%s: %+v", framework, got)
		}
	}

	for name, mutate := range map[string]func(*BrokerEvidence){
		"cash":                  func(e *BrokerEvidence) { e.Cash = "99" },
		"borrowed buying power": func(e *BrokerEvidence) { e.NonMarginableBuyingPower = "99" },
		"stale":                 func(e *BrokerEvidence) { e.ReadAt = e.At.Add(-3 * time.Minute) },
		"blocked":               func(e *BrokerEvidence) { e.Blocked = true },
		"suspended":             func(e *BrokerEvidence) { e.TradeSuspended = true },
		"wrong status":          func(e *BrokerEvidence) { e.Status = "INACTIVE" },
	} {
		t.Run(name, func(t *testing.T) {
			e := complianceEvidence(at)
			mutate(&e)
			got := CheckCompliance(AlpacaIntraday, e, complianceEntry(), nil)
			if got.Allowed || got.Code == ComplianceAccepted {
				t.Fatal(got)
			}
		})
	}
}

func TestCheckComplianceCashRequiresSettledCash(t *testing.T) {
	at := complianceAt()
	e := complianceEvidence(at)
	e.SettledCash = "99"
	got := CheckCompliance(CashSettlement, e, complianceEntry(), nil)
	if got.Allowed || got.Code != ComplianceSettled {
		t.Fatal(got)
	}
	e.SettledCash = "100"
	if got := CheckCompliance(CashSettlement, e, complianceEntry(), nil); !got.Allowed {
		t.Fatal(got)
	}
}

func TestCheckComplianceFailsClosedOnUnknownOrInvalidInput(t *testing.T) {
	at := complianceAt()
	for name, test := range map[string]struct {
		framework ComplianceFramework
		entry     ComplianceRequest
	}{
		"unknown framework": {ComplianceFramework("other"), complianceEntry()},
		"zero cost":         {AlpacaIntraday, ComplianceRequest{Side: "buy", Cost: "0"}},
		"bad decimal":       {AlpacaIntraday, ComplianceRequest{Side: "buy", Cost: "one"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := CheckCompliance(test.framework, complianceEvidence(at), test.entry, nil)
			if got.Allowed || got.Code != ComplianceInvalid {
				t.Fatal(got)
			}
		})
	}
}

func TestCheckComplianceProtectiveActionsRemainAvailable(t *testing.T) {
	got := CheckCompliance(ComplianceFramework("unknown"), BrokerEvidence{}, ComplianceRequest{Side: "sell", Protective: true}, nil)
	if !got.Allowed || got.Code != ComplianceAccepted {
		t.Fatal(got)
	}
}

func TestCheckComplianceLegacyPDTFailsClosedAndCountsConservatively(t *testing.T) {
	at := complianceAt()
	e := complianceEvidence(at)
	base := LegacyPDTWindow{Authenticated: true, Complete: true, AccountID: e.AccountID, Start: at.AddDate(0, 0, -8), End: at}
	if got := CheckCompliance(LegacyPDT, e, complianceEntry(), nil); got.Code != ComplianceWindow {
		t.Fatal(got)
	}

	trades := []DayTrade{
		{OpenedAt: at.AddDate(0, 0, -4), ClosedAt: at.AddDate(0, 0, -4).Add(time.Hour)},
		{OpenedAt: at.AddDate(0, 0, -3), ClosedAt: at.AddDate(0, 0, -3).Add(time.Hour)},
		{OpenedAt: at.AddDate(0, 0, -2), ClosedAt: at.AddDate(0, 0, -2).Add(time.Hour)},
	}
	base.Trades = trades
	entry := complianceEntry()
	entry.PotentialSameDayExit = true
	got := CheckCompliance(LegacyPDT, e, entry, &base)
	if got.Allowed || got.Code != CompliancePDT || got.CountedDayTrades != 4 {
		t.Fatal(got)
	}

	base.Trades = append(trades[:2], DayTrade{OpenedAt: at})
	got = CheckCompliance(LegacyPDT, e, entry, &base)
	if got.Allowed || got.Code != CompliancePDT || got.CountedDayTrades != 4 {
		t.Fatal(got)
	}

	// A multi-day position is not a day trade. It remains part of ordinary
	// portfolio risk controls, outside the legacy trade-count rule.
	base.Trades = []DayTrade{{OpenedAt: at.AddDate(0, 0, -4), ClosedAt: at.AddDate(0, 0, -3)}}
	got = CheckCompliance(LegacyPDT, e, complianceEntry(), &base)
	if !got.Allowed || got.CountedDayTrades != 1 || !got.PotentialDayTrade {
		t.Fatal(got)
	}
}

func TestCheckComplianceLegacyPDTRejectsAmbiguousWindow(t *testing.T) {
	at := complianceAt()
	w := &LegacyPDTWindow{Authenticated: true, Complete: true, AccountID: complianceEvidence(at).AccountID, Start: at.AddDate(0, 0, -8), End: at,
		Trades: []DayTrade{{OpenedAt: at.Add(time.Hour)}}}
	got := CheckCompliance(LegacyPDT, complianceEvidence(at), complianceEntry(), w)
	if got.Allowed || got.Code != ComplianceWindow {
		t.Fatal(got)
	}
}

func TestCheckComplianceLegacyPDTBindsFreshCompleteWindowToAccount(t *testing.T) {
	at := complianceAt()
	e := complianceEvidence(at)
	base := LegacyPDTWindow{Authenticated: true, Complete: true, AccountID: e.AccountID, Start: at.AddDate(0, 0, -8), End: at.Add(-time.Minute)}
	if got := CheckCompliance(LegacyPDT, e, complianceEntry(), &base); !got.Allowed {
		t.Fatal(got)
	}
	for name, mutate := range map[string]func(*LegacyPDTWindow){
		"wrong account": func(w *LegacyPDTWindow) { w.AccountID = "other" },
		"stale window":  func(w *LegacyPDTWindow) { w.End = at.Add(-3 * time.Minute) },
		"future window": func(w *LegacyPDTWindow) { w.End = at.Add(time.Second) },
		"partial page":  func(w *LegacyPDTWindow) { w.Complete = false },
	} {
		t.Run(name, func(t *testing.T) {
			w := base
			mutate(&w)
			got := CheckCompliance(LegacyPDT, e, complianceEntry(), &w)
			if got.Allowed || got.Code != ComplianceWindow {
				t.Fatal(got)
			}
		})
	}
}

func TestEntryCannotClaimProtectiveStatus(t *testing.T) {
	for _, request := range []ComplianceRequest{{Side: "buy", Protective: true, Cost: "1"}, {Side: "buy", Cost: "1/2"}, {Side: "buy", Cost: "1e2"}} {
		if CheckCompliance(CashSettlement, complianceEvidence(complianceAt()), request, nil).Allowed {
			t.Fatal("bad request accepted")
		}
	}
}

func TestAlpacaIntradayMaintenance(t *testing.T) {
	e := complianceEvidence(complianceAt())
	for _, margin := range []string{"", "bad", "1000.01", "1101"} {
		e.MaintenanceMargin = margin
		if got := CheckCompliance(AlpacaIntraday, e, complianceEntry(), nil); got.Allowed || got.Code != ComplianceMaintenance {
			t.Fatal(got)
		}
	}
	e.MaintenanceMargin = "1000"
	if !CheckCompliance(AlpacaIntraday, e, complianceEntry(), nil).Allowed {
		t.Fatal("exact boundary refused")
	}
}
