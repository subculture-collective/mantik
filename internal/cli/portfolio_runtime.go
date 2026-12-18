package cli

import (
	"errors"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

// Keep the operating schedule, evidence and permission in separate files.
// A missing grant at startup or during a review pauses only new exposure.
type portfolioConfig struct {
	service.PortfolioSchedule
	InboxFile, GrantFile, CredentialsFile, Journal string
	StandingFile, BrokerControlsFile               string
}

func openPortfolioRuntime(path string) (*service.PortfolioRuntime, *alpaca.Journal, error) {
	if path == "" {
		return nil, nil, nil
	}
	var c portfolioConfig
	c.Binding.Budget.ReserveMicros = -1
	c.Binding.Budget.StockLimitMicros = -1
	c.Binding.Budget.KalshiLimitMicros = -1
	if err := readPaperJSON(path, &c, true); err != nil {
		return nil, nil, err
	}
	if c.StandingFile != "" && (c.GrantFile != "" || c.StandingFile == c.InboxFile || c.StandingFile == path || c.StandingFile == c.CredentialsFile) {
		return nil, nil, errors.New("standing approval requires a separate private file and no manual grant")
	}
	if path := c.BrokerControlsFile; path != "" && (c.Managed == nil || c.StandingFile == "" || path == c.StandingFile || path == c.CredentialsFile || path == c.InboxFile) {
		return nil, nil, errors.New("broker controls require a separate private source and managed schedule")
	}
	var inbox func() (service.PortfolioInbox, error)
	if c.InboxFile != "" {
		inbox = func() (service.PortfolioInbox, error) {
			var in service.PortfolioInbox
			err := readPaperJSON(c.InboxFile, &in, true)
			return in, err
		}
	}
	var grant func() (service.PortfolioGrant, error)
	if c.GrantFile != "" {
		if c.GrantFile == c.InboxFile || c.GrantFile == path {
			return nil, nil, errors.New("separate portfolio grant required")
		}
		grant = func() (service.PortfolioGrant, error) {
			var g service.PortfolioGrant
			err := readPaperJSON(c.GrantFile, &g, true)
			return g, err
		}
	}
	var trader *alpaca.PaperTrader
	var journal *alpaca.Journal
	if c.Journal != "" || c.CredentialsFile != "" {
		if !c.Protect || c.Journal == "" || c.CredentialsFile == "" {
			return nil, nil, errors.New("portfolio stock protection needs both a journal and paper credentials")
		}
		broker, j, err := openFollowBroker(followPaperFlags{journal: c.Journal, credentials: c.CredentialsFile, account: c.Binding.BrokerAccountID})
		if err != nil {
			return nil, nil, err
		}
		trader, journal = broker.(*alpaca.PaperTrader), j
	}
	var runtime *service.PortfolioRuntime
	var err error
	if c.StandingFile != "" {
		runtime, err = service.NewStandingPortfolioRuntime(c.PortfolioSchedule, trader, inbox, func() (service.StandingPolicy, error) {
			var policy service.StandingPolicy
			err := readPaperJSON(c.StandingFile, &policy, true)
			return policy, err
		})
	} else {
		runtime, err = service.NewPortfolioRuntime(c.PortfolioSchedule, trader, inbox, grant)
	}
	if err == nil && c.BrokerControlsFile != "" {
		runtime.SetBrokerControls(func() (service.BrokerControls, error) {
			var controls service.BrokerControls
			err := readPaperJSON(c.BrokerControlsFile, &controls, true)
			return controls, err
		})
	}
	if err != nil && journal != nil {
		return nil, nil, errors.Join(err, journal.Close())
	}
	return runtime, journal, err
}
