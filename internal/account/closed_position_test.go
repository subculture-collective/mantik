package account

import (
	"math/big"
	"testing"
)

// A fully sold symbol stays in the replay at zero. Nobody fetches its price
// any more, so requiring one would block every later reconciliation.
func TestMarksIgnoreClosedPositions(t *testing.T) {
	held := map[string]*big.Rat{"SOLD": new(big.Rat), "HELD": big.NewRat(2, 1)}
	rows, err := marks(held, map[string]string{"HELD": "10"})
	if err != nil || len(rows) != 1 || rows[0].Asset != "HELD" {
		t.Fatal("closed position still needs a price", rows, err)
	}
	if rows, err = marks(held, map[string]string{"HELD": "10", "SOLD": "5"}); err != nil || len(rows) != 2 {
		t.Fatal("a supplied mark was dropped", rows, err)
	}
	if _, err = marks(held, map[string]string{"SOLD": "5"}); err == nil {
		t.Fatal("held position valued without a price")
	}
	if _, err = marks(map[string]*big.Rat{"SHORT": big.NewRat(-1, 1)}, nil); err == nil {
		t.Fatal("short position valued without a price")
	}
}
