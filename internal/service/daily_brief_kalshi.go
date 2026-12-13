package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// BriefKalshi is the brief's Kalshi part. It is read from stored records only
// and stays apart from the stock book: it feeds no portfolio total, return or
// SPY comparison, and it carries no model narrative.
type BriefKalshi struct {
	BookID      string
	Version     int64
	Paused      bool
	ObservedAt  time.Time
	DayStart    time.Time
	Unavailable string `json:",omitempty"`
	Sleeves     []BriefKalshiSleeve
	// Calibration is one report per weather model version, never pooled.
	Calibration            []BriefKalshiCalibration
	CalibrationUnavailable string `json:",omitempty"`
}

// BriefKalshiSleeve is one sleeve on the brief's New York day.
type BriefKalshiSleeve struct {
	ID, Label, Credit                     string
	CapitalMicros, CashMicros, FeesMicros int64
	ReservedMicros                        int64
	DayFills                              int
	DayContracts, DayFeesMicros           int64
	DaySettled                            []string
	DayRealizedMicros                     int64
	OpenPositions                         map[string]int64
}

// BriefKalshiCalibration counts settled markets per probability bucket toward
// the maker policy's minimum.
type BriefKalshiCalibration struct {
	ModelVersion             string
	Predictions, Settled     int
	Pending, NeededPerBucket int
	BucketSettled            []int
}

// KalshiBriefStore is what the brief reads: the paper book log and the weather
// history behind calibration.
type KalshiBriefStore interface {
	kalshi.PaperBookStore
	kalshi.WeatherHistory
}

// BuildBriefKalshi reads one paper book and the calibration as of at. A
// missing book is reported in the part, not as an error.
func BuildBriefKalshi(ctx context.Context, store KalshiBriefStore, book string, at time.Time) *BriefKalshi {
	out := &BriefKalshi{BookID: book, ObservedAt: at, Sleeves: []BriefKalshiSleeve{}}
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		loc = time.UTC
	}
	n := at.In(loc)
	out.DayStart = time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc).UTC()
	log, err := store.KalshiBookLog(ctx, book)
	switch {
	case errors.Is(err, storage.ErrKalshiBookNotFound):
		out.Unavailable = "kalshi_book_not_found"
		return out
	case err != nil:
		out.Unavailable = "kalshi_book_unavailable"
		return out
	}
	for _, c := range log.Commands {
		if c.At.After(at) {
			out.Unavailable = "kalshi_book_newer_than_brief_clock"
			return out
		}
	}
	paper, err := kalshi.LoadPaperBook(log)
	if err != nil {
		out.Unavailable = "kalshi_book_replay_failed"
		return out
	}
	report := paper.Report()
	out.Version, out.Paused = report.Version, report.Paused
	settled := map[string][]string{}
	for _, c := range log.Commands {
		if c.Kind != storage.KalshiBookSettlement || c.At.Before(out.DayStart) {
			continue
		}
		var p struct {
			MarketTicker string `json:"market_ticker"`
		}
		if json.Unmarshal(c.Payload, &p) == nil && p.MarketTicker != "" {
			settled[c.Sleeve] = append(settled[c.Sleeve], p.MarketTicker)
		}
	}
	for _, s := range report.Sleeves {
		row := BriefKalshiSleeve{ID: s.ID, Label: s.Label, Credit: s.Credit, CapitalMicros: s.CapitalMicros, CashMicros: s.Report.CashMicros, FeesMicros: s.Report.FeesMicros, ReservedMicros: s.Report.ReservedMicros, DaySettled: settled[s.ID], OpenPositions: map[string]int64{}}
		slices.Sort(row.DaySettled)
		for _, f := range s.Report.Fills {
			if !f.At.Before(out.DayStart) {
				row.DayFills++
				row.DayContracts += f.Contracts
				row.DayFeesMicros += f.FeeMicros
			}
		}
		for k, v := range s.Report.Positions {
			if v != 0 {
				row.OpenPositions[k] = v
			}
		}
		if row.DayRealizedMicros, err = paper.SleeveRealized(s.ID, out.DayStart); err != nil {
			out.Unavailable = "kalshi_book_replay_failed"
			return out
		}
		out.Sleeves = append(out.Sleeves, row)
	}
	need := kalshi.DefaultMakerPolicy().MinimumBucketSettled
	for _, version := range []string{kalshi.WeatherModelVersion, kalshi.WeatherModelVersionV2} {
		c, err := kalshi.CalibrateWeather(ctx, store, version, at)
		if err != nil {
			out.Calibration, out.CalibrationUnavailable = nil, "kalshi_calibration_unavailable"
			break
		}
		row := BriefKalshiCalibration{ModelVersion: version, Predictions: c.Predictions, Settled: c.Settled, Pending: c.Pending, NeededPerBucket: need}
		for _, b := range c.Buckets {
			row.BucketSettled = append(row.BucketSettled, b.Count)
		}
		out.Calibration = append(out.Calibration, row)
	}
	return out
}

func microsText(v int64) string {
	sign := ""
	if v < 0 {
		sign, v = "-", -v
	}
	return fmt.Sprintf("%s%d.%06d", sign, v/1000000, v%1000000)
}

// renderBriefKalshi writes the Kalshi part. It prints nothing when the service
// has no Kalshi book configured.
func renderBriefKalshi(w io.Writer, k *BriefKalshi) error {
	if k == nil {
		return nil
	}
	if k.Unavailable != "" {
		_, e := fmt.Fprintf(w, "Kalshi paper book %s: unavailable (%s)\n", k.BookID, k.Unavailable)
		return e
	}
	if _, e := fmt.Fprintf(w, "Kalshi paper book %s (apart from the stock book and SPY; notional, unqualified): journal %d, paused %t; day from %s\n", k.BookID, k.Version, k.Paused, k.DayStart.Format(time.RFC3339)); e != nil {
		return e
	}
	for _, s := range k.Sleeves {
		if _, e := fmt.Fprintf(w, "  Kalshi sleeve %s (%s; %s): capital USD %s; cash USD %s; fees USD %s; day: %d fills (%d contracts, fees USD %s), settled %v, realized after fees USD %s; open %v; resting reserve USD %s\n", s.ID, s.Label, s.Credit, microsText(s.CapitalMicros), microsText(s.CashMicros), microsText(s.FeesMicros), s.DayFills, s.DayContracts, microsText(s.DayFeesMicros), s.DaySettled, microsText(s.DayRealizedMicros), s.OpenPositions, microsText(s.ReservedMicros)); e != nil {
			return e
		}
	}
	if k.CalibrationUnavailable != "" {
		_, e := fmt.Fprintf(w, "  Kalshi calibration: unavailable (%s)\n", k.CalibrationUnavailable)
		return e
	}
	for _, c := range k.Calibration {
		if _, e := fmt.Fprintf(w, "  Kalshi calibration %s: %d settled, %d pending; settled per tenth-wide bucket (%d needed each) %v\n", c.ModelVersion, c.Settled, c.Pending, c.NeededPerBucket, c.BucketSettled); e != nil {
			return e
		}
	}
	return nil
}
