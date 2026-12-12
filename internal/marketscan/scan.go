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
	// Version names the ranking rules and the record's shape. v2 adds back
	// cash distributions, adjusts 52-week figures for them and screens
	// liquidity on the sessions before the scanned one.
	Version = "market-scan-v2"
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

// Distribution is one cash payment a share, in dollars: a cash dividend or a
// fund's capital-gain distribution. Amount is exact decimal text. Symbol is
// the ticker the provider's record names.
type Distribution struct {
	ExDate string `json:"ex_date"`
	Amount string `json:"amount"`
	Symbol string `json:"symbol"`
}

// Row is one ranked stock and the figures that ranked it. Open, Close and
// PreviousClose are the raw bars' exact text. A figure whose window holds a
// share-basis action (a split, reverse split, unit split, stock dividend or
// spin-off) is left out, and ShareActions lists those ex-dates. Cash
// distributions are accounted for instead: the move and gap add back what went
// ex on the session, the 52-week figures are on the session's price basis,
// and Distributions lists what was accounted for.
type Row struct {
	AssetID       string         `json:"asset_id"`
	Symbol        string         `json:"symbol"`
	Open          string         `json:"open"`
	Close         string         `json:"close"`
	PreviousClose string         `json:"previous_close"`
	MovePercent   float64        `json:"move_percent"`
	GapPercent    float64        `json:"gap_percent"`
	Volume        int64          `json:"volume"`
	AverageVolume *float64       `json:"average_volume,omitempty"`
	VolumeRatio   *float64       `json:"volume_ratio,omitempty"`
	YearHigh      string         `json:"year_high,omitempty"`
	YearLow       string         `json:"year_low,omitempty"`
	NewHigh       bool           `json:"new_high"`
	NewLow        bool           `json:"new_low"`
	ShareActions  []string       `json:"share_actions,omitempty"`
	Distributions []Distribution `json:"distributions,omitempty"`
	Reason        string         `json:"reason"`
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
	// Liquid passed the screen on the sessions before the scanned one.
	Liquid int `json:"liquid"`
	// Ranked are the liquid stocks with a bar for the session, a previous
	// close and no share-basis action between the two.
	Ranked int `json:"ranked"`
	// ShareActions are the liquid stocks with a share-basis action in the
	// window of at least one figure.
	ShareActions int `json:"share_actions"`
	// Distributions are the ranked stocks whose move and gap add back a cash
	// distribution that went ex on the session.
	Distributions int `json:"distributions"`
	NewHighs      int `json:"new_highs"`
	NewLows       int `json:"new_lows"`
	// Requests are the provider responses the scan used: asset lists,
	// share-basis action pages, distribution pages and bar pages.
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
// date order, the ex-dates of its share-basis actions and its cash
// distributions. Bars after the session are ignored.
//
// A share-basis figure is left out when an ex-date falls after the first bar
// of its window and on or before the session: the window then mixes share
// bases, and a split would look like a move.
//
// A distribution of D a share lowers the price by about D on its ex-date. The
// move and gap add back what went ex after the previous bar and on or before
// the session: (close + D) / previous close − 1 and (open + D) / previous
// close − 1. For the 52-week figures each earlier bar's high and low are
// multiplied by 1 − D / the close before the ex-date, for every distribution
// after that bar, so the window is on the session's price basis. A factor
// that is not positive leaves the 52-week figures out. A distribution applies
// only when its ticker is the stock's on the bar before or on its ex-date.
func Analyze(assetID string, bars []Bar, exDates []string, distributions []Distribution, session string) (Row, Outcome, error) {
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
	// paid[i] is the cash a share that went ex after bar i-1 and on or before
	// bar i, so bar i is the first on the lower price basis.
	paid := make([]float64, n)
	type applied struct {
		at int
		d  Distribution
	}
	used := []applied{}
	for _, d := range distributions {
		if d.ExDate <= bars[0].Date || d.ExDate > session {
			continue
		}
		i, _ := slices.BinarySearchFunc(bars, d.ExDate, func(b Bar, date string) int { return cmp.Compare(b.Date, date) })
		if d.Symbol != "" && d.Symbol != bars[i-1].Symbol && d.Symbol != bars[i].Symbol {
			continue
		}
		amount, err := strconv.ParseFloat(d.Amount, 64)
		if err != nil || !(amount > 0) || !finite(amount) {
			return Row{}, 0, fmt.Errorf("%w: %s distribution on %s has an invalid amount", ErrInvalid, assetID, d.ExDate)
		}
		paid[i] += amount
		used = append(used, applied{i, d})
	}
	last, before, cash := values[n-1], values[n-2], paid[n-1]
	r := Row{AssetID: assetID, Symbol: cur.Symbol, Open: cur.Open, Close: cur.Close, PreviousClose: prev.Close, Volume: cur.Volume,
		MovePercent: round(100*((last[3]+cash)/before[3]-1), 4), GapPercent: round(100*((last[0]+cash)/before[3]-1), 4)}
	note := func(from string) {
		for _, d := range exDates {
			if d > from && d <= session && !slices.Contains(r.ShareActions, d) {
				r.ShareActions = append(r.ShareActions, d)
			}
		}
	}
	listed := n - 1 // distributions from this bar on are listed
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
			listed = first + 1
			// factor[i] brings bar i to the session's price basis.
			factor, ok := make([]float64, n), true
			factor[n-1] = 1
			for i := n - 2; i >= first; i-- {
				factor[i] = factor[i+1]
				if paid[i+1] > 0 {
					factor[i] *= 1 - paid[i+1]/values[i][3]
				}
				ok = ok && factor[i] > 0
			}
			if ok {
				hi, lo := first, first
				for i := first; i < n-1; i++ {
					if values[i][1]*factor[i] > values[hi][1]*factor[hi] {
						hi = i
					}
					if values[i][2]*factor[i] < values[lo][2]*factor[lo] {
						lo = i
					}
				}
				level := func(i, j int) string {
					if factor[i] == 1 {
						return []string{bars[i].High, bars[i].Low}[j-1]
					}
					return strconv.FormatFloat(round(values[i][j]*factor[i], 4), 'f', -1, 64)
				}
				r.YearHigh, r.YearLow = level(hi, 1), level(lo, 2)
				r.NewHigh, r.NewLow = last[1] > values[hi][1]*factor[hi], last[2] < values[lo][2]*factor[lo]
			}
		}
	}
	for _, u := range used {
		if u.at >= listed {
			r.Distributions = append(r.Distributions, u.d)
		}
	}
	slices.SortFunc(r.Distributions, func(a, b Distribution) int {
		return cmp.Or(cmp.Compare(a.ExDate, b.ExDate), cmp.Compare(a.Symbol, b.Symbol), cmp.Compare(a.Amount, b.Amount))
	})
	slices.Sort(r.ShareActions)
	r.Reason = reason(r, cash)
	return r, Ranked, nil
}

func round(v float64, places int) float64 {
	scale := math.Pow(10, float64(places))
	return math.Round(v*scale) / scale
}

// reason says in plain words why the row is worth a look. cash is what went
// ex on the session.
func reason(r Row, cash float64) string {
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
	if cash > 0 {
		fmt.Fprintf(&b, " A cash distribution of $%s a share went ex on the session; the move and gap add it back.", strconv.FormatFloat(round(cash, 6), 'f', -1, 64))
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
// Ties go to the symbol, then the asset ID. Picks then takes, in turn, each
// list's next row not already picked, up to length rows. A stock that leads
// several lists, as a large move usually leads the movers, gaps and new highs
// or lows, takes one pick, and those lists still give their next rows: a list
// of distinct volume spikes on flat prices gets one pick a round, not half of
// them.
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
	next := make([]int, len(lists))
	for more := true; more && len(picks) < length; {
		more = false
		for l, list := range lists {
			for next[l] < len(list) && seen[list[next[l]].AssetID] {
				next[l]++
			}
			if next[l] == len(list) || len(picks) == length {
				continue
			}
			more = true
			seen[list[next[l]].AssetID] = true
			picks = append(picks, list[next[l]])
		}
	}
	return movers, volume, gaps, highs, lows, picks
}
