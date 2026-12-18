// Package service exposes the same operations to CLI clients and future tools.
package service

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/cappedbook"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workflow"
)

func Handler(store storage.Store, token string) http.Handler {
	return HandlerWithClock(store, token, WallClock{})
}

// HandlerWithClock uses an explicit operational clock for readiness and recovery.
func HandlerWithClock(store storage.Store, token string, clock Clock) http.Handler {
	return handlerWithPolicy(store, token, clock, nil)
}

type ServiceOptions struct {
	// PortfolioOverviewFile names private, read-only evidence for the web app.
	PortfolioOverviewFile string
	PortfolioRuntime      *PortfolioRuntime

	Policy       *FeedReadinessPolicy
	Acquisitions *CorporateAcquisitionReader
	References   *CorporateReferenceReader
	Daily        *DailyBarWorker
	Bluesky      *SocialBlueskyWorker
	SecCopy      *SecCopyWorker
	// SecMarket reads insider filings for every US issuer and opens
	// research cases. When nil its readiness stays not_configured.
	SecMarket *SecMarketWorker
	// PaperBroker enables real placement of retained follow intents. When
	// nil the place route reports unavailable and nothing is posted.
	PaperBroker cappedbook.Broker
	// FollowExit enables automatic due-exit enforcement for placed follow
	// orders. Its readiness is reported under copy_follow_exit; when nil the
	// capability stays not_configured and exits remain manual.
	FollowExit *FollowExitWorker
	// PaperAccount shows the broker paper account. When nil the route reports
	// that none is configured.
	PaperAccount PaperAccountSource
	// Market shows stock prices and news. When nil the routes report that
	// none is configured.
	Market MarketSource
	// MarketScan scans the listed market after each session's close. Its
	// readiness is reported under market_scan; when nil the capability is
	// not_configured. Recorded scans stay readable either way.
	MarketScan *MarketScanWorker
	// TheoryCheck runs the history check of each kept theory. Its readiness
	// is reported under theory_check; when nil the capability is
	// not_configured. Recorded checks stay readable either way.
	TheoryCheck *TheoryCheckWorker
	// KalshiWeather forecasts and settles Kalshi weather markets. Its
	// readiness is reported under kalshi_weather; when nil the capability
	// is not_configured. The calibration report stays readable either way.
	KalshiWeather *KalshiWeatherWorker
	// KalshiClaims forecasts weekly jobless-claims markets and records their
	// official results. Its readiness is reported under kalshi_claims; when
	// nil the capability is not_configured. The calibration report stays
	// readable either way.
	KalshiClaims *KalshiClaimsWorker
	// KalshiCollect collects Kalshi markets, events and books on an
	// interval. Its readiness is reported under kalshi_collection; when nil
	// the capability is not_configured.
	KalshiCollect *KalshiCollectWorker
	// KalshiCycle runs the sleeves of a Kalshi paper book on an interval.
	// Its readiness is reported under kalshi_cycle; when nil the capability
	// reports not_configured.
	KalshiCycle *KalshiCycleWorker
}

func handlerWithPolicy(store storage.Store, token string, clock Clock, policy *FeedReadinessPolicy) http.Handler {
	return handlerWithOptions(store, token, clock, ServiceOptions{Policy: policy})
}

func handlerWithOptions(store storage.Store, token string, clock Clock, opts ServiceOptions) http.Handler {
	policy, acquisitions, references, bars, bluesky, secCopy := opts.Policy, opts.Acquisitions, opts.References, opts.Daily, opts.Bluesky, opts.SecCopy
	paperBroker := opts.PaperBroker
	followExit := opts.FollowExit
	workers := readinessWorkers{bars: bars, bluesky: bluesky, secCopy: secCopy, secMarket: opts.SecMarket, followExit: followExit, marketScan: opts.MarketScan, theoryCheck: opts.TheoryCheck, kalshiWeather: opts.KalshiWeather, kalshiClaims: opts.KalshiClaims, kalshiCollect: opts.KalshiCollect, kalshiCycle: opts.KalshiCycle}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/feed-readiness-policy", func(w http.ResponseWriter, r *http.Request) {
		write(w, 200, struct {
			Configured                bool                 `json:"configured"`
			Policy                    *FeedReadinessPolicy `json:"policy"`
			CollectorLivenessVerified bool                 `json:"collector_liveness_verified"`
			QualificationCredit       bool                 `json:"qualification_credit"`
		}{Configured: policy != nil, Policy: policy})
	})
	libraryRoutes(mux)
	incubationHealthRoutes(mux, store, clock)
	brokerAccountRoutes(mux, opts.PaperAccount, clock)
	runtimeStore, _ := store.(PortfolioRuntimeStore)
	opts.PortfolioRuntime.register(mux, token, runtimeStore)
	portfolioOverviewRoute(mux, store, token, clock, opts.PortfolioOverviewFile, opts.PortfolioRuntime)
	marketRoutes(mux, opts.Market, clock)
	marketScanRoutes(mux, store)
	dailyUniverseRoutes(mux, bars)
	marketCloseRoutes(mux, store, clock)
	theoryRoutes(mux, store, clock)
	theoryCheckRoutes(mux, store)
	kalshiWeatherRoutes(mux, store, clock)
	kalshiClaimsRoutes(mux, store, clock)
	kalshiOpportunityRoutes(mux, store)
	kalshiViewRoutes(mux, store, clock, opts.KalshiCycle.Book())
	theoryRecordRoutes(mux, store, clock)
	forwardTrialRoutes(mux, store)
	tradingRecordRoutes(mux, store)
	paperAccountRoutes(mux, store, clock)
	allocationPolicyRoutes(mux, store, clock)
	paperStrategyRoutes(mux, store, clock)
	paperDecisionRoutes(mux, store, clock)
	paperDecisionMarketRoutes(mux, store)
	paperOutcomeRoutes(mux, store, clock)
	paperOutcomeMarketRoutes(mux, store)
	paperAttributionRoutes(mux, store)
	decisionReviewRoutes(mux, store, clock)
	paperEvaluationDeclarationRoutes(mux, store, clock)
	forwardDeclarationRoutes(mux, store, clock)
	forwardAssessmentRoutes(mux, store, clock, token)
	strategyReviewRoutes(mux, store, clock, token)
	kalshiBook := ""
	if opts.KalshiCycle != nil {
		kalshiBook = opts.KalshiCycle.book
	}
	dailyBriefRoutes(mux, store, clock, token, kalshiBook)
	paperEvaluationEvidenceRoutes(mux, store, clock)
	paperEvaluationEntryReplayRoutes(mux, store, clock)
	paperEvaluationProtectiveReplayRoutes(mux, store, clock)
	paperEvaluationCapitalReplayRoutes(mux, store, clock)
	paperEvaluationAssessmentRoutes(mux, store, clock)
	ownedAdmissionReviewRoutes(mux, store, clock)
	socialWatchRoutes(mux, store, clock, bluesky, secCopy, paperBroker)
	secMarketRoutes(mux, store, opts.SecMarket)
	ownedAllocationRoutes(mux, store, clock)
	paperExecutionRoutes(mux, store, clock)
	fixtureCapitalRoutes(mux, store)
	paperLedgerRoutes(mux, store, clock)
	newsRoutes(mux, store, clock)
	reviewRoutes(mux, store, clock)
	extractionRoutes(mux, store, clock)
	localCaptureRoutes(mux, store, clock)
	switchyardCaptureRoutes(mux, store, clock)
	extractionAdmissionRoutes(mux, store, clock)
	localCaptureAdmissionRoutes(mux, store, clock)
	switchyardCaptureAdmissionRoutes(mux, store, clock)
	hypothesisRoutes(mux, store, clock)
	trialRoutes(mux, store, clock)
	candidateRoutes(mux, store, clock)
	candidateIntentRoutes(mux, store, clock)
	generationIntentRoutes(mux, store, clock)
	generationOutcomeRoutes(mux, store, clock)
	generatedCandidateRoutes(mux, store, clock)
	candidateOutcomeRoutes(mux, store, clock)
	trialAttemptRoutes(mux, store, clock)
	trialRunRoutes(mux, store, clock)
	externalJobRoutes(mux, store, clock)
	trialAssessmentRoutes(mux, store)
	researchHistoryRoutes(mux, store)
	exceptionRoutes(mux, store)
	caseRoutes(mux, store)
	activityRoutes(mux, store)
	routingRoutes(mux, store)
	researchRoutes(mux, store)
	feedCollectorRoutes(mux, store, clock, policy)
	feedEvidenceRoutes(mux, store, clock, policy)
	feedArchiveRoutes(mux, store, clock)
	paperRecordArchiveRoutes(mux, store, clock)
	paperHistoryRoutes(mux, store)
	ownedAllocationHistoryRoutes(mux, store)
	ownedAllocationBackfillRoutes(mux, store)
	ownedAllocationContributionRoutes(mux, store)
	feedArchiveSourceRoutes(mux, store)
	corporateActionSourceRoutes(mux, store, clock)
	corporateAcquisitionRoutes(mux, acquisitions, store, clock)
	corporateReferenceRoutes(mux, references, store, clock)
	operationalRoutes(mux, store, clock, policy, workers)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		write(w, 200, map[string]string{"status": "up", "mode": "paper_fixture"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		scope := r.URL.Query().Get("scope")
		if scope == "" {
			scope = "storage"
		}
		readinessResponse(w, r, store, clock, policy, workers, scope, true)
	})
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		snapshot, err := store.Snapshot(ctx)
		if err != nil {
			failed(w, err)
			return
		}
		write(w, 200, snapshot)
	})
	mux.HandleFunc("POST /v1/observations", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 16384)
		defer r.Body.Close()
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var observation domain.Observation
		if err := decoder.Decode(&observation); err != nil {
			write(w, 400, map[string]string{"error": "invalid observation JSON"})
			return
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			write(w, 400, map[string]string{"error": "expected one JSON object"})
			return
		}
		if err := workflow.Validate(observation); err != nil {
			write(w, 422, map[string]string{"error": err.Error()})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		receipt, err := store.Ingest(ctx, observation)
		if errors.Is(err, storage.ErrConflict) {
			write(w, 409, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			failed(w, err)
			return
		}
		status := http.StatusCreated
		if receipt.Duplicate {
			status = http.StatusOK
		}
		write(w, status, receipt)
	})
	supervisionRoutes(mux, store)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token != "" && r.URL.Path != "/healthz" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			write(w, 401, map[string]string{"error": "authentication required"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func failed(w http.ResponseWriter, err error) {
	slog.Error("storage operation failed", "error", err)
	write(w, 503, map[string]string{"error": "storage operation failed"})
}
func write(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
