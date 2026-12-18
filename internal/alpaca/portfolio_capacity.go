package alpaca

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// PortfolioCapacity obtains the account reading used to reduce an approved
// cash-only portfolio policy. It intentionally does not enter PaperTrader's
// gate. SubmitChecked invokes it from its before-post callback while that gate
// is already held, and entering it there would deadlock.
//
// It performs one authenticated GET and has no order or journal write path.
func (p *PaperTrader) PortfolioCapacity(ctx context.Context) (PaperAccountStatus, error) {
	if p == nil || p.account == "" {
		return PaperAccountStatus{}, errors.New("paper capacity is unavailable")
	}
	raw, status, err := p.request(ctx, http.MethodGet, "/v2/account", nil)
	if err != nil {
		return PaperAccountStatus{}, err
	}
	var account struct {
		ID             string  `json:"id"`
		Status         string  `json:"status"`
		Currency       string  `json:"currency"`
		TradingBlocked *bool   `json:"trading_blocked"`
		AccountBlocked *bool   `json:"account_blocked"`
		Equity         string  `json:"equity"`
		Cash           string  `json:"cash"`
		BuyingPower    string  `json:"buying_power"`
		Maintenance    string  `json:"maintenance_margin"`
		NonMarginable  string  `json:"non_marginable_buying_power"`
		EffectivePower *string `json:"effective_buying_power"`
		Multiplier     string  `json:"multiplier"`
		TradeSuspended *bool   `json:"trade_suspended_by_user"`
	}
	if status != http.StatusOK || json.Unmarshal(raw, &account) != nil || account.ID != p.account ||
		account.Currency != "USD" || account.TradingBlocked == nil || account.AccountBlocked == nil || account.TradeSuspended == nil {
		return PaperAccountStatus{}, errors.New("paper capacity is unavailable")
	}
	return PaperAccountStatus{
		AccountID: account.ID, Status: account.Status, Blocked: *account.TradingBlocked || *account.AccountBlocked,
		MaintenanceMargin: account.Maintenance, Equity: account.Equity, Cash: account.Cash, BuyingPower: account.BuyingPower, NonMarginableBuyingPower: account.NonMarginable, EffectiveBuyingPower: account.EffectivePower, Multiplier: account.Multiplier, TradeSuspended: *account.TradeSuspended, ReadAt: time.Now().UTC(),
	}, nil
}
