package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
)

// ReplayDirEnv names a private directory in which one user's processes keep
// each book's verified replay. A new process resumes from it. Without it, every
// process replays every book from its first event.
const ReplayDirEnv = "MANTIK_REPLAY_DIR"

// replayFileStep is how many new versions a process verifies between saves, so
// at most this many are replayed again.
const replayFileStep = 64

const replayFileHeader = "mantik-book-replay-v1 %d %s\n"

func openReplayDir(dir string) error {
	if dir == "" {
		return nil
	}
	if !filepath.IsAbs(dir) || os.MkdirAll(dir, 0o700) != nil {
		return errors.New(ReplayDirEnv + " must name a private absolute directory")
	}
	return nil
}

func replayFile(dir, id string) string {
	return filepath.Join(dir, cappedDigest([]byte(id))+".state")
}

// saveReplay replaces the book's file. The copy is only a shortcut, so a
// failure to write it stops nothing.
func saveReplay(dir, id string, version int64, raw []byte) {
	file, err := os.CreateTemp(dir, "replay-*.partial") // mode 0600
	if err == nil {
		_, err = fmt.Fprintf(file, replayFileHeader, version, cappedDigest(raw))
		if err == nil {
			_, err = file.Write(raw)
		}
		err = errors.Join(err, file.Close())
		if err == nil {
			err = os.Rename(file.Name(), replayFile(dir, id))
		}
		if err != nil {
			_ = os.Remove(file.Name())
		}
	}
	if err != nil {
		slog.Warn("cannot save the book's verified replay", "error", err)
	}
}

// savedReplay returns the book state that a process of this user verified
// earlier, and its version. The state counts only while the database's own
// history still records it at that version, it has this configuration, and it
// passes today's rules. Otherwise the book is replayed from the start.
func savedReplay(ctx context.Context, q cappedQuery, dir string, cfg account.CappedConfig, version int64) ([]byte, int64) {
	path := replayFile(dir, cfg.ID)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, 0
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || stat.Uid != uint32(os.Getuid()) {
		return nil, 0
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0
	}
	header, raw, _ := bytes.Cut(data, []byte("\n"))
	var v int64
	var digest, recorded string
	if n, err := fmt.Sscanf(string(header)+"\n", replayFileHeader, &v, &digest); n != 2 || err != nil || v < 1 || v > version || cappedDigest(raw) != digest {
		return nil, 0
	}
	if q.QueryRow(ctx, `SELECT state_sha256 FROM mantik_capped_book_history WHERE book_id=$1 AND sequence=$2`, cfg.ID, v).Scan(&recorded) != nil || recorded != digest {
		return nil, 0
	}
	var state account.CappedState
	if json.Unmarshal(raw, &state) != nil || state.Version != v || account.ValidateCappedState(state) != nil {
		return nil, 0
	}
	want, err := json.Marshal(cfg)
	if err != nil {
		return nil, 0
	}
	if got, err := json.Marshal(state.Config); err != nil || !bytes.Equal(got, want) {
		return nil, 0
	}
	return raw, v
}
