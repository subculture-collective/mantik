package marketdata

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

func TestCheckCoverageWithDelistings(t *testing.T) {
	cal := []string{"2026-01-05", "2026-01-06", "2026-01-07", "2026-01-08"}
	at := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	bar := func(asset, date string) storage.DailyBar {
		return storage.DailyBar{AssetID: asset, Symbol: asset, Date: date, Open: "100", High: "100", Low: "100", Close: "100", VWAP: "100"}
	}
	bars := map[string][]storage.DailyBar{
		"asset-a": {bar("asset-a", "2026-01-05"), bar("asset-a", "2026-01-06")},
		"asset-b": {bar("asset-b", "2026-01-05"), bar("asset-b", "2026-01-06"), bar("asset-b", "2026-01-07"), bar("asset-b", "2026-01-08")},
	}
	leave := Delisting{AssetID: "asset-a", LeaveDate: "2026-01-06", KnownAt: at, SourceID: "sec-edgar-form25/x", TerminalReturn: "-0.5", ReturnBasis: "cash"}

	cov, err := CheckCoverageWithDelistings(cal, []string{"asset-a", "asset-b"}, bars, []Delisting{leave})
	if err != nil {
		t.Fatal(err)
	}
	if cov.Bars != 6 || cov.DelistedObserved != 1 || cov.DelistedUnavailable != 0 {
		t.Fatalf("coverage = %+v", cov)
	}

	// Unavailable return: counted, still passes bar coverage.
	leave.ReturnBasis = "unavailable"
	leave.TerminalReturn = ""
	cov, err = CheckCoverageWithDelistings(cal, []string{"asset-a", "asset-b"}, bars, []Delisting{leave})
	if err != nil || cov.DelistedUnavailable != 1 {
		t.Fatalf("unavailable = %+v %v", cov, err)
	}

	// Legacy coverage still refuses the missing post-leave bars.
	if _, err := CheckCoverage(cal, []string{"asset-a", "asset-b"}, bars); err == nil {
		t.Fatal("legacy coverage accepted missing bars")
	}
	// Bars after leave refuse.
	bars["asset-a"] = append(bars["asset-a"], bar("asset-a", "2026-01-07"))
	if _, err := CheckCoverageWithDelistings(cal, []string{"asset-a", "asset-b"}, bars, []Delisting{leave}); err == nil {
		t.Fatal("post-delisting bar accepted")
	}
}

func TestDelistingValidateAndKnownAt(t *testing.T) {
	at := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	d := Delisting{AssetID: "a", LeaveDate: "2026-01-06", KnownAt: at, SourceID: "s", ReturnBasis: "unavailable"}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	d.TerminalReturn = "-0.5"
	if err := d.Validate(); err == nil {
		t.Fatal("unavailable with return accepted")
	}
	d.ReturnBasis = "cash"
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	got := DelistingsKnownAt([]Delisting{d}, at.Add(-time.Hour))
	if len(got) != 0 {
		t.Fatalf("known before clock = %+v", got)
	}
	if got := DelistingsKnownAt([]Delisting{d}, at); len(got) != 1 {
		t.Fatalf("known at clock = %+v", got)
	}
}
