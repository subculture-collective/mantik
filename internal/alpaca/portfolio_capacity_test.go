package alpaca

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestPortfolioCapacityUsesOneReadOnlyAccountRequest(t *testing.T) {
	var requests atomic.Int32
	p, _ := paperFixture(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v2/account" || r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error(r.Method, r.URL.Path)
		}
		_, _ = fmt.Fprint(w, `{"id":"account-1","status":"ACTIVE","currency":"USD","trading_blocked":false,"account_blocked":false,"trade_suspended_by_user":false,"maintenance_margin":"15.10","equity":"100.50","cash":"75.25","buying_power":"301","multiplier":"4","non_marginable_buying_power":"75.25","effective_buying_power":"75.25"}`)
	})
	// Model the SubmitChecked hook, which already owns the gate.
	p.gate <- struct{}{}
	got, err := p.PortfolioCapacity(context.Background())
	<-p.gate
	if err != nil || got.MaintenanceMargin != "15.10" || got.Equity != "100.50" || got.Cash != "75.25" || got.EffectiveBuyingPower == nil || *got.EffectiveBuyingPower != "75.25" || got.ReadAt.IsZero() || requests.Load() != 1 {
		t.Fatal(got, err, requests.Load())
	}
}

func TestPortfolioCapacityRefusesIncompleteOrWrongAccount(t *testing.T) {
	for _, body := range []string{`{}`, `{"id":"other","currency":"USD","trading_blocked":false,"account_blocked":false,"trade_suspended_by_user":false}`, `{"id":"account-1","currency":"EUR","trading_blocked":false,"account_blocked":false,"trade_suspended_by_user":false}`, `{"id":"account-1","currency":"USD","account_blocked":false,"trade_suspended_by_user":false}`} {
		p, _ := paperFixture(t, func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, body) })
		if _, err := p.PortfolioCapacity(context.Background()); err == nil {
			t.Fatal(body)
		}
	}
}
