package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/feedcollector"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

const PaperRetentionWorkerInterval = time.Minute
const PaperRetentionWorkerCapability = "paper_retention"

type PaperRetentionWorkerStore interface {
	storage.PaperDecisionStore
	storage.PaperOutcomeStore
	storage.PaperRecordArchiveStore
	storage.PaperRetirementStore
	storage.FeedEvidenceStore
	storage.FeedRetentionStore
	storage.SocialWatchStore
	storage.SocialResearchDispatchStore
	storage.SocialArchiveStore
	storage.SECMarketResearchStore
	storage.SECMarketArchiveStore
	storage.CappedBookStore
}

// PaperRetentionLimits are the active counts at which the worker starts to
// archive and retire. They sit at half of each working limit, so a writer
// keeps room while records wait for a pending outcome or an open allocation.
type PaperRetentionLimits struct {
	Decisions, Outcomes, Publications, Admissions, Commands int
}

var DefaultPaperRetentionLimits = PaperRetentionLimits{
	Decisions:    storage.MaxPaperDecisions / 2,
	Outcomes:     storage.MaxPaperOutcomes / 2,
	Publications: storage.MaxFeedEvidence / 2,
	Admissions:   feedcollector.MaxAdmissions / 2,
	Commands:     feedcollector.MaxCommands / 2,
}

func (l PaperRetentionLimits) valid() bool {
	return l.Decisions > 0 && l.Outcomes > 0 && l.Publications > 0 && l.Admissions > 0 && l.Commands > 0
}

// PaperRetentionState remembers the active counts at the last archive that
// retired nothing. Every new archive holds the whole active set, so the worker
// waits for growth before it writes another one. A restart forgets this and
// costs at most one extra archive of each kind.
type PaperRetentionState struct {
	paperArchived bool
	paperCount    int
	feedRotated   bool
	feedCount     int
	socialKept    time.Time
	socialChecked time.Time
	secChecked    time.Time
}

// PaperRetentionReport lists what one cycle wrote. Nil means the step did not
// run. None of these receipts grants admission, execution or qualification.
type PaperRetentionReport struct {
	Archive    *storage.PaperRecordArchiveReceipt `json:"archive,omitempty"`
	Retirement *storage.PaperRetirementReceipt    `json:"retirement,omitempty"`
	Rotation   *storage.FeedArchiveReceipt        `json:"rotation,omitempty"`
	Social     *storage.SocialRotationReceipt     `json:"social,omitempty"`
	SECMarket  *storage.SECMarketRotationReceipt  `json:"sec_market,omitempty"`
}

// RunPaperRetentionCycle retires sealed paper records, rotates feed sources and
// archives old social entries once an active count reaches its limit. The storage owners decide what may
// leave; this cycle only decides when to ask. Paper records go first because
// feed rotation keeps every source an active decision or outcome still reads.
// Each step commits on its own, so a later error keeps the earlier results.
func RunPaperRetentionCycle(ctx context.Context, store PaperRetentionWorkerStore, clock Clock, limits PaperRetentionLimits, state *PaperRetentionState) (PaperRetentionReport, error) {
	var report PaperRetentionReport
	if clock == nil || state == nil || !limits.valid() {
		return report, storage.ErrPaperRetirementInvalid
	}
	cycleCtx, cancel := context.WithTimeout(ctx, raceDeadlineScale*50*time.Second)
	defer cancel()
	err := retainPaperAndFeed(cycleCtx, store, clock, limits, state, &report)
	// The social journal has its own limits, so a paper or feed failure does
	// not hold it back, and its failure does not hide theirs.
	err = errors.Join(err, rotateSocial(cycleCtx, store, clock, state, &report))
	// The insider-filing cases have their own limit and are checked on their own.
	err = errors.Join(err, rotateSECMarket(cycleCtx, store, clock, state, &report))
	return report, err
}

func retainPaperAndFeed(cycleCtx context.Context, store PaperRetentionWorkerStore, clock Clock, limits PaperRetentionLimits, state *PaperRetentionState, report *PaperRetentionReport) error {
	decisions, err := store.PaperDecisions(cycleCtx, evaluateOwnedPaperDecision)
	if err != nil {
		return err
	}
	outcomes, err := store.PaperOutcomes(cycleCtx, evaluateOwnedPaperDecision, evaluateOwnedPaperOutcome)
	if err != nil {
		return err
	}
	owner := decisions.ReceiverID
	if outcomes.ReceiverID != owner {
		return storage.ErrPaperRetirementConflict
	}
	if len(decisions.Records) >= limits.Decisions || len(outcomes.Records) >= limits.Outcomes {
		if err := retirePaperRecords(cycleCtx, store, clock, owner, len(decisions.Records)+len(outcomes.Records), max(1, (limits.Decisions+limits.Outcomes)/8), state, report); err != nil {
			return err
		}
	}
	feed, err := store.FeedEvidence(cycleCtx)
	if err != nil {
		return err
	}
	if feed.ReceiverID != owner {
		return storage.ErrPaperRetirementConflict
	}
	count := len(feed.Records) + len(feed.Collectors.Admissions) + len(feed.Collectors.Commands)
	if len(feed.Records) < limits.Publications && len(feed.Collectors.Admissions) < limits.Admissions && len(feed.Collectors.Commands) < limits.Commands {
		return nil
	}
	if state.feedRotated && count < state.feedCount+max(1, limits.Publications/4) {
		return nil
	}
	rotation, err := store.RotateFeed(cycleCtx, owner, clock.Now, validateFeedArchiveSource, evaluateOwnedPaperDecision, evaluateOwnedPaperOutcome)
	if err != nil {
		return err
	}
	report.Rotation = &rotation
	state.feedRotated, state.feedCount = true, count
	if r := rotation.Retention; r != nil {
		state.feedCount -= r.PublicationsRetired + r.AdmissionsRetired + r.CommandsRetired
	}
	return nil
}

// socialRetry is how long the worker waits after a social rotation that moved
// nothing. Entries leave by age, so time alone can free some.
const socialRetry = time.Hour

// socialCheck is how often the worker measures the social journal. Reading
// the dispatch list locks the routing rows, and the journal grows by a few
// posts an hour.
const socialCheck = 10 * time.Minute

// rotateSocial archives old social entries and finished dispatches once the
// working journal or the dispatch list reaches half its limit. Storage keeps
// recent entries, open cases and pending requests. This step adds the copy-follow
// records whose orders the capped books still show as working or holding
// shares, so the follow-exit worker keeps finding them.
func rotateSocial(ctx context.Context, store PaperRetentionWorkerStore, clock Clock, state *PaperRetentionState, report *PaperRetentionReport) error {
	now := clock.Now()
	if !state.socialKept.IsZero() && now.Sub(state.socialKept) < socialRetry || !state.socialChecked.IsZero() && now.Sub(state.socialChecked) < socialCheck {
		return nil
	}
	state.socialChecked = now
	history, err := store.SocialHistory(ctx)
	if err != nil {
		return err
	}
	dispatches, err := store.SocialResearchDispatches(ctx)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(history.Journal())
	if err != nil {
		return err
	}
	if len(history.History) < socialwatch.MaxEntries/2 && len(raw) < socialwatch.MaxJournalBytes/2 && len(dispatches.Records) < storage.MaxSocialResearchDispatches/2 {
		return nil
	}
	receipt, err := store.RotateSocial(ctx, history.ReceiverID, clock.Now, unfinishedFollows(ctx, store, history))
	if err != nil {
		return err
	}
	report.Social = &receipt
	state.socialKept = time.Time{}
	if receipt.Unchanged {
		state.socialKept = now
	}
	return nil
}

// rotateSECMarket moves finished insider-filing cases to the archive, so the
// room for new ones counts only cases still working. A case is finished when
// its research is written and the case is closed; storage keeps it in the
// working list until the day it opened has passed. Nothing is deleted.
func rotateSECMarket(ctx context.Context, store PaperRetentionWorkerStore, clock Clock, state *PaperRetentionState, report *PaperRetentionReport) error {
	now := clock.Now()
	if !state.secChecked.IsZero() && now.Sub(state.secChecked) < socialCheck {
		return nil
	}
	state.secChecked = now
	cases, err := store.SECMarketResearch(ctx)
	if err != nil || len(cases.Records) == 0 {
		return err
	}
	receipt, err := store.RotateSECMarket(ctx, clock.Now)
	if err != nil {
		return err
	}
	if !receipt.Unchanged {
		report.SECMarket = &receipt
	}
	return nil
}

// unfinishedFollows names the copy-follow records an exit or placement may
// still need: an execution intent whose order the book reserved but no
// placement records, a buy placement with shares or orders left, and a sell
// placement whose order may still fill, with every exit of those placements.
// A book that cannot be read keeps its records.
func unfinishedFollows(ctx context.Context, store storage.CappedBookStore, history socialwatch.Catalog) []string {
	books := map[string]account.CappedState{}
	failed := map[string]bool{}
	book := func(id string) (account.CappedState, bool) {
		if state, ok := books[id]; ok || failed[id] {
			return state, ok
		}
		state, err := store.CappedBook(ctx, id)
		if err != nil {
			failed[id] = true
			return state, false
		}
		books[id] = state
		return state, true
	}
	var needs []string
	placed := map[string]bool{}
	for _, placement := range history.FollowPlacements {
		placed[placement.IntentID] = true
		state, ok := book(placement.BookID)
		if ok {
			progress, err := followExitProgressOf(state, placement)
			if ok = err == nil; ok && placement.Side == "buy" {
				ok, err = followPlacementFinished(state, placement, progress)
				ok = ok && err == nil
			} else if ok {
				ok = !progress.EntryLive
			}
		}
		if ok {
			continue
		}
		needs = append(needs, socialwatch.RecordKey(placement.ID))
		for _, exit := range history.FollowExits {
			if exit.PlacementID == placement.ID {
				needs = append(needs, socialwatch.RecordKey(exit.ID))
			}
		}
	}
	for _, intent := range history.FollowExecutionIntents {
		if placed[intent.ID] {
			continue
		}
		if state, ok := book(intent.BookID); !ok || followReserve(state, socialwatch.FollowClientOrderID(intent.ID)) != nil {
			needs = append(needs, socialwatch.RecordKey(intent.ID))
		}
	}
	return needs
}

// retirePaperRecords asks the retirement owner first. It writes a new archive
// only when that would let a record retire: one the head archive does not
// hold, or one a custody checkpoint binds at the head epoch.
func retirePaperRecords(ctx context.Context, store PaperRetentionWorkerStore, clock Clock, owner string, count, step int, state *PaperRetentionState, report *PaperRetentionReport) error {
	retire := func() (storage.PaperRetirementReceipt, error) {
		r, err := store.RetirePaperRecords(ctx, owner, evaluateOwnedPaperDecision, evaluateOwnedPaperOutcome)
		if err == nil {
			report.Retirement = &r
		}
		return r, err
	}
	r, err := retire()
	if err != nil {
		return err
	}
	if len(r.Retired) > 0 {
		state.paperArchived = false
		return nil
	}
	if r.Epoch != 0 && r.Retained.Unsealed+r.Retained.OutcomeUnsealed+r.Retained.CustodyBound == 0 {
		return nil
	}
	if state.paperArchived && count < state.paperCount+step {
		return nil
	}
	archive, err := store.ArchivePaperRecords(ctx, owner, clock.Now, evaluateOwnedPaperDecision, evaluateOwnedPaperOutcome)
	if err != nil {
		return err
	}
	report.Archive = &archive
	state.paperArchived, state.paperCount = true, count
	if archive.Duplicate {
		return nil
	}
	if r, err = retire(); err != nil {
		return err
	}
	if len(r.Retired) > 0 {
		state.paperArchived = false
	}
	return nil
}

// RunPaperRetentionWorker recovers immediately, then checks every minute. Its
// health is separate from protective monitoring and grants no qualification.
func RunPaperRetentionWorker(ctx context.Context, store PaperRetentionWorkerStore, worker string, clock Clock) {
	pending := pendingFailure{}
	state := &PaperRetentionState{}
	defer func() {
		recordWorkerCycle(context.Background(), store, worker, PaperRetentionWorkerCapability, clock, PaperRetentionWorkerInterval, nil, true, &pending)
	}()
	for {
		if ctx.Err() != nil {
			return
		}
		report, err := RunPaperRetentionCycle(ctx, store, clock, DefaultPaperRetentionLimits, state)
		if ctx.Err() != nil {
			return
		}
		recordWorkerCycle(ctx, store, worker, PaperRetentionWorkerCapability, clock, PaperRetentionWorkerInterval, err, false, &pending)
		if err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("paper retention cycle failed", "error", err)
		}
		if r := report.Retirement; r != nil && len(r.Retired) > 0 {
			slog.Info("paper records retired", "epoch", r.Epoch, "decisions", r.Decisions, "outcomes", r.Outcomes, "reviews", r.Reviews)
		}
		if r := report.Rotation; r != nil && r.Retention != nil && !r.Retention.Duplicate {
			slog.Info("feed sources rotated", "sequence", r.Retention.Sequence, "publications", r.Retention.PublicationsRetired, "admissions", r.Retention.AdmissionsRetired, "commands", r.Retention.CommandsRetired)
		}
		if r := report.Social; r != nil && r.Archived != nil && !r.Unchanged {
			slog.Info("social journal rotated", "archived_through", r.Archived.Through, "entries", r.Entries, "working", r.Working, "dispatches", r.Dispatches)
		}
		if r := report.SECMarket; r != nil {
			slog.Info("insider-filing cases archived", "archived", r.Archived, "working", r.Working, "total", r.Total)
		}
		if err := clock.Wait(ctx, PaperRetentionWorkerInterval); err != nil {
			return
		}
	}
}
