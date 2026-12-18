// portfolio-inbox emits current, retained Kalshi signals for the paper
// portfolio runtime. It has no dispatch, estimate, grant, broker, or write
// path. Its PostgreSQL connection is read-only and it prints only JSON.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"math/big"
	"os"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("portfolio-inbox", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	database := os.Getenv("DATABASE_URL")
	bookID := flags.String("book", "", "bound Kalshi paper book")
	sleeve := flags.String("sleeve", "", "bound promoted sleeve")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || database == "" || *bookID == "" || *sleeve == "" {
		return errors.New("portfolio-inbox requires DATABASE_URL, book and sleeve")
	}
	store, err := storage.OpenReadOnlyPostgres(ctx, database)
	if err != nil {
		return err
	}
	defer store.Close()
	book, err := kalshi.OpenPaperBook(ctx, store, *bookID)
	if err != nil {
		return err
	}
	rows, err := kalshi.PortfolioLongshot(ctx, store, book, *sleeve, time.Now().UTC())
	if err != nil {
		return err
	}
	inbox := service.PortfolioInbox{Stocks: []service.PortfolioStockSignal{}, Kalshi: []service.PortfolioKalshiSignal{}, Estimates: []service.PortfolioEstimate{}}
	for _, row := range rows {
		terms, err := termsFor(row)
		if err != nil {
			return err
		}
		inbox.Kalshi = append(inbox.Kalshi, service.PortfolioKalshiSignal{RecipeID: row.RecipeID, Decision: row.Decision, Terms: terms})
	}
	return json.NewEncoder(out).Encode(inbox)
}

func termsFor(row kalshi.PortfolioLongshotDecision) (service.ShadowTerms, error) {
	if len(row.Decision.Intents) != 1 {
		return service.ShadowTerms{}, errors.New("portfolio longshot has multiple intents")
	}
	in := row.Decision.Intents[0]
	price, ok := new(big.Rat).SetString(in.Order.Limit)
	if !ok {
		return service.ShadowTerms{}, errors.New("portfolio longshot limit is invalid")
	}
	price.Mul(price, big.NewRat(1_000_000, 1))
	if !price.IsInt() || price.Num().Int64() < 2 {
		return service.ShadowTerms{}, errors.New("portfolio longshot limit is unsafe")
	}
	exit := in.ExpiresAt.Add(5 * time.Minute)
	if row.CloseAt.Before(exit) {
		exit = row.CloseAt
	}
	if !exit.After(in.ExpiresAt) {
		return service.ShadowTerms{}, errors.New("portfolio longshot exit is unavailable")
	}
	return service.ShadowTerms{ExpiresAt: in.ExpiresAt, MaxEvidenceAge: 2 * time.Minute, MaxQuoteAge: 2 * time.Minute, MinPriceMicros: 2, Plan: tradeproposal.Plan{ThesisID: "kalshi-longshot-fade-v1", InvalidateAtMicros: 1, ExitBy: exit}}, nil
}
