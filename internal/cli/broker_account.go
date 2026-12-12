package cli

import (
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/overview"
)

type paperAccountFlags struct{ credentials, account string }

// openPaperAccount builds the read-only account and market views. With neither
// flag set the service shows no broker account and no stock prices.
func openPaperAccount(f paperAccountFlags) (*alpaca.PaperAccountReader, *alpaca.MarketView, error) {
	if f == (paperAccountFlags{}) {
		return nil, nil, nil
	}
	if f.credentials == "" || f.account == "" {
		return nil, nil, errors.New("the paper account view requires paper-account-credentials-file and paper-account-id together")
	}
	var creds alpaca.PaperCredentials
	if err := readPaperJSON(f.credentials, &creds, true); err != nil {
		return nil, nil, err
	}
	reader, err := alpaca.NewPaperAccountReader(creds, f.account)
	if err != nil {
		return nil, nil, err
	}
	market, err := alpaca.NewMarketView(creds)
	return reader, market, err
}

type brokerAccountStatus = alpaca.PaperAccountStatus

// brokerAccount is what the service knows about its broker account. Failure
// holds the reason when the account is configured but could not be read.
type brokerAccount struct {
	Configured bool
	Failure    string
	Status     alpaca.PaperAccountStatus
}

// marketClosed is false when the account could not be read.
func (a brokerAccount) marketClosed() bool { return overview.Account(a).MarketClosed() }

// phase is the part of the trading day. Alpaca's clock decides regular hours,
// because it knows the days that close early.
func (a brokerAccount) phase(now time.Time) exchangecalendar.Phase {
	if a.Status.MarketOpen {
		return exchangecalendar.Regular
	}
	if p := exchangecalendar.PhaseAt(now); p != exchangecalendar.Regular {
		return p
	}
	return exchangecalendar.AfterHours
}

// marketState says in words what the market is doing.
func (a brokerAccount) marketState(now time.Time) string {
	switch p := a.phase(now); p {
	case exchangecalendar.Regular:
		return "open until " + a.Status.NextClose.Local().Format(localClock)
	case exchangecalendar.Closed:
		return "closed, opens " + a.Status.NextOpen.Local().Format(localClock)
	case exchangecalendar.Overnight:
		return "overnight trading, opens " + a.Status.NextOpen.Local().Format(localClock)
	default:
		return string(p) + ", opens " + a.Status.NextOpen.Local().Format(localClock)
	}
}

// dayMove is the change in equity since the last close.
func dayMove(s brokerAccountStatus) (dollars, percentage float64) {
	now, before := decimal(s.Equity), decimal(s.LastEquity)
	return now - before, percentMove(before, now)
}

// decimal reads a decimal string for display; NaN means not reported.
func decimal(text string) float64 {
	v, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return math.NaN()
	}
	return v
}

// usd formats a decimal string as dollars and cents; "-" means not reported.
func usd(decimal string) string {
	r, ok := new(big.Rat).SetString(decimal)
	if !ok {
		return "-"
	}
	text := r.FloatString(2)
	sign := ""
	if strings.HasPrefix(text, "-") {
		sign, text = "-", text[1:]
	}
	whole, cents, _ := strings.Cut(text, ".")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	return sign + "$" + whole + "." + cents
}
