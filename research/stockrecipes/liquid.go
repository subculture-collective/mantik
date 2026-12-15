package main

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
)

const liquidSchema = "liquid-common-stock-v2"

// Keep the exact directory bytes. Reclassify on every replay.
type directories struct {
	Nasdaq     string    `json:"nasdaqlisted"`
	Other      string    `json:"otherlisted"`
	ObservedAt time.Time `json:"observed_at"`
}

var commonLabel = regexp.MustCompile(`(?i)\bcommon (stock|shares?)\b`)
var otherLabel = regexp.MustCompile(`(?i)\b(preferred|units?|warrants?|rights?|funds?|notes?|depositary|depository|etfs?|etns?)\b`)

func (d directories) classes(session string, at time.Time) (map[string]string, error) {
	if d.ObservedAt.IsZero() || d.ObservedAt.After(at) {
		return nil, errors.New("directory unavailable at scan")
	}
	classes := map[string]string{}
	for _, file := range []struct {
		data, key string
		etf, test int
	}{{d.Nasdaq, "Symbol", 6, 3}, {d.Other, "ACT Symbol", 4, 6}} {
		r := csv.NewReader(strings.NewReader(file.data))
		r.Comma = '|'
		// The other-listed footer can have one field fewer than its header.
		r.FieldsPerRecord = -1
		h, err := r.Read()
		if err != nil || len(h) < 7 || h[0] != file.key || h[1] != "Security Name" || h[file.etf] != "ETF" || h[file.test] != "Test Issue" {
			return nil, errors.New("unexpected directory header")
		}
		for {
			row, err := r.Read()
			if err != nil {
				return nil, fmt.Errorf("incomplete %s directory: %w", file.key, err)
			}
			if stamp, ok := strings.CutPrefix(row[0], "File Creation Time: "); ok {
				created, e := time.ParseInLocation("0102200615:04", stamp, exchangecalendar.NewYork(at).Location())
				if e != nil || created.After(d.ObservedAt) || created.Format(time.DateOnly) != session {
					return nil, errors.New("wrong directory vintage")
				}
				if _, e = r.Read(); e != io.EOF {
					return nil, errors.New("trailing directory entries")
				}
				break
			}
			if len(row) != len(h) || row[0] == "" {
				return nil, errors.New("malformed directory entry")
			}
			kind := "unclassified"
			switch {
			case classes[row[0]] != "":
				kind = "ambiguous"
			case row[file.test] != "N":
				kind = "test or unknown issue"
			case row[file.etf] == "Y":
				kind = "fund"
			case otherLabel.MatchString(row[1]):
				kind = "excluded security label"
			case row[file.etf] == "N" && commonLabel.MatchString(row[1]):
				kind = "common_stock"
			}
			classes[row[0]] = kind
		}
	}
	return classes, nil
}

type coverage struct{ listed, matched, eligible, complete int }

func (c coverage) check() error {
	if c.listed < 10000 || 10*c.matched < 9*c.listed || c.eligible == 0 || 4*c.complete < 3*c.eligible {
		return fmt.Errorf("insufficient coverage: %d listed, %d directory matches, %d complete of %d eligible", c.listed, c.matched, c.complete, c.eligible)
	}
	return nil
}

func (c *coverage) classify(classes map[string]string, a candidate, row *basketRow) {
	c.listed++
	row.Kind = classes[a.Symbol]
	if row.Kind != "" {
		c.matched++
	} else {
		row.Kind = "no directory match"
	}
	row.Eligible = new(row.Kind == "common_stock" && *a.Fractionable)
	switch {
	case row.Kind != "common_stock":
		row.Exclusion = row.Kind
	case !*a.Fractionable:
		row.Exclusion = "not fractionable"
	default:
		c.eligible++
		if a.Unsupported != "" {
			row.Exclusion = "unsupported action: " + a.Unsupported
		}
	}
}
