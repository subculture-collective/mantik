package probe

import (
	"context"
	"math/big"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
)

type bars struct{ missing string }

func (b bars) AdjustedBars(_ context.Context, a string, at time.Time) (marketdata.Series, error) {
	if a == b.missing {
		return marketdata.Series{AssetID: a, AsOf: at}, nil
	}
	day := at.AddDate(0, 0, -1)
	raw := storage.DailyBar{AssetID: a, Symbol: a, Date: day.Format(time.DateOnly), Open: "10", High: "10", Low: "10", Close: "10", VWAP: "10", Volume: 100, ObservedAt: day, PublishedAt: day, AvailableAt: day}
	return marketdata.Adjust(a, []storage.DailyBar{raw}, nil, at)
}

func TestProbeConfigAndIdentity(t *testing.T) {
	for _, bad := range [][]string{nil, {"aapl"}, {"AAPL", "AAPL"}, {"A", "B", "C", "D", "E", "F", "G", "H", "I"}, {""}} {
		if _, e := New(Config{Assets: bad}); e == nil {
			t.Fatal("accepted", bad)
		}
	}
	a, e := New(Config{Assets: []string{"MSFT", "BRK.B", "AAPL"}})
	if e != nil {
		t.Fatal(e)
	}
	b, _ := New(Config{Assets: []string{"AAPL", "MSFT", "BRK.B"}})
	ia, e := a.Spec().ID()
	ib, _ := b.Spec().ID()
	if e != nil || ia != ib || !a.Spec().Probe || a.Spec().ModelDriven || a.Spec().Params["assets"] != "AAPL,BRK.B,MSFT" {
		t.Fatal(a.Spec(), ia, ib, e)
	}
	plain := a.Spec()
	plain.Probe = false
	if ip, _ := plain.ID(); ip == ia {
		t.Fatal("probe flag does not change identity")
	}
	both := a.Spec()
	both.ModelDriven = true
	if both.Validate() == nil {
		t.Fatal("a probe cannot be model-driven")
	}
}

func TestProbeTargetsEqualWeightsNeverAboveOne(t *testing.T) {
	at := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	for n := 1; n <= MaxAssets; n++ {
		assets := []string{"A", "B", "C", "D", "E", "F", "G", "H"}[:n]
		s, e := New(Config{Assets: assets})
		if e != nil {
			t.Fatal(e)
		}
		v, e := strategy.Build(context.Background(), s.Spec(), bars{}, at, assets, strategy.Book{})
		if e != nil {
			t.Fatal(e)
		}
		d, e := strategy.Decide(s, v)
		if e != nil || len(d.Targets) != n {
			t.Fatal(n, d, e)
		}
		sum := new(big.Rat)
		for _, x := range d.Targets {
			w, ok := new(big.Rat).SetString(x.Weight)
			if !ok || w.Sign() <= 0 {
				t.Fatal(x)
			}
			sum.Add(sum, w)
		}
		if sum.Cmp(big.NewRat(1, 1)) > 0 || sum.Cmp(big.NewRat(99999999999, 100000000000)) < 0 {
			t.Fatal(n, sum.FloatString(12))
		}
	}
	s, _ := New(Config{Assets: []string{"AAPL", "MSFT"}})
	v, e := strategy.Build(context.Background(), s.Spec(), bars{missing: "MSFT"}, at, s.Assets(), strategy.Book{})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = strategy.Decide(s, v); e == nil {
		t.Fatal("probe targeted an asset without a completed bar")
	}
}
