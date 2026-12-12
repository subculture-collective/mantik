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

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/bluesky"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

const SocialBlueskyWorkerCapability = "social_bluesky_intake"
const SocialBlueskyWorkerInterval = 30 * time.Second
const socialBlueskyFeedLimit = 25

// getPosts rechecks only posts first received this recently, so the request
// does not grow with every post ever retained. A later deletion goes unseen.
const socialBlueskyDeletionRecheck = 30 * 24 * time.Hour

type BlueskySource interface {
	GetProfile(context.Context, string) (bluesky.ProfileResult, error)
	GetAuthorFeed(context.Context, string, int) (bluesky.FeedResult, error)
	GetPosts(context.Context, []string) (bluesky.PostsResult, error)
}

// StockChecker describes one symbol at the broker. The service's market
// view is one; any-stock watches need it.
type StockChecker interface {
	Describe(context.Context, string) (alpaca.StockDescription, error)
}

const (
	// stockCheckAge is how long a symbol's check is trusted.
	stockCheckAge = 24 * time.Hour
	// stockChecksPerCycle leaves most of the market view's share of broker
	// requests to the app. A post waiting for a check is read next cycle.
	stockChecksPerCycle = 10
	maxStockChecks      = 4096
	maxPostSymbols      = 16
)

type stockCheck struct {
	listed bool
	at     time.Time
}

// listedStock is an active, tradable US stock on a listed exchange, the same
// rule the stock universe uses.
func listedStock(a alpaca.StockDescription) bool {
	return a.Class == "us_equity" && a.Status == "active" && a.Tradable && a.Exchange != "" && a.Exchange != "OTC"
}

type BlueskyWatchStatus struct {
	Status                 string
	Handle                 string
	ErrorCode              string
	CheckedAt              time.Time
	ProviderAccessVerified bool
}

// SocialBlueskyWorker polls enabled Bluesky watches against the public API,
// retains raw responses in its private journal, verifies permanent DIDs, and
// submits symbol-matched posts, reposts, and deletions into SocialWatchStore.
type SocialBlueskyWorker struct {
	source            BlueskySource
	stocks            StockChecker
	journal           *bluesky.Journal
	automaticDispatch bool
	mu                sync.RWMutex
	at                time.Time
	completed         time.Time
	watchStatuses     map[string]BlueskyWatchStatus
	failure           bool
	lastErrorCode     string
	failedWatches     []string
	// missing holds the items absent from the previous poll; only Cycle uses it.
	missing map[string]bool
	// checked holds recent stock checks; only Cycle uses it.
	checked map[string]stockCheck
}

// NewSocialBlueskyWorker reads Bluesky watches. stocks may be nil; any-stock
// watches then keep no posts and report stock_check_not_configured.
func NewSocialBlueskyWorker(source BlueskySource, journal *bluesky.Journal, automaticDispatch bool, stocks StockChecker) (*SocialBlueskyWorker, error) {
	if source == nil || journal == nil {
		return nil, errors.New("bluesky intake requires a source and private journal")
	}
	return &SocialBlueskyWorker{
		source:            source,
		stocks:            stocks,
		journal:           journal,
		automaticDispatch: automaticDispatch,
		watchStatuses:     map[string]BlueskyWatchStatus{},
		checked:           map[string]stockCheck{},
	}, nil
}

// namedStocks keeps the candidates that name a listed US stock, at most 16
// in symbol order. ok is false when a check could not be made this cycle.
func (w *SocialBlueskyWorker) namedStocks(ctx context.Context, candidates []string, now time.Time, budget *int) (stocks []string, ok bool, err error) {
	stocks = []string{}
	for _, s := range candidates {
		if len(stocks) == maxPostSymbols {
			break
		}
		c, seen := w.checked[s]
		if !seen || now.Before(c.at) || now.Sub(c.at) >= stockCheckAge {
			if w.stocks == nil || *budget <= 0 {
				return nil, false, nil
			}
			*budget--
			a, err := w.stocks.Describe(ctx, s)
			if err != nil && !errors.Is(err, alpaca.ErrUnknownStock) {
				*budget = 0 // the rest wait for the next cycle
				return nil, false, err
			}
			c = stockCheck{listed: err == nil && a.Symbol == s && listedStock(a), at: now}
			if len(w.checked) >= maxStockChecks {
				clear(w.checked)
			}
			w.checked[s] = c
		}
		if c.listed {
			stocks = append(stocks, s)
		}
	}
	return stocks, true, nil
}

type blueskyCandidate struct {
	watchID      string
	policySHA256 string
	behavior     string
	delaySeconds int64
	did          string
	postURI      string
	kind         string
	occurredAt   time.Time
	text         string
	symbols      []string
	repostOf     *socialwatch.SourceRef
	receivedAt   time.Time
	bodySHA256   string
}

func classifyBlueskyError(err error) (status, code string) {
	switch {
	case errors.Is(err, bluesky.ErrIdentityMismatch):
		return "account_identity_mismatch", "account_identity_mismatch"
	case errors.Is(err, bluesky.ErrAccountUnavailable):
		return "account_unavailable", "account_unavailable"
	case errors.Is(err, socialwatch.ErrCapacity):
		return "journal_capacity_exhausted", "journal_capacity_exhausted"
	default:
		return "connector_unavailable", "connector_unavailable"
	}
}

func blueskyCaptureID(watchID, postURI string, revision int64) string {
	return "bsky-" + workerplan.Digest([]byte(fmt.Sprintf("%s\x00%s\x00%d", watchID, postURI, revision)))[:32]
}

func sourceKeyString(s socialwatch.SourceRef) string {
	return workerplan.Hash(s)
}

// activeSocialSources names the sources whose newest accepted capture is a
// recorded post, not a deletion.
func activeSocialSources(history []socialwatch.Entry) map[string]bool {
	active := map[string]bool{}
	for _, e := range history {
		if e.Capture == nil || !e.Capture.SourceAccepted {
			continue
		}
		c := e.Capture
		k := sourceKeyString(c.Source.Source)
		if c.Source.Kind == "delete" {
			delete(active, k)
		} else if c.Command.EvidenceClass == "recorded_social_unqualified" {
			active[k] = true
		}
	}
	return active
}

// archivedSourceActive reads a source the working journal no longer holds
// from the archive, so a repost of an older post still starts research.
func archivedSourceActive(ctx context.Context, store storage.SocialWatchStore, s socialwatch.SourceRef) bool {
	catalog, err := socialHistoryWith(ctx, store, socialwatch.SourceKey(s))
	return err == nil && activeSocialSources(catalog.History)[sourceKeyString(s)]
}

func (w *SocialBlueskyWorker) Cycle(ctx context.Context, store storage.SocialWatchStore, now time.Time) (err error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	now = now.UTC()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	statuses := map[string]BlueskyWatchStatus{}
	var failures []error
	var failedRefs []string
	var lastCode string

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
			w.lastErrorCode = "social_bluesky_cycle_failed"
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

	activeItems, err := w.journal.ActiveItems()
	if err != nil {
		lastCode = "bluesky_journal_unavailable"
		return err
	}
	activeByWatch := map[string][]bluesky.RetainedItem{}
	for _, item := range activeItems {
		activeByWatch[item.WatchID] = append(activeByWatch[item.WatchID], item)
	}

	// Track active non-deleted sources in SocialWatchStore so resolved reposts
	// can request research safely while external/deleted parents stay unqueued.
	activeSources := activeSocialSources(history.History)

	var candidates []blueskyCandidate
	checks := stockChecksPerCycle
	type deletionCandidate struct {
		watchID      string
		policySHA256 string
		did          string
		item         bluesky.RetainedItem
	}
	var deletions []deletionCandidate
	// One 200 response with an empty list is not proof of deletion: an item
	// must be absent from two consecutive polls.
	missing := map[string]bool{}
	absent := func(d deletionCandidate) {
		key := d.watchID + "\x00" + d.item.PostURI
		missing[key] = true
		if w.missing[key] {
			deletions = append(deletions, d)
		}
	}

	for _, view := range history.Watches {
		p := view.Policy.Command.Policy
		if p.Provider != "bluesky" {
			continue
		}
		if !p.Enabled {
			statuses[p.ID] = BlueskyWatchStatus{
				Status:    "watch_disabled",
				CheckedAt: now,
			}
			continue
		}

		prof, profErr := w.source.GetProfile(ctx, p.AccountID)
		if recErr := w.journal.RecordRaw(p.ID, p.AccountID, prof.Capture, profErr); recErr != nil {
			lastCode = "bluesky_journal_unavailable"
			return recErr
		}
		if profErr != nil {
			st, code := classifyBlueskyError(profErr)
			statuses[p.ID] = BlueskyWatchStatus{Status: st, ErrorCode: code, CheckedAt: now}
			lastCode = code
			failedRefs = append(failedRefs, "watch:"+p.ID)
			failures = append(failures, fmt.Errorf("watch %s profile: %w", p.ID, profErr))
			continue
		}

		feed, feedErr := w.source.GetAuthorFeed(ctx, p.AccountID, socialBlueskyFeedLimit)
		if recErr := w.journal.RecordRaw(p.ID, p.AccountID, feed.Capture, feedErr); recErr != nil {
			lastCode = "bluesky_journal_unavailable"
			return recErr
		}
		if feedErr != nil {
			st, code := classifyBlueskyError(feedErr)
			statuses[p.ID] = BlueskyWatchStatus{Status: st, Handle: prof.Profile.Handle, ErrorCode: code, CheckedAt: now}
			lastCode = code
			failedRefs = append(failedRefs, "watch:"+p.ID)
			failures = append(failures, fmt.Errorf("watch %s feed: %w", p.ID, feedErr))
			continue
		}

		watchStatus := BlueskyWatchStatus{
			Status:                 "connector_active",
			Handle:                 prof.Profile.Handle,
			CheckedAt:              now,
			ProviderAccessVerified: true,
		}
		stockFailed := func(code string, err error) {
			watchStatus.Status, watchStatus.ErrorCode, watchStatus.ProviderAccessVerified = code, code, false
			lastCode = code
			failedRefs = append(failedRefs, "watch:"+p.ID)
			failures = append(failures, fmt.Errorf("watch %s: %w", p.ID, err))
		}
		if p.AnyStock && w.stocks == nil {
			stockFailed("stock_check_not_configured", errors.New("any-stock intake needs the market view"))
		}

		// Detect deletions of previously retained original posts via getPosts,
		// and deletions of recent reposts absent from the active feed window.
		watchActive := activeByWatch[p.ID]
		var postURIs []string
		var activeReposts []bluesky.RetainedItem
		for _, item := range watchActive {
			firstReceived := item.ReceivedAt
			if firstReceived.IsZero() {
				firstReceived = item.OccurredAt
			}
			if item.Kind == "repost" {
				activeReposts = append(activeReposts, item)
			} else if now.Sub(firstReceived) <= socialBlueskyDeletionRecheck {
				postURIs = append(postURIs, item.PostURI)
			}
		}
		if len(postURIs) > 0 {
			postsRes, postsErr := w.source.GetPosts(ctx, postURIs)
			for _, cap := range postsRes.Captures {
				if recErr := w.journal.RecordRaw(p.ID, p.AccountID, cap, postsErr); recErr != nil {
					lastCode = "bluesky_journal_unavailable"
					return recErr
				}
			}
			if postsErr != nil {
				st, code := classifyBlueskyError(postsErr)
				watchStatus = BlueskyWatchStatus{Status: st, Handle: prof.Profile.Handle, ErrorCode: code, CheckedAt: now}
				lastCode = code
				failedRefs = append(failedRefs, "watch:"+p.ID)
				failures = append(failures, fmt.Errorf("watch %s getPosts: %w", p.ID, postsErr))
			} else {
				for _, item := range watchActive {
					if slices.Contains(postURIs, item.PostURI) && !postsRes.Present[item.PostURI] {
						absent(deletionCandidate{
							watchID:      p.ID,
							policySHA256: view.Policy.SHA256,
							did:          p.AccountID,
							item:         item,
						})
					}
				}
			}
		}

		if len(activeReposts) > 0 {
			presentReposts := map[string]bool{}
			var oldestFeedAt time.Time
			for _, item := range feed.Items {
				itemAt := item.CreatedAt
				if item.Repost != nil {
					presentReposts[item.Repost.URI] = true
					itemAt = item.Repost.IndexedAt
				}
				if oldestFeedAt.IsZero() || itemAt.Before(oldestFeedAt) {
					oldestFeedAt = itemAt
				}
			}
			for _, item := range activeReposts {
				if !presentReposts[item.PostURI] && (len(feed.Items) == 0 || item.OccurredAt.After(oldestFeedAt)) {
					absent(deletionCandidate{
						watchID:      p.ID,
						policySHA256: view.Policy.SHA256,
						did:          p.AccountID,
						item:         item,
					})
				}
			}
		}

		minAt := view.Policy.RegisteredAt.Add(-time.Duration(p.MaxObservationDelaySeconds) * time.Second)
		for _, item := range feed.Items {
			postURI := item.URI
			kind := "post"
			occurredAt := item.CreatedAt
			var repostOf *socialwatch.SourceRef
			if item.Repost != nil {
				postURI = item.Repost.URI
				kind = "repost"
				occurredAt = item.Repost.IndexedAt
				repostOf = &socialwatch.SourceRef{
					Provider:  "bluesky",
					AccountID: item.AuthorDID,
					PostID:    item.URI,
				}
			}
			if occurredAt.Before(minAt) || occurredAt.After(now) {
				continue
			}
			retained, hasErr := w.journal.HasRetained(p.ID, postURI)
			if hasErr != nil {
				lastCode = "bluesky_journal_unavailable"
				return hasErr
			}
			if retained {
				continue
			}
			var symbols []string
			if p.AnyStock {
				found, ok, checkErr := w.namedStocks(ctx, bluesky.ExtractCashtags(item.Text, item.Facets), now, &checks)
				if checkErr != nil {
					stockFailed("stock_check_unavailable", checkErr)
				}
				if !ok {
					continue // read again next cycle
				}
				symbols = found
			} else {
				symbols = bluesky.ExtractSymbols(item.Text, item.Facets, p.Symbols)
			}
			if len(symbols) == 0 {
				continue
			}
			candidates = append(candidates, blueskyCandidate{
				watchID:      p.ID,
				policySHA256: view.Policy.SHA256,
				behavior:     p.Behavior,
				delaySeconds: p.MaxObservationDelaySeconds,
				did:          p.AccountID,
				postURI:      postURI,
				kind:         kind,
				occurredAt:   occurredAt,
				text:         item.Text,
				symbols:      symbols,
				repostOf:     repostOf,
				receivedAt:   feed.Capture.CompletedAt,
				bodySHA256:   workerplan.Digest(feed.Capture.Body),
			})
		}

		statuses[p.ID] = watchStatus
	}
	w.missing = missing

	// Sort chronologically with original posts before reposts so cross-watch
	// reposts resolve against parents committed in the same poll cycle.
	slices.SortFunc(candidates, func(a, b blueskyCandidate) int {
		if !a.occurredAt.Equal(b.occurredAt) {
			if a.occurredAt.Before(b.occurredAt) {
				return -1
			}
			return 1
		}
		if a.kind != b.kind {
			if a.kind == "post" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.postURI, b.postURI)
	})

	for _, c := range candidates {
		if ctx.Err() != nil {
			return errors.Join(append(failures, ctx.Err())...)
		}
		original := socialwatch.Original{
			Schema:     "mantik-social-recording-v1",
			Source:     socialwatch.SourceRef{Provider: "bluesky", AccountID: c.did, PostID: c.postURI},
			Revision:   1,
			Kind:       c.kind,
			OccurredAt: c.occurredAt,
			ObservedAt: now,
			Text:       c.text,
			Symbols:    c.symbols,
			RepostOf:   c.repostOf,
		}
		raw, marshalErr := json.Marshal(original)
		if marshalErr != nil {
			failures = append(failures, marshalErr)
			continue
		}
		requestResearch := c.behavior == "research" && now.Sub(c.occurredAt) <= time.Duration(c.delaySeconds)*time.Second
		if requestResearch && c.kind == "repost" {
			requestResearch = c.repostOf != nil && (activeSources[sourceKeyString(*c.repostOf)] || archivedSourceActive(ctx, store, *c.repostOf))
		}
		capID := blueskyCaptureID(c.watchID, c.postURI, 1)
		cmd := socialwatch.CaptureCommand{
			RequestResearch: requestResearch,
			ID:              capID,
			ReceiverID:      history.ReceiverID,
			WatchID:         c.watchID,
			PolicySHA256:    c.policySHA256,
			EvidenceClass:   "recorded_social_unqualified",
			Original:        string(raw),
			OriginalSHA256:  workerplan.Digest(raw),
		}
		receipt, applyErr := store.ApplySocialCommand(ctx, socialwatch.Command{Capture: &cmd}, func() time.Time { return now })
		if applyErr != nil {
			st, code := classifyBlueskyError(applyErr)
			if cur, ok := statuses[c.watchID]; ok {
				cur.Status, cur.ErrorCode, cur.ProviderAccessVerified = st, code, false
				statuses[c.watchID] = cur
			}
			lastCode = code
			failedRefs = append(failedRefs, "watch:"+c.watchID)
			failures = append(failures, fmt.Errorf("watch %s capture %s: %w", c.watchID, capID, applyErr))
			continue
		}
		if receipt.Entry.Capture != nil {
			if recErr := w.journal.RecordRetained(bluesky.RetainedItem{
				WatchID:       c.watchID,
				AccountDID:    c.did,
				PostURI:       c.postURI,
				Kind:          c.kind,
				RepostOfDID:   repostDID(c.repostOf),
				RepostOfURI:   repostURI(c.repostOf),
				OccurredAt:    c.occurredAt,
				CaptureID:     capID,
				CaptureSHA256: receipt.Entry.Capture.SHA256,
				ReceivedAt:    c.receivedAt,
				BodySHA256:    c.bodySHA256,
			}); recErr != nil {
				lastCode = "bluesky_journal_unavailable"
				return recErr
			}
			if receipt.Entry.Capture.SourceAccepted {
				activeSources[sourceKeyString(original.Source)] = true
			}
		}
	}

	for _, d := range deletions {
		if ctx.Err() != nil {
			return errors.Join(append(failures, ctx.Err())...)
		}
		occurredAt := now
		if d.item.OccurredAt.After(occurredAt) {
			occurredAt = d.item.OccurredAt
		}
		original := socialwatch.Original{
			Schema:     "mantik-social-recording-v1",
			Source:     socialwatch.SourceRef{Provider: "bluesky", AccountID: d.did, PostID: d.item.PostURI},
			Revision:   2,
			Kind:       "delete",
			OccurredAt: occurredAt,
			ObservedAt: occurredAt,
			Text:       "",
			Symbols:    []string{},
		}
		raw, marshalErr := json.Marshal(original)
		if marshalErr != nil {
			failures = append(failures, marshalErr)
			continue
		}
		capID := blueskyCaptureID(d.watchID, d.item.PostURI, 2)
		cmd := socialwatch.CaptureCommand{
			ID:             capID,
			ReceiverID:     history.ReceiverID,
			WatchID:        d.watchID,
			PolicySHA256:   d.policySHA256,
			EvidenceClass:  "recorded_social_unqualified",
			Original:       string(raw),
			OriginalSHA256: workerplan.Digest(raw),
		}
		receipt, applyErr := store.ApplySocialCommand(ctx, socialwatch.Command{Capture: &cmd}, func() time.Time { return occurredAt })
		if applyErr != nil {
			st, code := classifyBlueskyError(applyErr)
			if cur, ok := statuses[d.watchID]; ok {
				cur.Status, cur.ErrorCode, cur.ProviderAccessVerified = st, code, false
				statuses[d.watchID] = cur
			}
			lastCode = code
			failedRefs = append(failedRefs, "watch:"+d.watchID)
			failures = append(failures, fmt.Errorf("watch %s delete %s: %w", d.watchID, capID, applyErr))
			continue
		}
		if receipt.Entry.Capture != nil {
			if recErr := w.journal.RecordDeleted(bluesky.DeletedItem{
				WatchID:       d.watchID,
				AccountDID:    d.did,
				PostURI:       d.item.PostURI,
				DeletedAt:     occurredAt,
				CaptureID:     capID,
				CaptureSHA256: receipt.Entry.Capture.SHA256,
			}); recErr != nil {
				lastCode = "bluesky_journal_unavailable"
				return recErr
			}
			delete(activeSources, sourceKeyString(original.Source))
		}
	}

	return errors.Join(failures...)
}

func repostDID(ref *socialwatch.SourceRef) string {
	if ref == nil {
		return ""
	}
	return ref.AccountID
}

func repostURI(ref *socialwatch.SourceRef) string {
	if ref == nil {
		return ""
	}
	return ref.PostID
}

// WatchStatus enriches a WatchView for a Bluesky watch with its latest
// connector verification state.
func (w *SocialBlueskyWorker) WatchStatus(view socialwatch.WatchView) socialwatch.WatchView {
	if w == nil || view.Policy.Command.Policy.Provider != "bluesky" {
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
	view.ConnectorHandle = st.Handle
	view.ConnectorError = st.ErrorCode
	view.LastCheckedAt = st.CheckedAt
	view.ProviderAccessVerified = st.ProviderAccessVerified
	view.DispatchAvailable = w.automaticDispatch && p.Behavior == "research" && st.ProviderAccessVerified
	return view
}

// Readiness reports whether the Bluesky intake connector is configured, live,
// and free of account or connector failures.
func (w *SocialBlueskyWorker) Readiness(now time.Time) domain.CapabilityReadiness {
	cap := domain.CapabilityReadiness{
		Status:       "not_configured",
		Code:         "social_bluesky_not_configured",
		EvidenceRefs: []string{},
	}
	if w == nil {
		return cap
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.at.IsZero() || now.Before(w.completed) || now.Sub(w.completed) > 2*time.Minute {
		cap.Status = "degraded"
		cap.Code = "social_bluesky_stale"
		return cap
	}
	if w.failure {
		cap.Status = "degraded"
		cap.Code = w.lastErrorCode
		if cap.Code == "" {
			cap.Code = "social_bluesky_cycle_failed"
		}
		cap.EvidenceRefs = append([]string(nil), w.failedWatches...)
		return cap
	}
	cap.Ready = true
	cap.Status = "ready"
	cap.Code = "social_bluesky_current"
	return cap
}

// Run polls enabled Bluesky watches immediately and repeats every 30 seconds.
func (w *SocialBlueskyWorker) Run(ctx context.Context, store storage.SocialWatchStore, clock Clock) {
	for ctx.Err() == nil {
		cycleCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		if err := w.Cycle(cycleCtx, store, clock.Now()); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("bluesky intake cycle failed", "error", err)
		}
		cancel()
		if err := clock.Wait(ctx, SocialBlueskyWorkerInterval); err != nil {
			return
		}
	}
}
