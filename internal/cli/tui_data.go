package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/alpaca"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workhealth"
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

// watchlist is the stocks the reader added, kept in this user's own files.
func (e *tuiEnv) watchlist() ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(e.dir, "watchlist.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var out []string
	if err != nil || json.Unmarshal(raw, &out) != nil {
		return nil, errors.New("cannot read the watchlist file")
	}
	return slices.DeleteFunc(out, func(s string) bool { return !stockSymbol.MatchString(s) }), nil
}

// toggleWatch adds a stock to the watchlist, or removes it.
func (e *tuiEnv) toggleWatch(symbol string) (added bool, err error) {
	list, err := e.watchlist()
	if err != nil {
		return false, err
	}
	if slices.Contains(list, symbol) {
		list = slices.DeleteFunc(list, func(s string) bool { return s == symbol })
	} else {
		list, added = append(list, symbol), true
	}
	slices.Sort(list)
	raw, err := json.Marshal(list)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(e.dir, 0o700); err != nil {
		return false, errors.New("cannot create Mantik's private directory")
	}
	path := filepath.Join(e.dir, "watchlist.json")
	if err := os.WriteFile(path+".new", append(raw, '\n'), 0o600); err != nil {
		return false, errors.New("cannot write the watchlist file")
	}
	return added, os.Rename(path+".new", path)
}

func (e *tuiEnv) notes() ([]stockNote, error) {
	return loadInvestigations(filepath.Join(e.dir, "investigations"), 200)
}

// collectorSettings reads the rehearsal collector's settings on this machine,
// without the ones that may hold a secret.
func collectorSettings() map[string]string {
	out := map[string]string{}
	f, err := os.Open(collectorEnvFile())
	if err != nil {
		return out
	}
	defer func() { _ = f.Close() }()
	for scanner := bufio.NewScanner(io.LimitReader(f, 64<<10)); scanner.Scan(); {
		key, value, ok := strings.Cut(strings.TrimSpace(scanner.Text()), "=")
		if ok && strings.HasPrefix(key, "QUAL_") {
			out[key] = strings.Trim(value, `"'`)
		}
	}
	return out
}

func collectorEnvFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "mantik", "qual-collect.env")
}

// collectorCycles reads the collector's attempts, newest first.
func collectorCycles(dir string) ([]service.QualCycleRecord, error) {
	if dir == "" {
		return nil, nil
	}
	f, err := os.Open(filepath.Join(dir, "qual-cycles.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("cannot read the collector's journal")
	}
	defer func() { _ = f.Close() }()
	out := []service.QualCycleRecord{}
	for scanner := bufio.NewScanner(io.LimitReader(f, 8<<20)); scanner.Scan(); {
		var r service.QualCycleRecord
		if json.Unmarshal(scanner.Bytes(), &r) == nil {
			out = append(out, r)
		}
	}
	slices.Reverse(out)
	return out, nil
}

// --- systemd -----------------------------------------------------------------

// tuiUnit is one of Mantik's background services on this machine.
type tuiUnit struct {
	Unit, Load, Active, Sub, Description string
	Next                                 time.Time `json:"-"`
	Last                                 time.Time `json:"-"`
	Docker                               bool      `json:"-"`
	Timed                                bool      `json:"-"` // a timer starts it
}

const (
	supervisorUnit = "mantik-supervisor.service"
	quotesUnit     = "mantik-safety-quotes.service"
)

func (u tuiUnit) down() bool {
	switch {
	case u.Docker:
		return u.Active != "active" || strings.Contains(u.Sub, "unhealthy")
	case u.Unit == supervisorUnit, u.Unit == quotesUnit, strings.HasSuffix(u.Unit, ".timer"):
		return u.Active != "active" // these always run
	}
	return u.Active == "failed"
}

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

// systemdUnits lists Mantik's user services. Without systemd there are none.
func systemdUnits(ctx context.Context) ([]tuiUnit, error) {
	read := func(out any, args ...string) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		raw, err := exec.CommandContext(ctx, "systemctl", append([]string{"--user", "--no-pager", "--output=json", "--all"}, args...)...).Output()
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, out)
	}
	var units []tuiUnit
	switch err := read(&units, "list-units", "mantik-*"); {
	case errors.Is(err, exec.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, errors.New("systemctl does not answer")
	}
	var timers []struct {
		Next, Last float64
		Unit       string
	}
	_ = read(&timers, "list-timers", "mantik-*") // only adds the next run
	for i := range units {
		for _, t := range timers {
			name, _ := strings.CutSuffix(t.Unit, ".timer")
			if t.Unit != units[i].Unit && name+".service" != units[i].Unit {
				continue
			}
			units[i].Timed = true
			if t.Next > 0 {
				units[i].Next = time.UnixMicro(int64(t.Next))
			}
			if t.Last > 0 {
				units[i].Last = time.UnixMicro(int64(t.Last))
			}
		}
	}
	slices.SortFunc(units, func(a, b tuiUnit) int { return strings.Compare(a.Unit, b.Unit) })
	return units, nil
}

// serviceUnits lists everything Mantik runs in the background here.
func serviceUnits(ctx context.Context) ([]tuiUnit, error) {
	units, err := systemdUnits(ctx)
	return append(units, dockerUnits(ctx)...), err
}

// dockerUnits lists the containers scripts/install.sh runs the service in.
func dockerUnits(ctx context.Context) []tuiUnit {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	project := os.Getenv("COMPOSE_PROJECT_NAME")
	if project == "" {
		project = "mantik-dev"
	}
	raw, err := exec.CommandContext(ctx, "docker", "ps", "--all", "--filter", "label=com.docker.compose.project="+project, "--format", "{{json .}}").Output()
	if err != nil {
		return nil
	}
	var out []tuiUnit
	for line := range strings.SplitSeq(string(raw), "\n") {
		var c struct{ Names, State, Status, Image string }
		if json.Unmarshal([]byte(line), &c) == nil && c.Names != "" {
			u := tuiUnit{Unit: c.Names, Active: c.State, Sub: c.Status, Description: "Docker container", Docker: true}
			if c.State == "running" {
				u.Active = "active"
			}
			out = append(out, u)
		}
	}
	slices.SortFunc(out, func(a, b tuiUnit) int { return strings.Compare(a.Unit, b.Unit) })
	return out
}

// unitLog reads the newest log lines of one service, newest first.
func unitLog(ctx context.Context, u tuiUnit) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "journalctl", "--user", "--no-pager", "--lines=200", "--output=short", "--unit", u.Unit)
	if u.Docker {
		cmd = exec.CommandContext(ctx, "docker", "logs", "--tail=200", "--timestamps", u.Unit)
	}
	raw, err := cmd.CombinedOutput()
	if err != nil {
		return nil, errors.New("the service's log cannot be read")
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	slices.Reverse(lines)
	return lines, nil
}

// safetyResult is the newest result of the supervisor's safety check.
type safetyResult struct {
	current bool
	text    string // why it is not current; empty without a supervisor
}

// safetyAge is how old a passing result may be. The check runs every minute.
const safetyAge = 5 * time.Minute

// supervisorSafety reads the supervisor's log, the only place that holds the
// result. Anything it cannot establish is not current.
func supervisorSafety(ctx context.Context, u tuiUnit) safetyResult {
	if u.Active != "active" {
		return safetyResult{text: "the supervisor is not running"}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "systemctl", "--user", "show", u.Unit, "--property=ActiveEnterTimestamp", "--value", "--timestamp=unix").Output()
	started := strings.TrimSpace(string(raw))
	if err != nil || !strings.HasPrefix(started, "@") {
		return safetyResult{text: "the supervisor's state cannot be read"}
	}
	raw, err = exec.CommandContext(ctx, "journalctl", "--user", "--no-pager", "--output=cat", "--lines=2000", "--since="+started, "--unit", u.Unit).Output()
	if err != nil {
		return safetyResult{text: "the supervisor's log cannot be read"}
	}
	return readSafety(string(raw), time.Now())
}

// readSafety finds the newest safety result in the supervisor's output: JSON
// objects of several lines, with other lines between them.
func readSafety(log string, now time.Time) safetyResult {
	newest := workhealth.Check{}
	var object strings.Builder
	for line := range strings.SplitSeq(log, "\n") {
		if line == "{" {
			object.Reset()
		}
		object.WriteString(line + "\n")
		var event incubationSupervisionEvent
		if line != "}" || json.Unmarshal([]byte(object.String()), &event) != nil {
			continue
		}
		if event.Kind == "safety" && event.Health != nil && event.Health.Code != "book_safety_cycle_in_progress" {
			newest = *event.Health
		}
	}
	switch {
	case newest.Code == "":
		return safetyResult{text: "it has not reported yet"}
	case !newest.Ready:
		return safetyResult{text: strings.ReplaceAll(plainText(newest.Code), "_", " ")}
	case now.Sub(newest.At) > safetyAge:
		return safetyResult{text: "its last report was " + ago(now.Sub(newest.At))}
	}
	return safetyResult{current: true}
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
