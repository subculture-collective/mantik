package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

func TestOpenPortfolioRuntime(t *testing.T) {
	if runtime, j, err := openPortfolioRuntime(""); err != nil || runtime != nil || j != nil {
		t.Fatal("default must stay disabled")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "owner.json")
	c := portfolioConfig{}
	c.Interval = time.Second
	c.Binding = service.PortfolioBinding{StockBookID: "stocks", BrokerAccountID: "paper-account", KalshiBookID: "simulator", KalshiSleeveID: "contracts", PolicyVersion: "v1",
		Budget: portfolio.Budget{ID: "main", Currency: "USD", AuthorizedMicros: 1000000, StockLimitMicros: 1000000, KalshiLimitMicros: 1000000, MaxAge: time.Minute}}
	c.Policy = portfolio.Policy{ID: "v1", Budget: c.Binding.Budget}
	write := func() {
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	if runtime, j, err := openPortfolioRuntime(path); err != nil || runtime == nil || j != nil {
		t.Fatal("observation mode", err)
	}
	c.InboxFile = filepath.Join(dir, "evidence.json")
	c.GrantFile = filepath.Join(dir, "allow.json")
	c.Start = time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)
	c.End = c.Start.Add(time.Minute)
	write()
	if _, _, err := openPortfolioRuntime(path); err == nil {
		t.Fatal("entry with protection disabled")
	}
	c.Protect = true
	write()
	if _, _, err := openPortfolioRuntime(path); err == nil {
		t.Fatal("stock authority without dedicated journal")
	}
	c.Binding.Budget.StockLimitMicros = 0
	c.Policy.Budget = c.Binding.Budget
	write()
	if w, _, err := openPortfolioRuntime(path); err != nil || w == nil {
		t.Fatal("missing grant must not disable protection", err)
	}
	c.StandingFile = filepath.Join(dir, "standing.json")
	write()
	if _, _, err := openPortfolioRuntime(path); err == nil {
		t.Fatal("two approval modes")
	}
	c.GrantFile = ""
	c.StandingFile = c.InboxFile
	write()
	if _, _, err := openPortfolioRuntime(path); err == nil {
		t.Fatal("inbox authorized itself")
	}
	c.StandingFile = filepath.Join(dir, "standing.json")
	write()
	if w, _, err := openPortfolioRuntime(path); err != nil || w == nil {
		t.Fatal("missing standing file stopped protection", err)
	}
	c.AutoDispatch, c.Reevaluate = true, true
	c.Discovery = &service.PortfolioDiscovery{Kalshi: &service.KalshiDiscoveryRule{ModelVersion: "model", Basis: "test", MaxForecastAge: time.Hour}}
	write()
	if _, _, err := openPortfolioRuntime(path); err == nil {
		t.Fatal("mixed native and private sources")
	}
	c.InboxFile = ""
	write()
	if w, _, err := openPortfolioRuntime(path); err != nil || w == nil {
		t.Fatal("native automatic intake", err)
	}
	c.StandingFile = ""
	write()
	if _, _, err := openPortfolioRuntime(path); err == nil {
		t.Fatal("automatic mode without standing policy")
	}
	c.AutoDispatch = false
	write()
	if w, _, err := openPortfolioRuntime(path); err != nil || w == nil {
		t.Fatal("native observation", err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openPortfolioRuntime(path); err == nil {
		t.Fatal("public config")
	}
}
