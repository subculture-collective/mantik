package service

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// secMarketRoutes shows what the market-wide SEC intake read, the research
// cases still working and, one page at a time, the finished ones in the
// archive. All are read-only.
func secMarketRoutes(mux *http.ServeMux, store storage.Store, worker *SecMarketWorker) {
	mux.HandleFunc("GET /v1/sec-market-filings", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "sec market filings do not accept query parameters"})
			return
		}
		write(w, 200, worker.Filings())
	})
	cases, ok := store.(storage.SECMarketResearchStore)
	if !ok {
		return
	}
	mux.HandleFunc("GET /v1/sec-market-research", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			write(w, 400, map[string]string{"error": "sec market research does not accept query parameters"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		v, err := cases.SECMarketResearch(ctx)
		if err != nil {
			failed(w, err)
			return
		}
		write(w, 200, v)
	})
	if archive, ok := store.(storage.SECMarketArchiveStore); ok {
		// One bounded page of finished cases, newest first. next_before reads
		// the page below; the chain is checked across pages.
		mux.HandleFunc("GET /v1/sec-market-research/archive", func(w http.ResponseWriter, r *http.Request) {
			values, err := url.ParseQuery(r.URL.RawQuery)
			before, limit := int64(0), storage.MaxSECMarketArchivePage
			for key, value := range values {
				if (key != "before" && key != "limit") || len(value) != 1 {
					err = errors.New("unknown parameter")
				}
			}
			if err == nil && values.Has("before") {
				before, err = strconv.ParseInt(values.Get("before"), 10, 64)
			}
			if err == nil && values.Has("limit") {
				limit, err = strconv.Atoi(values.Get("limit"))
			}
			if err != nil || before < 0 || limit < 1 || limit > storage.MaxSECMarketArchivePage || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
				write(w, 400, map[string]string{"error": "the archive takes before and limit (1 to 100) only"})
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			page, err := archive.SECMarketArchive(ctx, before, limit)
			if err != nil {
				failed(w, err)
				return
			}
			write(w, 200, page)
		})
	}
}
