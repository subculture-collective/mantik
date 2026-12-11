package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/risk"
	"github.com/jackc/pgx/v5"
)

// recordedReplay is a database whose history records one state hash.
type recordedReplay struct {
	cappedQuery
	sha string
}

func (r recordedReplay) QueryRow(context.Context, string, ...any) pgx.Row { return r }
func (r recordedReplay) Scan(dest ...any) error {
	if r.sha == "" {
		return pgx.ErrNoRows
	}
	*dest[0].(*string) = r.sha
	return nil
}

func TestSavedReplayCountsOnlyWhileTheDatabaseRecordsIt(t *testing.T) {
	_, state := replayCacheFixture(t, 100)
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	digest := cappedDigest(raw)
	for name, c := range map[string]struct {
		sha    string // what the database records
		head   int64
		config func(*account.CappedConfig)
		file   func(t *testing.T, path string)
		want   bool
	}{
		"unchanged":          {sha: digest, head: 100, want: true},
		"older prefix":       {sha: digest, head: 500, want: true},
		"other state":        {sha: cappedDigest([]byte("other")), head: 100},
		"not recorded":       {head: 100},
		"newer than history": {sha: digest, head: 99},
		"other account":      {sha: digest, head: 100, config: func(c *account.CappedConfig) { c.OpeningCash = "1999" }},
		"readable by others": {sha: digest, head: 100, file: func(t *testing.T, path string) {
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		"link": {sha: digest, head: 100, file: func(t *testing.T, path string) {
			if err := os.Rename(path, path+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(path+".real", path); err != nil {
				t.Fatal(err)
			}
		}},
		"cut short": {sha: digest, head: 100, file: func(t *testing.T, path string) {
			if err := os.Truncate(path, 200); err != nil {
				t.Fatal(err)
			}
		}},
		"missing": {sha: digest, head: 100, file: func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			cache := cappedReplayCache{dir: t.TempDir()}
			cache.remember(state.Config.ID, state.Version, true, raw)
			cfg := state.Config
			if c.config != nil {
				c.config(&cfg)
			}
			if c.file != nil {
				c.file(t, replayFile(cache.dir, cfg.ID))
			}
			got, v := savedReplay(context.Background(), recordedReplay{sha: c.sha}, cache.dir, cfg, c.head)
			if c.want != (v == state.Version && string(got) == string(raw)) || !c.want && (v != 0 || got != nil) {
				t.Fatal(v, len(got))
			}
		})
	}

	// A state that breaks today's rules never counts, whatever the hashes say.
	state.Events[0].At = state.Config.OpenedAt.Add(-time.Hour)
	if raw, err = json.Marshal(state); err != nil {
		t.Fatal(err)
	}
	cache := cappedReplayCache{dir: t.TempDir()}
	cache.remember(state.Config.ID, state.Version, true, raw)
	if got, v := savedReplay(context.Background(), recordedReplay{sha: cappedDigest(raw)}, cache.dir, state.Config, 100); got != nil || v != 0 {
		t.Fatal("invalid state resumed", v)
	}
}

func TestReplayIsSavedEveryFewVersions(t *testing.T) {
	cache := cappedReplayCache{dir: t.TempDir()}
	saved := func() string {
		data, err := os.ReadFile(replayFile(cache.dir, "book"))
		if err != nil {
			return ""
		}
		return string(data)
	}
	for v, want := range map[int64]bool{63: false, 64: true, 127: false, 128: true} {
		cache := cappedReplayCache{dir: t.TempDir()}
		if v > 64 {
			cache.entry("book").resumed(64)
		}
		cache.remember("book", v, true, []byte("state"))
		if _, err := os.Stat(replayFile(cache.dir, "book")); (err == nil) != want {
			t.Error(v, err)
		}
	}
	cache.remember("book", 100, false, []byte("legacy"))
	if saved() != "" {
		t.Fatal("a legacy state was saved")
	}
	// A directory that cannot be written stops nothing.
	cache.dir = filepath.Join(cache.dir, "missing")
	cache.remember("book", 200, true, []byte("state"))
	if raw, v, _ := cache.entry("book").snapshot(); v != 200 || string(raw) != "state" {
		t.Fatal(v, string(raw))
	}
	if err := openReplayDir("relative"); err == nil {
		t.Fatal("relative directory accepted")
	}
}

// historyReads records where each read of a book's history starts.
type historyReads struct {
	cappedQuery
	after []int64
}

func (q *historyReads) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.after = append(q.after, args[1].(int64))
	return q.cappedQuery.Query(ctx, sql, args...)
}

func TestPostgresContractsCappedReplayResumesInANewProcess(t *testing.T) {
	p := timerPostgres(t, "replay_resume")
	p.cappedReplay.dir = t.TempDir()
	ctx := context.Background()
	at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	state, err := p.CreateCappedBook(ctx, account.DefaultCappedConfig("resume", "resume-paper", account.Cash, at))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for i := range 70 {
		c := account.BookCommand{ID: fmt.Sprint(i), Kind: "risk_observe", At: at, Marks: map[string]string{"SPY": fmt.Sprint(100 + i)}}
		if i == 0 {
			c.Kind, c.Marks, c.RiskControl = "risk_control", nil, &risk.Control{Action: "kill"}
		}
		state = writeReplayTransition(t, ctx, tx, state, c)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = p.CappedBook(ctx, state.Config.ID); err != nil {
		t.Fatal(err)
	}

	// read loads the book as a new process would, and says where it started.
	read := func() []int64 {
		t.Helper()
		next := &Postgres{pool: p.pool, cappedReplay: cappedReplayCache{dir: p.cappedReplay.dir}}
		q := &historyReads{cappedQuery: p.pool}
		got, err := next.loadCapped(ctx, q, state.Config.ID)
		if err != nil || !reflect.DeepEqual(got, state) {
			t.Fatal("new process read another state", err)
		}
		return q.after
	}
	if got := read(); len(got) != 1 || got[0] != 64 {
		t.Fatal("new process did not resume", got)
	}
	// A saved state that the database never recorded is replayed from the start.
	other := state
	other.Version = 64
	raw, err := json.Marshal(other)
	if err != nil {
		t.Fatal(err)
	}
	saveReplay(p.cappedReplay.dir, state.Config.ID, 64, raw)
	if got := read(); len(got) == 0 || got[0] != 0 {
		t.Fatal("an unrecorded state was resumed", got)
	}
}
