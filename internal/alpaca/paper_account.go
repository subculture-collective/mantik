package alpaca

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
)

// PaperAccountStatus is a display reading of a paper account. Amounts keep the
// venue's decimal strings; an amount the venue left out is empty. It is not
// evidence for a decision, a fill or qualification.
type PaperAccountStatus struct {
	AccountID                string             `json:"account_id"`
	Status                   string             `json:"status"`
	Blocked                  bool               `json:"blocked"`
	Equity                   string             `json:"equity"`
	LastEquity               string             `json:"last_equity"`
	Cash                     string             `json:"cash"`
	BuyingPower              string             `json:"buying_power"`
	MaintenanceMargin        string             `json:"-"`
	NonMarginableBuyingPower string             `json:"-"`
	EffectiveBuyingPower     *string            `json:"-"`
	Multiplier               string             `json:"-"`
	TradeSuspended           bool               `json:"-"`
	MarketOpen               bool               `json:"market_open"`
	NextOpen                 time.Time          `json:"next_open"`
	NextClose                time.Time          `json:"next_close"`
	Positions                []PaperHolding     `json:"positions"`
	Orders                   []PaperOrderStatus `json:"orders"` // newest first, at most 20
	ReadAt                   time.Time          `json:"read_at"`
}

// PaperHolding is one open position as the venue values it.
type PaperHolding struct {
	Symbol       string `json:"symbol"`
	Qty          string `json:"qty"`
	CurrentPrice string `json:"current_price"`
	MarketValue  string `json:"market_value"`
	UnrealizedPL string `json:"unrealized_pl"`
}

// PaperOrderStatus is one recent order. Symbol is empty for a multi-leg order.
type PaperOrderStatus struct {
	Symbol         string    `json:"symbol"`
	Side           string    `json:"side"`
	Qty            string    `json:"qty"`
	FilledQty      string    `json:"filled_qty"`
	FilledAvgPrice string    `json:"filled_avg_price"`
	Status         string    `json:"status"`
	SubmittedAt    time.Time `json:"submitted_at"`
}

// PaperAccountReader reads one expected paper account for display. It sends
// only GET requests to the paper endpoint and cannot place or cancel an order.
type PaperAccountReader struct {
	credentials PaperCredentials
	account     string
	origin      string
	http        *http.Client
}

// NewPaperAccountReader requires one credential mode and the expected account ID.
func NewPaperAccountReader(c PaperCredentials, account string) (*PaperAccountReader, error) {
	if !c.valid() || !paperID.MatchString(account) {
		return nil, errors.New("paper account view requires one credential mode and an account ID")
	}
	return &PaperAccountReader{credentials: c, account: account, origin: paperOrigin, http: newPaperHTTP()}, nil
}

// PaperAccount reads the account, market clock, positions and latest orders.
func (r *PaperAccountReader) PaperAccount(ctx context.Context) (PaperAccountStatus, error) {
	var account struct {
		ID             string  `json:"id"`
		Status         string  `json:"status"`
		TradingBlocked bool    `json:"trading_blocked"`
		AccountBlocked bool    `json:"account_blocked"`
		Equity         string  `json:"equity"`
		LastEquity     string  `json:"last_equity"`
		Cash           string  `json:"cash"`
		BuyingPower    string  `json:"buying_power"`
		NonMarginable  string  `json:"non_marginable_buying_power"`
		EffectivePower *string `json:"effective_buying_power"`
		Multiplier     string  `json:"multiplier"`
		TradeSuspended bool    `json:"trade_suspended_by_user"`
	}
	if err := r.get(ctx, "/v2/account", &account); err != nil {
		return PaperAccountStatus{}, err
	}
	if account.ID != r.account {
		return PaperAccountStatus{}, errors.New("paper account does not match the configured account ID")
	}
	var clock struct {
		IsOpen    bool      `json:"is_open"`
		NextOpen  time.Time `json:"next_open"`
		NextClose time.Time `json:"next_close"`
	}
	if err := r.get(ctx, "/v2/clock", &clock); err != nil {
		return PaperAccountStatus{}, err
	}
	positions, orders := []PaperHolding{}, []PaperOrderStatus{}
	if err := r.get(ctx, "/v2/positions", &positions); err != nil {
		return PaperAccountStatus{}, err
	}
	if err := r.get(ctx, "/v2/orders?status=all&direction=desc&limit=20", &orders); err != nil {
		return PaperAccountStatus{}, err
	}
	text := []string{account.Status, account.Equity, account.LastEquity, account.Cash, account.BuyingPower}
	for _, p := range positions {
		text = append(text, p.Symbol, p.Qty, p.CurrentPrice, p.MarketValue, p.UnrealizedPL)
	}
	for _, o := range orders {
		text = append(text, o.Symbol, o.Side, o.Qty, o.FilledQty, o.FilledAvgPrice, o.Status)
	}
	for _, s := range text {
		// These reach a terminal, so control characters are refused.
		if len(s) > 64 || strings.ContainsFunc(s, unicode.IsControl) {
			return PaperAccountStatus{}, errors.New("paper account returned unusable text")
		}
	}
	return PaperAccountStatus{
		AccountID: account.ID, Status: account.Status, Blocked: account.TradingBlocked || account.AccountBlocked,
		Equity: account.Equity, LastEquity: account.LastEquity, Cash: account.Cash, BuyingPower: account.BuyingPower,
		NonMarginableBuyingPower: account.NonMarginable, EffectiveBuyingPower: account.EffectivePower, Multiplier: account.Multiplier, TradeSuspended: account.TradeSuspended,
		MarketOpen: clock.IsOpen, NextOpen: clock.NextOpen, NextClose: clock.NextClose,
		Positions: positions, Orders: orders, ReadAt: time.Now().UTC(),
	}, nil
}

// get returns fixed error text, so no response body or credential can leak.
func (r *PaperAccountReader) get(ctx context.Context, path string, target any) error {
	_, err := r.read(ctx, path, target)
	return err
}

// read is get that also returns the original response bytes.
func (r *PaperAccountReader) read(ctx context.Context, path string, target any) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.origin+path, nil)
	if err != nil {
		return nil, errors.New("invalid paper account request")
	}
	r.credentials.authorize(req.Header)
	res, err := r.http.Do(req)
	if err != nil {
		return nil, errors.New("paper account could not be reached")
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return nil, errors.New("paper account refused the credentials")
	}
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("paper account read failed")
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, MaxBytes+1))
	if err != nil || len(raw) > MaxBytes || json.Unmarshal(raw, target) != nil {
		return nil, errors.New("paper account returned an unusable response")
	}
	return raw, nil
}

// AccountEquity reads the account's equity and returns the original response,
// so the caller can keep it and record its digest. It never reads buying
// power or margin, and refuses another or an inactive account.
func (r *PaperAccountReader) AccountEquity(ctx context.Context) (string, []byte, error) {
	var account struct {
		ID             string `json:"id"`
		Status         string `json:"status"`
		TradingBlocked bool   `json:"trading_blocked"`
		AccountBlocked bool   `json:"account_blocked"`
		Equity         string `json:"equity"`
	}
	raw, err := r.read(ctx, "/v2/account", &account)
	if err != nil {
		return "", nil, err
	}
	if account.ID != r.account || account.Status != "ACTIVE" || account.TradingBlocked || account.AccountBlocked || !decimalPattern.MatchString(account.Equity) {
		return "", nil, errors.New("paper account mismatch, unavailable, blocked or without equity")
	}
	return account.Equity, raw, nil
}
