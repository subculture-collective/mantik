package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/analyst"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial/admit"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/workhealth"
)

// This configuration belongs to the credentialed operator process. It is read
// once, separately from the changing strategy input and its execution quotes.
type incubationSafetyInput struct {
	QuotesFile            string
	Symbols               []string
	Fees                  map[string]string
	MaximumHoldingSeconds int64
	IntervalSeconds       int64
}

type incubationSafetyFile string

func (path incubationSafetyFile) Quotes(ctx context.Context, symbols []string, at time.Time) (map[string]account.IncubationQuote, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var quotes map[string]account.IncubationQuote
	if err := readPaperJSON(string(path), &quotes, true); err != nil {
		return nil, err
	}
	out := make(map[string]account.IncubationQuote, len(symbols))
	for _, symbol := range symbols {
		q, ok := quotes[symbol]
		if !ok || q.Symbol != symbol {
			return nil, errors.New("independent safety quote missing or misbound")
		}
		if err := account.ValidateIncubationQuote(q, at.Add(-time.Minute-time.Nanosecond), at); err != nil {
			return nil, err
		}
		out[symbol] = q
	}
	return out, nil
}

type incubationSupervisionEvent struct {
	Kind    string
	At      time.Time
	Health  *workhealth.Check         `json:",omitempty"`
	CycleID string                    `json:",omitempty"`
	Result  *service.IncubationResult `json:",omitempty"`
	Error   string                    `json:",omitempty"`
}

// restampStagedCycle moves a staged cycle's decision clock to just after the
// last retained book event, refreshing quotes that predate the new decision
// clock from the safety quote source. The cycle ID and strategy inputs are
// unchanged; only DecidedAt, ExecuteAt and (when stale) Quotes move. A universe
// must be as of the decision clock, so a cycle with one is not restamped: its
// strategy could not build and the cycle would become a hold.
func restampStagedCycle(ctx context.Context, runner service.IncubationRunner, source incubationSafetyFile, input incubationInput) (incubationInput, error) {
	for _, entry := range input.Strategies {
		if entry.Universe != nil {
			return incubationInput{}, errors.New("universe is pinned to the staged decision clock")
		}
	}
	state, err := runner.Store.CappedBook(ctx, runner.BookID)
	if err != nil {
		return incubationInput{}, err
	}
	decidedAt := input.DecidedAt
	if len(state.Events) > 0 {
		if last := state.Events[len(state.Events)-1].At; !last.Before(decidedAt) {
			decidedAt = last.Add(time.Millisecond)
		}
	}
	quotes := input.Quotes
	stale := false
	for _, q := range quotes {
		if !q.OccurredAt.After(decidedAt) {
			stale = true
		}
	}
	if stale {
		symbols := make([]string, 0, len(quotes))
		for symbol := range quotes {
			symbols = append(symbols, symbol)
		}
		slices.Sort(symbols)
		deadline := time.Now().Add(10 * time.Second)
		for {
			fresh, qErr := source.Quotes(ctx, symbols, time.Now().UTC())
			if qErr == nil {
				allFresh := len(fresh) == len(symbols)
				for _, q := range fresh {
					if !q.OccurredAt.After(decidedAt) {
						allFresh = false
					}
				}
				if allFresh {
					quotes = fresh
					break
				}
			}
			if time.Now().After(deadline) {
				return incubationInput{}, errors.New("no quote newer than restamped decision within 10 seconds")
			}
			if err := (service.WallClock{}).Wait(ctx, 100*time.Millisecond); err != nil {
				return incubationInput{}, err
			}
		}
	}
	input.DecidedAt = decidedAt
	input.Quotes = quotes
	executeAt := time.Now().UTC()
	for _, q := range quotes {
		if q.ReceivedAt.After(executeAt) {
			executeAt = q.ReceivedAt
		}
	}
	if !executeAt.After(decidedAt) {
		executeAt = decidedAt.Add(time.Millisecond)
	}
	input.ExecuteAt = executeAt
	return input, nil
}

func runIncubationSupervision(ctx context.Context, runner service.IncubationRunner, cyclePath, configPath string, out io.Writer, journal analyst.EvidenceReader) error {
	var cfg incubationSafetyInput
	if err := readPaperJSON(configPath, &cfg, true); err != nil {
		return err
	}
	if !filepath.IsAbs(cfg.QuotesFile) || filepath.Clean(cfg.QuotesFile) == filepath.Clean(cyclePath) || filepath.Clean(cfg.QuotesFile) == filepath.Clean(configPath) || cfg.MaximumHoldingSeconds < 1 || cfg.MaximumHoldingSeconds > admit.SafetyHoldingSeconds || cfg.IntervalSeconds < 1 || cfg.IntervalSeconds > 60 {
		// The longest holding limit is a forward trial's whole window.
		return errors.New("supervise requires an independent absolute quote path, a holding duration from 1 second through 189 days and a 1–60 second interval")
	}
	source := incubationSafetyFile(cfg.QuotesFile)
	interval := time.Duration(cfg.IntervalSeconds) * time.Second
	worker, err := service.NewIncubationSafetyWorker(runner, source, service.IncubationSafetyPolicy{Symbols: cfg.Symbols, Fees: cfg.Fees, MaximumHolding: time.Duration(cfg.MaximumHoldingSeconds) * time.Second}, interval)
	if err != nil {
		return err
	}
	runner.Safety = worker
	workerCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- worker.Run(workerCtx, service.WallClock{}) }()
	joined := false
	defer func() {
		stop()
		if !joined {
			<-done
		}
	}()
	// A cycle holds the turn on the safety worker's paper client; a stalled one
	// must not keep protective work waiting longer than a safety cycle may run.
	run := func(req service.IncubationRequest) (service.IncubationResult, error) {
		runCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		return runner.Run(runCtx, req)
	}
	var lastInput, lastHealth string
	for ctx.Err() == nil {
		at := time.Now().UTC()
		// The worker supervises outstanding obligations independently of the
		// staged file. Check the symbols requested by this cycle. The worker
		// separately enforces the configured universe and book ownership.
		var input incubationInput
		inputErr := readGateJSON(cyclePath, &input, 32<<20)
		requested := make([]string, 0, len(input.Quotes))
		for symbol := range input.Quotes {
			requested = append(requested, symbol)
		}
		slices.Sort(requested)
		quotes, readErr := source.Quotes(ctx, requested, at)
		marks := make(map[string]string, len(quotes))
		for symbol, q := range quotes {
			marks[symbol] = q.Bid
		}
		health := worker.Readiness(ctx, at, marks)
		if readErr != nil {
			health = workhealth.Check{Status: "unavailable", Code: "independent_safety_quotes_unavailable", At: at}
		}
		// A status transition is inspection only. The runner and adapter repeat
		// current entry admission; this report is never restored as authority.
		key := health.Status + "/" + health.Code
		if key != lastHealth {
			if err := emit(out, incubationSupervisionEvent{Kind: "safety", At: at, Health: &health}); err != nil {
				return err
			}
			lastHealth = key
		}
		if health.Ready {
			err := inputErr
			var req service.IncubationRequest
			if err == nil {
				var h string
				h, err = service.IncubationInputHash(input)
				req.InputSHA256 = h
				if err == nil && h != lastInput {
					fs, _ := runner.Store.(forward.Store)
					req, err = incubationRequestFromJournal(ctx, input, journal, fs)
				}
			}
			if err != nil {
				key := "invalid:" + err.Error()
				if key != lastInput {
					if e := emit(out, incubationSupervisionEvent{Kind: "cycle_refused", At: at, Error: err.Error()}); e != nil {
						return e
					}
					lastInput = key
				}
			} else if req.InputSHA256 != lastInput {
				originalHash := req.InputSHA256
				result, runErr := run(req)
				// A staged cycle decided just before a safety sync event was
				// retained is refused by design: the decision did not see
				// that state (#225). Restamp the staged clocks just after
				// the retained head and retry in this same turn; the safety
				// worker is then in its wait interval, so the retry's turn
				// acquisition is not raced by another append.
				for attempt := 0; runErr != nil && strings.Contains(runErr.Error(), "decision precedes retained book state") && attempt < 3; attempt++ {
					restamped, restampErr := restampStagedCycle(ctx, runner, source, input)
					if restampErr != nil {
						break
					}
					hash, hashErr := service.IncubationInputHash(restamped)
					if hashErr != nil {
						break
					}
					fs, _ := runner.Store.(forward.Store)
					restampedReq, reqErr := incubationRequestFromJournal(ctx, restamped, journal, fs)
					if reqErr != nil {
						break
					}
					restampedReq.InputSHA256 = hash
					req = restampedReq
					result, runErr = run(req)
				}
				event := incubationSupervisionEvent{Kind: "cycle", At: time.Now().UTC(), CycleID: req.ID, Result: &result}
				if runErr != nil {
					event.Error = runErr.Error()
				}
				if e := emit(out, event); e != nil {
					return e
				}
				// Track the on-disk file's hash, not a restamped retry's, so
				// the same staged file is not picked up again next poll.
				lastInput = originalHash
			}
		}
		if err := (service.WallClock{}).Wait(ctx, 250*time.Millisecond); err != nil {
			break
		}
	}
	stop()
	<-done
	joined = true
	// Shutdown does not claim that venue exposure was flattened. The durable
	// ledger and adapter intents remain available to a restarted supervisor.
	if err := emit(out, incubationSupervisionEvent{Kind: "supervision_stopped", At: time.Now().UTC()}); err != nil {
		return err
	}
	return ctx.Err()
}

// The supervised path uses the same strict shape and full-input hash as run.
func readIncubationCycle(path string) (service.IncubationRequest, error) {
	var raw json.RawMessage
	if err := readGateJSON(path, &raw, 32<<20); err != nil {
		return service.IncubationRequest{}, err
	}
	return service.DecodeIncubationInput(raw)
}
