package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/cappedbook"
	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/routing"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"
)

// followIntentLife bounds the age of an execution intent at placement, and so of
// the price it was sized from. It is the exit worker's quote freshness bound.
const followIntentLife = time.Minute

var followFeePattern = regexp.MustCompile(`^\d+(\.\d+)?$`)

func sameInt64Ptr(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func socialWatchError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, socialwatch.ErrInvalid), errors.Is(err, routing.ErrInvalid):
		write(w, 422, map[string]string{"error": err.Error()})
	case errors.Is(err, routing.ErrConflict), errors.Is(err, socialwatch.ErrConflict), errors.Is(err, socialwatch.ErrCapacity), errors.Is(err, storage.ErrReceiverMismatch):
		write(w, 409, map[string]string{"error": err.Error()})
	case errors.Is(err, socialwatch.ErrNotFound):
		write(w, 404, map[string]string{"error": err.Error()})
	default:
		write(w, 503, map[string]string{"error": "social watch storage unavailable"})
	}
}

// socialHistoryWith reads the working journal. When the entry a key names has
// moved to the archive, it reads again with that entry and what it cites, so a
// record is still found by ID.
func socialHistoryWith(ctx context.Context, backend storage.SocialWatchStore, key string) (socialwatch.Catalog, error) {
	all, err := backend.SocialHistory(ctx)
	archive, ok := backend.(storage.SocialArchiveStore)
	if err != nil || !ok || all.Archived == nil || slices.ContainsFunc(all.History, func(e socialwatch.Entry) bool { return slices.Contains(e.Keys(), key) }) {
		return all, err
	}
	return archive.SocialHistoryWith(ctx, []string{key})
}

func socialWatchRoutes(mux *http.ServeMux, store storage.Store, clock Clock, blueskyWorker *SocialBlueskyWorker, secWorker *SecCopyWorker, paperBroker cappedbook.Broker) {
	blueskyIntake := blueskyWorker
	if dispatcher, ok := store.(storage.SocialResearchDispatchStore); ok {
		mux.HandleFunc("POST /v1/social-research-dispatches", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RawQuery != "" || r.URL.ForceQuery {
				socialWatchError(w, socialwatch.ErrInvalid)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 4096)
			defer r.Body.Close()
			raw, err := io.ReadAll(r.Body)
			var c storage.SocialResearchDispatchCommand
			if err != nil || workerplan.ReadBoundedShape(raw, &c, 4096) != nil {
				socialWatchError(w, socialwatch.ErrInvalid)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			v, err := dispatcher.DispatchSocialResearch(ctx, c, clock.Now)
			if err != nil {
				socialWatchError(w, err)
				return
			}
			code := 201
			if v.Duplicate {
				code = 200
			}
			write(w, code, v)
		})
		mux.HandleFunc("GET /v1/social-research-dispatches", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RawQuery != "" || r.URL.ForceQuery {
				socialWatchError(w, socialwatch.ErrInvalid)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			v, err := dispatcher.SocialResearchDispatches(ctx)
			if err != nil {
				socialWatchError(w, err)
				return
			}
			write(w, 200, v)
		})
	}
	backend, ok := store.(storage.SocialWatchStore)
	if !ok {
		return
	}
	post := func(w http.ResponseWriter, r *http.Request, policy bool) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		limit := int64(64 << 10)
		if policy || r.Pattern == "POST /v1/social-research-requests" || r.Pattern == "POST /v1/copy-follow-proposals" || r.Pattern == "POST /v1/copy-follow-acceptances" {
			limit = 4096
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		var c socialwatch.Command
		if r.Pattern == "POST /v1/copy-follow-acceptances" {
			var selected socialwatch.FollowAcceptCommand
			if workerplan.ReadBoundedShape(raw, &selected, int(limit)) != nil || selected.Validate() != nil {
				socialWatchError(w, socialwatch.ErrInvalid)
				return
			}
			c.FollowAccept = &selected
		} else if r.Pattern == "POST /v1/copy-follow-proposals" {
			var selected socialwatch.FollowCommand
			if workerplan.ReadBoundedShape(raw, &selected, int(limit)) != nil || selected.Validate() != nil {
				socialWatchError(w, socialwatch.ErrInvalid)
				return
			}
			c.Follow = &selected
		} else if r.Pattern == "POST /v1/social-research-requests" {
			var selected socialwatch.ResearchCommand
			if workerplan.ReadBoundedShape(raw, &selected, int(limit)) != nil || selected.Validate() != nil {
				socialWatchError(w, socialwatch.ErrInvalid)
				return
			}
			c.Research = &selected
		} else if policy {
			var p socialwatch.PolicyCommand
			if workerplan.ReadBoundedShape(raw, &p, int(limit)) != nil || p.Validate() != nil {
				socialWatchError(w, socialwatch.ErrInvalid)
				return
			}
			if r.Pattern == "POST /v1/copy-watches" && p.Policy.Behavior == "configured_rule" {
				socialWatchError(w, socialwatch.ErrInvalid)
				return
			}
			c.Policy = &p
		} else {
			var p socialwatch.CaptureCommand
			if workerplan.ReadBoundedShape(raw, &p, int(limit)) != nil {
				socialWatchError(w, socialwatch.ErrInvalid)
				return
			}
			if _, err := p.Decode(); err != nil {
				socialWatchError(w, err)
				return
			}
			if r.Pattern == "POST /v1/copy-recordings" {
				o, _ := p.Decode()
				if o.Schema != socialwatch.CopyRecordingSchema {
					socialWatchError(w, socialwatch.ErrInvalid)
					return
				}
			}
			c.Capture = &p
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		receipt, err := backend.ApplySocialCommand(ctx, c, clock.Now)
		if err != nil {
			socialWatchError(w, err)
			return
		}
		code := 201
		if receipt.Duplicate {
			code = 200
		}
		write(w, code, receipt)
	}
	mux.HandleFunc("POST /v1/social-research-requests", func(w http.ResponseWriter, r *http.Request) { post(w, r, false) })
	mux.HandleFunc("POST /v1/copy-follow-proposals", func(w http.ResponseWriter, r *http.Request) { post(w, r, false) })
	mux.HandleFunc("POST /v1/copy-follow-acceptances", func(w http.ResponseWriter, r *http.Request) { post(w, r, false) })
	mux.HandleFunc("POST /v1/social-watches", func(w http.ResponseWriter, r *http.Request) { post(w, r, true) })
	mux.HandleFunc("POST /v1/social-recordings", func(w http.ResponseWriter, r *http.Request) { post(w, r, false) })
	mux.HandleFunc("POST /v1/copy-watches", func(w http.ResponseWriter, r *http.Request) { post(w, r, true) })
	mux.HandleFunc("POST /v1/copy-recordings", func(w http.ResponseWriter, r *http.Request) { post(w, r, false) })
	read := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		all, err := backend.SocialHistory(ctx)
		if err != nil {
			socialWatchError(w, err)
			return
		}
		if blueskyIntake != nil {
			for i := range all.Watches {
				all.Watches[i] = blueskyIntake.WatchStatus(all.Watches[i])
			}
		}
		if secWorker != nil {
			for i := range all.Watches {
				all.Watches[i] = secWorker.WatchStatus(all.Watches[i])
			}
		}
		if id := r.PathValue("id"); id != "" {
			for _, v := range all.Watches {
				if v.Policy.Command.Policy.ID == id {
					write(w, 200, v)
					return
				}
			}
			socialWatchError(w, socialwatch.ErrNotFound)
			return
		}
		write(w, 200, all)
	}
	applicability := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		all, err := socialHistoryWith(ctx, backend, socialwatch.CommandKey(r.PathValue("id")))
		if err != nil {
			socialWatchError(w, err)
			return
		}
		result, err := socialwatch.InspectApplicability(all.Journal(), r.PathValue("id"), clock.Now())
		if err != nil {
			socialWatchError(w, err)
			return
		}
		write(w, http.StatusOK, result)
	}
	// A retained recording is immutable source material, not current applicability.
	// SocialHistory replays the complete owner and returns only after COMMIT.
	recording := func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		all, err := socialHistoryWith(ctx, backend, socialwatch.CommandKey(id))
		if err != nil {
			// Invalid durable source data is an owner failure, not a bad GET.
			write(w, http.StatusServiceUnavailable, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		copyOnly := r.Pattern == "GET /v1/copy-recordings/{id}"
		for _, entry := range all.History {
			c := entry.Capture
			if c != nil && c.Command.ID == id && (c.Source.Schema == socialwatch.CopyRecordingSchema) == copyOnly {
				write(w, http.StatusOK, c)
				return
			}
		}
		socialWatchError(w, socialwatch.ErrNotFound)
	}
	mux.HandleFunc("GET /v1/social-research-requests/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		history, err := socialHistoryWith(ctx, backend, socialwatch.RecordKey(id))
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		for _, request := range history.ResearchRequests {
			if request.ID == id {
				write(w, 200, request)
				return
			}
		}
		socialWatchError(w, socialwatch.ErrNotFound)
	})
	mux.HandleFunc("GET /v1/copy-follow-proposals/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		history, err := socialHistoryWith(ctx, backend, socialwatch.RecordKey(id))
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		for _, proposal := range history.FollowProposals {
			if proposal.ID == id {
				write(w, 200, proposal)
				return
			}
		}
		socialWatchError(w, socialwatch.ErrNotFound)
	})
	mux.HandleFunc("POST /v1/copy-follow-acceptances/{id}/admission-preview", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		var input struct {
			BookID string            `json:"book_id"`
			Marks  map[string]string `json:"marks"`
		}
		if err != nil || workerplan.ReadBoundedShape(raw, &input, 64<<10) != nil || !paperaccount.ID.MatchString(input.BookID) || input.Marks == nil || len(input.Marks) > 64 {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		history, err := socialHistoryWith(ctx, backend, socialwatch.RecordKey(id))
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		var acceptance *socialwatch.FollowAcceptance
		for i := range history.FollowAcceptances {
			if history.FollowAcceptances[i].ID == id {
				acceptance = &history.FollowAcceptances[i]
				break
			}
		}
		if acceptance == nil {
			socialWatchError(w, socialwatch.ErrNotFound)
			return
		}
		bookStore, ok := store.(interface {
			CappedBook(context.Context, string) (account.CappedState, error)
		})
		if !ok {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		state, err := bookStore.CappedBook(ctx, input.BookID)
		if errors.Is(err, account.ErrBookNotFound) {
			write(w, 404, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		write(w, http.StatusOK, PreviewFollowAdmission(*acceptance, state, input.Marks, clock.Now()))
	})
	mux.HandleFunc("POST /v1/copy-follow-acceptances/{id}/admit", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		var input struct {
			ID     string            `json:"id"`
			BookID string            `json:"book_id"`
			Marks  map[string]string `json:"marks"`
		}
		if err != nil || workerplan.ReadBoundedShape(raw, &input, 64<<10) != nil || !paperaccount.ID.MatchString(input.ID) || !paperaccount.ID.MatchString(input.BookID) || input.Marks == nil || len(input.Marks) > 64 {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		history, err := socialHistoryWith(ctx, backend, socialwatch.RecordKey(id))
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		var acceptance *socialwatch.FollowAcceptance
		for i := range history.FollowAcceptances {
			if history.FollowAcceptances[i].ID == id {
				acceptance = &history.FollowAcceptances[i]
				break
			}
		}
		if acceptance == nil {
			socialWatchError(w, socialwatch.ErrNotFound)
			return
		}
		bookStore, ok := store.(interface {
			CappedBook(context.Context, string) (account.CappedState, error)
		})
		if !ok {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		state, err := bookStore.CappedBook(ctx, input.BookID)
		if errors.Is(err, account.ErrBookNotFound) {
			write(w, 404, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		// Admission always recomputes the preview from the current book;
		// a caller-supplied preview is never trusted as admission evidence.
		preview := PreviewFollowAdmission(*acceptance, state, input.Marks, clock.Now())
		cmd := socialwatch.FollowAdmissionCommand{
			ID: input.ID, ReceiverID: acceptance.ReceiverID, AcceptanceID: acceptance.ID, AcceptanceSHA256: acceptance.SHA256,
			PreviewSHA256: preview.SHA256, BookID: preview.BookID, BookVersion: preview.BookVersion,
			Symbol: preview.Symbol, Side: preview.Side, MarkPrice: preview.MarkPrice, EvaluatedAt: preview.EvaluatedAt,
			CurrentExposureCents: preview.CurrentExposureCents, PendingBuyExposureCents: preview.PendingBuyExposureCents,
			ProposedNotionalCents: preview.ProposedNotionalCents, ProjectedExposureCents: preview.ProjectedExposureCents,
			MaxExposureCents: preview.MaxExposureCents, WithinBounds: preview.WithinBounds, Reasons: preview.Reasons,
		}
		receipt, err := backend.ApplySocialCommand(ctx, socialwatch.Command{FollowAdmission: &cmd}, clock.Now)
		if err != nil {
			socialWatchError(w, err)
			return
		}
		code := 201
		if receipt.Duplicate {
			code = 200
		}
		write(w, code, receipt)
	})
	mux.HandleFunc("POST /v1/copy-follow-admissions/{id}/execution-preview", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		var input struct {
			Marks map[string]string `json:"marks"`
		}
		if err != nil || workerplan.ReadBoundedShape(raw, &input, 64<<10) != nil || input.Marks == nil || len(input.Marks) > 64 {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		history, err := socialHistoryWith(ctx, backend, socialwatch.RecordKey(id))
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		var admission *socialwatch.FollowAdmission
		for i := range history.FollowAdmissions {
			if history.FollowAdmissions[i].ID == id {
				admission = &history.FollowAdmissions[i]
				break
			}
		}
		if admission == nil {
			socialWatchError(w, socialwatch.ErrNotFound)
			return
		}
		var acceptance *socialwatch.FollowAcceptance
		for i := range history.FollowAcceptances {
			if history.FollowAcceptances[i].ID == admission.AcceptanceID {
				acceptance = &history.FollowAcceptances[i]
				break
			}
		}
		if acceptance == nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		bookStore, ok := store.(interface {
			CappedBook(context.Context, string) (account.CappedState, error)
		})
		if !ok {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		state, err := bookStore.CappedBook(ctx, admission.BookID)
		if errors.Is(err, account.ErrBookNotFound) {
			write(w, 404, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		preview := PreviewFollowAdmission(*acceptance, state, input.Marks, clock.Now())
		write(w, http.StatusOK, DeriveFollowExecution(*admission, *acceptance, preview, clock.Now()))
	})
	mux.HandleFunc("POST /v1/copy-follow-admissions/{id}/execute", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		var input struct {
			ID    string            `json:"id"`
			Marks map[string]string `json:"marks"`
		}
		if err != nil || workerplan.ReadBoundedShape(raw, &input, 64<<10) != nil || !paperaccount.ID.MatchString(input.ID) || input.Marks == nil || len(input.Marks) > 64 {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		history, err := socialHistoryWith(ctx, backend, socialwatch.RecordKey(id))
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		var admission *socialwatch.FollowAdmission
		for i := range history.FollowAdmissions {
			if history.FollowAdmissions[i].ID == id {
				admission = &history.FollowAdmissions[i]
				break
			}
		}
		if admission == nil {
			socialWatchError(w, socialwatch.ErrNotFound)
			return
		}
		var acceptance *socialwatch.FollowAcceptance
		for i := range history.FollowAcceptances {
			if history.FollowAcceptances[i].ID == admission.AcceptanceID {
				acceptance = &history.FollowAcceptances[i]
				break
			}
		}
		if acceptance == nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		bookStore, ok := store.(interface {
			CappedBook(context.Context, string) (account.CappedState, error)
		})
		if !ok {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		state, err := bookStore.CappedBook(ctx, admission.BookID)
		if errors.Is(err, account.ErrBookNotFound) {
			write(w, 404, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		preview := PreviewFollowAdmission(*acceptance, state, input.Marks, clock.Now())
		execution := DeriveFollowExecution(*admission, *acceptance, preview, clock.Now())
		if !execution.ReadyForExecution {
			write(w, http.StatusConflict, map[string]any{"error": "execution preview not ready", "reasons": execution.Reasons, "preview": execution})
			return
		}
		cmd := socialwatch.FollowExecutionIntentCommand{
			ID: input.ID, ReceiverID: admission.ReceiverID, AdmissionID: admission.ID, AdmissionSHA256: admission.SHA256,
			ExecutionPreviewSHA256: execution.SHA256, BookID: execution.BookID, BookVersion: execution.CurrentBookVersion,
			Symbol: execution.Symbol, Side: execution.Side, MarkPrice: execution.MarkPrice, Quantity: execution.Quantity,
			LimitPriceCents: *execution.LimitPriceCents, StopPriceCents: execution.StopPriceCents, EvaluatedAt: execution.EvaluatedAt,
		}
		receipt, err := backend.ApplySocialCommand(ctx, socialwatch.Command{FollowExecutionIntent: &cmd}, clock.Now)
		if err != nil {
			socialWatchError(w, err)
			return
		}
		code := 201
		if receipt.Duplicate {
			code = 200
		}
		write(w, code, receipt)
	})
	var placing sync.Mutex
	mux.HandleFunc("POST /v1/copy-follow-execution-intents/{id}/place", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		var input struct {
			ID    string            `json:"id"`
			Fee   string            `json:"fee"`
			Marks map[string]string `json:"marks"`
		}
		if err != nil || workerplan.ReadBoundedShape(raw, &input, 64<<10) != nil || !paperaccount.ID.MatchString(input.ID) || input.Marks == nil || len(input.Marks) > 64 || !followFeePattern.MatchString(input.Fee) {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		if paperBroker == nil {
			write(w, http.StatusServiceUnavailable, map[string]string{"error": "follow paper broker not configured"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		// Only this process can open the paper journal, so one lock makes the
		// one-placement-per-acceptance check hold through the POST.
		placing.Lock()
		defer placing.Unlock()
		history, err := socialHistoryWith(ctx, backend, socialwatch.RecordKey(id))
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		var intent *socialwatch.FollowExecutionIntent
		for i := range history.FollowExecutionIntents {
			if history.FollowExecutionIntents[i].ID == id {
				intent = &history.FollowExecutionIntents[i]
				break
			}
		}
		if intent == nil {
			socialWatchError(w, socialwatch.ErrNotFound)
			return
		}
		for _, existing := range history.FollowPlacements {
			if existing.IntentID == intent.ID {
				write(w, http.StatusOK, existing)
				return
			}
		}
		var admission *socialwatch.FollowAdmission
		for i := range history.FollowAdmissions {
			if history.FollowAdmissions[i].ID == intent.AdmissionID {
				admission = &history.FollowAdmissions[i]
				break
			}
		}
		var acceptance *socialwatch.FollowAcceptance
		for i := range history.FollowAcceptances {
			if history.FollowAcceptances[i].ID == admission.AcceptanceID {
				acceptance = &history.FollowAcceptances[i]
				break
			}
		}
		if admission == nil || acceptance == nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		bookStore, ok := store.(storage.CappedBookStore)
		if !ok {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		clientID := socialwatch.FollowClientOrderID(intent.ID)
		now := clock.Now()
		recordPlacement := func(order alpaca.PaperOrder, placedAt time.Time) {
			receipt, aerr := retainFollowPlacement(ctx, backend, *intent, input.ID, order, placedAt, clock.Now)
			if aerr != nil {
				socialWatchError(w, aerr)
				return
			}
			code := 201
			if receipt.Duplicate {
				code = 200
			}
			write(w, code, receipt)
		}
		state, err := bookStore.CappedBook(ctx, intent.BookID)
		if errors.Is(err, account.ErrBookNotFound) {
			write(w, 404, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		// Recovery first: a prior POST whose placement record was lost is
		// looked up by the deterministic client ID and never reposted.
		if existing, oerr := paperBroker.Order(ctx, clientID); oerr == nil {
			if existing.ClientOrderID == clientID && existing.Symbol == intent.Symbol && existing.Side == intent.Side {
				placedAt := now
				if reserve := followReserve(state, clientID); reserve != nil {
					placedAt = reserve.At
				}
				recordPlacement(existing, placedAt)
				return
			}
			write(w, http.StatusConflict, map[string]string{"error": "venue order for follow client ID differs from intent"})
			return
		} else if !errors.Is(oerr, alpaca.ErrPaperNotSubmitted) {
			write(w, 503, map[string]string{"error": "venue lookup unavailable"})
			return
		}
		// One acceptance authorizes one order. Every later preview has a new
		// hash, so admissions and intents do not deduplicate it themselves.
		for _, other := range history.FollowExecutionIntents {
			if other.ID == intent.ID || other.AcceptanceID != acceptance.ID {
				continue
			}
			otherState, err := bookStore.CappedBook(ctx, other.BookID)
			if err != nil {
				write(w, 503, map[string]string{"error": "social watch storage unavailable"})
				return
			}
			if followReserve(otherState, socialwatch.FollowClientOrderID(other.ID)) != nil {
				write(w, http.StatusConflict, map[string]any{"error": "follow acceptance already placed", "reasons": []string{"acceptance_already_placed"}})
				return
			}
		}
		if age := now.Sub(intent.EvaluatedAt); age < 0 || age > followIntentLife {
			write(w, http.StatusConflict, map[string]any{"error": "execution intent expired", "reasons": []string{"intent_expired"}})
			return
		}
		// The order is posted before it can be recorded, so the source must be
		// current now.
		source, err := socialwatch.InspectApplicability(history.Journal(), acceptance.CaptureID, now)
		if err != nil {
			socialWatchError(w, err)
			return
		}
		if source.Status != "copy_source_mapping_and_admission_unavailable" {
			write(w, http.StatusConflict, map[string]any{"error": "follow source is no longer current", "reasons": []string{source.Status}})
			return
		}
		preview := PreviewFollowAdmission(*acceptance, state, input.Marks, now)
		execution := DeriveFollowExecution(*admission, *acceptance, preview, now)
		if !execution.ReadyForExecution {
			write(w, http.StatusConflict, map[string]any{"error": "execution preview not ready", "reasons": execution.Reasons, "preview": execution})
			return
		}
		if execution.Quantity != intent.Quantity || execution.LimitPriceCents == nil || *execution.LimitPriceCents != intent.LimitPriceCents || !sameInt64Ptr(execution.StopPriceCents, intent.StopPriceCents) || execution.MarkPrice != intent.MarkPrice {
			write(w, http.StatusConflict, map[string]any{"error": "execution terms differ from retained intent", "reasons": []string{"terms_changed_since_intent"}, "preview": execution})
			return
		}
		limit := fmt.Sprintf("%d.%02d", intent.LimitPriceCents/100, intent.LimitPriceCents%100)
		order := account.BookOrder{
			ID: clientID, Symbol: intent.Symbol, Quantity: intent.Quantity, Limit: limit, Side: intent.Side,
			Fee: input.Fee, AllocationID: intent.ID, SleeveID: followSleeve, StrategyID: "copy_follow",
			// A copied sale may only sell shares the follow sleeve holds.
			ReduceOnly: intent.Side == "sell", At: now,
		}
		placed, serr := cappedbook.Client{Store: bookStore, Broker: paperBroker, BookID: intent.BookID}.SubmitReserved(ctx, order, input.Marks)
		if serr != nil {
			if errors.Is(serr, alpaca.ErrPaperRejected) {
				write(w, http.StatusConflict, map[string]any{"error": "venue rejected follow order", "venue_status": placed.Status})
				return
			}
			if errors.Is(serr, cappedbook.ErrRiskRefused) {
				write(w, http.StatusConflict, map[string]any{"error": "book refused follow order", "reasons": []string{serr.Error()}})
				return
			}
			write(w, 503, map[string]string{"error": "follow placement unavailable"})
			return
		}
		recordPlacement(placed, now)
	})
	mux.HandleFunc("POST /v1/copy-follow-placements/{id}/sync", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		var input struct {
			Marks map[string]string `json:"marks"`
		}
		if err != nil || workerplan.ReadBoundedShape(raw, &input, 64<<10) != nil || input.Marks == nil || len(input.Marks) > 64 {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		if paperBroker == nil {
			write(w, http.StatusServiceUnavailable, map[string]string{"error": "follow paper broker not configured"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		history, err := socialHistoryWith(ctx, backend, socialwatch.RecordKey(id))
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		var placement *socialwatch.FollowPlacement
		for i := range history.FollowPlacements {
			if history.FollowPlacements[i].ID == id {
				placement = &history.FollowPlacements[i]
				break
			}
		}
		if placement == nil {
			socialWatchError(w, socialwatch.ErrNotFound)
			return
		}
		bookStore, ok := store.(storage.CappedBookStore)
		if !ok {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		client := cappedbook.Client{Store: bookStore, Broker: paperBroker, BookID: placement.BookID}
		state, err := client.SyncState(ctx, clock.Now(), input.Marks)
		if err != nil {
			write(w, 503, map[string]string{"error": "follow placement sync unavailable"})
			return
		}
		write(w, http.StatusOK, followPlacementView(state, *placement))
	})
	mux.HandleFunc("POST /v1/copy-follow-placements/{id}/exit", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		var input struct {
			ID    string            `json:"id"`
			Fee   string            `json:"fee"`
			Marks map[string]string `json:"marks"`
		}
		if err != nil || workerplan.ReadBoundedShape(raw, &input, 64<<10) != nil || !paperaccount.ID.MatchString(input.ID) || input.Marks == nil || len(input.Marks) > 64 || !followFeePattern.MatchString(input.Fee) {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		if paperBroker == nil {
			write(w, http.StatusServiceUnavailable, map[string]string{"error": "follow paper broker not configured"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		history, err := socialHistoryWith(ctx, backend, socialwatch.RecordKey(id))
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		var placement *socialwatch.FollowPlacement
		for i := range history.FollowPlacements {
			if history.FollowPlacements[i].ID == id {
				placement = &history.FollowPlacements[i]
				break
			}
		}
		if placement == nil {
			socialWatchError(w, socialwatch.ErrNotFound)
			return
		}
		var latest *socialwatch.FollowExit
		for i, existing := range history.FollowExits {
			if existing.PlacementID == placement.ID && (latest == nil || existing.Attempt > latest.Attempt) {
				latest = &history.FollowExits[i]
			}
		}
		var intent *socialwatch.FollowExecutionIntent
		for i := range history.FollowExecutionIntents {
			if history.FollowExecutionIntents[i].ID == placement.IntentID {
				intent = &history.FollowExecutionIntents[i]
				break
			}
		}
		if intent == nil || intent.Side != "buy" {
			write(w, http.StatusConflict, map[string]string{"error": "only buy placements have follow exits"})
			return
		}
		bookStore, ok := store.(storage.CappedBookStore)
		if !ok {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		now := clock.Now()
		exit, receipt, ferr := placeFollowExit(ctx, backend, bookStore, paperBroker, *placement, *intent, history.FollowExits, input.ID, input.Fee, input.Marks, now)
		if ferr != nil {
			var failure *followExitFailure
			if errors.As(ferr, &failure) {
				switch failure.Code {
				case "lookup_unavailable":
					write(w, 503, map[string]string{"error": "venue lookup unavailable"})
				case "mark_missing_or_invalid":
					write(w, http.StatusConflict, map[string]any{"error": "exit mark unavailable", "reasons": []string{"mark_missing_or_invalid"}})
				case "sync_unavailable":
					write(w, 503, map[string]string{"error": "follow placement sync unavailable"})
				case "no_remaining_position":
					if latest != nil {
						write(w, http.StatusOK, latest)
						return
					}
					write(w, http.StatusConflict, map[string]any{"error": failure.Message, "reasons": []string{"no_remaining_position"}, "view": failure.View})
				case "exit_not_due":
					write(w, http.StatusConflict, map[string]any{
						"error": "exit not due", "reasons": []string{"exit_not_due"},
						"deadline_at": failure.DeadlineAt, "stop_price_cents": failure.StopCents, "mark_price": failure.MarkPrice, "view": failure.View,
					})
				case "exit_terms_unavailable":
					write(w, http.StatusConflict, map[string]any{"error": "exit terms unavailable", "reasons": []string{failure.DeriveReason}})
				case "venue_rejected":
					write(w, http.StatusConflict, map[string]any{"error": "venue rejected follow exit", "venue_status": failure.VenueStatus})
				case "placement_unavailable":
					write(w, 503, map[string]string{"error": "follow exit placement unavailable"})
				default:
					write(w, 503, map[string]string{"error": "follow exit placement unavailable"})
				}
				return
			}
			socialWatchError(w, ferr)
			return
		}
		if receipt.Entry.FollowExit == nil {
			write(w, http.StatusOK, exit)
			return
		}
		code := 201
		if receipt.Duplicate {
			code = 200
		}
		write(w, code, receipt)
	})
	mux.HandleFunc("GET /v1/copy-follow-exits/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		history, err := socialHistoryWith(ctx, backend, socialwatch.RecordKey(id))
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		for _, exit := range history.FollowExits {
			if exit.ID == id {
				write(w, 200, exit)
				return
			}
		}
		socialWatchError(w, socialwatch.ErrNotFound)
	})
	mux.HandleFunc("GET /v1/copy-follow-placements/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		history, err := socialHistoryWith(ctx, backend, socialwatch.RecordKey(id))
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		for _, placement := range history.FollowPlacements {
			if placement.ID == id {
				if bookStore, ok := store.(storage.CappedBookStore); ok {
					if state, err := bookStore.CappedBook(ctx, placement.BookID); err == nil {
						write(w, 200, followPlacementView(state, placement))
						return
					}
				}
				write(w, 200, FollowPlacementView{FollowPlacement: placement, FilledQuantity: "0.000000000", DerivedStatus: "unknown"})
				return
			}
		}
		socialWatchError(w, socialwatch.ErrNotFound)
	})
	mux.HandleFunc("GET /v1/copy-follow-execution-intents/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		history, err := socialHistoryWith(ctx, backend, socialwatch.RecordKey(id))
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		for _, intent := range history.FollowExecutionIntents {
			if intent.ID == id {
				write(w, 200, intent)
				return
			}
		}
		socialWatchError(w, socialwatch.ErrNotFound)
	})
	mux.HandleFunc("GET /v1/copy-follow-acceptances/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		history, err := socialHistoryWith(ctx, backend, socialwatch.RecordKey(id))
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		for _, acceptance := range history.FollowAcceptances {
			if acceptance.ID == id {
				write(w, 200, acceptance)
				return
			}
		}
		socialWatchError(w, socialwatch.ErrNotFound)
	})
	mux.HandleFunc("GET /v1/social-delay-profile", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			socialWatchError(w, socialwatch.ErrInvalid)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		history, err := backend.SocialHistory(ctx)
		if err != nil {
			write(w, 503, map[string]string{"error": "social watch storage unavailable"})
			return
		}
		write(w, http.StatusOK, socialwatch.DelayProfileOf(history))
	})
	if archive, ok := store.(storage.SocialArchiveStore); ok {
		// One bounded page of archived entries or dispatches, newest first.
		// next_before reads the page below; the chain is checked across pages.
		mux.HandleFunc("GET /v1/social-archive", func(w http.ResponseWriter, r *http.Request) {
			values, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
				socialWatchError(w, socialwatch.ErrInvalid)
				return
			}
			for key, value := range values {
				if (key != "kind" && key != "before" && key != "limit") || len(value) != 1 {
					socialWatchError(w, socialwatch.ErrInvalid)
					return
				}
			}
			kind, before, limit := cmp.Or(values.Get("kind"), "entry"), int64(0), storage.MaxSocialArchivePage
			if values.Has("before") {
				before, err = strconv.ParseInt(values.Get("before"), 10, 64)
			}
			if err == nil && values.Has("limit") {
				limit, err = strconv.Atoi(values.Get("limit"))
			}
			if err != nil {
				socialWatchError(w, socialwatch.ErrInvalid)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			page, err := archive.SocialArchive(ctx, kind, before, limit)
			if err != nil {
				socialWatchError(w, err)
				return
			}
			write(w, 200, page)
		})
	}
	mux.HandleFunc("GET /v1/social-recordings/{id}", recording)
	mux.HandleFunc("GET /v1/copy-recordings/{id}", recording)
	mux.HandleFunc("GET /v1/social-recordings/{id}/applicability", applicability)
	mux.HandleFunc("GET /v1/copy-recordings/{id}/applicability", applicability)
	mux.HandleFunc("GET /v1/social-history", read)
	mux.HandleFunc("GET /v1/social-watches/{id}", read)
	mux.HandleFunc("GET /v1/copy-watches/{id}", read)
}
