package alpaca

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/recoverydrill"
)

// ErrSubmissionUnknown requires lookup by the original client ID, never a new POST.
// ErrPaperNotSubmitted means no durable adapter intent exists for this ID.
var ErrPaperNotSubmitted = errors.New("paper order was not submitted")

var ErrSubmissionUnknown = errors.New("paper submission unresolved; recover with the same client order ID")

// ErrPaperRejected means the venue definitively rejected a submission, so the
// order was never created. Its client ID stays fenced; a new exit or entry
// needs a new client ID. The capped book releases the reservation.
var ErrPaperRejected = errors.New("paper order rejected by the venue and never created")

// ErrJournalBehindVenue means the venue has an order under a client ID that
// this journal never recorded. The journal is older than the book, usually
// after restoring one without the other. Nothing is aborted or released.
var ErrJournalBehindVenue = errors.New("venue has an order this journal never recorded; restore the journal that matches the book")

// definiteRejection lists POST statuses that mean the venue did not accept the
// request: malformed, forbidden or failed validation. Timeouts, rate limits and
// 5xx stay unresolved.
func definiteRejection(status int) bool {
	return status == http.StatusBadRequest || status == http.StatusForbidden || status == http.StatusUnprocessableEntity
}

// PaperCredentials selects either API keys or an OAuth bearer, never both.
type PaperCredentials struct {
	Key        string `json:"key,omitempty"`
	Secret     string `json:"secret,omitempty"`
	OAuthToken string `json:"oauth_token,omitempty"`
}

const paperOrigin = "https://paper-api.alpaca.markets"

func newPaperHTTP() *http.Client {
	return &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
}

func (c PaperCredentials) valid() bool {
	keys := c.Key != "" && c.Secret != "" && c.OAuthToken == ""
	bearer := c.Key == "" && c.Secret == "" && c.OAuthToken != ""
	return keys || bearer
}

func (c PaperCredentials) authorize(h http.Header) {
	if c.OAuthToken != "" {
		h.Set("Authorization", "Bearer "+c.OAuthToken)
		return
	}
	h.Set("APCA-API-KEY-ID", c.Key)
	h.Set("APCA-API-SECRET-KEY", c.Secret)
}

// StockOrder is deliberately limited to simple day stock orders.
type StockOrder struct {
	ClientOrderID string `json:"client_order_id"`
	Symbol        string `json:"symbol"`
	Qty           string `json:"qty"`
	Side          string `json:"side"`
	Type          string `json:"type"`
	TimeInForce   string `json:"time_in_force"`
	LimitPrice    string `json:"limit_price,omitempty"`
}

// PaperOrder retains exact decimal fill quantities and venue state.
type PaperOrder struct {
	ID             string  `json:"id"`
	ClientOrderID  string  `json:"client_order_id"`
	Symbol         string  `json:"symbol"`
	Qty            string  `json:"qty"`
	Side           string  `json:"side"`
	Type           string  `json:"type"`
	TimeInForce    string  `json:"time_in_force"`
	LimitPrice     string  `json:"limit_price"`
	FilledQty      string  `json:"filled_qty"`
	FilledAvgPrice *string `json:"filled_avg_price"`
	Status         string  `json:"status"`
}

// PaperTrader uses a private, process-locked journal to fence submission retries.
// Its endpoint is fixed to Alpaca paper; the market-read Client remains read-only.
type PaperTrader struct {
	credentials  PaperCredentials
	account      string
	journal      *Journal
	http         *http.Client
	origin       string
	marketOrigin string
	quoteBudget  portfolioQuoteBudget
	now          func() time.Time
	gate         chan struct{}
	optionReply  *optionPendingReply
}

// PaperAccountID reports the explicitly bound expected paper account identity.
func (p *PaperTrader) PaperAccountID() string { return p.account }

// InspectSharedCash verifies the whole paper account before any shared-cash
// preflight has staged its intent. It acquires the trader gate itself.
func (p *PaperTrader) InspectSharedCash(ctx context.Context, symbol string, floorMicros, requiredCostMicros int64, expected map[string]string) error {
	if err := p.enter(); err != nil {
		return err
	}
	defer func() { <-p.gate }()
	return p.CheckSharedCash(ctx, symbol, floorMicros, requiredCostMicros, expected)
}

// CheckSharedCash verifies the whole paper account before a separately
// journaled cash slice opens a new position. It requires enough cash and buying
// power, and refuses to place the slice beside an unaccounted order or a
// position in the requested symbol. Call it from SubmitChecked's beforePost
// callback while the trader gate is held.
func (p *PaperTrader) CheckSharedCash(ctx context.Context, symbol string, floorMicros, requiredCostMicros int64, expected map[string]string) error {
	if !symbolPattern.MatchString(symbol) || floorMicros < 0 || requiredCostMicros <= 0 || expected == nil {
		return errors.New("invalid shared paper cash check")
	}
	for held, quantity := range expected {
		if !symbolPattern.MatchString(held) || !positivePaperDecimal(quantity) {
			return errors.New("invalid expected shared paper positions")
		}
	}

	raw, status, err := p.request(ctx, http.MethodGet, "/v2/account", nil)
	if err != nil {
		return err
	}
	var account struct {
		ID             string  `json:"id"`
		Status         string  `json:"status"`
		Currency       string  `json:"currency"`
		Cash           string  `json:"cash"`
		BuyingPower    string  `json:"buying_power"`
		Multiplier     string  `json:"multiplier"`
		NonMarginable  string  `json:"non_marginable_buying_power"`
		EffectivePower *string `json:"effective_buying_power"`
		TradingBlocked *bool   `json:"trading_blocked"`
		AccountBlocked *bool   `json:"account_blocked"`
		TradeSuspended *bool   `json:"trade_suspended_by_user"`
	}
	if status != http.StatusOK || json.Unmarshal(raw, &account) != nil || account.ID != p.account ||
		account.Status != "ACTIVE" || account.Currency != "USD" || account.TradingBlocked == nil || *account.TradingBlocked || account.AccountBlocked == nil || *account.AccountBlocked || account.TradeSuspended == nil || *account.TradeSuspended ||
		!atLeastMicros(account.Cash, floorMicros) || !atLeastMicros(account.Cash, requiredCostMicros) ||
		!atLeastMicros(account.BuyingPower, requiredCostMicros) || !atLeastMicros(account.NonMarginable, requiredCostMicros) ||
		!positivePaperDecimal(account.Multiplier) || account.EffectivePower != nil && !atLeastMicros(*account.EffectivePower, requiredCostMicros) {
		return errors.New("shared paper account is unavailable or lacks cash")
	}

	raw, status, err = p.request(ctx, http.MethodGet, "/v2/positions", nil)
	if err != nil {
		return err
	}
	var positions []struct {
		Symbol string `json:"symbol"`
		Qty    string `json:"qty"`
		Side   string `json:"side"`
	}
	if status != http.StatusOK || json.Unmarshal(raw, &positions) != nil || positions == nil {
		return errors.New("shared paper positions unavailable")
	}
	seen := map[string]string{}
	for _, position := range positions {
		if !symbolPattern.MatchString(position.Symbol) || !positivePaperDecimal(position.Qty) || position.Side != "long" || seen[position.Symbol] != "" {
			return errors.New("shared paper positions are unavailable")
		}
		seen[position.Symbol] = position.Qty
	}
	if seen[symbol] != "" {
		return errors.New("shared paper account already holds the symbol")
	}
	if len(seen) != len(expected) {
		return errors.New("shared paper positions do not match the book")
	}
	for held, quantity := range expected {
		actual, ok := seen[held]
		if !ok || !samePaperDecimal(actual, quantity) {
			return errors.New("shared paper positions do not match the book")
		}
	}

	raw, status, err = p.request(ctx, http.MethodGet, "/v2/orders?status=open&limit=500", nil)
	if err != nil {
		return err
	}
	var orders []json.RawMessage
	if status != http.StatusOK || json.Unmarshal(raw, &orders) != nil || orders == nil || len(orders) != 0 {
		return errors.New("shared paper account has open orders")
	}
	return nil
}

func atLeastMicros(cash string, floorMicros int64) bool {
	if !paperDecimal.MatchString(cash) {
		return false
	}
	value, ok := new(big.Rat).SetString(cash)
	if !ok || value.Sign() < 0 {
		return false
	}
	value.Mul(value, big.NewRat(1_000_000, 1))
	if value.Denom().Cmp(big.NewInt(1)) != 0 {
		return false
	}
	return value.Num().Cmp(big.NewInt(floorMicros)) >= 0
}

// Order recovers an already-journaled intent by its original client ID. It
// never POSTs, including when a capped reservation predates adapter submission.
func (p *PaperTrader) Order(ctx context.Context, clientID string) (PaperOrder, error) {
	if !paperID.MatchString(clientID) {
		return PaperOrder{}, errors.New("invalid client order ID")
	}
	if err := p.enter(); err != nil {
		return PaperOrder{}, err
	}
	defer func() { <-p.gate }()
	if err := p.bind(ctx); err != nil {
		return PaperOrder{}, err
	}
	if _, err := p.journal.read("paper-abort-"+clientID+".json", MaxBytes); err == nil {
		return PaperOrder{}, ErrPaperNotSubmitted
	} else if !errors.Is(err, os.ErrNotExist) {
		return PaperOrder{}, err
	}
	raw, err := p.journal.read("paper-intent-"+clientID+".json", MaxBytes)
	if errors.Is(err, os.ErrNotExist) {
		return PaperOrder{}, ErrPaperNotSubmitted
	}
	if err != nil {
		return PaperOrder{}, err
	}
	var intent StockOrder
	if json.Unmarshal(raw, &intent) != nil || intent.ClientOrderID != clientID || intent.validate() != nil {
		return PaperOrder{}, errors.New("invalid retained paper intent")
	}
	return p.lookup(ctx, intent)
}

// NewPaperTrader requires an explicitly expected paper account ID and durable journal.
func NewPaperTrader(c PaperCredentials, account string, j *Journal) (*PaperTrader, error) {
	if !c.valid() || !paperID.MatchString(account) || j == nil {
		return nil, errors.New("paper trader requires one credential mode, account ID and journal")
	}
	return &PaperTrader{credentials: c, account: account, journal: j, origin: paperOrigin, marketOrigin: "https://data.alpaca.markets", now: time.Now, gate: make(chan struct{}, 1), http: newPaperHTTP()}, nil
}

var paperID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var paperDecimal = regexp.MustCompile(`^(0|[1-9][0-9]{0,15})(\.[0-9]{1,9})?$`)

func positivePaperDecimal(s string) bool {
	if !paperDecimal.MatchString(s) {
		return false
	}
	r, ok := new(big.Rat).SetString(s)
	return ok && r.Sign() > 0
}

// Validate checks the adapter order grammar before a local reservation is made.
func (o StockOrder) Validate() error { return o.validateNew() }

func (o StockOrder) validate() error {
	if !paperID.MatchString(o.ClientOrderID) || !symbolPattern.MatchString(o.Symbol) || !positivePaperDecimal(o.Qty) || !slices.Contains([]string{"buy", "sell"}, o.Side) || o.TimeInForce != "day" || !slices.Contains([]string{"market", "limit"}, o.Type) || (o.Type == "limit" && !positivePaperDecimal(o.LimitPrice)) || (o.Type == "market" && o.LimitPrice != "") {
		return errors.New("invalid simple day stock order")
	}
	return nil
}

// validateNew adds the venue tick rule for a new submission. Retained intents
// from before the rule keep their original prices so they can be looked up.
func (o StockOrder) validateNew() error {
	if err := o.validate(); err != nil {
		return err
	}
	if o.Type == "limit" {
		price, _ := new(big.Rat).SetString(o.LimitPrice)
		if StockLimit(price, o.Side == "buy").Cmp(price) != 0 {
			return errors.New("stock limit price must be a whole cent, or 0.0001 below $1")
		}
	}
	return nil
}

// StockLimit rounds a stock limit price to the venue's tick: a whole cent at $1
// and above, $0.0001 below. Buys round up and sells round down, so the rounded
// limit is never less conservative than the price it came from.
func StockLimit(price *big.Rat, buy bool) *big.Rat {
	tick := big.NewRat(1, 100)
	if price.Cmp(big.NewRat(1, 1)) < 0 {
		tick = big.NewRat(1, 10000)
	}
	steps := new(big.Rat).Quo(price, tick)
	n := new(big.Int).Quo(steps.Num(), steps.Denom())
	if buy && new(big.Rat).SetInt(n).Cmp(steps) != 0 {
		n.Add(n, big.NewInt(1))
	}
	return new(big.Rat).Mul(new(big.Rat).SetInt(n), tick)
}

// request retains every bounded raw response before its caller decodes it.
// A retention failure stops the operation even if the venue accepted the order.
func (p *PaperTrader) request(ctx context.Context, method, path string, body []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, p.origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, errors.New("invalid paper request")
	}
	p.credentials.authorize(req.Header)
	req.Header.Set("Content-Type", "application/json")
	pending, err := p.startOptionReply(method, path, body)
	if err != nil {
		return nil, 0, err
	}
	res, err := p.http.Do(req)
	if err != nil {
		return nil, 0, errors.Join(errors.New("paper transport failed"), p.finishOptionReply(pending))
	}
	raw, readErr := io.ReadAll(io.LimitReader(res.Body, MaxBytes+1))
	_ = res.Body.Close()
	partial := readErr != nil || len(raw) > MaxBytes
	if len(raw) > MaxBytes {
		raw = raw[:MaxBytes]
	}
	record, err := json.Marshal(struct {
		Method, Path string
		Status       int
		At           time.Time
		Partial      bool
		SHA256       string
		Raw          []byte
	}{method, path, res.StatusCode, p.journal.stamp(), partial, Digest(string(raw)), raw})
	if err != nil {
		return nil, res.StatusCode, err
	}
	if err = p.journal.writeOnce("paper-response-"+rand.Text()+".json", record); err != nil {
		return nil, res.StatusCode, err
	}
	if partial {
		return nil, res.StatusCode, errors.Join(errors.New("paper response incomplete or oversized"), p.finishOptionReply(pending))
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if err := p.finishOptionReply(pending); err != nil {
			return nil, res.StatusCode, err
		}
	} else if pending != nil {
		pending.ResponseSHA256 = Digest(string(raw))
	}
	return raw, res.StatusCode, nil
}

func (p *PaperTrader) bind(ctx context.Context) error {
	raw, status, err := p.request(ctx, http.MethodGet, "/v2/account", nil)
	if err != nil {
		return err
	}
	if status != 200 {
		// A refusal such as 429 is not an account mismatch.
		return fmt.Errorf("paper account check HTTP %d", status)
	}
	var a struct {
		ID             string `json:"id"`
		Status         string `json:"status"`
		TradingBlocked bool   `json:"trading_blocked"`
		AccountBlocked bool   `json:"account_blocked"`
	}
	if status != 200 || json.Unmarshal(raw, &a) != nil || a.ID != p.account || a.Status != "ACTIVE" || a.TradingBlocked || a.AccountBlocked {
		return errors.New("paper account mismatch, unavailable or blocked")
	}
	return p.journal.writeOnce("paper-account.json", []byte(p.account))
}

func (p *PaperTrader) enter() error {
	select {
	case p.gate <- struct{}{}:
		return nil
	default:
		return ErrBackpressure
	}
}

// Submit commits an intent before the sole POST. Any later call for that ID
// performs only GET, including after process death or a 404 on recovery.
func (p *PaperTrader) Submit(ctx context.Context, o StockOrder) (PaperOrder, error) {
	return p.SubmitChecked(ctx, o, nil)
}

// SubmitChecked checks initial submission authority after preparatory reads and
// durable intent retention, immediately before POST. A refusal durably aborts
// that ID. Retained intents recover by GET only, without calling beforePost.
func (p *PaperTrader) SubmitChecked(ctx context.Context, o StockOrder, beforePost func() error) (PaperOrder, error) {
	if err := o.validateNew(); err != nil {
		return PaperOrder{}, err
	}
	if err := p.enter(); err != nil {
		return PaperOrder{}, err
	}
	defer func() { <-p.gate }()
	if err := p.bind(ctx); err != nil {
		return PaperOrder{}, err
	}
	if err := p.requireStockJournal(); err != nil {
		return PaperOrder{}, err
	}
	if _, err := p.journal.read("paper-abort-"+o.ClientOrderID+".json", MaxBytes); err == nil {
		return PaperOrder{}, ErrPaperNotSubmitted
	} else if !errors.Is(err, os.ErrNotExist) {
		return PaperOrder{}, err
	}
	intent, _ := json.Marshal(o)
	name := "paper-intent-" + o.ClientOrderID + ".json"
	previous, err := p.journal.read(name, MaxBytes)
	if err == nil {
		if !bytes.Equal(previous, intent) {
			return PaperOrder{}, ErrJournalConflict
		}
		return p.lookup(ctx, o)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return PaperOrder{}, err
	}
	// Asset identity is checked before committing submission authority.
	raw, status, err := p.request(ctx, http.MethodGet, "/v2/assets/"+url.PathEscape(o.Symbol), nil)
	if err != nil {
		return PaperOrder{}, err
	}
	var asset struct {
		Class    string `json:"class"`
		Symbol   string `json:"symbol"`
		Tradable bool   `json:"tradable"`
	}
	if status != 200 || json.Unmarshal(raw, &asset) != nil || asset.Class != "us_equity" || asset.Symbol != o.Symbol || !asset.Tradable {
		return PaperOrder{}, errors.New("paper order requires a tradable US equity")
	}
	if err = p.journal.writeOnce(name, intent); err != nil {
		return PaperOrder{}, err
	}
	if beforePost != nil {
		if err = beforePost(); err != nil {
			// The adapter gate proves no POST started. Preserve both the intent
			// fence and a durable abort so the capped reservation can be released.
			return PaperOrder{}, errors.Join(err, p.writeAbort(o.ClientOrderID))
		}
	}
	recoverydrill.Interrupt(recoverydrill.IntentRetained, o.Side, o.ClientOrderID)
	raw, status, err = p.request(ctx, http.MethodPost, "/v2/orders", intent)
	recoverydrill.Interrupt(recoverydrill.OrderPosted, o.Side, o.ClientOrderID)
	if err == nil && status >= 200 && status < 300 {
		if order, decodeErr := decodePaperOrder(raw, o); decodeErr == nil {
			return order, nil
		}
	}
	// Never retry POST, even for a rejection, timeout, truncated response or 5xx.
	// A definite rejection that the venue also cannot find is recorded so the
	// reservation can be released instead of blocking every later cycle.
	if err == nil && definiteRejection(status) {
		order, lookupStatus, lookupErr := p.lookupStatus(ctx, o)
		if lookupErr == nil {
			return order, nil
		}
		if lookupStatus == http.StatusNotFound {
			return PaperOrder{}, errors.Join(ErrPaperRejected, p.writeRejection(o.ClientOrderID, "post_status_"+strconv.Itoa(status)+"_then_not_found", Digest(string(raw))))
		}
		return PaperOrder{}, ErrSubmissionUnknown
	}
	return p.lookup(ctx, o)
}

// writeRejection durably fences a client ID as rejected by the venue.
func (p *PaperTrader) writeRejection(clientID, reason, evidence string) error {
	raw, err := json.Marshal(struct{ AccountID, ClientID, Reason, EvidenceSHA256 string }{p.account, clientID, reason, evidence})
	if err != nil {
		return err
	}
	return p.journal.writeOnce("paper-rejected-"+clientID+".json", raw)
}

// AbsentAfter is how long the venue must still report no order after an
// intent was retained before a lookup records the submission as rejected
// (decision 30). It is far longer than the 5-second HTTP timeout and the usual
// 60–100 second server-side request limits, so a POST the venue has not shown
// by then was not accepted.
const AbsentAfter = 2 * time.Minute

// ResolveAbsent records a venue rejection for an unresolved submission that the
// venue still cannot find at least minAge after its intent was retained. It
// is the operator's form of what lookup does after AbsentAfter; it never POSTs
// and never applies to a found order.
func (p *PaperTrader) ResolveAbsent(ctx context.Context, clientID string, minAge time.Duration) error {
	if !paperID.MatchString(clientID) || minAge < AbsentAfter {
		return errors.New("resolve-absent requires a client ID and at least " + AbsentAfter.String())
	}
	if err := p.enter(); err != nil {
		return err
	}
	defer func() { <-p.gate }()
	if err := p.bind(ctx); err != nil {
		return err
	}
	name := "paper-intent-" + clientID + ".json"
	raw, err := p.journal.read(name, MaxBytes)
	if err != nil {
		return errors.Join(errors.New("no retained intent for this client ID"), err)
	}
	var intent StockOrder
	if json.Unmarshal(raw, &intent) != nil || intent.ClientOrderID != clientID || intent.validate() != nil {
		return errors.New("invalid retained paper intent")
	}
	retained, err := p.journal.modTime(name)
	if err != nil {
		return err
	}
	if time.Since(retained) < minAge {
		return errors.New("intent is too recent to resolve as absent")
	}
	if _, status, err := p.lookupStatus(ctx, intent); err == nil || status != http.StatusNotFound {
		return errors.New("venue order exists or lookup is inconclusive; nothing resolved")
	}
	return p.writeRejection(clientID, "operator_resolved_absent_after_"+minAge.String(), "")
}

func decodePaperOrder(raw []byte, want StockOrder) (PaperOrder, error) {
	var o PaperOrder
	if json.Unmarshal(raw, &o) != nil || o.ID == "" || o.ClientOrderID != want.ClientOrderID || o.Symbol != want.Symbol || o.Side != want.Side || o.Type != want.Type || o.TimeInForce != want.TimeInForce || !samePaperDecimal(o.Qty, want.Qty) || (want.Type == "limit" && !samePaperDecimal(o.LimitPrice, want.LimitPrice)) || o.Status == "" {
		return PaperOrder{}, errors.New("paper order response does not match retained intent")
	}
	return o, nil
}

func samePaperDecimal(a, b string) bool {
	x, ok := new(big.Rat).SetString(a)
	y, ok2 := new(big.Rat).SetString(b)
	return ok && ok2 && x.Cmp(y) == 0
}

// Funded supervisor orders carry a binding digest. An ambiguous entry
// or covered sale stays charged until an explicit resolution or venue proof.
var supervisorID = regexp.MustCompile(`^(entry-[a-f0-9]{32}|exit-[a-f0-9]{32}-[0-9]+)$`)

func (p *PaperTrader) lookup(ctx context.Context, o StockOrder) (PaperOrder, error) {
	order, status, err := p.lookupStatus(ctx, o)
	if err == nil {
		return order, nil
	}
	if status == http.StatusNotFound {
		if _, readErr := p.journal.read("paper-rejected-"+o.ClientOrderID+".json", MaxBytes); readErr == nil {
			return PaperOrder{}, ErrPaperRejected
		}
		if supervisorID.MatchString(o.ClientOrderID) {
			return PaperOrder{}, ErrSubmissionUnknown
		}
		// An intent the venue still cannot find after AbsentAfter was never
		// accepted. Fence it, so its reservation is released without an operator.
		retained, readErr := p.journal.modTime("paper-intent-" + o.ClientOrderID + ".json")
		if readErr == nil && time.Since(retained) >= AbsentAfter {
			if err := p.writeRejection(o.ClientOrderID, "resolved_absent_after_"+AbsentAfter.String(), ""); err != nil {
				return PaperOrder{}, errors.Join(ErrSubmissionUnknown, err)
			}
			return PaperOrder{}, ErrPaperRejected
		}
	}
	return PaperOrder{}, ErrSubmissionUnknown
}

// lookupStatus reads one order by its original client ID and reports the HTTP
// status, so a caller can tell a missing order from an inconclusive read.
func (p *PaperTrader) lookupStatus(ctx context.Context, o StockOrder) (PaperOrder, int, error) {
	raw, status, err := p.request(ctx, http.MethodGet, "/v2/orders:by_client_order_id?"+url.Values{"client_order_id": {o.ClientOrderID}}.Encode(), nil)
	if err != nil || status != 200 {
		return PaperOrder{}, status, ErrSubmissionUnknown
	}
	order, err := decodePaperOrder(raw, o)
	if err != nil {
		return PaperOrder{}, status, ErrSubmissionUnknown
	}
	return order, status, nil
}

// Cancel cancels only an order previously declared in this journal.
func (p *PaperTrader) Cancel(ctx context.Context, clientID string) error {
	return p.cancel(ctx, clientID, "", false)
}

// CancelEntry refuses a different venue binding and never cancels a sale.
// A lost submission response can leave the original venue ID unknown.
func (p *PaperTrader) CancelEntry(ctx context.Context, clientID, venueID string) error {
	return p.cancel(ctx, clientID, venueID, true)
}

func (p *PaperTrader) cancel(ctx context.Context, clientID, venueID string, entry bool) error {
	if !paperID.MatchString(clientID) {
		return errors.New("invalid client order ID")
	}
	if err := p.enter(); err != nil {
		return err
	}
	defer func() { <-p.gate }()
	if err := p.bind(ctx); err != nil {
		return err
	}
	if err := p.requireStockJournal(); err != nil {
		return err
	}
	raw, err := p.journal.read("paper-intent-"+clientID+".json", MaxBytes)
	if err != nil {
		return err
	}
	var intent StockOrder
	if json.Unmarshal(raw, &intent) != nil || intent.ClientOrderID != clientID || intent.validate() != nil {
		return errors.New("invalid retained order")
	}
	o, err := p.lookup(ctx, intent)
	if err != nil {
		return err
	}
	if entry {
		if intent.Side != "buy" || !paperID.MatchString(o.ID) || venueID != "" && venueID != o.ID {
			return ErrSubmissionUnknown
		}
		if slices.Contains([]string{"filled", "canceled", "expired", "rejected", "pending_cancel"}, o.Status) {
			return nil
		}
	}
	_, status, err := p.request(ctx, http.MethodDelete, "/v2/orders/"+url.PathEscape(o.ID), nil)
	if err != nil {
		return err
	}
	if status != 204 {
		return fmt.Errorf("paper cancellation HTTP %d", status)
	}
	return nil
}

// PositionDifference compares exact signed share quantities by venue asset ID.
type PositionDifference struct{ AssetID, Expected, Actual string }

// Reconcile retains raw venue positions and reports all quantity differences.
// Expected quantities must describe the entire account, including other books.
func (p *PaperTrader) Reconcile(ctx context.Context, expected map[string]string) ([]PositionDifference, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer func() { <-p.gate }()
	if err := p.bind(ctx); err != nil {
		return nil, err
	}
	for id, q := range expected {
		if !paperID.MatchString(id) || !validSignedQty(q) {
			return nil, errors.New("invalid expected positions")
		}
	}
	raw, status, err := p.request(ctx, http.MethodGet, "/v2/positions", nil)
	if err != nil {
		return nil, err
	}
	if status != 200 {
		return nil, fmt.Errorf("paper positions HTTP %d", status)
	}
	var positions []struct {
		AssetID string `json:"asset_id"`
		Qty     string `json:"qty"`
	}
	if json.Unmarshal(raw, &positions) != nil {
		return nil, errors.New("invalid paper positions")
	}
	actual := map[string]string{}
	for _, pos := range positions {
		if !paperID.MatchString(pos.AssetID) || !validSignedQty(pos.Qty) {
			return nil, errors.New("invalid venue position")
		}
		if _, ok := actual[pos.AssetID]; ok {
			return nil, errors.New("duplicate venue asset")
		}
		actual[pos.AssetID] = pos.Qty
	}
	ids := map[string]bool{}
	for id := range expected {
		ids[id] = true
	}
	for id := range actual {
		ids[id] = true
	}
	keys := make([]string, 0, len(ids))
	for id := range ids {
		keys = append(keys, id)
	}
	slices.Sort(keys)
	diffs := []PositionDifference{}
	for _, id := range keys {
		want, ok := expected[id]
		if !ok {
			want = "0"
		}
		got, ok := actual[id]
		if !ok {
			got = "0"
		}
		if !samePaperDecimal(want, got) {
			diffs = append(diffs, PositionDifference{id, want, got})
		}
	}
	return diffs, nil
}

func validSignedQty(q string) bool {
	if len(q) > 0 && q[0] == '-' {
		q = q[1:]
	}
	return paperDecimal.MatchString(q)
}

// Fills retains raw account fill activities, with bounded pagination. No fill
// is inferred from order status; callers keep venue fee/quantity fields intact.
func (p *PaperTrader) Fills(ctx context.Context, after time.Time) ([]json.RawMessage, error) {
	if after.IsZero() {
		return nil, errors.New("fills require an explicit lower time bound")
	}
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer func() { <-p.gate }()
	if err := p.bind(ctx); err != nil {
		return nil, err
	}
	var all []json.RawMessage
	token := ""
	for page := 0; page < 100; page++ {
		v := url.Values{"after": {after.UTC().Format(time.RFC3339Nano)}, "direction": {"asc"}, "page_size": {"100"}}
		if token != "" {
			v.Set("page_token", token)
		}
		raw, status, err := p.request(ctx, http.MethodGet, "/v2/account/activities/FILL?"+v.Encode(), nil)
		if err != nil {
			return nil, err
		}
		if status != 200 {
			return nil, fmt.Errorf("paper fills HTTP %d", status)
		}
		var fills []json.RawMessage
		if json.Unmarshal(raw, &fills) != nil {
			return nil, errors.New("invalid fill response")
		}
		all = append(all, fills...)
		if len(fills) < 100 {
			return all, nil
		}
		var last struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(fills[len(fills)-1], &last) != nil || last.ID == "" || last.ID == token {
			return nil, errors.New("invalid fill pagination")
		}
		token = last.ID
	}
	return nil, errors.New("fill pagination limit exceeded; narrow the window")
}

// AbortUnsubmitted durably fences a client ID that has no submission intent.
// If Submit won the adapter gate first, the existing intent prevents release.
// If abort wins first, every later Submit for that ID is refused before POST.
// A missing intent proves no POST only while the journal is as new as the
// book, which a restore can break, so the venue must also report that it has
// no order under this client ID.
func (p *PaperTrader) AbortUnsubmitted(ctx context.Context, clientID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !paperID.MatchString(clientID) {
		return errors.New("invalid client order ID")
	}
	if err := p.enter(); err != nil {
		return err
	}
	defer func() { <-p.gate }()
	if _, err := p.journal.read("paper-abort-"+clientID+".json", MaxBytes); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := p.journal.read("paper-intent-"+clientID+".json", MaxBytes); err == nil {
		return ErrSubmissionUnknown
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := p.bind(ctx); err != nil {
		return err
	}
	_, status, err := p.request(ctx, http.MethodGet, "/v2/orders:by_client_order_id?"+url.Values{"client_order_id": {clientID}}.Encode(), nil)
	if err != nil {
		return err
	}
	if status == http.StatusOK {
		return ErrJournalBehindVenue
	}
	if status != http.StatusNotFound {
		return ErrSubmissionUnknown
	}
	return p.writeAbort(clientID)
}

// writeAbort requires the adapter gate and proof that no POST began for this ID.
func (p *PaperTrader) writeAbort(clientID string) error {
	raw, err := json.Marshal(struct{ AccountID, ClientID string }{p.account, clientID})
	if err != nil {
		return err
	}
	return p.journal.writeOnce("paper-abort-"+clientID+".json", raw)
}

// PaperJournalID identifies the intent journal only for the fixed paper
// endpoint. A supervisor must recover against the same journal after restart.
func (p *PaperTrader) PaperJournalID() string {
	if p == nil || p.origin != paperOrigin || p.journal == nil {
		return ""
	}
	return p.journal.ID
}
