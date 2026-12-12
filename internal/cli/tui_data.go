package cli

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// How long the app reuses an answer, so sections that share a source do not
// ask the service for it again.
const (
	tuiFresh  = 8 * time.Second
	tuiSlower = 45 * time.Second
)

type tuiCached struct {
	at  time.Time
	raw json.RawMessage
}

// raw reads one service path, which may carry a query.
func (e *tuiEnv) raw(ctx context.Context, path string, ttl time.Duration) (json.RawMessage, error) {
	e.mu.Lock()
	c, ok := e.cache[path]
	e.mu.Unlock()
	if ok && time.Since(c.at) < ttl {
		return c.raw, nil
	}
	p, query, _ := strings.Cut(path, "?")
	values, err := url.ParseQuery(query)
	if err != nil {
		return nil, errors.New("the query is not valid")
	}
	if query == "" {
		values = nil
	}
	var raw json.RawMessage
	if err := requestBoundedWithTimeout(ctx, e.base, p, nil, &raw, values, 8<<20, false, 30*time.Second); err != nil {
		return nil, readable(err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cache == nil || len(e.cache) > 64 {
		e.cache = map[string]tuiCached{}
	}
	e.cache[path] = tuiCached{time.Now(), raw}
	return raw, nil
}

func (e *tuiEnv) forget() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cache = nil
}

// tuiGet reads one service path as a T.
func tuiGet[T any](ctx context.Context, e *tuiEnv, path string, ttl time.Duration) (T, error) {
	var out T
	raw, err := e.raw(ctx, path, ttl)
	if err != nil {
		return out, err
	}
	if json.Unmarshal(raw, &out) != nil {
		return out, errors.New("the service's answer could not be read; is it an older version?")
	}
	return out, nil
}

// serviceError is a failed request in the reader's words.
type serviceError struct {
	text string
	err  error
}

func (e *serviceError) Error() string { return e.text }
func (e *serviceError) Unwrap() error { return e.err }

func readable(err error) error {
	var failure *httpFailure
	if !errors.As(err, &failure) {
		return &serviceError{"The Mantik service cannot be reached.", err}
	}
	switch {
	case failure.Status == 401 || failure.Status == 403:
		return &serviceError{"The Mantik service refused this terminal. Set MANTIK_API_TOKEN to the service's token.", err}
	case failure.Status == 404 && failure.Message == "":
		return &serviceError{"The running Mantik service does not offer this. It may be an older version.", err}
	case failure.Message != "":
		return &serviceError{"The Mantik service said: " + plainText(failure.Message), err}
	}
	return &serviceError{"The Mantik service failed with HTTP status " + compact(float64(failure.Status)) + ".", err}
}

// isStatus reports whether err is an HTTP answer with this status.
func isStatus(err error, status int) bool {
	var failure *httpFailure
	return errors.As(err, &failure) && failure.Status == status
}

// marketScan reads the latest market scan. It is false when the service has
// recorded none, or is too old to scan.
func (e *tuiEnv) marketScan(ctx context.Context) (marketscan.Scan, bool, error) {
	scan, err := tuiGet[marketscan.Scan](ctx, e, "/v1/market/scan", tuiSlower)
	if isStatus(err, 404) {
		return scan, false, nil
	}
	return scan, err == nil, err
}

func (e *tuiEnv) social(ctx context.Context) (socialwatch.Catalog, error) {
	return tuiGet[socialwatch.Catalog](ctx, e, "/v1/social-history", tuiFresh)
}

func (e *tuiEnv) trading(ctx context.Context) (storage.TradingRecords, error) {
	v, err := tuiGet[storage.TradingRecords](ctx, e, "/v1/trading-records", tuiSlower)
	if err == nil && e.bookID() == "" && len(v.Books) > 0 {
		e.setBook(v.Books[0].ID)
	}
	return v, err
}

func (e *tuiEnv) operations(ctx context.Context) (domain.OperationsSnapshot, error) {
	return tuiGet[domain.OperationsSnapshot](ctx, e, "/v1/operations", tuiFresh)
}

func (e *tuiEnv) account(ctx context.Context) (brokerAccount, error) {
	v, err := tuiGet[brokerAccountStatus](ctx, e, "/v1/broker-account", tuiFresh)
	switch {
	case err == nil:
		return brokerAccount{Configured: true, Status: v}, nil
	case isStatus(err, 404):
		return brokerAccount{}, nil
	case isStatus(err, 502):
		return brokerAccount{Configured: true, Failure: err.Error()}, nil
	}
	return brokerAccount{}, err
}

// quotes and closes ask for many stocks in as many requests as that takes.
func (e *tuiEnv) quotes(ctx context.Context, symbols []string) (map[string]alpaca.StockQuote, error) {
	out := map[string]alpaca.StockQuote{}
	for part := range slices.Chunk(symbols, alpaca.MaxViewSymbols) {
		v, err := tuiGet[service.MarketQuotes](ctx, e, "/v1/market/quotes?symbols="+strings.Join(part, ","), tuiFresh)
		if err != nil {
			return out, err
		}
		for _, q := range v.Quotes {
			out[q.Symbol] = q
		}
	}
	return out, nil
}

func (e *tuiEnv) closes(ctx context.Context, symbols []string) (map[string][]float64, error) {
	out := map[string][]float64{}
	for part := range slices.Chunk(symbols, alpaca.MaxViewSymbols) {
		v, err := tuiGet[service.MarketHistory](ctx, e, "/v1/market/history?symbols="+strings.Join(part, ","), tuiSlower)
		if err != nil {
			return out, err
		}
		maps.Copy(out, v.Closes)
	}
	return out, nil
}

// --- private files -----------------------------------------------------------

// The readers of the private files and of what runs on this machine are in
// internal/hostinfo, which the web server shares. What stays here lays their
// data out for the terminal.

// watchlist is the stocks the reader added, kept in this user's own files.
func (e *tuiEnv) watchlist() ([]string, error) { return hostinfo.Watchlist(e.dir) }

// toggleWatch adds a stock to the watchlist, or removes it.
func (e *tuiEnv) toggleWatch(symbol string) (added bool, err error) {
	return hostinfo.ToggleWatch(e.dir, symbol)
}

func (e *tuiEnv) notes() ([]stockNote, error) {
	return hostinfo.LoadInvestigations(filepath.Join(e.dir, "investigations"), 200)
}

// collectorSettings reads the rehearsal collector's settings on this machine,
// without the ones that may hold a secret.
func collectorSettings() map[string]string {
	return hostinfo.CollectorSettings(collectorEnvFile())
}

func collectorEnvFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return hostinfo.CollectorSettingsFile(home)
}

// collectorCycles reads the collector's attempts, newest first.
func collectorCycles(dir string) ([]service.QualCycleRecord, error) {
	return hostinfo.CollectorCycles(dir)
}

// --- systemd -----------------------------------------------------------------

// tuiUnit is one of Mantik's background services on this machine.
type tuiUnit hostinfo.Unit

const (
	supervisorUnit = hostinfo.SupervisorUnit
	quotesUnit     = hostinfo.QuotesUnit
)

func (u tuiUnit) down() bool { return hostinfo.Unit(u).Down() }

// state says in words what the service is doing.
func (u tuiUnit) state() (string, tone) {
	timer := strings.HasSuffix(u.Unit, ".timer")
	switch {
	case u.down():
		return u.Active + " (" + u.Sub + ")", toneBad
	case u.Docker:
		return strings.ToLower(u.Sub), toneGood
	case timer && !u.Next.IsZero():
		return "next run " + u.Next.Local().Format(localClock), toneGood
	case u.Active == "active" && !timer, u.Active == "activating" && u.Timed:
		return "running", toneGood
	case u.Timed && u.Active == "inactive":
		return "waits for its next run", toneDim
	}
	return u.Active + " (" + u.Sub + ")", toneDim
}

// hostServices reads Mantik's services on this machine.
func hostServices() hostinfo.Services {
	return hostinfo.Services{ComposeProject: os.Getenv("COMPOSE_PROJECT_NAME")}
}

// serviceUnits lists everything Mantik runs in the background here.
func serviceUnits(ctx context.Context) ([]tuiUnit, error) {
	units, err := hostServices().List(ctx)
	out := make([]tuiUnit, len(units))
	for i, u := range units {
		out[i] = tuiUnit(u)
	}
	return out, err
}

// unitLog reads the newest log lines of one service, newest first.
func unitLog(ctx context.Context, u tuiUnit) ([]string, error) {
	return hostServices().Log(ctx, hostinfo.Unit(u))
}

// safetyResult is the newest result of the supervisor's safety check.
type safetyResult struct {
	current bool
	text    string // why it is not current; empty without a supervisor
}

// supervisorSafety reads the supervisor's log, the only place that holds the
// result. Anything it cannot establish is not current.
func supervisorSafety(ctx context.Context, u tuiUnit) safetyResult {
	return safetyWords(hostServices().Safety(ctx, hostinfo.Unit(u)))
}

// readSafety finds the newest safety result in the supervisor's output.
func readSafety(log string, now time.Time) safetyResult {
	return safetyWords(hostinfo.ReadSafety(log, now))
}

// safetyWords says in words why a safety result is not current.
func safetyWords(s hostinfo.Safety) safetyResult {
	switch s.Problem {
	case "":
		return safetyResult{current: s.Current}
	case hostinfo.NotRunning:
		return safetyResult{text: "the supervisor is not running"}
	case hostinfo.StateUnreadable:
		return safetyResult{text: "the supervisor's state cannot be read"}
	case hostinfo.LogUnreadable:
		return safetyResult{text: "the supervisor's log cannot be read"}
	case hostinfo.NotReported:
		return safetyResult{text: "it has not reported yet"}
	case hostinfo.Failing:
		return safetyResult{text: strings.ReplaceAll(plainText(s.Code), "_", " ")}
	}
	return safetyResult{text: "its last report was " + ago(s.Age)}
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
