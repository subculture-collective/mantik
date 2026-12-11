package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/secfilings"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

const SecCopyWorkerCapability = "sec_copy_intake"
const SecCopyWorkerInterval = 5 * time.Minute
const secCopyMaxFilingsPerCycle = 16

// secCopyMaxDeferral is the furthest future activity date worth waiting for.
const secCopyMaxDeferral = 30 * 24 * time.Hour

// SecSource is the EDGAR surface the intake worker polls.
type SecSource interface {
	GetSubmissions(ctx context.Context, cik string) (secfilings.SubmissionsResult, error)
	GetDocument(ctx context.Context, cik, accession, primaryDocument string) (secfilings.DocumentResult, error)
	FilingIndexFiles(ctx context.Context, cik, accession string) ([]string, secfilings.RawCapture, error)
	TickerDirectory(ctx context.Context) (map[string]string, secfilings.RawCapture, error)
}

type SecWatchStatus struct {
	Status                 string
	Name                   string
	ErrorCode              string
	CheckedAt              time.Time
	ProviderAccessVerified bool
}

// SecCopyWorker polls EDGAR submissions for enabled sec-edgar watches,
// retains raw responses in its private journal, and maps Form 4, Form 144,
// Schedule 13D, Schedule 13G and Form 13F observations into copy captures in
// the socialwatch store.
// It never requests research at capture time (copy research selection is a
// separate retained-record operation) and grants no follow, admission or
// execution authority.
type SecCopyWorker struct {
	source  SecSource
	journal *secfilings.Journal

	mu            sync.RWMutex
	at            time.Time
	completed     time.Time
	watchStatuses map[string]SecWatchStatus
	failure       bool
	lastErrorCode string
	failedWatches []string
}

func NewSecCopyWorker(source SecSource, journal *secfilings.Journal) (*SecCopyWorker, error) {
	if source == nil || journal == nil {
		return nil, errors.New("sec copy intake requires a source and private journal")
	}
	return &SecCopyWorker{source: source, journal: journal, watchStatuses: map[string]SecWatchStatus{}}, nil
}

func classifySecError(err error) (status, code string) {
	switch {
	case errors.Is(err, secfilings.ErrIdentityMismatch):
		return "account_identity_mismatch", "account_identity_mismatch"
	case errors.Is(err, secfilings.ErrFilingUnavailable):
		return "account_unavailable", "account_unavailable"
	case errors.Is(err, socialwatch.ErrCapacity):
		return "journal_capacity_exhausted", "journal_capacity_exhausted"
	default:
		return "connector_unavailable", "connector_unavailable"
	}
}

func secCaptureID(watchID, postID string) string {
	return "sec-" + workerplan.Digest([]byte(watchID + "\x00" + postID + "\x00" + "1"))[:32]
}

func boundedText(s string) string {
	if len(s) <= 8000 {
		return s
	}
	s = s[:8000]
	for !utf8.ValidString(s) && len(s) > 0 {
		s = s[:len(s)-1]
	}
	return strings.TrimSpace(s)
}

// activeAnnouncements returns the latest accepted, non-deleted social
// capture per source, for candidate announcement linking.
func activeAnnouncements(history socialwatch.Catalog) []socialwatch.CaptureRecord {
	latest := map[string]socialwatch.CaptureRecord{}
	for _, e := range history.History {
		if e.Capture == nil || !e.Capture.SourceAccepted {
			continue
		}
		c := e.Capture
		if c.Source.Schema != "mantik-social-recording-v1" {
			continue
		}
		key := sourceKeyString(c.Source.Source)
		if c.Source.Kind == "delete" {
			delete(latest, key)
		} else {
			latest[key] = *c
		}
	}
	out := make([]socialwatch.CaptureRecord, 0, len(latest))
	for _, c := range latest {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b socialwatch.CaptureRecord) int {
		if a.RetainedAt.Equal(b.RetainedAt) {
			return strings.Compare(a.Source.Source.PostID, b.Source.Source.PostID)
		}
		if a.RetainedAt.Before(b.RetainedAt) {
			return -1
		}
		return 1
	})
	return out
}

func candidateAnnouncement(announcements []socialwatch.CaptureRecord, symbol string, occurredAt, now time.Time) *socialwatch.SourceRef {
	var best *socialwatch.CaptureRecord
	for i := range announcements {
		c := &announcements[i]
		if !slices.Contains(c.Source.Symbols, symbol) {
			continue
		}
		o := c.Source.OccurredAt
		if o.Before(occurredAt.Add(-24*time.Hour)) || o.After(now) {
			continue
		}
		if best == nil || c.RetainedAt.After(best.RetainedAt) {
			best = c
		}
	}
	if best == nil {
		return nil
	}
	ref := best.Source.Source
	return &ref
}

func (w *SecCopyWorker) Cycle(ctx context.Context, store storage.SocialWatchStore, now time.Time) (err error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	now = now.UTC()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	statuses := map[string]SecWatchStatus{}
	var failures []error
	var failedRefs []string
	var lastCode string
	markFailed := func(watchID, status, code string, cause error) {
		st := statuses[watchID]
		st.Status, st.ErrorCode, st.CheckedAt, st.ProviderAccessVerified = status, code, now, false
		statuses[watchID] = st
		lastCode = code
		failedRefs = append(failedRefs, "watch:"+watchID)
		failures = append(failures, cause)
	}

	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.at = now
		w.completed = now
		w.watchStatuses = statuses
		w.failure = len(failures) > 0 || err != nil
		if lastCode != "" {
			w.lastErrorCode = lastCode
		} else if err != nil {
			w.lastErrorCode = "sec_copy_cycle_failed"
		} else {
			w.lastErrorCode = ""
		}
		w.failedWatches = failedRefs
	}()

	history, err := store.SocialHistory(ctx)
	if err != nil {
		lastCode = "social_history_unavailable"
		return err
	}
	announcements := activeAnnouncements(history)
	var tickerDirectory map[string]string
	tickerDirectoryFetched := false
	var tickerDirectoryErr error

	for _, view := range history.Watches {
		p := view.Policy.Command.Policy
		if p.Provider != "sec-edgar" {
			continue
		}
		if !p.Enabled {
			statuses[p.ID] = SecWatchStatus{Status: "watch_disabled", CheckedAt: now}
			continue
		}
		cik := p.AccountID
		subs, subErr := w.source.GetSubmissions(ctx, cik)
		if recErr := w.journal.RecordRaw(p.ID, cik, subs.Capture, subErr); recErr != nil {
			lastCode = "sec_journal_unavailable"
			return recErr
		}
		if subErr != nil {
			st, code := classifySecError(subErr)
			markFailed(p.ID, st, code, fmt.Errorf("watch %s submissions: %w", p.ID, subErr))
			continue
		}
		statuses[p.ID] = SecWatchStatus{
			Status: "connector_active", Name: subs.Submissions.Name,
			CheckedAt: now, ProviderAccessVerified: true,
		}

		minFilingDate := view.Policy.RegisteredAt.Add(-time.Duration(p.MaxObservationDelaySeconds) * time.Second).Truncate(24 * time.Hour)
		attempted := 0
		for _, entry := range subs.Submissions.Filings {
			if attempted >= secCopyMaxFilingsPerCycle {
				break
			}
			if entry.Form != "4" && entry.Form != "4/A" && entry.Form != "144" && entry.Form != "SC 13D" && entry.Form != "SC 13D/A" && entry.Form != "SCHEDULE 13D" && entry.Form != "SCHEDULE 13D/A" && entry.Form != "SCHEDULE 13G" && entry.Form != "SCHEDULE 13G/A" && entry.Form != "SC 13G" && entry.Form != "SC 13G/A" && entry.Form != "13F-HR" && entry.Form != "13F-HR/A" {
				continue
			}
			if entry.FilingDate.Before(minFilingDate) || entry.FilingDate.After(now.Add(48*time.Hour)) {
				continue
			}
			seen, hasErr := w.journal.HasFiling(p.ID, entry.Accession)
			if hasErr != nil {
				lastCode = "sec_journal_unavailable"
				return hasErr
			}
			if seen {
				continue
			}
			attempted++
			mark := func(emitted int, failure string) error {
				if failure != "" {
					slog.Warn("sec filing given up", "watch", p.ID, "accession", entry.Accession, "form", entry.Form, "reason", failure)
				}
				return w.journal.RecordFiling(secfilings.FilingItem{
					WatchID: p.ID, CIK: cik, Accession: entry.Accession, Form: entry.Form,
					ProcessedAt: now, EmittedCount: emitted, Failure: failure,
				})
			}
			// permanent reports a fetch that is not worth repeating; any
			// other failure fails the watch and leaves the filing unmarked.
			permanent := func(what string, cause error) bool {
				if errors.Is(cause, secfilings.ErrPermanent) || errors.Is(cause, secfilings.ErrInvalidInput) {
					return true
				}
				st, code := classifySecError(cause)
				markFailed(p.ID, st, code, fmt.Errorf("watch %s filing %s%s: %w", p.ID, entry.Accession, what, cause))
				return false
			}

			docRes, docErr := w.source.GetDocument(ctx, cik, entry.Accession, entry.PrimaryDocument)
			if recErr := w.journal.RecordRaw(p.ID, cik, docRes.Capture, docErr); recErr != nil {
				lastCode = "sec_journal_unavailable"
				return recErr
			}
			if docErr != nil {
				if permanent("", docErr) {
					if recErr := mark(0, "primary document: "+docErr.Error()); recErr != nil {
						lastCode = "sec_journal_unavailable"
						return recErr
					}
				}
				continue
			}

			var activities []secfilings.ParsedActivity
			var mappingVersion string
			skipFiling := false
			failure := ""
			unreadable := "primary document did not parse as form " + entry.Form
			switch entry.Form {
			case "4", "4/A":
				doc, parseErr := secfilings.ParseForm4(docRes.Body)
				if parseErr != nil {
					skipFiling, failure = true, unreadable
					break
				}
				identityOK := doc.IssuerCIK == cik
				for _, owner := range doc.OwnerCIKs {
					if owner == cik {
						identityOK = true
					}
				}
				if !identityOK {
					skipFiling = true
					break
				}
				mappingVersion = "sec-edgar-form4-v1"
				activities = doc.Form4Activities(cik)
			case "144":
				doc, parseErr := secfilings.ParseForm144(docRes.Body)
				if parseErr != nil {
					skipFiling, failure = true, unreadable
					break
				}
				if doc.IssuerCIK != cik || len(subs.Submissions.Tickers) != 1 {
					skipFiling = true
					break
				}
				act, actErr := doc.Form144Activity(subs.Submissions.Tickers[0], entry.FilingDate)
				if actErr != nil {
					skipFiling = true
					break
				}
				mappingVersion = "sec-edgar-form144-v1"
				activities = []secfilings.ParsedActivity{act}
			case "SC 13D", "SC 13D/A":
				doc, parseErr := secfilings.ParseSchedule13D(docRes.Body)
				if parseErr != nil {
					// An unsupported HTML layout is permanent for this
					// document; the raw response is retained above, so
					// skip without failing the watch or refetching.
					skipFiling, failure = true, unreadable
					break
				}
				// A 13D cover page carries a CUSIP, not a ticker or CIK,
				// so only issuer watches (exactly one entity ticker)
				// can map the filing unambiguously.
				if len(subs.Submissions.Tickers) != 1 {
					skipFiling = true
					break
				}
				act, actErr := doc.Schedule13DActivity(subs.Submissions.Tickers[0])
				if actErr != nil {
					skipFiling = true
					break
				}
				mappingVersion = "sec-edgar-schedule13d-v1"
				activities = []secfilings.ParsedActivity{act}
			case "SCHEDULE 13D", "SCHEDULE 13D/A":
				doc, parseErr := secfilings.ParseSchedule13DXML(docRes.Body)
				if parseErr != nil {
					skipFiling, failure = true, unreadable
					break
				}
				if doc.IssuerCIK != cik || len(subs.Submissions.Tickers) != 1 {
					skipFiling = true
					break
				}
				act, actErr := doc.Schedule13DActivity(subs.Submissions.Tickers[0])
				if actErr != nil {
					skipFiling = true
					break
				}
				mappingVersion = "sec-edgar-schedule13d-xml-v1"
				activities = []secfilings.ParsedActivity{act}
			case "SCHEDULE 13G", "SCHEDULE 13G/A", "SC 13G", "SC 13G/A":
				doc, parseErr := secfilings.ParseSchedule13G(docRes.Body)
				if parseErr != nil {
					// Older HTML/text 13G filings have no structured
					// cover to parse; the raw document is retained
					// above, so skip without failing the watch.
					skipFiling, failure = true, unreadable
					break
				}
				if doc.IssuerCIK != cik || len(subs.Submissions.Tickers) != 1 {
					skipFiling = true
					break
				}
				act, actErr := doc.Schedule13GActivity(subs.Submissions.Tickers[0])
				if actErr != nil {
					skipFiling = true
					break
				}
				mappingVersion = "sec-edgar-schedule13g-v1"
				activities = []secfilings.ParsedActivity{act}
			case "13F-HR", "13F-HR/A":
				cover, parseErr := secfilings.ParseForm13FCover(docRes.Body)
				if parseErr != nil {
					skipFiling, failure = true, unreadable
					break
				}
				if !tickerDirectoryFetched {
					tickerDirectoryFetched = true
					dir, dirCap, dirErr := w.source.TickerDirectory(ctx)
					if recErr := w.journal.RecordRaw(p.ID, cik, dirCap, dirErr); recErr != nil {
						lastCode = "sec_journal_unavailable"
						return recErr
					}
					tickerDirectory, tickerDirectoryErr = dir, dirErr
				}
				if tickerDirectoryErr != nil {
					st, code := classifySecError(tickerDirectoryErr)
					markFailed(p.ID, st, code, fmt.Errorf("watch %s ticker directory: %w", p.ID, tickerDirectoryErr))
					continue
				}
				files, idxCap, idxErr := w.source.FilingIndexFiles(ctx, cik, entry.Accession)
				if recErr := w.journal.RecordRaw(p.ID, cik, idxCap, idxErr); recErr != nil {
					lastCode = "sec_journal_unavailable"
					return recErr
				}
				if idxErr != nil {
					if !permanent(" index", idxErr) {
						continue
					}
					skipFiling, failure = true, "filing index: "+idxErr.Error()
					break
				}
				merged := map[string]secfilings.Form13FHolding{}
				parsedAny := false
				var tableErr error
				for _, name := range files {
					if name == "primary_doc.xml" || !strings.HasSuffix(strings.ToLower(name), ".xml") {
						continue
					}
					info, ferr := w.source.GetDocument(ctx, cik, entry.Accession, name)
					if recErr := w.journal.RecordRaw(p.ID, cik, info.Capture, ferr); recErr != nil {
						lastCode = "sec_journal_unavailable"
						return recErr
					}
					if ferr != nil {
						// A table missing from the sum would understate
						// holdings, so stop at the first failed fetch.
						tableErr = ferr
						break
					}
					rows, perr := secfilings.ParseInformationTable(info.Body)
					if perr != nil {
						continue
					}
					parsedAny = true
					for _, h := range rows {
						if existing, ok := merged[h.CUSIP]; ok {
							existing.Shares += h.Shares
							merged[h.CUSIP] = existing
						} else {
							merged[h.CUSIP] = h
						}
					}
				}
				if tableErr != nil {
					if !permanent(" information table", tableErr) {
						continue
					}
					skipFiling, failure = true, "information table: "+tableErr.Error()
					break
				}
				if !parsedAny {
					skipFiling, failure = true, "no readable information table"
					break
				}
				cusips := make([]string, 0, len(merged))
				for cusip := range merged {
					cusips = append(cusips, cusip)
				}
				slices.Sort(cusips)
				mappingVersion = "sec-edgar-form13f-name-v1"
				for rank, cusip := range cusips {
					h := merged[cusip]
					ticker, ok := tickerDirectory[secfilings.NormalizeIssuerName(h.Name)]
					if !ok {
						continue
					}
					act, actErr := cover.Form13FActivity(h, ticker, rank+1)
					if actErr != nil {
						continue
					}
					activities = append(activities, act)
				}
			}
			if skipFiling {
				if recErr := mark(0, failure); recErr != nil {
					lastCode = "sec_journal_unavailable"
					return recErr
				}
				continue
			}

			emitted := 0
			filingFailed, deferred := false, false
			for _, act := range activities {
				if !slices.Contains(p.Symbols, act.Symbol) {
					continue
				}
				suffix := "-t"
				if act.Kind == "observed_holding" {
					suffix = "-h"
				}
				postID := entry.Accession + suffix + fmt.Sprint(act.Index)
				retained, hasErr := w.journal.HasRetained(p.ID, postID)
				if hasErr != nil {
					lastCode = "sec_journal_unavailable"
					return hasErr
				}
				if retained {
					continue
				}
				if act.OccurredAt.After(now) {
					// Not emittable yet: leave the filing unmarked. A date
					// further out is a filer's mistake, and waiting for it
					// would spend a fetch on this filing every cycle.
					deferred = deferred || act.OccurredAt.Sub(now) <= secCopyMaxDeferral
					continue
				}
				announcement := candidateAnnouncement(announcements, act.Symbol, act.OccurredAt, now)
				orderRef := ""
				if act.Kind != "observed_holding" {
					orderRef = entry.Accession
				}
				original := socialwatch.Original{
					Schema:     socialwatch.CopyRecordingSchema,
					Source:     socialwatch.SourceRef{Provider: "sec-edgar", AccountID: cik, PostID: postID},
					Revision:   1,
					Kind:       "post",
					OccurredAt: act.OccurredAt,
					ObservedAt: now,
					Text:       boundedText(act.Text + " (accession " + entry.Accession + ", form " + entry.Form + ")"),
					Symbols:    []string{act.Symbol},
					Activity: &socialwatch.Activity{
						Kind: act.Kind, State: act.State,
						SourceSymbol: act.Symbol, Symbol: act.Symbol,
						MappingVersion: mappingVersion, Side: act.Side,
						QuantityUnits: act.QuantityUnits, QuantityUnitClaim: "shares",
						PriceCents: act.PriceCents, OrderRef: orderRef,
						Announcement: announcement,
					},
				}
				raw, marshalErr := json.Marshal(original)
				if marshalErr != nil {
					filingFailed = true
					markFailed(p.ID, "connector_unavailable", "connector_unavailable", marshalErr)
					continue
				}
				capID := secCaptureID(p.ID, postID)
				cmd := socialwatch.CaptureCommand{
					ID: capID, ReceiverID: history.ReceiverID, WatchID: p.ID,
					PolicySHA256: view.Policy.SHA256, EvidenceClass: "recorded_copy_unqualified",
					Original: string(raw), OriginalSHA256: workerplan.Digest(raw),
				}
				receipt, applyErr := store.ApplySocialCommand(ctx, socialwatch.Command{Capture: &cmd}, func() time.Time { return now })
				if applyErr != nil {
					filingFailed = true
					st, code := classifySecError(applyErr)
					markFailed(p.ID, st, code, fmt.Errorf("watch %s capture %s: %w", p.ID, capID, applyErr))
					continue
				}
				if receipt.Entry.Capture != nil {
					if recErr := w.journal.RecordRetained(secfilings.RetainedItem{
						WatchID: p.ID, CIK: cik, PostID: postID, Accession: entry.Accession,
						Kind: act.Kind, OccurredAt: act.OccurredAt,
						CaptureID: capID, CaptureSHA256: receipt.Entry.Capture.SHA256,
					}); recErr != nil {
						lastCode = "sec_journal_unavailable"
						return recErr
					}
					emitted++
				}
			}
			if filingFailed || deferred {
				continue
			}
			if recErr := mark(emitted, ""); recErr != nil {
				lastCode = "sec_journal_unavailable"
				return recErr
			}
		}
	}

	return errors.Join(failures...)
}

// WatchStatus enriches a WatchView for an sec-edgar watch with its latest
// connector verification state. DispatchAvailable stays false: copy
// research selection is a separate retained-record operation, never a
// capture-time effect of this connector.
func (w *SecCopyWorker) WatchStatus(view socialwatch.WatchView) socialwatch.WatchView {
	if w == nil || view.Policy.Command.Policy.Provider != "sec-edgar" {
		return view
	}
	p := view.Policy.Command.Policy
	if !p.Enabled {
		view.ConnectorStatus = "watch_disabled"
		view.ProviderAccessVerified = false
		view.DispatchAvailable = false
		return view
	}
	w.mu.RLock()
	st, ok := w.watchStatuses[p.ID]
	w.mu.RUnlock()
	if !ok {
		view.ConnectorStatus = "connector_pending"
		view.ProviderAccessVerified = false
		view.DispatchAvailable = false
		return view
	}
	view.ConnectorStatus = st.Status
	view.ConnectorHandle = st.Name
	view.ConnectorError = st.ErrorCode
	view.LastCheckedAt = st.CheckedAt
	view.ProviderAccessVerified = st.ProviderAccessVerified
	view.DispatchAvailable = false
	return view
}

// Readiness reports whether SEC copy intake is configured, current, and
// free of failures.
func (w *SecCopyWorker) Readiness(now time.Time) domain.CapabilityReadiness {
	cap := domain.CapabilityReadiness{
		Status: "not_configured", Code: "sec_copy_not_configured", EvidenceRefs: []string{},
	}
	if w == nil {
		return cap
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.at.IsZero() || now.Before(w.completed) || now.Sub(w.completed) > 15*time.Minute {
		cap.Status = "degraded"
		cap.Code = "sec_copy_stale"
		return cap
	}
	if w.failure {
		cap.Status = "degraded"
		cap.Code = w.lastErrorCode
		if cap.Code == "" {
			cap.Code = "sec_copy_cycle_failed"
		}
		cap.EvidenceRefs = append([]string(nil), w.failedWatches...)
		return cap
	}
	cap.Ready = true
	cap.Status = "ready"
	cap.Code = "sec_copy_current"
	return cap
}

// Run polls enabled sec-edgar watches immediately and repeats every five
// minutes (filings arrive on a daily cadence; EDGAR fair access applies).
func (w *SecCopyWorker) Run(ctx context.Context, store storage.SocialWatchStore, clock Clock) {
	for ctx.Err() == nil {
		cycleCtx, cancel := context.WithTimeout(ctx, 100*time.Second)
		if err := w.Cycle(cycleCtx, store, clock.Now()); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("sec copy intake cycle failed", "error", err)
		}
		cancel()
		if err := clock.Wait(ctx, SecCopyWorkerInterval); err != nil {
			return
		}
	}
}
