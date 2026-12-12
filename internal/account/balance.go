package account

import (
	"errors"
	"math/big"

	"git.subcult.tv/subculture-collective/mantik/internal/allocation"
)

// ErrBalanceRequired refuses an account-balance rebalance that could add
// exposure without a recorded balance reading.
var ErrBalanceRequired = errors.New("account_balance_reading_required")

// CheckRebalanceBalance checks a rebalance's balance reading against its book.
// A fixed-funding book refuses one. An account-balance book needs a valid
// reading for its paper account, unless every target only holds or exits:
// protective work never waits for a broker read.
func CheckRebalanceBalance(cfg CappedConfig, req allocation.RebalanceRequest) error {
	if cfg.FundingMode != BalanceFunded {
		if req.Balance != nil {
			return errors.New("account balance reading on a fixed-funding book")
		}
		return nil
	}
	if req.Balance == nil {
		for _, t := range req.Targets {
			if !t.Decision.HoldExposure && !allocation.FlatTarget(t.Decision) {
				return ErrBalanceRequired
			}
		}
		return nil
	}
	return req.Balance.Validate(cfg.BrokerAccountID, req.At)
}

// balanceSizingEquity is the equity an account-balance book sizes from: the
// recorded reading, or the ledger's own equity when that is lower. Other
// books, and a hold or exit without a reading, size from the ledger.
func balanceSizingEquity(cfg CappedConfig, req allocation.RebalanceRequest, ledger string) string {
	if cfg.FundingMode != BalanceFunded || req.Balance == nil {
		return ledger
	}
	reading, ok := new(big.Rat).SetString(req.Balance.Equity)
	own, ownOK := new(big.Rat).SetString(ledger)
	if !ok || !ownOK || own.Cmp(reading) < 0 {
		return ledger
	}
	return reading.FloatString(9)
}
