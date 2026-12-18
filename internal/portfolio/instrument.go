package portfolio

import (
	"errors"
	"strings"
)

// MarshalText gives instrument limits stable JSON map keys for review replay.
func (i Instrument) MarshalText() ([]byte, error) {
	if i.Venue != Stocks && i.Venue != Kalshi || !named(i.Symbol) {
		return nil, errors.New("invalid portfolio instrument")
	}
	return []byte(string(i.Venue) + "/" + i.Symbol), nil
}

func (i *Instrument) UnmarshalText(raw []byte) error {
	venue, symbol, _ := strings.Cut(string(raw), "/")
	*i = Instrument{Venue(venue), symbol}
	_, err := i.MarshalText()
	return err
}
