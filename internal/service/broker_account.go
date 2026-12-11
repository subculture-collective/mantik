package service

import (
	"context"
	"net/http"
	"sync"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
)

// PaperAccountSource reads the configured broker paper account for display.
type PaperAccountSource interface {
	PaperAccount(context.Context) (alpaca.PaperAccountStatus, error)
}

// BrokerAccountNotConfigured marks a service with no broker account to show.
const BrokerAccountNotConfigured = "broker_account_not_configured"

// brokerAccountMaxAge spaces broker reads, however many clients poll, so the
// view does not use up the request allowance that order work shares.
const brokerAccountMaxAge = 15 * time.Second

func brokerAccountRoutes(mux *http.ServeMux, source PaperAccountSource, clock Clock) {
	var (
		mu     sync.Mutex
		readAt time.Time
		last   alpaca.PaperAccountStatus
		failed error
	)
	mux.HandleFunc("GET /v1/broker-account", func(w http.ResponseWriter, r *http.Request) {
		if source == nil {
			write(w, 404, map[string]string{"code": BrokerAccountNotConfigured, "error": "no broker account is configured"})
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if now := clock.Now(); readAt.IsZero() || now.Before(readAt) || now.Sub(readAt) >= brokerAccountMaxAge {
			// A client that hangs up must not leave its cancellation behind
			// as the retained result.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 8*time.Second)
			defer cancel()
			last, failed = source.PaperAccount(ctx)
			readAt = now
		}
		if failed != nil {
			write(w, 502, map[string]string{"error": failed.Error()})
			return
		}
		write(w, 200, last)
	})
}
