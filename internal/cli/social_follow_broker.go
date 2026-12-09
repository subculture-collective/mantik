package cli

import (
	"errors"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/cappedbook"
)

type followPaperFlags struct{ journal, credentials, account string }

// followExitFlags configures the automatic follow-exit worker. All fields
// are required together with the follow paper flags when automatic exits
// are enabled; with none set, exits stay manual via the placement route.
type followExitFlags struct {
	automatic  bool
	quotesFile string
	fee        string
}

// openFollowBroker builds the paper broker used only to place retained
// follow execution intents. All three flags are required together; with
// none set, placement stays unavailable and nothing can be posted.
func openFollowBroker(f followPaperFlags) (cappedbook.Broker, *alpaca.Journal, error) {
	if f == (followPaperFlags{}) {
		return nil, nil, nil
	}
	if f.journal == "" || f.credentials == "" || f.account == "" {
		return nil, nil, errors.New("follow paper placement requires follow-paper-journal, follow-paper-credentials-file and follow-paper-account-id together")
	}
	var creds alpaca.PaperCredentials
	if err := readPaperJSON(f.credentials, &creds, true); err != nil {
		return nil, nil, err
	}
	journal, err := alpaca.OpenJournal(f.journal)
	if err != nil {
		return nil, nil, err
	}
	broker, err := alpaca.NewPaperTrader(creds, f.account, journal)
	if err != nil {
		_ = journal.Close()
		return nil, nil, err
	}
	return broker, journal, nil
}
