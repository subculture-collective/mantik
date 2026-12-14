package service

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/operational"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// readinessWorkers are the optional workers that report their own readiness.
// A nil worker reports not_configured.
type readinessWorkers struct {
	bars          *DailyBarWorker
	bluesky       *SocialBlueskyWorker
	secCopy       *SecCopyWorker
	secMarket     *SecMarketWorker
	followExit    *FollowExitWorker
	marketScan    *MarketScanWorker
	theoryCheck   *TheoryCheckWorker
	kalshiWeather *KalshiWeatherWorker
	kalshiClaims  *KalshiClaimsWorker
	kalshiCollect *KalshiCollectWorker
	kalshiCycle   *KalshiCycleWorker
}

func (k readinessWorkers) apply(at time.Time, storageOK bool, report *domain.ReadinessReport) {
	applyDailyBarReadiness(k.bars, at, storageOK, report)
	applyBlueskyReadiness(k.bluesky, at, storageOK, report)
	applySecCopyReadiness(k.secCopy, at, storageOK, report)
	applyCapability(SecMarketWorkerCapability, k.secMarket.Readiness(at), storageOK, report)
	applyFollowExitReadiness(k.followExit, at, storageOK, report)
	applyCapability("market_scan", k.marketScan.Readiness(at), storageOK, report)
	applyCapability(TheoryCheckCapability, k.theoryCheck.Readiness(at), storageOK, report)
	applyCapability(KalshiWeatherCapability, k.kalshiWeather.Readiness(at), storageOK, report)
	applyCapability(KalshiClaimsCapability, k.kalshiClaims.Readiness(at), storageOK, report)
	applyCapability(KalshiCollectionCapability, k.kalshiCollect.Readiness(at), storageOK, report)
	applyCapability(KalshiCycleCapability, k.kalshiCycle.Readiness(at), storageOK, report)
}

func readinessResponse(w http.ResponseWriter, r *http.Request, store storage.Store, clock Clock, policy *FeedReadinessPolicy, workers readinessWorkers, scope string, enforce bool) {
	if !slices.Contains(operational.Scopes, scope) {
		write(w, 400, map[string]string{"error": "unknown readiness scope"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	snapshot, err := store.Snapshot(ctx)
	at := clock.Now()
	report := operational.Readiness(snapshot.State, at, err == nil, scope)
	applyFeedReadiness(ctx, store, at, policy, err == nil, &report)
	workers.apply(at, err == nil, &report)
	status := 200
	if enforce && !report.Ready {
		status = 503
	}
	write(w, status, report)
}

func operationalRoutes(mux *http.ServeMux, store storage.Store, clock Clock, policy *FeedReadinessPolicy, workers readinessWorkers) {
	mux.HandleFunc("GET /v1/readiness/{scope}", func(w http.ResponseWriter, r *http.Request) {
		readinessResponse(w, r, store, clock, policy, workers, r.PathValue("scope"), false)
	})
	mux.HandleFunc("GET /v1/operations", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		snapshot, err := store.Snapshot(ctx)
		if err != nil {
			failed(w, err)
			return
		}
		at := clock.Now()
		report := operational.Inspect(snapshot.State, at)
		applyFeedReadiness(ctx, store, at, policy, true, &report.Readiness)
		workers.apply(at, true, &report.Readiness)
		write(w, 200, report)
	})
	backend, ok := store.(storage.OperationalStore)
	if !ok {
		return
	}
	mux.HandleFunc("POST /v1/operations/exceptions/{id}/recover", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RequestID string `json:"request_id"`
			Operation string `json:"operation"`
		}
		if !routingBody(w, r, &body) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		receipt, err := backend.RecoverException(ctx, r.PathValue("id"), body.RequestID, body.Operation, clock.Now())
		if err != nil {
			switch {
			case errors.Is(err, storage.ErrExceptionNotFound):
				write(w, 404, map[string]string{"error": err.Error()})
			case errors.Is(err, storage.ErrRecoveryConflict), errors.Is(err, storage.ErrRecoveryLimit):
				write(w, 409, map[string]string{"error": err.Error()})
			case errors.Is(err, storage.ErrRecoveryInvalid):
				write(w, 422, map[string]string{"error": err.Error()})
			default:
				failed(w, err)
			}
			return
		}
		write(w, 200, receipt)
	})
}

func applyDailyBarReadiness(bars *DailyBarWorker, at time.Time, storageOK bool, report *domain.ReadinessReport) {
	cap := bars.Readiness(at)
	if !storageOK {
		cap.Ready = false
		cap.Status = "unavailable"
		cap.Code = "storage_unavailable"
	}
	report.Capabilities["daily_bars"] = cap
	if report.Scope == "daily_bars" {
		report.Ready = cap.Ready
		report.Status = "not_ready"
		if cap.Ready {
			report.Status = "ready"
		}
	}
}

func applyBlueskyReadiness(bluesky *SocialBlueskyWorker, at time.Time, storageOK bool, report *domain.ReadinessReport) {
	cap := bluesky.Readiness(at)
	if !storageOK {
		cap.Ready = false
		cap.Status = "unavailable"
		cap.Code = "storage_unavailable"
	}
	report.Capabilities["social_bluesky_intake"] = cap
	if report.Scope == "social_bluesky_intake" {
		report.Ready = cap.Ready
		report.Status = "not_ready"
		if cap.Ready {
			report.Status = "ready"
		}
	}
}

func applySecCopyReadiness(secCopy *SecCopyWorker, at time.Time, storageOK bool, report *domain.ReadinessReport) {
	cap := secCopy.Readiness(at)
	if !storageOK {
		cap.Ready = false
		cap.Status = "unavailable"
		cap.Code = "storage_unavailable"
	}
	report.Capabilities["sec_copy_intake"] = cap
	if report.Scope == "sec_copy_intake" {
		report.Ready = cap.Ready
		report.Status = "not_ready"
		if cap.Ready {
			report.Status = "ready"
		}
	}
}

func applyFollowExitReadiness(followExit *FollowExitWorker, at time.Time, storageOK bool, report *domain.ReadinessReport) {
	cap := followExit.Readiness(at)
	if !storageOK {
		cap.Ready = false
		cap.Status = "unavailable"
		cap.Code = "storage_unavailable"
	}
	report.Capabilities["copy_follow_exit"] = cap
	if report.Scope == "copy_follow_exit" {
		report.Ready = cap.Ready
		report.Status = "not_ready"
		if cap.Ready {
			report.Status = "ready"
		}
	}
}

// applyCapability reports one optional worker's readiness, and the report's
// readiness when the scope names it.
func applyCapability(name string, cap domain.CapabilityReadiness, storageOK bool, report *domain.ReadinessReport) {
	if !storageOK {
		cap.Ready = false
		cap.Status = "unavailable"
		cap.Code = "storage_unavailable"
	}
	report.Capabilities[name] = cap
	if report.Scope == name {
		report.Ready = cap.Ready
		report.Status = "not_ready"
		if cap.Ready {
			report.Status = "ready"
		}
	}
}
