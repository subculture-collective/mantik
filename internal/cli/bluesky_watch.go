package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"git.subcult.tv/subculture-collective/mantik/internal/bluesky"
	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
)

// blueskyWatchDelay is how old a post may be and still start research.
const blueskyWatchDelay = 24 * 60 * 60

// blueskyEdit is one change to a followed account. AnyStock looks for any
// listed stock; otherwise Symbols may be empty to keep what a followed account
// looks for, or to look for any stock on a new one. Enabled may be nil to keep
// the current state.
type blueskyEdit struct {
	Account  string
	Symbols  []string
	AnyStock bool
	Enabled  *bool
}

// watchStocks names what a watch looks for in posts.
func watchStocks(p socialwatch.Policy) string {
	if p.AnyStock {
		return "any stock"
	}
	return strings.Join(p.Symbols, ", ")
}

type blueskyProfiles interface {
	GetProfile(context.Context, string) (bluesky.ProfileResult, error)
}

// parseSymbols reads a list such as "aapl, $SPY msft".
func parseSymbols(text string) ([]string, error) {
	list := strings.FieldsFunc(strings.ToUpper(text), func(r rune) bool { return r == ',' || r == ' ' || r == ';' })
	for i, s := range list {
		list[i] = strings.TrimPrefix(s, "$")
		if !stockSymbol.MatchString(list[i]) {
			return nil, fmt.Errorf("%q is not a stock symbol", s)
		}
	}
	slices.Sort(list)
	list = slices.Compact(list)
	if len(list) > 16 {
		return nil, errors.New("an account can be matched with at most 16 stocks")
	}
	return list, nil
}

var stockSymbol = hostinfo.StockSymbol

// blueskyActor accepts a handle, an @handle, a profile address or a DID.
func blueskyActor(text string) string {
	text = strings.TrimSpace(text)
	if _, after, ok := strings.Cut(text, "bsky.app/profile/"); ok {
		text, _, _ = strings.Cut(after, "/")
	}
	text = strings.TrimPrefix(text, "@")
	if text != "" && !strings.ContainsAny(text, ".:") {
		text += ".bsky.social"
	}
	return text
}

var watchIDText = regexp.MustCompile(`[^a-z0-9]+`)

// saveBlueskyWatch follows an account, or edits one that is already followed.
// The posts it retains may start research; they never place an order.
func saveBlueskyWatch(ctx context.Context, base string, profiles blueskyProfiles, edit blueskyEdit, out io.Writer) error {
	actor := blueskyActor(edit.Account)
	if !bluesky.ValidHandle(actor) && !bluesky.ValidDID(actor) {
		return errors.New("give a Bluesky handle such as name.bsky.social")
	}
	if edit.AnyStock && len(edit.Symbols) > 0 {
		return errors.New("look for any stock or for a list of stocks, not both")
	}
	found, err := profiles.GetProfile(ctx, actor)
	if err != nil {
		return fmt.Errorf("cannot find %s on Bluesky: %w", actor, err)
	}
	var history socialwatch.Catalog
	if err := request(ctx, base, "/v1/social-history", nil, &history); err != nil {
		return err
	}
	label := plainText(found.Profile.Handle)
	policy := socialwatch.Policy{Provider: "bluesky", AccountID: found.Profile.DID, Symbols: edit.Symbols, Behavior: "research", MaxObservationDelaySeconds: blueskyWatchDelay, Enabled: true}
	if len(edit.Symbols) == 0 {
		policy.Symbols, policy.AnyStock = []string{}, true
	}
	previous, verb := "", "Following"
	ids := map[string]bool{}
	for _, w := range history.Watches {
		p := w.Policy.Command.Policy
		ids[p.ID] = true
		if p.Provider != "bluesky" || p.AccountID != policy.AccountID {
			continue
		}
		before := p
		switch {
		case edit.AnyStock:
			p.Symbols, p.AnyStock = []string{}, true
		case len(edit.Symbols) > 0:
			p.Symbols, p.AnyStock = edit.Symbols, false
		}
		if edit.Enabled != nil {
			p.Enabled = *edit.Enabled
		}
		if slices.Equal(before.Symbols, p.Symbols) && before.AnyStock == p.AnyStock && before.Enabled == p.Enabled {
			state := "already following"
			if !p.Enabled {
				state = "still paused:"
			}
			_, err := fmt.Fprintf(out, "No change: %s %s for %s.\n", state, label, watchStocks(p))
			return err
		}
		policy, previous, verb = p, w.Policy.SHA256, "Updated"
		if !p.Enabled {
			verb = "Paused"
		}
	}
	if previous == "" {
		if edit.Enabled != nil && !*edit.Enabled {
			return fmt.Errorf("%s is not followed", label)
		}
		name, _, _ := strings.Cut(found.Profile.Handle, ".")
		name = strings.Trim(watchIDText.ReplaceAllString(strings.ToLower(name), "-"), "-")
		policy.ID = "watch-" + name[:min(len(name), 60)]
		for n := 2; ids[policy.ID]; n++ {
			policy.ID = fmt.Sprintf("watch-%s-%d", name[:min(len(name), 60)], n)
		}
	}
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	var receipt socialwatch.Receipt
	if err := request(ctx, base, "/v1/social-watches", socialwatch.PolicyCommand{ID: "policy-" + hex.EncodeToString(id[:]), ReceiverID: history.ReceiverID, PreviousSHA256: previous, Policy: policy}, &receipt); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s %s for posts about %s.\n", verb, label, watchStocks(policy))
	return err
}

func runBlueskyWatch(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("bluesky-watch", flag.ContinueOnError)
	fs.SetOutput(errOut)
	base := fs.String("api-url", defaultURL, "service HTTP origin")
	account := fs.String("account", "", "Bluesky handle, profile address or DID")
	symbols := fs.String("symbols", "", "only these stocks, at most 16, for example AAPL,SPY; a new account without them looks for any stock")
	anyStock := fs.Bool("any-stock", false, "look for any listed US stock a post names as $SYMBOL")
	pause := fs.Bool("pause", false, "stop reading this account")
	resume := fs.Bool("resume", false, "start reading a paused account again")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *account == "" || *pause && *resume || *anyStock && *symbols != "" {
		return errors.New("bluesky-watch requires account, at most one of pause and resume, and at most one of symbols and any-stock")
	}
	list, err := parseSymbols(*symbols)
	if err != nil {
		return err
	}
	edit := blueskyEdit{Account: *account, Symbols: list, AnyStock: *anyStock}
	if *pause || *resume {
		edit.Enabled = resume
	}
	return saveBlueskyWatch(ctx, *base, bluesky.NewClient(), edit, out)
}
