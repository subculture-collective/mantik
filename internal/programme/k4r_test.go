package programme

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// frozenK4R pins the third programme as frozen pins the first.
var frozenK4R = struct {
	Version int
	Header  string
	Entries map[string]string
}{1, "450710b556a943f0dcb0f8a85b67f524f3a02bf119230d03c8af000d0ca98dea", map[string]string{
	"country-momentum":   "3ac19f87631ff15f5aa5e324c319af86a5e5eefc5524d8a48711866811e14e01",
	"covered-call-fund":  "ff31f6df1a339c01eef8f424c2b679eb911255b4587fe9ab964aba3299d3892d",
	"country-long-short": "0647a120ca69b518de73b781b83b9227970928165cd6b6bf5a77ae6721a6a3b4",
	"country-lowvol":     "99c4cc53c827a7bba1734d224b0b8d0dd61c2e505183fb43d5a3a764029879bd",
}}

func TestProgrammeK4R(t *testing.T) {
	r, err := LoadProgramme("k4r-2026-12")
	if err != nil {
		t.Fatal(err)
	}
	if r.K != 4 || len(r.Hypotheses) != 4 || r.Version != frozenK4R.Version || r.Header() != frozenK4R.Header {
		t.Fatal("registry header or version changed", r.Version, r.Header())
	}
	for _, h := range r.Hypotheses {
		if got := h.Digest(); got != frozenK4R.Entries[h.Name] {
			t.Errorf("entry %s changed after registration: %s", h.Name, got)
		}
		if _, _, err := r.RunBinding(h.Name, nil); err != nil {
			t.Error(h.Name, "does not bind", err)
		}
	}
	// Every held entry of the second programme names its runnable replacement.
	held, err := LoadProgramme("k4-2026-12")
	if err != nil {
		t.Fatal(err)
	}
	for i, h := range held.Hypotheses {
		if h.ReplacedBy != r.Programme+"/"+r.Hypotheses[i].Name {
			t.Error(h.Name, "is replaced by", h.ReplacedBy)
		}
	}
}

// A long and short entry's one borrow rate becomes a rate for every asset.
func TestWalkForwardCarriesShortingRates(t *testing.T) {
	r, err := LoadProgramme("k4r-2026-12")
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range r.Hypotheses {
		w := h.Gate.Windows[0]
		in := RunInput{Hypothesis: h.Name, Window: w.Name, Balance: "2000", AssetIDs: map[string]string{}, Minimum: map[string]backtest.TradeabilityPlan{}}
		retained := map[string][]storage.DailyBar{}
		for _, s := range h.Symbols() {
			in.AssetIDs[s] = "id-" + s
			retained["id-"+s] = []storage.DailyBar{{Symbol: s, Date: w.To}}
		}
		for _, n := range h.Neighbours {
			in.Minimum[n.Name] = backtest.TradeabilityPlan{}
		}
		for d := time.Date(1998, 1, 2, 0, 0, 0, 0, time.UTC); d.Format(time.DateOnly) <= w.To; d = d.AddDate(0, 0, 1) {
			if exchangecalendar.Session(d) {
				in.Calendar = append(in.Calendar, d.Format(time.DateOnly))
			}
		}
		g, err := WalkForward(r, h, in, retained)
		if err != nil {
			t.Fatal(h.Name, err)
		}
		if h.Name != "country-long-short" {
			if g.Account != "cash" || len(g.BorrowRates) != 0 || g.FinancingRate != "" {
				t.Error(h.Name, "carries shorting rates", g.Account, g.BorrowRates, g.FinancingRate)
			}
			continue
		}
		if g.Account != "margin" || g.Unlevered || len(g.BorrowRates) != len(g.Assets) || g.FinancingRate != "0.08" {
			t.Error("shorting rates were not carried", g.Account, g.BorrowRates, g.FinancingRate)
		}
		for _, a := range g.Assets {
			if g.BorrowRates[a] != "0.03" {
				t.Error(a, "has borrow rate", g.BorrowRates[a])
			}
		}
	}
}
