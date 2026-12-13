package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// runKalshiBook creates, shows, pauses and resumes a Kalshi paper book, and
// opens its sleeves. add-rehearsal opens a no-credit rehearsal sleeve that
// runs a recipe on the cycle. The book trades paper money only; nothing here reaches
// Kalshi.
func runKalshiBook(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("kalshi-book", flag.ContinueOnError)
	fs.SetOutput(errOut)
	database := fs.String("database-url", os.Getenv("DATABASE_URL"), "isolated Mantik PostgreSQL URL")
	action := fs.String("action", "show", "init, open, add-rehearsal, show, pause or resume")
	id := fs.String("book", "", "paper book ID")
	balance := fs.String("balance", "", "paper balance in dollars (init)")
	sleeve := fs.String("sleeve", "", "sleeve ID (open)")
	label := fs.String("label", "", "sleeve label: rehearsal, trial or promoted (open)")
	capital := fs.String("capital", "", "sleeve capital in dollars, from the unallocated balance (open; add-rehearsal defaults to 1000)")
	recipeLabel := fs.String("recipe", "", "recipe the cycle runs in the sleeve, such as kalshi-weather-maker-v1 (open, add-rehearsal)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *database == "" || *id == "" || fs.NArg() != 0 {
		return errors.New("kalshi-book requires database-url, book and no positional arguments")
	}
	var balanceMicros, capitalMicros int64
	var recipe string
	if *recipeLabel != "" || *action == "add-rehearsal" {
		registry, err := kalshi.DefaultRecipeRegistry()
		if err != nil {
			return err
		}
		_, identity, ok := registry.LookupLabel(*recipeLabel)
		if !ok {
			return fmt.Errorf("kalshi-book needs a known recipe, such as kalshi-weather-maker-v1, kalshi-longshot-v1 or kalshi-weather-two-sided-v1; got %q", *recipeLabel)
		}
		recipe = identity
	}
	switch *action {
	case "init":
		v, err := kalshi.DollarsMicros(*balance)
		if err != nil || v <= 0 {
			return errors.New("kalshi-book init requires a positive dollar balance")
		}
		balanceMicros = v
	case "open":
		v, err := kalshi.DollarsMicros(*capital)
		if err != nil || v <= 0 || *sleeve == "" || *label == "" {
			return errors.New("kalshi-book open requires sleeve, label and a positive dollar capital")
		}
		capitalMicros = v
	case "add-rehearsal":
		if *capital == "" {
			*capital = "1000"
		}
		if *sleeve == "" {
			*sleeve = "rehearsal-" + *recipeLabel
		}
		v, err := kalshi.DollarsMicros(*capital)
		if err != nil || v <= 0 || (*label != "" && *label != storage.KalshiSleeveRehearsal) {
			return errors.New("kalshi-book add-rehearsal requires a positive dollar capital and opens a rehearsal sleeve only")
		}
		capitalMicros = v
	case "show", "pause", "resume":
		if recipe != "" {
			return errors.New("kalshi-book recipe applies to open and add-rehearsal")
		}
	default:
		return fmt.Errorf("unknown kalshi-book action %q", *action)
	}
	store, err := storage.OpenPostgres(ctx, *database)
	if err != nil {
		return err
	}
	defer store.Close()
	if *action == "init" {
		if _, err := store.CreateKalshiBook(ctx, storage.KalshiBook{ID: *id, InitialMicros: balanceMicros}); err != nil {
			if errors.Is(err, storage.ErrKalshiBookConflict) {
				return fmt.Errorf("paper book %s already exists with another balance", *id)
			}
			return err
		}
	}
	book, err := kalshi.OpenPaperBook(ctx, store, *id)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	switch *action {
	case "open":
		err = book.OpenRecipeSleeve(*sleeve, *label, recipe, capitalMicros, now)
	case "add-rehearsal":
		err = book.OpenRecipeSleeve(*sleeve, storage.KalshiSleeveRehearsal, recipe, capitalMicros, now)
	case "pause":
		err = book.Pause(now)
	case "resume":
		err = book.Resume(now)
	}
	if err != nil {
		return err
	}
	if err := book.Save(ctx, store); err != nil {
		return err
	}
	return emit(out, book.Report())
}
