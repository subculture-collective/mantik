package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

const (
	basketSize      = 20
	historySessions = 253 // 231-session return, lagged 21 sessions, needs 253 closes
	basketSchema    = "mantik-stock-basket-v1"
	treatment       = "Liquidity uses raw close times raw volume. Adjusted history back-adjusts prices for splits and cash dividends and volume for splits only."
)

type source struct {
	ID         string    `json:"id"`
	ObservedAt time.Time `json:"observed_at"`
	From       string    `json:"from,omitempty"`
	Through    string    `json:"through,omitempty"`
}

type candidate struct {
	Fractionable *bool                        `json:"fractionable,omitempty"`
	Unsupported  string                       `json:"unsupported,omitempty"`
	AssetID      string                       `json:"asset_id"`
	Symbol       string                       `json:"symbol"`
	Kind         string                       `json:"kind"`
	Eligible     *bool                        `json:"eligible"`
	ListedFrom   string                       `json:"listed_from,omitempty"`
	DelistedOn   string                       `json:"delisted_on,omitempty"`
	Bars         []storage.DailyBar           `json:"bars"`
	Actions      []marketdata.CorporateAction `json:"actions"`
}

type basketInput struct {
	Protocol    string          `json:"protocol,omitempty"`
	Directories *directories    `json:"directories,omitempty"`
	ScanID      string          `json:"scan_id"`
	Scan        marketscan.Scan `json:"scan"`
	Reference   source          `json:"reference"`
	Bars        source          `json:"bars"`
	Actions     source          `json:"actions"`
	Candidates  []candidate     `json:"candidates"`
}

type basketRow struct {
	AssetID      string                       `json:"asset_id"`
	Symbol       string                       `json:"symbol"`
	Kind         string                       `json:"kind"`
	Eligible     *bool                        `json:"eligible"`
	ListedFrom   string                       `json:"listed_from,omitempty"`
	DelistedOn   string                       `json:"delisted_on,omitempty"`
	Exclusion    string                       `json:"exclusion,omitempty"`
	DollarVolume string                       `json:"average_dollar_volume,omitempty"`
	BarsDigest   string                       `json:"bars_sha256,omitempty"`
	Actions      []marketdata.CorporateAction `json:"applied_actions,omitempty"`
}

type basketReceipt struct {
	DirectoryDigest string      `json:"directories_sha256,omitempty"`
	Schema          string      `json:"schema"`
	ScanID          string      `json:"scan_id"`
	ScanDigest      string      `json:"scan_sha256"`
	Session         string      `json:"session"`
	ObservedAt      time.Time   `json:"scan_observed_at"`
	Reference       source      `json:"reference"`
	Bars            source      `json:"bars"`
	Actions         source      `json:"actions"`
	HistoryFrom     string      `json:"history_from"`
	LiquidityFrom   string      `json:"liquidity_from"`
	Survivorship    string      `json:"survivorship"`
	RevisionPolicy  string      `json:"revision_policy"`
	Treatment       string      `json:"treatment"`
	Universe        []basketRow `json:"universe"`
	Selected        []string    `json:"selected"`
	Submission      string      `json:"submission"`
}

type frozenBasket struct {
	Receipt basketReceipt `json:"receipt"`
	Digest  string        `json:"sha256"`
}

func digest(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func datesThrough(session string, at time.Time) ([]string, error) {
	day, err := time.Parse(time.DateOnly, session)
	local := exchangecalendar.NewYork(at)
	today := local.Format(time.DateOnly)
	cal := exchangecalendar.At(at)
	if err != nil || !cal.Session(day) || today < session || today == session && local.Hour() < 16 {
		return nil, fmt.Errorf("scan must identify a completed exchange session")
	}
	dates := make([]string, historySessions)
	for i := len(dates) - 1; i >= 0; i-- {
		dates[i] = day.Format(time.DateOnly)
		if i > 0 {
			var ok bool
			day, ok = cal.Previous(day)
			if !ok {
				return nil, fmt.Errorf("exchange calendar lacks %d sessions", historySessions)
			}
		}
	}
	return dates, nil
}

func freeze(in basketInput) (frozenBasket, error) {
	if err := in.Scan.Validate(); err != nil {
		return frozenBasket{}, err
	}
	at := in.Scan.ObservedAt.UTC()
	if in.ScanID == "" || !in.Reference.ObservedAt.Equal(in.Scan.ReferenceObservedAt) {
		return frozenBasket{}, fmt.Errorf("scan identity and its original reference snapshot are required")
	}
	for _, s := range []source{in.Reference, in.Bars, in.Actions} {
		if s.ID == "" || s.ObservedAt.IsZero() || s.ObservedAt.After(at) {
			return frozenBasket{}, fmt.Errorf("reference, bars and actions require identified source coverage at the scan clock")
		}
	}
	dates, err := datesThrough(in.Scan.SessionDate, at)
	if err != nil {
		return frozenBasket{}, err
	}
	for _, s := range []source{in.Bars, in.Actions} {
		_, fromErr := time.Parse(time.DateOnly, s.From)
		_, throughErr := time.Parse(time.DateOnly, s.Through)
		if fromErr != nil || throughErr != nil || s.From > dates[0] || s.Through < in.Scan.SessionDate {
			return frozenBasket{}, fmt.Errorf("source %q lacks coverage of %s through %s", s.ID, dates[0], in.Scan.SessionDate)
		}
	}
	scanDigest, err := digest(in.Scan)
	if err != nil {
		return frozenBasket{}, err
	}
	r := basketReceipt{
		Schema: basketSchema, ScanID: in.ScanID, ScanDigest: scanDigest, Session: in.Scan.SessionDate, ObservedAt: at,
		Reference: in.Reference, Bars: in.Bars, Actions: in.Actions, HistoryFrom: dates[0],
		LiquidityFrom:  dates[len(dates)-marketscan.VolumeSessions],
		Survivorship:   "Listed-roster snapshot at the scan; earlier delistings and names absent from that reference may be missing.",
		RevisionPolicy: "Use the original reference and only bar and action revisions available by their frozen source clocks.",
		Treatment:      treatment,
	}
	r.Reference.ObservedAt = r.Reference.ObservedAt.UTC()
	r.Bars.ObservedAt = r.Bars.ObservedAt.UTC()
	r.Actions.ObservedAt = r.Actions.ObservedAt.UTC()
	var classes map[string]string
	var cov coverage
	if in.Protocol != "" || in.Directories != nil {
		if in.Protocol != liquidSchema || in.Directories == nil {
			return frozenBasket{}, fmt.Errorf("invalid selection protocol")
		}
		classes, err = in.Directories.classes(r.Session, at)
		if err != nil {
			return frozenBasket{}, err
		}
		r.Schema = liquidSchema
		r.DirectoryDigest, err = digest(in.Directories)
		if err != nil {
			return frozenBasket{}, err
		}
	}
	type rank struct {
		symbol string
		volume *big.Rat
	}
	var ranks []rank
	listed := make(map[string]string)
	seen := make(map[string]bool)
	for _, c := range in.Candidates {
		if c.AssetID == "" || c.Symbol == "" || seen[c.AssetID] {
			return frozenBasket{}, fmt.Errorf("invalid or repeated asset identity %q", c.AssetID)
		}
		seen[c.AssetID] = true
		if classes != nil && (c.Fractionable == nil || c.ListedFrom != "" || c.Kind != "" || c.Eligible != nil || c.DelistedOn != "") {
			return frozenBasket{}, fmt.Errorf("invalid v2 reference for %s", c.Symbol)
		}
		if classes == nil && (c.Fractionable != nil || c.Unsupported != "") {
			return frozenBasket{}, fmt.Errorf("missing v2 protocol for %s", c.Symbol)
		}
		row := basketRow{AssetID: c.AssetID, Symbol: c.Symbol, Kind: c.Kind, Eligible: c.Eligible, ListedFrom: c.ListedFrom, DelistedOn: c.DelistedOn}
		if c.DelistedOn != "" {
			if _, err := time.Parse(time.DateOnly, c.DelistedOn); err != nil {
				return frozenBasket{}, fmt.Errorf("%s has an invalid delisting date", c.AssetID)
			}
		}
		if c.DelistedOn != "" && c.DelistedOn <= r.Session {
			row.Exclusion = "delisted by scan session"
		} else {
			listed[c.AssetID] = c.Symbol
			// A later delisting must be absent from the frozen metadata.
			row.DelistedOn = ""
			if classes != nil {
				cov.classify(classes, c, &row)
				if row.Exclusion != "" {
					r.Universe = append(r.Universe, row)
					continue
				}
				c.Kind = row.Kind
				c.Eligible = row.Eligible
			}
			volume, err := measure(c, &row, dates, r.Bars.ObservedAt, r.Actions.ObservedAt, at, classes != nil)
			if err != nil {
				return frozenBasket{}, fmt.Errorf("%s: %w", c.AssetID, err)
			}
			if volume != nil {
				ranks = append(ranks, rank{c.Symbol, volume})
			}
		}
		r.Universe = append(r.Universe, row)
	}
	if classes != nil {
		cov.complete = len(ranks)
		if err := cov.check(); err != nil {
			return frozenBasket{}, err
		}
	}
	if len(listed) != in.Scan.Counts.Listed {
		return frozenBasket{}, fmt.Errorf("reference covers %d of %d listed assets", len(listed), in.Scan.Counts.Listed)
	}
	for _, list := range append(in.Scan.Lists(), in.Scan.Picks) {
		for _, row := range list {
			if listed[row.AssetID] != row.Symbol {
				return frozenBasket{}, fmt.Errorf("reference lacks scanned asset %s (%s)", row.AssetID, row.Symbol)
			}
		}
	}
	symbols := make(map[string]bool)
	for _, symbol := range listed {
		if symbols[symbol] {
			return frozenBasket{}, fmt.Errorf("ambiguous listed ticker %s", symbol)
		}
		symbols[symbol] = true
	}
	if len(ranks) < basketSize {
		return frozenBasket{}, fmt.Errorf("need %d covered eligible common stocks, found %d", basketSize, len(ranks))
	}
	slices.SortFunc(r.Universe, func(a, b basketRow) int { return cmp.Compare(a.AssetID, b.AssetID) })
	slices.SortFunc(ranks, func(a, b rank) int { return cmp.Or(b.volume.Cmp(a.volume), cmp.Compare(a.symbol, b.symbol)) })
	for _, pick := range ranks[:basketSize] {
		r.Selected = append(r.Selected, pick.symbol)
	}
	sub, err := submission(r.Selected, at)
	if err != nil {
		return frozenBasket{}, err
	}
	data, err := json.Marshal(sub)
	if err != nil {
		return frozenBasket{}, err
	}
	r.Submission = string(data) + "\n"
	hash, err := digest(r)
	return frozenBasket{Receipt: r, Digest: hash}, err
}

func measure(c candidate, row *basketRow, dates []string, barClock, actionClock, at time.Time, liquid bool) (*big.Rat, error) {
	switch c.Kind {
	case "fund", "other":
		row.Exclusion = c.Kind
		return nil, nil
	case "common_stock":
	default:
		return nil, fmt.Errorf("missing or unknown security classification")
	}
	if c.Eligible == nil {
		return nil, fmt.Errorf("missing eligibility at scan")
	}
	if !*c.Eligible {
		row.Exclusion = "ineligible at scan"
		return nil, nil
	}
	if !liquid {
		if _, err := time.Parse(time.DateOnly, c.ListedFrom); err != nil || c.ListedFrom > dates[len(dates)-1] {
			return nil, fmt.Errorf("missing or invalid listing date")
		}
	}
	if c.Bars == nil || c.Actions == nil {
		return nil, fmt.Errorf("missing bar or corporate-action coverage")
	}
	first, last := dates[0], dates[len(dates)-1]
	byDate := make(map[string]storage.DailyBar)
	type version struct {
		date     string
		revision int
	}
	seen := make(map[version]storage.DailyBar)
	for _, b := range c.Bars {
		if b.Date < first || b.Date > last || b.AvailableAt.After(barClock) {
			continue
		}
		if b.AssetID != c.AssetID || liquid && b.Symbol != c.Symbol || b.Revision < 1 || b.PublishedAt.IsZero() || b.ObservedAt.IsZero() ||
			b.AvailableAt.IsZero() || b.PublishedAt.After(b.AvailableAt) || b.ObservedAt.After(b.AvailableAt) || b.Volume < 0 {
			return nil, fmt.Errorf("invalid bar identity, clocks or volume on %s", b.Date)
		}
		b.PublishedAt, b.ObservedAt, b.AvailableAt = b.PublishedAt.UTC(), b.ObservedAt.UTC(), b.AvailableAt.UTC()
		key := version{b.Date, b.Revision}
		if prior, ok := seen[key]; ok && b != prior {
			return nil, fmt.Errorf("conflicting bar revisions on %s", b.Date)
		}
		seen[key] = b
		if b.Revision > byDate[b.Date].Revision {
			byDate[b.Date] = b
		}
	}
	var bars []storage.DailyBar
	for _, date := range dates {
		if date < c.ListedFrom {
			continue
		}
		b, ok := byDate[date]
		if !ok {
			if liquid {
				row.Exclusion = "missing session bar on " + date
				return nil, nil
			}
			return nil, fmt.Errorf("missing session bar on %s", date)
		}
		bars = append(bars, b)
	}
	actions, err := basketActions(c.Actions, last, actionClock)
	if err != nil {
		return nil, err
	}
	adjusted, err := marketdata.Adjust(c.AssetID, bars, actions, at)
	if err != nil {
		return nil, err
	}
	row.Actions = adjusted.Applied
	row.BarsDigest, err = digest(bars)
	if err != nil {
		return nil, err
	}
	if len(adjusted.Bars) < len(dates) {
		row.Exclusion = "insufficient adjusted history"
		return nil, nil
	}
	for _, b := range adjusted.Bars {
		close, ok := new(big.Rat).SetString(b.Close)
		if !ok || close.Sign() <= 0 {
			return nil, fmt.Errorf("invalid adjusted close on %s", b.Date)
		}
	}
	sum := new(big.Rat)
	for _, b := range bars[len(bars)-marketscan.VolumeSessions:] {
		close, _ := new(big.Rat).SetString(b.Close) // validated by Adjust
		sum.Add(sum, close.Mul(close, new(big.Rat).SetInt64(b.Volume)))
	}
	mean := sum.Quo(sum, big.NewRat(marketscan.VolumeSessions, 1))
	row.DollarVolume = mean.FloatString(12)
	return mean, nil
}

// Resolve revisions before filtering ex-dates so a postponement withdraws
// the earlier record, even when the new date is past the scan session.
func basketActions(input []marketdata.CorporateAction, session string, at time.Time) ([]marketdata.CorporateAction, error) {
	latest := make(map[string]marketdata.CorporateAction)
	type version struct {
		id    string
		known time.Time
	}
	seen := make(map[version]marketdata.CorporateAction)
	for _, a := range input {
		if a.KnownAt.After(at) {
			continue
		}
		a.KnownAt = a.KnownAt.UTC()
		if err := marketdata.CheckAction(a); err != nil {
			return nil, err
		}
		key := version{a.SourceID, a.KnownAt}
		if prior, ok := seen[key]; ok && a != prior {
			return nil, fmt.Errorf("conflicting corporate-action revisions for %s", a.SourceID)
		}
		seen[key] = a
		if a.KnownAt.After(latest[a.SourceID].KnownAt) {
			latest[a.SourceID] = a
		}
	}
	var actions []marketdata.CorporateAction
	for _, a := range latest {
		if a.ExDate <= session {
			actions = append(actions, a)
		}
	}
	return actions, nil
}
