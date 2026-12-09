package service

import (
	"context"
	"errors"
	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/paperaccount"
	"git.subcult.tv/subculture-collective/mantik/internal/routing"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
	"io"
	"net/http"
	"time"
)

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
func socialWatchRoutes(mux *http.ServeMux, store storage.Store, clock Clock, blueskyWorker *SocialBlueskyWorker, secWorker *SecCopyWorker) {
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
		all, err := backend.SocialHistory(ctx)
		if err != nil {
			socialWatchError(w, err)
			return
		}
		result, err := socialwatch.InspectApplicability(socialwatch.Journal{Schema: socialwatch.Schema, ReceiverID: all.ReceiverID, Entries: all.History}, r.PathValue("id"), clock.Now())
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
		all, err := backend.SocialHistory(ctx)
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
		history, err := backend.SocialHistory(ctx)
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
		history, err := backend.SocialHistory(ctx)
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
		history, err := backend.SocialHistory(ctx)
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
		history, err := backend.SocialHistory(ctx)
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
		history, err := backend.SocialHistory(ctx)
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
		history, err := backend.SocialHistory(ctx)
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
	mux.HandleFunc("GET /v1/copy-follow-execution-intents/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !paperaccount.ID.MatchString(id) || r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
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
		history, err := backend.SocialHistory(ctx)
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
	mux.HandleFunc("GET /v1/social-recordings/{id}", recording)
	mux.HandleFunc("GET /v1/copy-recordings/{id}", recording)
	mux.HandleFunc("GET /v1/social-recordings/{id}/applicability", applicability)
	mux.HandleFunc("GET /v1/copy-recordings/{id}/applicability", applicability)
	mux.HandleFunc("GET /v1/social-history", read)
	mux.HandleFunc("GET /v1/social-watches/{id}", read)
	mux.HandleFunc("GET /v1/copy-watches/{id}", read)
}
