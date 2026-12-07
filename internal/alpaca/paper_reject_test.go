package alpaca

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// rejectFixture answers a POST with postStatus and every client-ID lookup with
// lookupStatus, counting POSTs.
func rejectFixture(t *testing.T, postStatus, lookupStatus int) (*PaperTrader, string, *int) {
	t.Helper()
	posts := 0
	p, root := paperFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/account":
			_, _ = w.Write([]byte(`{"id":"account-1","status":"ACTIVE"}`))
		case "/v2/assets/SPY":
			_, _ = w.Write([]byte(`{"symbol":"SPY","class":"us_equity","tradable":true}`))
		case "/v2/orders":
			posts++
			w.WriteHeader(postStatus)
			_, _ = w.Write([]byte(`{"code":42210000,"message":"invalid limit_price"}`))
		case "/v2/orders:by_client_order_id":
			w.WriteHeader(lookupStatus)
			if lookupStatus == 200 {
				_, _ = w.Write([]byte(testPaperResponse))
				return
			}
			_, _ = w.Write([]byte(`{"code":40410000,"message":"order not found"}`))
		default:
			t.Error("unexpected path", r.URL.Path)
		}
	})
	return p, root, &posts
}

func TestPaperDefiniteRejectionIsRecordedNeverResubmitted(t *testing.T) {
	ctx := context.Background()
	for _, status := range []int{400, 403, 422} {
		p, root, posts := rejectFixture(t, status, 404)
		if _, err := p.Submit(ctx, testStockOrder()); !errors.Is(err, ErrPaperRejected) {
			t.Fatal(status, err)
		}
		if _, err := os.Stat(filepath.Join(root, "paper-rejected-mantik-test.json")); err != nil {
			t.Fatal("rejection not durable", err)
		}
		if _, err := p.Submit(ctx, testStockOrder()); !errors.Is(err, ErrPaperRejected) || *posts != 1 {
			t.Fatal("retry resubmitted or lost the rejection", err, *posts)
		}
		if _, err := p.Order(ctx, "mantik-test"); !errors.Is(err, ErrPaperRejected) {
			t.Fatal(err)
		}
		if err := p.AbortUnsubmitted(ctx, "mantik-test"); !errors.Is(err, ErrSubmissionUnknown) {
			t.Fatal("a posted ID must stay fenced", err)
		}
	}
	// A rejection the venue can still find, or a server error, is never recorded.
	p, _, _ := rejectFixture(t, 422, 200)
	if o, err := p.Submit(ctx, testStockOrder()); err != nil || o.ID != "order-1" {
		t.Fatal(o, err)
	}
	for _, status := range []int{429, 500, 503} {
		p, root, _ := rejectFixture(t, status, 404)
		if _, err := p.Submit(ctx, testStockOrder()); !errors.Is(err, ErrSubmissionUnknown) {
			t.Fatal(status, err)
		}
		if _, err := os.Stat(filepath.Join(root, "paper-rejected-mantik-test.json")); err == nil {
			t.Fatal("inconclusive status recorded as rejected", status)
		}
	}
}

func TestPaperResolveAbsentRequiresAgeAndMissingOrder(t *testing.T) {
	ctx := context.Background()
	p, root, posts := rejectFixture(t, 503, 404)
	if _, err := p.Submit(ctx, testStockOrder()); !errors.Is(err, ErrSubmissionUnknown) {
		t.Fatal(err)
	}
	if err := p.ResolveAbsent(ctx, "mantik-test", time.Minute); err == nil {
		t.Fatal("accepted a minimum age under AbsentAfter")
	}
	if err := p.ResolveAbsent(ctx, "mantik-test", 10*time.Minute); err == nil {
		t.Fatal("resolved a recent intent")
	}
	old := time.Now().Add(-11 * time.Minute)
	if err := os.Chtimes(filepath.Join(root, "paper-intent-mantik-test.json"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := p.ResolveAbsent(ctx, "unknown-id", 10*time.Minute); err == nil {
		t.Fatal("resolved an ID with no intent")
	}
	if err := p.ResolveAbsent(ctx, "mantik-test", 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Order(ctx, "mantik-test"); !errors.Is(err, ErrPaperRejected) || *posts != 1 {
		t.Fatal(err, *posts)
	}
	// An order the venue can find is never resolved as absent.
	found, root2, _ := rejectFixture(t, 503, 200)
	if _, err := found.Submit(ctx, testStockOrder()); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(filepath.Join(root2, "paper-intent-mantik-test.json"), old, old)
	if err := found.ResolveAbsent(ctx, "mantik-test", 10*time.Minute); err == nil {
		t.Fatal("resolved an existing order")
	}
}

// Decision 30: a lookup that still finds no venue order AbsentAfter after the
// intent was retained records the rejection itself. A found order, or an
// inconclusive lookup, is never resolved.
func TestPaperLookupResolvesAbsentIntentAfterAbsentAfter(t *testing.T) {
	ctx := context.Background()
	old := time.Now().Add(-AbsentAfter - time.Second)
	for _, c := range []struct {
		lookup int
		want   error
	}{{404, ErrPaperRejected}, {200, nil}, {500, ErrSubmissionUnknown}} {
		p, root, posts := rejectFixture(t, 503, c.lookup)
		_, _ = p.Submit(ctx, testStockOrder())
		if c.lookup == 404 {
			if _, err := p.Order(ctx, "mantik-test"); !errors.Is(err, ErrSubmissionUnknown) {
				t.Fatal("resolved a recent intent", err)
			}
		}
		if err := os.Chtimes(filepath.Join(root, "paper-intent-mantik-test.json"), old, old); err != nil {
			t.Fatal(err)
		}
		_, err := p.Order(ctx, "mantik-test")
		if c.want == nil && err != nil || c.want != nil && !errors.Is(err, c.want) || *posts != 1 {
			t.Fatal(c.lookup, err, *posts)
		}
		raw, readErr := os.ReadFile(filepath.Join(root, "paper-rejected-mantik-test.json"))
		if (readErr == nil) != (c.lookup == 404) {
			t.Fatal("rejection fence", c.lookup, readErr)
		}
		if c.lookup == 404 && !strings.Contains(string(raw), "resolved_absent_after_2m0s") {
			t.Fatal("missing resolution reason", string(raw))
		}
	}
}

func TestStockLimitTicks(t *testing.T) {
	for _, c := range []struct {
		in   string
		buy  bool
		want string
	}{{"349.135345", false, "349.13"}, {"349.135345", true, "349.14"}, {"349.13", true, "349.13"}, {"0.123456", false, "0.1234"}, {"0.123456", true, "0.1235"}, {"1", false, "1"}} {
		in, _ := new(big.Rat).SetString(c.in)
		want, _ := new(big.Rat).SetString(c.want)
		if got := StockLimit(in, c.buy); got.Cmp(want) != 0 {
			t.Fatal(c, got.FloatString(6))
		}
	}
	o := testStockOrder()
	o.Side, o.LimitPrice = "sell", "349.135345"
	if o.Validate() == nil {
		t.Fatal("accepted a sub-penny limit")
	}
	if o.validate() != nil {
		t.Fatal("a retained pre-rule intent must stay readable")
	}
	o.LimitPrice = "0.1234"
	if o.Validate() != nil {
		t.Fatal("refused a valid sub-dollar tick")
	}
}

// An intent retained before the tick rule, with an off-tick limit, can still be
// looked up and resolved as absent.
func TestPaperOffTickRetainedIntentStaysRecoverable(t *testing.T) {
	ctx := context.Background()
	p, root, posts := rejectFixture(t, 422, 404)
	o := testStockOrder()
	o.Side, o.LimitPrice = "sell", "1.005"
	raw, _ := json.Marshal(o)
	if err := p.journal.writeOnce("paper-intent-mantik-test.json", raw); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Order(ctx, "mantik-test"); !errors.Is(err, ErrSubmissionUnknown) {
		t.Fatal(err)
	}
	old := time.Now().Add(-11 * time.Minute)
	if err := os.Chtimes(filepath.Join(root, "paper-intent-mantik-test.json"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := p.ResolveAbsent(ctx, "mantik-test", 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Order(ctx, "mantik-test"); !errors.Is(err, ErrPaperRejected) || *posts != 0 {
		t.Fatal(err, *posts)
	}
}
