package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

type brokerAccountFixture struct {
	calls int
	err   error
}

func (f *brokerAccountFixture) PaperAccount(ctx context.Context) (alpaca.PaperAccountStatus, error) {
	f.calls++
	if ctx.Err() != nil {
		return alpaca.PaperAccountStatus{}, ctx.Err()
	}
	return alpaca.PaperAccountStatus{AccountID: "account-1", Equity: "100"}, f.err
}

type brokerAccountClock struct{ now time.Time }

func (c *brokerAccountClock) Now() time.Time                            { return c.now }
func (c *brokerAccountClock) Wait(context.Context, time.Duration) error { return nil }

func TestBrokerAccountRoute(t *testing.T) {
	clock := &brokerAccountClock{now: time.Date(2026, 1, 5, 15, 0, 0, 0, time.UTC)}
	source := &brokerAccountFixture{}
	h := handlerWithOptions(storage.NewMemory(), "token", clock, ServiceOptions{PaperAccount: source})
	get := func(ctx context.Context, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/v1/broker-account", nil).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	ctx, cancel := context.WithCancel(context.Background())
	if w := get(ctx, "wrong"); w.Code != 401 || source.calls != 0 {
		t.Fatal(w.Code, source.calls)
	}
	cancel() // a client that has gone must not poison the shared reading
	if w := get(ctx, "token"); w.Code != 200 || !strings.Contains(w.Body.String(), `"equity":"100"`) {
		t.Fatal(w.Code, w.Body)
	}
	clock.now = clock.now.Add(brokerAccountMaxAge - time.Second)
	if w := get(context.Background(), "token"); w.Code != 200 || source.calls != 1 {
		t.Fatal("reading not reused", w.Code, source.calls)
	}
	source.err = errors.New("paper account could not be reached")
	clock.now = clock.now.Add(time.Second)
	for range 2 { // a failure is reused too, so an outage is not hammered
		if w := get(context.Background(), "token"); w.Code != 502 || source.calls != 2 || strings.Contains(w.Body.String(), "100") {
			t.Fatal(w.Code, source.calls, w.Body)
		}
	}
}

func TestBrokerAccountNotConfigured(t *testing.T) {
	w := httptest.NewRecorder()
	handlerWithOptions(storage.NewMemory(), "", WallClock{}, ServiceOptions{}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/broker-account", nil))
	if w.Code != 404 || !strings.Contains(w.Body.String(), BrokerAccountNotConfigured) {
		t.Fatal(w.Code, w.Body)
	}
}
