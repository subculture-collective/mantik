package cli

import (
	"context"
	"io"
	"strings"
	"testing"
)

func TestServePaperAccountFlagsRequireBoth(t *testing.T) {
	for _, flag := range [][]string{{"--paper-account-id", "account-1"}, {"--paper-account-credentials-file", "/tmp/unused-credentials.json"}} {
		if err := Run(context.Background(), append([]string{"serve"}, flag...), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "together") {
			t.Fatal(flag, err)
		}
	}
}

func TestUSD(t *testing.T) {
	for in, want := range map[string]string{"": "-", "0": "$0.00", "999.999": "$1,000.00", "-1234567.891": "-$1,234,567.89", "12": "$12.00", "x": "-"} {
		if got := usd(in); got != want {
			t.Errorf("usd(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDayMove(t *testing.T) {
	dollars, move := dayMove(brokerAccountStatus{Equity: "99", LastEquity: "100"})
	if dollars != -1 || move > -0.99 || move < -1.01 {
		t.Fatal(dollars, move)
	}
	if _, move := dayMove(brokerAccountStatus{}); known(move) {
		t.Fatal("an unreported account moved", move)
	}
}
