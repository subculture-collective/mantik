// Package overview gathers what the Home page shows, as plain data: the things
// that need attention, the paper account and book, the trading windows, the
// markets, the latest posts and the background services, with the parts that
// could not be read and why.
//
// The terminal app and the web server both call [Gather], so both raise the
// same alerts. The result holds no terminal colours or layout; tones are
// words ([Tone]) that each app draws its own way. Everything the gatherer
// reads comes through a [Source], so tests need no service, systemd or home
// directory, and the clock is passed in.
package overview

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/words"
)

// Tone says how a line should be drawn. Colour never carries meaning alone;
// the words beside it do.
type Tone string

// The tones.
const (
	Good Tone = "good" // working as it should
	Warn Tone = "warn" // look at it soon
	Bad  Tone = "bad"  // broken or blocked
	Dim  Tone = "dim"  // for information, or finished
)

// How old an answer from the service may be before it is read again. A Source
// that does not cache ignores it.
const (
	Fresh  = 8 * time.Second
	Slower = 45 * time.Second
)

// How many of the newest posts and investigations the overview lists.
const (
	LatestPosts = 4
	LatestNotes = 4
)

// Source is what the overview reads.
type Source interface {
	// Get reads one /v1 path, which may carry a query, into out. An error that
	// has an HTTPStatus method tells the overview which HTTP status the
	// service answered with. The error's text is shown to the reader.
	Get(ctx context.Context, path string, out any, maxAge time.Duration) error
	HostReader
}

// HostReader is what the overview reads on this machine.
type HostReader interface {
	// Units lists Mantik's background services. A failed read may still list
	// some.
	Units(ctx context.Context) ([]hostinfo.Unit, error)
	// Safety reads the supervisor's newest safety result.
	Safety(ctx context.Context, supervisor hostinfo.Unit) Safety
	// Investigations lists the newest saved investigations, newest first.
	Investigations() ([]hostinfo.Investigation, error)
	// Watchlist lists the stocks the owner added.
	Watchlist() ([]string, error)
	// Cycles lists the rehearsal collector's runs, newest first.
	Cycles() ([]service.QualCycleRecord, error)
	// Disk reads the space where the private state is kept.
	Disk() (hostinfo.Disk, bool)
}

// Options says what to gather.
type Options struct {
	// Now is the clock. It is read once; nil means time.Now.
	Now func() time.Time
	// Book is the paper book to show, or empty for the first one.
	Book string
	// Extra names stocks to include in the largest moves, such as ones the
	// reader looked up.
	Extra []string
}

// Overview is what Home shows. Each part fails on its own: a part that could
// not be read is empty and named in Failed.
type Overview struct {
	At time.Time `json:"at"`
	// Attention is what needs the reader's eye, the bad first.
	Attention []Item `json:"attention"`
	// Failed names the parts that could not be read. Several parts that fail
	// for one reason are one entry.
	Failed []Failure `json:"failed"`

	Account Account `json:"account"`
	// BookID is the paper book shown, and Books every paper book's ID.
	BookID  string   `json:"book_id,omitempty"`
	Books   []string `json:"books"`
	Book    *Book    `json:"book,omitempty"`
	Windows []Window `json:"windows"`
	// Safety is the supervisor's safety check; empty without a supervisor.
	Safety   Safety          `json:"safety"`
	LastRun  *Run            `json:"last_run,omitempty"`
	Markets  Markets         `json:"markets"`
	Posts    *Posts          `json:"posts,omitempty"`
	Data     *Data           `json:"data,omitempty"`
	Notes    []Note          `json:"investigations"`
	Services []hostinfo.Unit `json:"services"`
}

// Item is something the reader should look at.
type Item struct {
	Tone Tone   `json:"tone"`
	Text string `json:"text"`
	// Where is the tab and section that say more; empty when there is none.
	Where Place `json:"where,omitzero"`
}

// Place is a section of the terminal app, and of the web app's pages of the
// same names.
type Place struct {
	Tab     string `json:"tab"`
	Section string `json:"section"`
}

// String writes the place as "Tab, Section".
func (p Place) String() string {
	if p.Section == "" {
		return p.Tab
	}
	return p.Tab + ", " + p.Section
}

// Failure is a reason some parts could not be read.
type Failure struct {
	Parts  []string `json:"parts"`
	Reason string   `json:"reason"`
}

// Account is what the service knows about its broker account. Failure holds
// the reason when the account is configured but could not be read.
type Account struct {
	Configured bool                      `json:"configured"`
	Failure    string                    `json:"failure,omitempty"`
	Status     alpaca.PaperAccountStatus `json:"status"`
}

// MarketClosed is false when the account could not be read.
func (a Account) MarketClosed() bool {
	return a.Configured && a.Failure == "" && !a.Status.MarketOpen
}

// Book is the paper book shown: its owner view and whether it can trade.
type Book struct {
	View  account.OwnerBookView `json:"view"`
	State string                `json:"state"`
	Tone  Tone                  `json:"tone"`
}

// Window is a forward trading window that is open, opens later or is closing
// its holdings. Finished and replaced windows are left out.
type Window struct {
	ID        string    `json:"id"`
	Rehearsal bool      `json:"rehearsal"`
	Strategy  string    `json:"strategy"`
	State     string    `json:"state"`
	Tone      Tone      `json:"tone"`
	Start     time.Time `json:"start"`
	EntryEnd  time.Time `json:"entry_end"` // when it stops opening positions
}

// Safety is the newest result of the supervisor's safety check, in words.
type Safety struct {
	Current bool `json:"current"`
	// Text says why it is not current; empty when it is, and when there is no
	// supervisor.
	Text string `json:"text,omitempty"`
}

// Run is the collector's newest run.
type Run struct {
	At     time.Time `json:"at"`
	State  string    `json:"state"`
	Reason string    `json:"reason,omitempty"`
	Tone   Tone      `json:"tone"`
}

// Quote is a stock's price and its move since the previous close; Move is nil
// when the service sent no previous close.
type Quote struct {
	Symbol string   `json:"symbol"`
	Price  float64  `json:"price"`
	Move   *float64 `json:"move,omitempty"` // percent
}

// Markets are the indexes, the stocks held and watched, and the largest moves.
type Markets struct {
	Quotes []Quote `json:"quotes"`
	// Movers are every collected stock with a known move, best first.
	Movers []Quote `json:"movers"`
}

// Posts are the followed accounts' newest posts.
type Posts struct {
	Following int    `json:"following"`
	Latest    []Post `json:"latest"` // newest first
}

// Post is one kept post.
type Post struct {
	At      time.Time `json:"at"`
	Account string    `json:"account"`
	Text    string    `json:"text"`
}

// Data is how current the live data feeds are.
type Data struct {
	Feeds     []Feed     `json:"feeds"`
	Prices    *Prices    `json:"prices,omitempty"`
	CashRates []CashRate `json:"cash_rates"`
}

// Feed is one live data feed.
type Feed struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	State string `json:"state"`
	Tone  Tone   `json:"tone"`
}

// Prices counts the stocks with daily prices.
type Prices struct {
	Stocks int    `json:"stocks"`
	Last   string `json:"last"` // newest session
}

// CashRate is a cash rate and the day it was last set.
type CashRate struct {
	Percent string `json:"percent"`
	Last    string `json:"last"`
}

// Note is a saved investigation.
type Note struct {
	At     time.Time `json:"at"`
	Symbol string    `json:"symbol"`
	Text   string    `json:"text"` // the write-up's summary, else the question
}

// Gather reads everything Home shows. It never fails as a whole: a part that
// cannot be read is named in Failed and raises an item.
func Gather(ctx context.Context, src Source, opt Options) Overview {
	now := time.Now
	if opt.Now != nil {
		now = opt.Now
	}
	o := Overview{At: now(), Attention: []Item{}, Failed: []Failure{}, Books: []string{}, Windows: []Window{}, Markets: Markets{Quotes: []Quote{}, Movers: []Quote{}}, Notes: []Note{}, Services: []hostinfo.Unit{}}

	var mu sync.Mutex
	alert := func(t Tone, text string, where ...string) {
		mu.Lock()
		defer mu.Unlock()
		item := Item{Tone: t, Text: text}
		if len(where) > 0 {
			item.Where = Place{Tab: where[0], Section: where[1]}
		}
		o.Attention = append(o.Attention, item)
	}
	failures := map[string][]string{}
	failed := func(part string, err error) {
		mu.Lock()
		defer mu.Unlock()
		failures[err.Error()] = append(failures[err.Error()], part)
	}

	// The account is read once for the account part and the stock prices.
	readAccount := sync.OnceValues(func() (Account, error) {
		var status alpaca.PaperAccountStatus
		err := src.Get(ctx, "/v1/broker-account", &status, Fresh)
		switch {
		case err == nil:
			return Account{Configured: true, Status: status}, nil
		case IsStatus(err, 404):
			return Account{}, nil
		case IsStatus(err, 502):
			return Account{Configured: true, Failure: err.Error()}, nil
		}
		return Account{}, err
	})

	// What the parts leave for the steps that combine them after the wait.
	var (
		records storage.TradingRecords
		ops     *domain.OperationsSnapshot
		social  *socialwatch.Catalog
		cycles  []service.QualCycleRecord
		notes   []hostinfo.Investigation
	)
	var group sync.WaitGroup
	run := group.Go

	run(func() {
		a, err := readAccount()
		if err != nil {
			a = Account{Configured: true, Failure: err.Error()}
		}
		o.Account = a
		switch {
		case err != nil:
			failed("the paper account", err)
		case a.Failure != "":
			alert(Bad, "Cannot read the paper account. "+a.Failure)
		case a.Status.Blocked:
			alert(Bad, "Alpaca has blocked trading in the paper account.")
		}
	})
	run(func() {
		quotes, movers, err := readMarkets(ctx, src, readAccount, opt.Extra)
		o.Markets.Quotes, o.Markets.Movers = quotes, movers
		if err != nil && !IsStatus(err, 404) { // 404: no prices are configured
			failed("the stock prices", err)
		}
	})
	run(func() {
		var err error
		if err = src.Get(ctx, "/v1/trading-records", &records, Slower); err != nil {
			records = storage.TradingRecords{}
			failed("the paper books and trading windows", err)
			return
		}
		for _, b := range records.Books {
			o.Books = append(o.Books, b.ID)
		}
		if o.BookID = opt.Book; o.BookID == "" && len(o.Books) > 0 {
			o.BookID = o.Books[0]
		}
		if o.BookID == "" {
			return
		}
		var view account.OwnerBookView
		if err := src.Get(ctx, "/v1/capped-books/"+o.BookID+"/owner-view", &view, Fresh); err != nil {
			failed("the paper book "+o.BookID, err)
			return
		}
		state, t := BookState(view)
		o.Book = &Book{View: view, State: state, Tone: t}
		if t != Good {
			alert(t, "The paper book "+o.BookID+" is "+state+".", "Portfolio", "Paper book")
		}
	})
	run(func() {
		var v domain.OperationsSnapshot
		if err := src.Get(ctx, "/v1/operations", &v, Fresh); err != nil {
			failed("Mantik's own checks", err)
			return
		}
		ops = &v
		open := 0
		for _, x := range v.Exceptions {
			if x.Status == "open" {
				open++
			}
		}
		if open > 0 {
			alert(Bad, words.Plural(open, "problem")+" still open.", "System", "Problems")
		}
		start, end, tradingDay := exchangecalendar.RegularWindow(o.At)
		regular := tradingDay && !o.At.Before(start) && o.At.Before(end)
		seen := map[string]bool{}
		for _, b := range v.BookWorkers {
			if b.Readiness.Ready || !regular && b.Readiness.Status == "degraded" && !SessionFailed(b.Worker.Session) {
				continue
			}
			// Monitoring and delivery can describe the same failed safety cycle.
			why := BookWorkerReason(b)
			key := b.Book + "/" + why
			if seen[key] {
				continue
			}
			seen[key] = true
			detail := ""
			if !b.DegradedSince.IsZero() {
				detail = ", started " + words.Ago(o.At.Sub(b.DegradedSince))
			}
			if !b.Worker.LastSuccessAt.IsZero() {
				detail += ", last worked " + words.Ago(o.At.Sub(b.Worker.LastSuccessAt))
			}
			alert(Bad, "Paper safety for "+b.Book+" needs attention ("+why+detail+").", "System", "Health")
		}
		for _, name := range slices.Sorted(maps.Keys(v.Readiness.Capabilities)) {
			c := v.Readiness.Capabilities[name]
			if !c.Ready && c.Status != "not_configured" && c.Status != "not_applicable" {
				alert(Warn, CapabilityName(name)+" is not working ("+strings.ReplaceAll(c.Code, "_", " ")+").", "System", "Health")
			}
		}
	})
	run(func() {
		var v socialwatch.Catalog
		if err := src.Get(ctx, "/v1/social-history", &v, Fresh); err != nil {
			failed("the followed posts", err)
			return
		}
		social = &v
		for _, w := range v.Watches {
			if w.Policy.Command.Policy.Enabled && w.ConnectorError != "" {
				alert(Warn, "Posts by "+WatchName(w)+" cannot be read ("+strings.ReplaceAll(w.ConnectorError, "_", " ")+").", "Social", "Accounts")
			}
		}
		var dispatches struct{ Records []struct{} }
		if err := src.Get(ctx, "/v1/social-research-dispatches", &dispatches, Slower); err != nil {
			failed("the research started from posts", err)
		}
		if sent := len(dispatches.Records); len(v.History)*5 >= socialwatch.MaxEntries*4 || sent*5 >= storage.MaxSocialResearchDispatches*4 {
			alert(Warn, "The room for new posts is running out.", "Social", "Limits")
		}
	})
	run(func() {
		// A service without market-wide SEC intake has nothing to warn about.
		var opened storage.SECMarketResearchCatalog
		if err := src.Get(ctx, "/v1/sec-market-research", &opened, Slower); err == nil && opened.Capacity > 0 && len(opened.Records)*5 >= opened.Capacity*4 {
			alert(Warn, "The room for research started by insider filings is running out.", "Social", "Insider filings")
		}
	})
	run(func() {
		units, err := src.Units(ctx)
		if err != nil {
			failed("the background services", err)
		}
		if units != nil {
			o.Services = units
		}
		for _, u := range units {
			if u.Unit == hostinfo.SupervisorUnit {
				o.Safety = src.Safety(ctx, u)
			}
			if u.Down() {
				alert(Bad, "The background service "+u.Unit+" is "+u.Active+".", "System", "Services")
			}
		}
	})
	run(func() {
		var err error
		if notes, err = src.Investigations(); err != nil {
			failed("the investigations", err)
		}
		if cycles, err = src.Cycles(); err != nil {
			failed("the collector's runs", err)
		}
		if len(cycles) > 0 && cycles[0].Status == "failed" {
			alert(Bad, "The last collector run failed: "+cycles[0].Reason, "Trading", "Collector")
		}
		if d, ok := src.Disk(); ok && d.Total > 0 && float64(d.Free)/float64(d.Total) < 0.03 {
			free := float64(d.Free)
			alert(Warn, fmt.Sprintf("The disk is nearly full (%sB free, %.0f%%).", words.Compact(free), free/float64(d.Total)*100))
		}
	})
	group.Wait()

	for reason, parts := range failures {
		slices.Sort(parts)
		text := reason
		if len(parts) < 4 { // more than that is the whole service
			text = words.Sentence("Cannot read " + strings.Join(parts, " or ") + ". " + reason)
		}
		alert(Bad, text)
		o.Failed = append(o.Failed, Failure{Parts: parts, Reason: reason})
	}
	slices.SortFunc(o.Failed, func(a, b Failure) int { return cmp.Compare(a.Reason, b.Reason) })
	if o.Safety.Text != "" && !o.Account.MarketClosed() {
		alert(Bad, "The supervisor's safety check does not pass ("+o.Safety.Text+").", "System", "Services")
	}
	slices.SortStableFunc(o.Attention, func(a, b Item) int {
		if (a.Tone == Bad) != (b.Tone == Bad) {
			if a.Tone == Bad {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Text, b.Text)
	})

	o.Windows = windows(records.Windows, o.At)
	if len(cycles) > 0 {
		c := cycles[0]
		state, why, t := CycleState(c, records.Windows)
		o.LastRun = &Run{At: c.At, State: state, Reason: why, Tone: t}
	}
	if social != nil {
		o.Posts = posts(*social)
	}
	if ops != nil {
		o.Data = data(*ops, records)
	}
	for _, n := range notes[:min(len(notes), LatestNotes)] {
		text := n.Question
		if n.WriteUp != nil {
			text = n.WriteUp.Summary
		}
		o.Notes = append(o.Notes, Note{At: n.At, Symbol: words.Plain(n.Symbol), Text: words.Plain(text)})
	}
	return o
}

// SessionFailed keeps the last unresolved regular-session failure visible
// after the market closes. Ordinary overnight quote gaps do not qualify.
func SessionFailed(s *domain.BookReviewSession) bool {
	return s != nil && s.LastFailureAt.After(s.LastSuccessAt)
}

// BookWorkerReason names the affected positions beside the failure.
func BookWorkerReason(b domain.BookWorkerStatus) string {
	why := strings.ReplaceAll(b.Readiness.Code, "_", " ")
	symbols := b.AffectedSymbols
	if len(b.Worker.UncoveredSymbols) > 0 {
		symbols = b.Worker.UncoveredSymbols
	}
	if len(symbols) > 0 {
		why += " · " + strings.Join(symbols, ", ")
	}
	return why
}
