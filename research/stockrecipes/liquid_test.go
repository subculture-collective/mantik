package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func liquidFixture(t *testing.T) basketInput {
	in := basketFixture(t)
	in.Protocol = liquidSchema
	d := &directories{ObservedAt: in.Scan.ObservedAt, Nasdaq: "Symbol|Security Name|Market Category|Test Issue|Financial Status|Round Lot Size|ETF|NextShares\n", Other: "ACT Symbol|Security Name|Exchange|CQS Symbol|ETF|Round Lot Size|Test Issue|NASDAQ Symbol\n"}
	in.Directories = d
	in.Candidates = in.Candidates[:22]
	var rows strings.Builder
	for i := range in.Candidates {
		c := &in.Candidates[i]
		c.Kind = ""
		c.ListedFrom = ""
		c.Eligible = nil
		c.Fractionable = new(true)
		fmt.Fprintf(&rows, "%s|Example Common Stock|Q|N|N|100|N|N\n", c.Symbol)
	}
	for i := len(in.Candidates); i < 10000; i++ {
		s := fmt.Sprintf("F%d", i)
		in.Candidates = append(in.Candidates, candidate{AssetID: s, Symbol: s, Fractionable: new(true)})
		fmt.Fprintf(&rows, "%s|Example fund|Q|N|N|100|Y|N\n", s)
	}
	d.Nasdaq += rows.String() + "File Creation Time: 1211202616:01|||||||\n"
	d.Other += "File Creation Time: 1211202616:01||||||\n"
	in.Scan.Counts.Listed = len(in.Candidates)
	return in
}

func TestLiquidBasket(t *testing.T) {
	in := liquidFixture(t)
	in.Candidates[0].Bars = in.Candidates[0].Bars[1:]
	b, err := freeze(in)
	if err != nil {
		t.Fatal(err)
	}
	if b.Receipt.Schema != liquidSchema || b.Receipt.DirectoryDigest == "" || len(b.Receipt.Selected) != 20 || b.Receipt.Selected[0] != "S20" || slices.Contains(b.Receipt.Selected, "S00") {
		t.Fatal(b.Receipt.Selected)
	}
	in.Candidates[1].Actions = nil
	if _, err = freeze(in); err == nil {
		t.Fatal("accepted unavailable action coverage")
	}
}

func TestLiquidDirectory(t *testing.T) {
	in := liquidFixture(t)
	d := *in.Directories
	d.Other = strings.Replace(d.Other, "File Creation", "S00|Other Common Stock|N|S00|N|100|N|S00\nX|Warrant for common shares|N|X|N|100|N|X\nY|Ordinary shares|N|Y|N|100|N|Y\nFile Creation", 1)
	classes, err := d.classes(in.Scan.SessionDate, in.Scan.ObservedAt)
	if err != nil || classes["S00"] != "ambiguous" || classes["X"] == "common_stock" || classes["Y"] != "unclassified" || classes["F100"] != "fund" {
		t.Fatal(err)
	}
	if _, err = d.classes(in.Scan.SessionDate, in.Scan.ObservedAt.Add(-time.Second)); err == nil {
		t.Fatal("accepted future file")
	}
	d.Other = strings.Split(d.Other, "File Creation")[0]
	if _, err = d.classes(in.Scan.SessionDate, in.Scan.ObservedAt); err == nil {
		t.Fatal("accepted truncated directory")
	}
	for _, c := range []coverage{{9999, 9999, 100, 100}, {10000, 8999, 100, 100}, {10000, 9000, 100, 74}} {
		if c.check() == nil {
			t.Fatal(c)
		}
	}
	if err := (coverage{10000, 9000, 100, 75}).check(); err != nil {
		t.Fatal(err)
	}
}

func TestLiquidEligibility(t *testing.T) {
	in := liquidFixture(t)
	in.Candidates[20].Unsupported = "spin_off"
	b, err := freeze(in)
	if err != nil || slices.Contains(b.Receipt.Selected, "S20") {
		t.Fatal("unsupported action", err)
	}
	for _, row := range b.Receipt.Universe {
		if row.Symbol == "S20" && row.Exclusion != "unsupported action: spin_off" {
			t.Fatal(row.Exclusion)
		}
	}
	in.Candidates[20].Unsupported = ""
	in.Candidates[20].Fractionable = new(false)
	b, err = freeze(in)
	if err != nil || slices.Contains(b.Receipt.Selected, "S20") {
		t.Fatal("not fractionable", err)
	}
	in.Candidates[20].Fractionable = new(true)
	in.Candidates[20].Bars[0].Symbol = "FOREIGN"
	if _, err = freeze(in); err == nil {
		t.Fatal("accepted mismatched bar symbol")
	}
}
