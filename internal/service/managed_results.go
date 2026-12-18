package service

import (
	"cmp"
	"fmt"
	"math/big"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// managedResults is called only after the bound, non-trial books have passed
// native replay. A result belongs to the book that paid for it. Transfers,
// the shared parent and the broker's other holdings are never income.
func managedResults(books storage.PositionBook, sleeve string, at time.Time) ([]portfolio.AttributableResult, error) {
	var rows []portfolio.AttributableResult
	add := func(id string, t time.Time, n int64) {
		rows = append(rows, portfolio.AttributableResult{ID: id, ClosedAt: t.UTC(), NetMicros: n, Reviewed: true})
	}
	// Use the same average-cost release as the stock commitment ledger.
	_, _, err := replayClaims(books.Stock.Events, func(f account.BookFill, net *big.Rat) error {
		n, err := netMicros(net)
		if err == nil {
			add(fmt.Sprintf("stock-%020d", len(rows)), f.At, n)
		}
		return err
	})
	if err != nil {
		return nil, err
	}

	// Each simulator transaction includes any following fill records. Mark
	// inventory at its remaining cost, so only sales, netting and official
	// payouts move the realized balance. Ignore rest/cancel-only transitions.
	log := books.Kalshi
	prev := log.Book.InitialMicros
	for i, c := range log.Commands {
		if c.Kind != storage.KalshiBookFill && c.Kind != storage.KalshiBookSettlement {
			continue
		}
		if i+1 < len(log.Commands) && log.Commands[i+1].Kind == storage.KalshiBookFill {
			continue
		}
		prefix := log
		prefix.Commands = log.Commands[:i+1]
		prefix.Version = int64(i + 1)
		st, _, err := kalshiCapital(prefix, sleeve, at)
		if err != nil {
			return nil, err
		}
		next := st.Balance.NetCapitalMicros
		if next != prev {
			add(fmt.Sprintf("kalshi-%020d", i), c.At, next-prev)
		}
		prev = next
	}
	slices.SortFunc(rows, func(a, b portfolio.AttributableResult) int {
		return cmp.Or(a.ClosedAt.Compare(b.ClosedAt), cmp.Compare(a.ID, b.ID))
	})
	return rows, nil
}

func simulatedRisk(start int64, results []portfolio.AttributableResult, at time.Time) portfolio.RiskInput {
	// EvaluateCapital has already checked this exact sorted sequence for overflow.
	day, _ := portfolioNewYorkDay(at)
	in := portfolio.RiskInput{EquityMicros: start, HighWaterMicros: start, DayOpeningMicros: start}
	for _, r := range results {
		in.EquityMicros += r.NetMicros
		in.HighWaterMicros = max(in.HighWaterMicros, in.EquityMicros)
		if r.ClosedAt.Before(day) {
			in.DayOpeningMicros = in.EquityMicros
		}
	}
	return in
}
