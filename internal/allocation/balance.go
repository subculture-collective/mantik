package allocation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

// BalanceMaxAge is the oldest a balance reading may be at its rebalance.
// Equity moves slowly against a budget of a few percent of it; the reading
// still has to come from the same cycle.
const BalanceMaxAge = 5 * time.Minute

var balanceHash = regexp.MustCompile(`^[a-f0-9]{64}$`)

// ErrBalance refuses a missing, stale or altered balance reading.
var ErrBalance = errors.New("invalid account balance reading")

// AccountBalance is one reading of a paper account's equity, the capital an
// account-balance book sizes from. It is equity, never buying power or
// margin. Raw is the collector's statement of the reading and SourceSHA256
// its digest; ResponseSHA256 names the original provider response, which
// stays in the collector's private journal. Replay checks the statement, so a
// changed recorded balance is refused.
type AccountBalance struct {
	AccountID, Equity, ResponseSHA256, SourceSHA256 string
	ObservedAt, ReceivedAt                          time.Time
	Raw                                             []byte
}

type balanceStatement struct {
	AccountID, Equity, ResponseSHA256 string
	ObservedAt, ReceivedAt            time.Time
}

// NewAccountBalance writes the statement for one reading.
func NewAccountBalance(account, equity, response string, observed, received time.Time) (AccountBalance, error) {
	raw, err := json.Marshal(balanceStatement{account, equity, response, observed.UTC(), received.UTC()})
	if err != nil {
		return AccountBalance{}, err
	}
	sum := sha256.Sum256(raw)
	return AccountBalance{AccountID: account, Equity: equity, ResponseSHA256: response, SourceSHA256: hex.EncodeToString(sum[:]), ObservedAt: observed.UTC(), ReceivedAt: received.UTC(), Raw: raw}, nil
}

// Validate checks the reading against the book's paper account at the
// rebalance clock at: the statement must match the envelope and its digest,
// and the reading must be positive and no older than BalanceMaxAge.
func (b AccountBalance) Validate(account string, at time.Time) error {
	var s balanceStatement
	dec := json.NewDecoder(bytes.NewReader(b.Raw))
	dec.DisallowUnknownFields()
	if len(b.Raw) == 0 || len(b.Raw) > 4<<10 || dec.Decode(&s) != nil || dec.More() {
		return ErrBalance
	}
	sum := sha256.Sum256(b.Raw)
	equity, err := sizingRat(b.Equity)
	if err != nil || equity.Sign() <= 0 || hex.EncodeToString(sum[:]) != b.SourceSHA256 || !balanceHash.MatchString(b.ResponseSHA256) {
		return ErrBalance
	}
	if s.AccountID != b.AccountID || s.Equity != b.Equity || s.ResponseSHA256 != b.ResponseSHA256 || !s.ObservedAt.Equal(b.ObservedAt) || !s.ReceivedAt.Equal(b.ReceivedAt) {
		return ErrBalance
	}
	if b.AccountID == "" || b.AccountID != account || b.ObservedAt.IsZero() || b.ReceivedAt.Before(b.ObservedAt) || b.ReceivedAt.After(at) || at.Sub(b.ObservedAt) > BalanceMaxAge {
		return ErrBalance
	}
	return nil
}
