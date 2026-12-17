// Command signalaudit reports aggregate evidence from offline journal exports.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/bluesky"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/secfilings"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

type input struct {
	Window   *window
	Journal  *socialwatch.Journal
	Receipts []bluesky.RetainedItem
	Cases    []domain.SECMarketResearchDispatch
	Filings  []secfilings.MarketFiling
	Books    []account.CappedState
	SPY      []mark
}

type channel struct {
	Status                                                                                                            string
	DistinctSymbols, TimelyPolicies, Rejected, Skipped, MissingAdmission, MissingBook, EntriesFilled, PartialEntries  int
	ExitOrders, ExitRetries, ExitFills, PartialExits, MissingSPY                                                      int
	PolicyLinks, RejectionReasons, OrderStates                                                                        map[string]int
	symbols                                                                                                           map[string]bool
	Observations, Posts, Reposts, Edits, Deletions, Duplicates, DuplicateRequests                                     int
	Tickers, MultiTicker, TextCashtags, UnconfirmedTickers, BeforeRegistration, MissingReceipt, ReceiptAfterRetention int
	Accepted, ResearchOnly, Admissions, Placements, MissingEntry, MissingExit, Mismatches                             int
	RegistrationToOccurrenceMS, ObservationMS, ReceiptMS, AvailabilityMS, AdmissionMS, EntryMS                        []int64
	MissingCase, MissingPlacement, ClosedPairs, MatchedPairs                                                          int
	Economics                                                                                                         *economics
}

type report struct {
	Window              *summary
	Social, Copy, Form4 channel
	SyntheticExcluded   int
}

var invalid = errors.New("invalid signal evidence")

func main() {
	natural := flag.Bool("natural", false, "require the #522 observation manifest")
	export := flag.Bool("export", false, "assemble private natural input from natural.sql")
	bsky := flag.String("bluesky", "", "frozen Bluesky journal copy")
	sec := flag.String("sec", "", "frozen SEC journal copy")
	complete := flag.String("complete", "", "comma-separated reconciled sources")
	flag.Parse()
	d := json.NewDecoder(os.Stdin)
	d.DisallowUnknownFields()
	var in input
	exportOptions := *bsky != "" || *sec != "" || *complete != ""
	if flag.NArg() != 0 || *natural && *export || exportOptions && !*export ||
		d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF ||
		(*natural || *export) != (in.Window != nil) {
		fmt.Fprintln(os.Stderr, invalid)
		os.Exit(1)
	}
	if *export {
		if assemble(&in, *bsky, *sec, *complete, time.Now()) != nil || json.NewEncoder(os.Stdout).Encode(in) != nil {
			fmt.Fprintln(os.Stderr, invalid)
			os.Exit(1)
		}
		return
	}
	out, err := audit(in)
	if err != nil || json.NewEncoder(os.Stdout).Encode(out) != nil {
		fmt.Fprintln(os.Stderr, invalid)
		os.Exit(1)
	}
}

func audit(in input) (report, error) {
	return auditAt(in, time.Now())
}

func auditAt(in input, now time.Time) (report, error) {
	var out report
	var cat socialwatch.Catalog
	if in.Journal != nil {
		var err error
		cat, err = socialwatch.Read(*in.Journal)
		if err != nil {
			return out, invalid
		}
	}
	if in.Window != nil {
		var err error
		out.Window, err = manifest(in, now)
		if err != nil {
			return out, err
		}
		cat = project(cat)
	}
	receipts := map[string]bluesky.RetainedItem{}
	for _, r := range in.Receipts {
		hash := r.SHA256
		r.SHA256 = ""
		if r.CaptureID == "" || r.CaptureSHA256 == "" || hash != workerplan.Hash(r) || receipts[r.CaptureSHA256].CaptureID != "" {
			return out, invalid
		}
		receipts[r.CaptureSHA256] = r
	}
	captures := out.sources(cat, receipts)
	cases := map[string]domain.SECMarketResearchDispatch{}
	for _, d := range in.Cases {
		hash := d.SHA256
		d.SHA256 = ""
		if hash != workerplan.Hash(d) || d.CaseID == "" || cases[d.CaseID].CaseID != "" || d.AdmissionAvailable || d.ExecutionAvailable {
			return out, invalid
		}
		cases[d.CaseID] = d
	}
	seen := map[string]string{}
	for _, f := range in.Filings {
		hash := f.SHA256
		f.SHA256 = ""
		if hash != workerplan.Hash(f) || f.Accession == "" || f.Form != "4" && f.Form != "4/A" || f.AcceptedAt.IsZero() || f.ProcessedAt.IsZero() {
			return out, invalid
		}
		if in.Window != nil && !inside(f.ProcessedAt) {
			continue
		}
		c := &out.Form4
		c.Observations++
		if prior := seen[f.Accession]; prior != "" {
			if prior != hash {
				return out, invalid
			}
			c.Duplicates++
			continue
		}
		seen[f.Accession] = hash
		if f.Form == "4/A" {
			c.Edits++
		}
		if f.ProcessedAt.Before(f.AcceptedAt) {
			c.Mismatches++
		} else {
			c.AvailabilityMS = append(c.AvailabilityMS, f.ProcessedAt.Sub(f.AcceptedAt).Milliseconds())
		}
		if f.Symbol != "" {
			c.symbol(f.Symbol)
			c.Tickers++
		}
		if f.Outcome == "case_opened" && f.CaseID != "" && f.Symbol != "" {
			c.Accepted++
			d, ok := cases[f.CaseID]
			if !ok || in.Window != nil && !inside(d.At) {
				c.MissingCase++
				continue
			}
			cmd := d.Command
			if cmd.SignalID != storage.SECMarketSignalID(f.Accession) || cmd.Accession != f.Accession || cmd.Symbol != f.Symbol || cmd.DocumentSHA256 == "" || cmd.DocumentSHA256 != f.DocumentSHA256 || !cmd.AcceptedAt.Equal(f.AcceptedAt) || d.At.Before(f.AcceptedAt) {
				c.Mismatches++
				continue
			}
			c.ReceiptMS = append(c.ReceiptMS, d.At.Sub(f.AcceptedAt).Milliseconds())
			c.ResearchOnly++
		} else if f.Outcome == "case_opened" {
			c.Mismatches++
		}
	}
	books := map[string][]account.BookFill{}
	for _, b := range in.Books {
		if _, ok := books[b.Config.ID]; ok || account.ValidateCappedState(b) != nil {
			return out, invalid
		}
		books[b.Config.ID] = nil
		for _, e := range b.Events {
			if in.Window != nil && (!inside(e.At) || e.Fill != nil && !inside(e.Fill.At)) {
				continue
			}
			if e.Kind == "fill" && e.Fill != nil {
				books[b.Config.ID] = append(books[b.Config.ID], *e.Fill)
			}
		}
	}
	out, err := outWithPairs(out, cat, captures, books, in.SPY)
	if in.Window != nil {
		out.bookStates(cat, captures, in.Books)
		out.coverage(in.Window)
	}
	return out, err
}

func (out *report) sources(cat socialwatch.Catalog, receipts map[string]bluesky.RetainedItem) map[string]*socialwatch.CaptureRecord {
	policies := map[string]socialwatch.PolicyRecord{}
	captures := map[string]*socialwatch.CaptureRecord{}
	requested := map[string]bool{}
	for _, request := range cat.ResearchRequests {
		requested[request.CaptureID] = true
	}
	admitted := map[string]bool{}
	for _, a := range cat.FollowAdmissions {
		if a.WithinBounds {
			admitted[a.CaptureID] = true
		}
	}
	for _, e := range cat.History {
		if e.Policy != nil {
			policies[e.Policy.SHA256] = *e.Policy
		}
		r := e.Capture
		if r == nil {
			continue
		}
		if r.Command.EvidenceClass == "synthetic_unqualified" {
			out.SyntheticExcluded++
			continue
		}
		s := r.Source
		c := &out.Social
		if s.Schema == socialwatch.CopyRecordingSchema {
			c = &out.Copy
		}
		c.Observations++
		if r.SourceDuplicate {
			c.Duplicates++
		}
		if r.ResearchRequestDuplicate {
			c.DuplicateRequests++
		}
		if r.SourceAccepted {
			c.Accepted++
		}
		if requested[r.Command.ID] && !admitted[r.Command.ID] {
			c.ResearchOnly++
		}
		switch s.Kind {
		case "post":
			c.Posts++
		case "repost":
			c.Reposts++
		case "edit":
			c.Edits++
		case "delete":
			c.Deletions++
			continue
		}
		p, ok := policies[r.Command.PolicySHA256]
		if !ok || p.Command.Policy.ID != r.Command.WatchID {
			c.Mismatches++
			continue
		}
		if c.PolicyLinks == nil {
			c.PolicyLinks = map[string]int{}
		}
		c.PolicyLinks[p.SHA256]++
		if !s.OccurredAt.Before(p.RegisteredAt) {
			c.TimelyPolicies++
		}
		for _, sym := range s.Symbols {
			c.symbol(sym)
		}
		c.RegistrationToOccurrenceMS = append(c.RegistrationToOccurrenceMS, s.OccurredAt.Sub(p.RegisteredAt).Milliseconds())
		if s.OccurredAt.Before(p.RegisteredAt) {
			c.BeforeRegistration++
		}
		c.ObservationMS = append(c.ObservationMS, s.ObservedAt.Sub(s.OccurredAt).Milliseconds())
		c.AvailabilityMS = append(c.AvailabilityMS, r.RetainedAt.Sub(s.OccurredAt).Milliseconds())
		c.Tickers += len(s.Symbols)
		if len(s.Symbols) > 1 {
			c.MultiTicker++
		}
		if c == &out.Copy {
			if s.Activity == nil || !slices.Contains(s.Symbols, s.Activity.Symbol) {
				c.Mismatches++
				continue
			}
			captures[r.Command.ID] = r
			continue
		}
		tags := bluesky.ExtractCashtags(s.Text, nil)
		for _, sym := range s.Symbols {
			if slices.Contains(tags, sym) {
				c.TextCashtags++
			} else if p.Command.Policy.AnyStock || !slices.Contains(bluesky.ExtractSymbols(s.Text, nil, p.Command.Policy.Symbols), sym) {
				c.UnconfirmedTickers++
			}
		}
		item, ok := receipts[r.SHA256]
		if !ok || item.ReceivedAt.IsZero() || out.Window != nil && !inside(item.ReceivedAt) {
			c.MissingReceipt++
			continue
		}
		if item.Kind != s.Kind || item.CaptureID != r.Command.ID || item.WatchID != r.Command.WatchID || item.PostURI != s.Source.PostID || item.AccountDID != s.Source.AccountID || item.BodySHA256 == "" || !item.OccurredAt.Equal(s.OccurredAt) || item.ReceivedAt.Before(s.OccurredAt) {
			c.Mismatches++
			continue
		}
		if item.ReceivedAt.After(r.RetainedAt) {
			c.ReceiptAfterRetention++
		}
		c.ReceiptMS = append(c.ReceiptMS, item.ReceivedAt.Sub(s.OccurredAt).Milliseconds())
	}
	return captures
}
