package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/jackc/pgx/v5"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

type correctionBinding struct {
	Version                                                   string
	OriginalReportSHA256, SnapshotSHA256, BasketSHA256, SetID string
	TestBudget                                                int
	Originals                                                 []originalBinding
}
type originalBinding struct {
	Number, Attempt             int
	CheckSHA256, StrategySHA256 string
}

func preflight(ctx context.Context, conn *pgx.Conn, set theory.Set, declared report, path, digest string, out io.Writer) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var stored theory.Set
	if err := tx.QueryRow(ctx, "SELECT payload FROM mantik_theory_sets WHERE id=$1 AND (SELECT count(*) FROM mantik_theory_sets)=1", set.ID).Scan(&stored); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, "SELECT payload FROM mantik_theory_checks ORDER BY number,attempt LIMIT 3")
	if err != nil {
		return err
	}
	checks, err := pgx.CollectRows(rows, pgx.RowTo[theory.Check])
	if err != nil {
		return err
	}
	binding, err := bindOriginals(set, declared, raw, digest, stored, checks)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(binding)
}

func bindOriginals(set theory.Set, declared report, raw []byte, digest string, stored theory.Set, checks []theory.Check) (correctionBinding, error) {
	var original report
	var zero correctionBinding
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if workerplan.Digest(raw) != digest || !json.Valid(raw) || d.Decode(&original) != nil || !sameJSON(stored, set) || len(set.Theories) != 2 || len(checks) != 2 {
		return zero, errors.New("missing or changed original pair")
	}
	expected := declared
	expected.Checks = checks
	expected.Unresolved = []int{1, 2}
	if !sameJSON(original, expected) {
		return zero, errors.New("original report differs from frozen declaration or retained checks")
	}
	b := correctionBinding{Version: "stock-pair-preflight-v1", OriginalReportSHA256: digest, SnapshotSHA256: declared.Digest, BasketSHA256: declared.Basket, SetID: set.ID, TestBudget: 2}
	for i, c := range checks {
		rule := set.Theories[i]
		if c.Validate() != nil || c.SetID != set.ID || c.Number != rule.Number || c.Attempt != 1 || c.StrategyID != rule.StrategyID || c.Inputs.Cash != "1000" || !c.DataDrop || c.Status != theory.Dropped || c.Results != nil || len(c.Inputs.Trials) != 0 {
			return zero, errors.New("expected two original unscored data drops")
		}
		b.Originals = append(b.Originals, originalBinding{Number: c.Number, Attempt: 1, CheckSHA256: workerplan.Hash(c), StrategySHA256: workerplan.Hash(rule)})
	}
	return b, nil
}
