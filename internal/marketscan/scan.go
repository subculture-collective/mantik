// Package marketscan ranks the liquid US stocks after a trading session: by
// the session's move, its volume against the usual volume, the opening gap,
// and new 52-week highs and lows. A scan only feeds research. It holds no
// strategy, order, size or allocation, and it is not evidence that any stock
// will move again.
package marketscan

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// Version names the ranking rules and the record's shape.
	Version = "market-scan-v1"
	// DefaultListLength is the rows kept in each ranked list.
	DefaultListLength = 25
	// MaxListLength bounds each ranked list.
	MaxListLength = 100
	// VolumeSessions is the sessions before the scanned one whose mean volume
	// is the stock's usual volume.
	VolumeSessions = 20
	// YearSessions is the sessions, the scanned one included, that a 52-week
	// high or low compares. A stock with fewer has no 52-week figure.
	YearSessions = 252
)

var (
	ErrInvalid = errors.New("invalid market scan")
	dateText   = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	symbolText = regexp.MustCompile(`^[A-Z][A-Z0-9.]{0,15}$`)
	assetText  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:._-]{0,63}$`)
)

// Config is the liquidity screen and the length of each ranked list. The
// screen's fields mean what they mean for the stock-universe screen.
type Config struct {
	MinPrice               string `json:"min_price"`
	MinAverageDollarVolume string `json:"min_average_dollar_volume"`
	Sessions               int    `json:"sessions"`
	MaxAgeDays             int    `json:"max_age_days"`
	ListLength             int    `json:"list_length"`
}

// DefaultConfig is the stock-universe default screen ($5 and $1 million of
// average daily trading over 20 sessions) with 25 rows a list.
func DefaultConfig() Config {
	return Config{MinPrice: "5", MinAverageDollarVolume: "1000000", Sessions: 20, MaxAgeDays: 7, ListLength: DefaultListLength}
}

// Validate checks the list length and that the screen's numbers parse. The
// screen itself checks its own bounds.
func (c Config) Validate() error {
	price, pok := new(big.Rat).SetString(c.MinPrice)
	volume, vok := new(big.Rat).SetString(c.MinAverageDollarVolume)
	if !pok || !vok || price.Sign() <= 0 || volume.Sign() < 0 || c.Sessions < 1 || c.Sessions > 252 || c.MaxAgeDays < 1 || c.MaxAgeDays > 366 || c.ListLength < 1 || c.ListLength > MaxListLength {
		return fmt.Errorf("%w: a screen needs a positive price, a dollar volume, 1–252 sessions, 1–366 age days and 1–%d rows a list", ErrInvalid, MaxListLength)
	}
	return nil
}

// Bar is one stored raw daily bar, prices as exact decimal text.
type Bar struct {
	Date   string
	Symbol string
	Open   string
	High   string
	Low    string
	Close  string
	Volume int64
}

// Row is one ranked stock and the figures that ranked it. Prices are the raw
// bars' exact text. A figure whose window holds a share-basis action (a
// split, reverse split, unit split, stock dividend or spin-off) is left out,
// and ShareActions lists those ex-dates.
type Row struct {
	AssetID       string   `json:"asset_id"`
	Symbol        string   `json:"symbol"`
	Open          string   `json:"open"`
	Close         string   `json:"close"`
	PreviousClose string   `json:"previous_close"`
	MovePercent   float64  `json:"move_percent"`
	GapPercent    float64  `json:"gap_percent"`
	Volume        int64    `json:"volume"`
	AverageVolume *float64 `json:"average_volume,omitempty"`
	VolumeRatio   *float64 `json:"volume_ratio,omitempty"`
	YearHigh      string   `json:"year_high,omitempty"`
	YearLow       string   `json:"year_low,omitempty"`
	NewHigh       bool     `json:"new_high"`
	NewLow        bool     `json:"new_low"`
	ShareActions  []string `json:"share_actions,omitempty"`
	Reason        string   `json:"reason"`
}

// Question is what research asks about the row.
func (r Row) Question() string { return r.Reason + " What explains that?" }

// Counts says how the market narrowed to the ranked stocks, and what the
// scan's fetch did.
type Counts struct {
	// Listed is the active, tradable US stocks and ETFs on a listed exchange
	// (not OTC) in the asset reference, with a symbol the bar store accepts.
	Listed int `json:"listed"`
	// Priced have a bar for the session.
	Priced int `json:"priced"`
	// Liquid passed the screen.
	Liquid int `json:"liquid"`
	// Ranked are the liquid stocks with a bar for the session, a previous
	// close and no share-basis action between the two.
	Ranked int `json:"ranked"`
	// ShareActions are the liquid stocks with a share-basis action in the
	// window of at least one figure.
	ShareActions int `json:"share_actions"`
	NewHighs     int `json:"new_highs"`
	NewLows      int `json:"new_lows"`
	// Requests are the provider responses the scan used: asset lists,
	// share-basis action pages and bar pages.
	Requests      int `json:"requests"`
	BarsInserted  int `json:"bars_inserted"`
	BarsCorrected int `json:"bars_corrected"`
	BarsUnchanged int `json:"bars_unchanged"`
}

// Scan is the record of one session's scan. Picks interleaves the lists, so
// research sees the top of each.
type Scan struct {
	Version             string    `json:"version"`
	SessionDate         string    `json:"session_date"`
	ObservedAt          time.Time `json:"observed_at"`
	ReferenceObservedAt time.Time `json:"reference_observed_at"`
	Config              Config    `json:"config"`
	Counts              Counts    `json:"counts"`
	Picks               []Row     `json:"picks"`
	Movers              []Row     `json:"movers"`
	Volume              []Row     `json:"volume"`
	Gaps                []Row     `json:"gaps"`
	NewHighs            []Row     `json:"new_highs"`
	NewLows             []Row     `json:"new_lows"`
}

// Summary is a scan without its lists.
type Summary struct {
	SessionDate string    `json:"session_date"`
	ObservedAt  time.Time `json:"observed_at"`
	Counts      Counts    `json:"counts"`
}

// Summary drops the lists.
func (s Scan) Summary() Summary {
	return Summary{SessionDate: s.SessionDate, ObservedAt: s.ObservedAt, Counts: s.Counts}
}

// Lists names each ranked list, in the order picks take from them.
func (s Scan) Lists() [][]Row { return [][]Row{s.Movers, s.Volume, s.Gaps, s.NewHighs, s.NewLows} }

// Validate checks what the store relies on: the session date, the clocks,
// the configuration and well-formed, bounded lists.
func (s Scan) Validate() error {
	day, err := time.Parse(time.DateOnly, s.SessionDate)
	if s.Version != Version || err != nil || !dateText.MatchString(s.SessionDate) || day.Year() < 1993 || s.ObservedAt.IsZero() || s.ReferenceObservedAt.IsZero() {
		return fmt.Errorf("%w: a scan needs its version, session date and clocks", ErrInvalid)
	}
	if err := s.Config.Validate(); err != nil {
		return err
	}
	for _, list := range append(s.Lists(), s.Picks) {
		if len(list) > s.Config.ListLength {
			return fmt.Errorf("%w: a list is longer than the configured %d rows", ErrInvalid, s.Config.ListLength)
		}
		for _, r := range list {
			if !assetText.MatchString(r.AssetID) || !symbolText.MatchString(r.Symbol) || r.Reason == "" || !finite(r.MovePercent) || !finite(r.GapPercent) {
				return fmt.Errorf("%w: row %q", ErrInvalid, r.Symbol)
			}
		}
	}
	return nil
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// Outcome says why a stock was or was not ranked.
type Outcome int

const (
	// Ranked stocks have every figure their windows allow.
	Ranked Outcome = iota
	// NoSessionBar: the stock has no bar for the session.
	NoSessionBar
	// NoPreviousClose: the session is the stock's first stored bar.
	NoPreviousClose
	// ShareActionOnSession: a share-basis action took effect between the
	// previous close and the session, so its move would be the action's.
	ShareActionOnSession
)

// Analyze computes one stock's figures for a session from its raw bars in
// date order and the ex-dates of its share-basis actions. Bars after the
// session are ignored. A figure is left out when an ex-date falls after the
// first bar of its window and on or before the session: the window then
// mixes share bases, and a split would look like a move.
func Analyze(assetID string, bars []Bar, exDates []string, session string) (Row, Outcome, error) {
	n := 0
	for n < len(bars) && bars[n].Date <= session {
		if n > 0 && bars[n].Date <= bars[n-1].Date {
			return Row{}, 0, fmt.Errorf("%w: bars of %s are not in date order", ErrInvalid, assetID)
		}
		n++
	}
	bars = bars[:n]
	if n == 0 || bars[n-1].Date != session {
		return Row{}, NoSessionBar, nil
	}
	if n == 1 {
		return Row{}, NoPreviousClose, nil
	}
	cur, prev := bars[n-1], bars[n-2]
	splits := func(from string) bool {
		return slices.ContainsFunc(exDates, func(d string) bool { return d > from && d <= session })
	}
	if splits(prev.Date) {
		return Row{}, ShareActionOnSession, nil
	}
	values := make([][4]float64, n) // open, high, low, close
	for i, b := range bars {
		for j, text := range []string{b.Open, b.High, b.Low, b.Close} {
			v, err := strconv.ParseFloat(text, 64)
			if err != nil || !(v > 0) || !finite(v) {
				return Row{}, 0, fmt.Errorf("%w: %s bar %s has an invalid price", ErrInvalid, assetID, b.Date)
			}
			values[i][j] = v
		}
		if b.Volume < 0 {
			return Row{}, 0, fmt.Errorf("%w: %s bar %s has an invalid volume", ErrInvalid, assetID, b.Date)
		}
	}
	last, before := values[n-1], values[n-2]
	r := Row{AssetID: assetID, Symbol: cur.Symbol, Open: cur.Open, Close: cur.Close, PreviousClose: prev.Close, Volume: cur.Volume,
		MovePercent: round(100*(last[3]/before[3]-1), 4), GapPercent: round(100*(last[0]/before[3]-1), 4)}
	note := func(from string) {
		for _, d := range exDates {
			if d > from && d <= session && !slices.Contains(r.ShareActions, d) {
				r.ShareActions = append(r.ShareActions, d)
			}
		}
	}
	if n > VolumeSessions {
		window := bars[n-1-VolumeSessions : n-1]
		if splits(window[0].Date) {
			note(window[0].Date)
		} else {
			sum := 0.0
			for _, b := range window {
				sum += float64(b.Volume)
			}
			if mean := sum / VolumeSessions; mean > 0 {
				average, ratio := round(mean, 1), round(float64(cur.Volume)/mean, 4)
				r.AverageVolume, r.VolumeRatio = &average, &ratio
			}
		}
	}
	if n >= YearSessions {
		first := n - YearSessions
		if splits(bars[first].Date) {
			note(bars[first].Date)
		} else {
			hi, lo := first, first
			for i := first; i < n-1; i++ {
				if values[i][1] > values[hi][1] {
					hi = i
				}
				if values[i][2] < values[lo][2] {
					lo = i
				}
			}
			r.YearHigh, r.YearLow = bars[hi].High, bars[lo].Low
			r.NewHigh, r.NewLow = last[1] > values[hi][1], last[2] < values[lo][2]
		}
	}
	slices.Sort(r.ShareActions)
	r.Reason = reason(r)
	return r, Ranked, nil
}

func round(v float64, places int) float64 {
	scale := math.Pow(10, float64(places))
	return math.Round(v*scale) / scale
}

// reason says in plain words why the row is worth a look.
func reason(r Row) string {
	var b strings.Builder
	switch move := r.MovePercent; {
	case math.Abs(move) < 0.05:
		b.WriteString("It closed almost unchanged")
	case move > 0:
		fmt.Fprintf(&b, "It rose %.1f%%", move)
	default:
		fmt.Fprintf(&b, "It fell %.1f%%", -move)
	}
	if r.VolumeRatio != nil && *r.VolumeRatio >= 1.5 {
		fmt.Fprintf(&b, " on %.1f times its usual volume", *r.VolumeRatio)
	}
	b.WriteString(".")
	if gap := r.GapPercent; math.Abs(gap) >= 2 {
		side := "above"
		if gap < 0 {
			side = "below"
		}
		fmt.Fprintf(&b, " It opened %.1f%% %s the previous close.", math.Abs(gap), side)
	}
	if r.NewHigh {
		b.WriteString(" It reached a new 52-week high.")
	}
	if r.NewLow {
		b.WriteString(" It fell to a new 52-week low.")
	}
	return b.String()
}

// Rank fills the scan's lists from the ranked rows, length rows each:
//
//   - Movers: the largest moves, up or down.
//   - Volume: the highest volume against the usual volume.
//   - Gaps: the largest opening gaps, up or down.
//   - NewHighs: new 52-week highs, the largest rise first.
//   - NewLows: new 52-week lows, the largest fall first.
//
// Ties go to the symbol, then the asset ID. Picks then takes the first row of
// each list in turn, then the second, skipping repeats, up to length rows.
func Rank(rows []Row, length int) (movers, volume, gaps, highs, lows, picks []Row) {
	order := func(key func(Row) float64) func(a, b Row) int {
		return func(a, b Row) int {
			return cmp.Or(cmp.Compare(key(b), key(a)), cmp.Compare(a.Symbol, b.Symbol), cmp.Compare(a.AssetID, b.AssetID))
		}
	}
	list := func(keep func(Row) bool, key func(Row) float64) []Row {
		out := []Row{}
		for _, r := range rows {
			if keep(r) {
				out = append(out, r)
			}
		}
		slices.SortFunc(out, order(key))
		return out[:min(len(out), length)]
	}
	all := func(Row) bool { return true }
	movers = list(all, func(r Row) float64 { return math.Abs(r.MovePercent) })
	volume = list(func(r Row) bool { return r.VolumeRatio != nil }, func(r Row) float64 { return *r.VolumeRatio })
	gaps = list(all, func(r Row) float64 { return math.Abs(r.GapPercent) })
	highs = list(func(r Row) bool { return r.NewHigh }, func(r Row) float64 { return r.MovePercent })
	lows = list(func(r Row) bool { return r.NewLow }, func(r Row) float64 { return -r.MovePercent })
	picks = []Row{}
	seen := map[string]bool{}
	lists := [][]Row{movers, volume, gaps, highs, lows}
	for i := 0; len(picks) < length; i++ {
		more := false
		for _, l := range lists {
			if i >= len(l) {
				continue
			}
			more = true
			if r := l[i]; !seen[r.AssetID] && len(picks) < length {
				seen[r.AssetID] = true
				picks = append(picks, r)
			}
		}
		if !more {
			break
		}
	}
	return movers, volume, gaps, highs, lows, picks
}
