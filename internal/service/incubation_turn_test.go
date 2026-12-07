package service

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
)

// turnBroker admits one call at a time, as the paper client does, and can hold
// one call open so a test can start an entry cycle during a safety cycle.
type turnBroker struct {
	*incubationTestBroker
	gate   chan struct{}
	holdMu sync.Mutex
	hold   chan struct{} // closed by the test to finish the held call
	held   chan struct{} // closed once a call is being held
}

func (b *turnBroker) call() (func(), error) {
	select {
	case b.gate <- struct{}{}:
	default:
		return nil, alpaca.ErrBackpressure
	}
	b.holdMu.Lock()
	hold, held := b.hold, b.held
	b.hold, b.held = nil, nil
	b.holdMu.Unlock()
	if held != nil {
		close(held)
		<-hold
	}
	return func() { <-b.gate }, nil
}
func (b *turnBroker) AbortUnsubmitted(ctx context.Context, id string) error {
	done, err := b.call()
	if err != nil {
		return err
	}
	defer done()
	return b.incubationTestBroker.AbortUnsubmitted(ctx, id)
}
func (b *turnBroker) Submit(ctx context.Context, o alpaca.StockOrder) (alpaca.PaperOrder, error) {
	done, err := b.call()
	if err != nil {
		return alpaca.PaperOrder{}, err
	}
	defer done()
	return b.incubationTestBroker.Submit(ctx, o)
}
func (b *turnBroker) Order(ctx context.Context, id string) (alpaca.PaperOrder, error) {
	done, err := b.call()
	if err != nil {
		return alpaca.PaperOrder{}, err
	}
	defer done()
	return b.incubationTestBroker.Order(ctx, id)
}
func (b *turnBroker) Fills(ctx context.Context, since time.Time) ([]json.RawMessage, error) {
	done, err := b.call()
	if err != nil {
		return nil, err
	}
	defer done()
	return b.incubationTestBroker.Fills(ctx, since)
}

// #217: a supervisor's entry cycle and its safety cycle share one paper client.
// An entry cycle that starts during a safety cycle waits for it, then is admitted.
func TestIncubationEntryCycleWaitsForSafetyCycle(t *testing.T) {
	ctx := context.Background()
	r, req, strat, b := incubationFixture(t, false)
	stopIncubationTestSafety(r.Safety)
	broker := &turnBroker{incubationTestBroker: b, gate: make(chan struct{}, 1)}
	r.Broker = broker
	r.Safety = startIncubationTestSafety(t, r, req.DecidedAt)
	clock := r.Safety.source.(*incubationSafetyFixture)
	held, hold := make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(hold) })
	t.Cleanup(finish)
	broker.holdMu.Lock()
	broker.hold, broker.held = hold, held
	broker.holdMu.Unlock()
	clock.next <- req.DecidedAt
	<-held
	type result struct {
		out IncubationResult
		err error
	}
	ran := make(chan result, 1)
	go func() {
		out, err := r.Run(ctx, req)
		ran <- result{out, err}
	}()
	select {
	case got := <-ran:
		t.Fatal("entry cycle ran during a safety cycle:", got.err)
	case <-time.After(100 * time.Millisecond):
	}
	finish()
	<-clock.waiting
	got := <-ran
	if got.err != nil || len(got.out.Distribution.Orders) != 1 || b.posts != 1 || strat.calls != 1 {
		t.Fatal("entry cycle not admitted after the safety cycle", got.err, b.posts, strat.calls)
	}
}
