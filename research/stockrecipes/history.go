package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"git.subcult.tv/subculture-collective/mantik/internal/alpacarecord"
	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theorycheck"
	"git.subcult.tv/subculture-collective/mantik/internal/theoryhistory"
)

type snapshot struct {
	Basket     string                                 `json:"basket_sha256"`
	Submission theory.Submission                      `json:"submission"`
	Assets     []theoryhistory.Asset                  `json:"assets"`
	Bars       map[string][]storage.DailyBar          `json:"bars"`
	Pages      []alpacarecord.CorporateActionSnapshot `json:"pages"`
	Last       string                                 `json:"last"`
	ReadAt     time.Time                              `json:"read_at"`
}

type report struct {
	Digest     string              `json:"input_sha256"`
	Basket     string              `json:"basket_sha256"`
	Budget     int                 `json:"test_budget"`
	SetID      string              `json:"set_id"`
	Rules      []theory.Theory     `json:"rules"`
	Gaps       map[string][]string `json:"missing_sessions"`
	Checks     []theory.Check      `json:"checks,omitempty"`
	Unresolved []int               `json:"unresolved,omitempty"`
}

func prepareHistory(raw []byte, digest string) (snapshot, theory.Set, *report, error) {
	var s snapshot
	var empty theory.Set
	if fmt.Sprintf("%x", sha256.Sum256(raw)) != digest {
		return s, empty, nil, errors.New("input digest mismatch")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if !json.Valid(raw) || dec.Decode(&s) != nil {
		return s, empty, nil, errors.New("invalid snapshot JSON")
	}
	last, err := time.Parse(time.DateOnly, s.Last)
	published, clockErr := marketdata.PublicationClock(marketdata.AlpacaSIPDaily2015NY, s.Last)
	if err != nil || clockErr != nil || !exchangecalendar.Session(last) || s.ReadAt.Before(published) || s.ReadAt.Before(s.Submission.NoteAt) {
		return s, empty, nil, errors.New("invalid snapshot dates")
	}
	if b, err := hex.DecodeString(s.Basket); err != nil || len(b) != 32 {
		return s, empty, nil, errors.New("invalid basket digest")
	}
	var symbols []string
	gaps := map[string][]string{}
	ids := map[string]bool{}
	for _, a := range s.Assets {
		if a.AssetID == "" || ids[a.AssetID] {
			return s, empty, nil, errors.New("missing or repeated asset ID")
		}
		ids[a.AssetID] = true
		symbols = append(symbols, a.Symbol)
		seen := map[string]bool{}
		for _, b := range s.Bars[a.AssetID] {
			if b.AssetID != a.AssetID || seen[b.Date] || b.AvailableAt.IsZero() || b.AvailableAt.After(s.ReadAt) || b.Date > s.Last {
				return s, empty, nil, errors.New("invalid bar membership, revision or availability")
			}
			seen[b.Date] = true
		}
		for d := last.AddDate(-theoryhistory.HistoryYears, 0, 0); !d.After(last); d = d.AddDate(0, 0, 1) {
			if day := d.Format(time.DateOnly); exchangecalendar.Session(d) && !seen[day] {
				gaps[a.Symbol] = append(gaps[a.Symbol], day)
			}
		}
	}
	for id := range s.Bars {
		if !ids[id] {
			return s, empty, nil, errors.New("unexpected bar asset")
		}
	}
	want, err := submission(symbols, s.Submission.NoteAt)
	if err != nil || !sameJSON(want, s.Submission) {
		return s, empty, nil, errors.New("submission differs from frozen recipes or basket")
	}
	set, err := theorycheck.Build(want, s.ReadAt)
	if err != nil {
		return s, empty, nil, err
	}
	return s, set, &report{Digest: digest, Basket: s.Basket, Budget: 2, SetID: set.ID, Rules: set.Theories, Gaps: gaps}, nil
}

// PostgreSQL jsonb can change object key order in raw specs.
func sameJSON(a, b any) bool {
	normalize := func(v any) (any, error) {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		var out any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		err = dec.Decode(&out)
		return out, err
	}
	x, err := normalize(a)
	if err != nil {
		return false
	}
	y, err := normalize(b)
	return err == nil && reflect.DeepEqual(x, y)
}

type historyStore interface {
	storage.TheoryStore
	storage.TheoryCheckStore
	strategytrial.Store
	strategytrial.FamilyReader
}

func score(ctx context.Context, db historyStore, s snapshot, set theory.Set, r *report) error {
	sets, err := db.TheorySets(ctx, 2)
	if err != nil {
		return err
	}
	if len(sets) > 1 || len(sets) == 1 && sets[0].ID != set.ID {
		return errors.New("foreign theory set")
	}
	stored, _, err := db.RecordTheorySet(ctx, set)
	if err != nil {
		return err
	}
	if !sameJSON(stored, set) {
		return errors.New("stored proposal mismatch")
	}
	r.Rules = stored.Theories
	trials, err := db.StrategyTrials(ctx, theoryhistory.Family)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, rule := range stored.Theories {
		c, err := db.TheoryCheck(ctx, set.ID, rule.Number)
		if errors.Is(err, storage.ErrTheoryCheckNotFound) {
			for _, t := range trials {
				if !known[t.Start.ID] {
					return errors.New("unmatched prior trial, inspect interrupted run")
				}
			}
			var tallies []theory.CheckTally
			tallies, err = db.TheoryCheckTallies(ctx)
			if err != nil {
				return err
			}
			in := theoryhistory.Input{
				Set: stored.Summarize(), Number: rule.Number, Attempt: 1,
				Assets: s.Assets, Bars: s.Bars, Pages: s.Pages, Last: s.Last, ReadAt: s.ReadAt,
				Cash: "1000", StartedAt: time.Now().UTC(), Tallies: tallies,
			}
			c, err = theoryhistory.Check(ctx, db, in, time.Now)
			if err != nil {
				return err
			}
			c, _, err = db.RecordTheoryCheck(ctx, c)
		}
		if err != nil {
			return err
		}
		if c.Validate() != nil || c.Attempt != 1 || c.StrategyID != rule.StrategyID || c.SetID != set.ID || c.Number != rule.Number {
			return errors.New("stored attempt mismatch")
		}
		if c.Status == theory.Failed || c.DataDrop || len(c.Inputs.Trials) != 4 || c.Results == nil || c.Results.Deflated.Value == nil {
			r.Unresolved = append(r.Unresolved, c.Number)
		}
		var ids []string
		if c.Results != nil {
			for _, run := range append([]theory.Run{c.Results.Base, c.Results.Stress}, c.Results.Neighbours...) {
				if run.TrialID == "" {
					continue
				}
				t, err := db.StrategyTrial(ctx, run.TrialID)
				if err != nil || t.Start.ID != run.TrialID || t.Start.Family != theoryhistory.Family || t.Start.DataSHA256 != c.Inputs.DataSHA256 || t.Start.StrategyID != run.StrategyID || known[run.TrialID] {
					return errors.New("trial does not match history result")
				}
				ids = append(ids, run.TrialID)
				known[run.TrialID] = true
			}
		}
		if !slices.Equal(ids, c.Inputs.Trials) {
			return errors.New("history trial list mismatch")
		}
		r.Checks = append(r.Checks, c)
	}
	for _, t := range trials {
		if !known[t.Start.ID] {
			return errors.New("unmatched retained trial")
		}
	}
	return nil
}

func verifySelection(s snapshot, input basketInput) error {
	b, err := freeze(input)
	if err != nil {
		return err
	}
	r := b.Receipt
	var sub theory.Submission
	if b.Digest != s.Basket || r.Session != s.Last || json.Unmarshal([]byte(r.Submission), &sub) != nil || !sameJSON(sub, s.Submission) {
		return errors.New("snapshot does not match frozen selection")
	}
	ids := map[string]string{}
	for _, row := range r.Universe {
		if row.Exclusion == "" {
			ids[row.Symbol] = row.AssetID
		}
	}
	remaining := map[string]bool{}
	for _, symbol := range r.Selected {
		remaining[symbol] = true
	}
	for _, a := range s.Assets {
		if !remaining[a.Symbol] || ids[a.Symbol] != a.AssetID {
			return errors.New("asset differs from frozen selection")
		}
		delete(remaining, a.Symbol)
	}
	if len(remaining) != 0 {
		return errors.New("missing frozen asset")
	}
	return nil
}

func offline(args []string, out io.Writer) error {
	return history(args, out, nil)
}

func history(args []string, out io.Writer, original []string) error {
	if len(args) != 3 && len(args) != 5 {
		return errors.New("--history snapshot.json sha256 selection.json [declaration.json local-postgres-port]")
	}
	raw, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	s, set, r, err := prepareHistory(raw, args[1])
	if err != nil {
		return err
	}
	var input basketInput
	if err := readJSON(args[2], &input); err != nil {
		return err
	}
	if err := verifySelection(s, input); err != nil {
		return err
	}
	if len(args) == 5 {
		var declared report
		if err := readJSON(args[3], &declared); err != nil {
			return err
		}
		if !sameJSON(declared, r) {
			return errors.New("saved declaration differs from this snapshot")
		}

		port, err := strconv.ParseUint(args[4], 10, 16)
		if err != nil || port == 0 {
			return errors.New("invalid port")
		}
		ctx := context.Background()
		url := fmt.Sprintf("postgres://postgres@127.0.0.1:%d/mantik_test_486_%s?sslmode=disable", port, r.Digest[:40])
		lock, err := pgx.Connect(ctx, url)
		if err != nil {
			return errors.New("cannot open isolated research database")
		}
		defer lock.Close(ctx)
		var ok bool
		if err := lock.QueryRow(ctx, "select pg_try_advisory_lock(486)").Scan(&ok); err != nil || !ok {
			return errors.New("cannot acquire research lock")
		}
		if len(original) == 4 {
			var buf bytes.Buffer
			if err := preflight(ctx, lock, set, *r, original[0], original[1], &buf); err != nil {
				return err
			}
			var b correctionBinding
			if err := json.Unmarshal(buf.Bytes(), &b); err != nil {
				return err
			}
			return correct(ctx, lock, s, set, b, original[2], original[3], out)
		}
		if original != nil {
			return preflight(ctx, lock, set, *r, original[0], original[1], out)
		}
		db, err := storage.OpenPostgres(ctx, url)
		if err != nil {
			return err
		}
		defer db.Close()
		if err := score(ctx, db, s, set, r); err != nil {
			return err
		}
	}
	return json.NewEncoder(out).Encode(r)
}
