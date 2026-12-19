package account

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"time"
)

// SharedAllocation records the difference between a pristine shared slice
// and its new settled paper allocation. The operator checks the account,
// parent cash floor and approved target before appending at version zero.
// This allocates existing paper cash. It never transfers funds at the broker.
func SharedAllocation(cfg CappedConfig, targetMicros int64, at time.Time) (BookCommand, error) {
	var none BookCommand
	if cfg.validate() != nil || cfg.SharedParent == "" || at.IsZero() || at.Before(cfg.OpenedAt) || targetMicros <= 0 || targetMicros >= 1_000_000_000_000_000_000 {
		return none, errors.New("invalid shared allocation")
	}
	opening, _ := bookRat(cfg.OpeningCash)
	delta := big.NewRat(targetMicros, 1_000_000)
	delta.Sub(delta, opening)
	if delta.Sign() <= 0 || !new(big.Rat).Mul(delta, big.NewRat(1_000_000, 1)).IsInt() {
		return none, errors.New("shared allocation requires a positive whole-microdollar increase")
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return none, err
	}
	return BookCommand{Kind: "deposit", ID: fmt.Sprintf("shared-%x-%d", sha256.Sum256(raw), targetMicros), At: at.UTC(), EffectiveAt: at.UTC(), Amount: delta.FloatString(6)}, nil
}

func validSharedAllocation(cfg CappedConfig, c BookCommand) bool {
	amount, e := bookRat(c.Amount)
	if e != nil {
		return false
	}
	opening, _ := bookRat(cfg.OpeningCash)
	amount.Add(amount, opening).Mul(amount, big.NewRat(1_000_000, 1))
	if !amount.IsInt() || !amount.Num().IsInt64() {
		return false
	}
	expected, err := SharedAllocation(cfg, amount.Num().Int64(), c.At)
	return err == nil && reflect.DeepEqual(c, expected)
}
