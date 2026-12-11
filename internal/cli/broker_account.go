package cli

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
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

// brokerAccount is what the service knows about its broker account. Failure
// holds the reason when the account is configured but could not be read.
type brokerAccount struct {
	Configured bool
	Failure    string
	Status     alpaca.PaperAccountStatus
}

// fetchBrokerAccount treats a broker failure as a result to show, so a broker
// outage does not hide the rest of the view.
func fetchBrokerAccount(ctx context.Context, base string) (brokerAccount, error) {
	var a brokerAccount
	err := request(ctx, base, "/v1/broker-account", nil, &a.Status)
	var failure *httpFailure
	if errors.As(err, &failure) {
		switch failure.Status {
		case http.StatusNotFound: // not configured, or a service without this route
			return brokerAccount{}, nil
		case http.StatusBadGateway:
			return brokerAccount{Configured: true, Failure: failure.Message}, nil
		}
	}
	a.Configured = err == nil
	return a, err
}

const localClock = "Mon 15:04 MST"

func brokerAccountLines(a brokerAccount) []string {
	if a.Failure != "" {
		return []string{"ALPACA PAPER ACCOUNT", "UNAVAILABLE   " + a.Failure}
	}
	s := a.Status
	market := "closed, opens " + s.NextOpen.Local().Format(localClock)
	if s.MarketOpen {
		market = "open until " + s.NextClose.Local().Format(localClock)
	}
	status := strings.ToLower(s.Status)
	if s.Blocked {
		status += ", trading blocked"
	}
	lines := []string{
		"ALPACA PAPER ACCOUNT",
		"ACCOUNT       " + status,
		"MARKET        " + market,
		"EQUITY        " + usd(s.Equity) + dayChange(s),
		"CASH          " + usd(s.Cash),
		"BUYING POWER  " + usd(s.BuyingPower),
		"",
	}
	if len(s.Positions) == 0 {
		lines = append(lines, "POSITIONS     none")
	} else {
		lines = append(lines, fmt.Sprintf("%-14s%14s%14s%16s%16s", "POSITIONS", "quantity", "price", "value", "gain/loss"))
		for _, p := range s.Positions {
			lines = append(lines, fmt.Sprintf("  %-12s%14s%14s%16s%16s", p.Symbol, p.Qty, usd(p.CurrentPrice), usd(p.MarketValue), usd(p.UnrealizedPL)))
		}
	}
	lines = append(lines, "")
	if len(s.Orders) == 0 {
		return append(lines, "ORDERS        none")
	}
	lines = append(lines, "LATEST ORDERS")
	for i, o := range s.Orders {
		if i == 10 {
			break
		}
		fill := ""
		if o.FilledAvgPrice != "" {
			fill = " at " + usd(o.FilledAvgPrice)
			if o.FilledQty != o.Qty {
				fill = fmt.Sprintf(", %s filled%s", o.FilledQty, fill)
			}
		}
		symbol := o.Symbol
		if symbol == "" {
			symbol = "multi-leg order"
		}
		lines = append(lines, "  "+strings.Join(strings.Fields(o.SubmittedAt.Local().Format("Jan 2 15:04")+"  "+o.Side+" "+o.Qty+" "+symbol+" "+o.Status), " ")+fill)
	}
	return lines
}

func brokerAccountSidebar(a brokerAccount) []string {
	updated := "UPDATED  " + time.Now().UTC().Format("15:04:05Z")
	if a.Failure != "" {
		return []string{"ACCOUNT  unavailable", updated}
	}
	market := "closed"
	if a.Status.MarketOpen {
		market = "open"
	}
	return []string{
		"EQUITY   " + usd(a.Status.Equity),
		"CASH     " + usd(a.Status.Cash),
		fmt.Sprintf("HOLDING  %d", len(a.Status.Positions)),
		"MARKET   " + market,
		"MODE     paper",
		updated,
	}
}

// liveFeedLines reports which live sources the service collects.
func liveFeedLines(ctx context.Context, base string) ([]string, error) {
	var report domain.OperationsSnapshot
	if err := request(ctx, base, "/v1/operations", nil, &report); err != nil {
		return nil, err
	}
	lines := []string{"", "LIVE DATA"}
	for _, feed := range []struct{ name, capability string }{
		{"Daily stock bars", "daily_bars"},
		{"Bluesky posts", "social_bluesky_intake"},
		{"SEC filings", "sec_copy_intake"},
	} {
		c := report.Readiness.Capabilities[feed.capability]
		state := c.Status
		switch {
		case c.Ready:
			state = "current"
		case c.Status == "not_configured" || c.Status == "":
			state = "off"
		case c.Code != "":
			state += " (" + strings.ReplaceAll(c.Code, "_", " ") + ")"
		}
		lines = append(lines, fmt.Sprintf("  %-18s%s", feed.name, state))
	}
	return lines, nil
}

func dayChange(s alpaca.PaperAccountStatus) string {
	now, ok := new(big.Rat).SetString(s.Equity)
	before, okBefore := new(big.Rat).SetString(s.LastEquity)
	if !ok || !okBefore {
		return ""
	}
	change := new(big.Rat).Sub(now, before).FloatString(9)
	if !strings.HasPrefix(change, "-") {
		return "  (+" + usd(change) + " since the last close)"
	}
	return "  (" + usd(change) + " since the last close)"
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
