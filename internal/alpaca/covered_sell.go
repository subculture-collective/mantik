package alpaca

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/url"
)

// SubmitCovered checks the venue's free long shares under the submission
// gate. The caller independently verifies the native sleeve and current bid.
func (p *PaperTrader) SubmitCovered(ctx context.Context, o StockOrder, check func() error) (PaperOrder, error) {
	if o.Side != "sell" || o.Type != "limit" || check == nil {
		return PaperOrder{}, errors.New("covered sale requires a checked sell limit")
	}
	return p.SubmitChecked(ctx, o, func() error {
		raw, status, err := p.request(ctx, http.MethodGet, "/v2/positions/"+url.PathEscape(o.Symbol), nil)
		if err != nil {
			return err
		}
		var pos struct {
			Symbol, Side, Qty string
			Available         string `json:"qty_available"`
		}
		if status != http.StatusOK || json.Unmarshal(raw, &pos) != nil || pos.Symbol != o.Symbol ||
			pos.Side != "long" || !positivePaperDecimal(pos.Qty) || !positivePaperDecimal(pos.Available) {
			return errors.New("no confirmed available long position")
		}
		free, _ := new(big.Rat).SetString(pos.Available)
		held, _ := new(big.Rat).SetString(pos.Qty)
		want, _ := new(big.Rat).SetString(o.Qty)
		if free.Cmp(held) > 0 || free.Cmp(want) < 0 {
			return errors.New("insufficient available long shares")
		}
		return check()
	})
}
