package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/jackc/pgx/v5"

	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theoryhistory"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

type correctionRequest struct {
	Version string
	Binding correctionBinding
	Proofs  map[string]backtest.DistributionProof
}
type correctionResult struct {
	EvaluationID string
	Original     originalBinding
	Refusal      string
	Check        *theory.Check
	Trials       []strategytrial.Record
}
type correctionReport struct {
	RequestSHA256 string
	Binding       correctionBinding
	CoverageStop  bool
	Evaluations   []correctionResult
}

// Only the isolated runner owns this ledger. Slot zero pins the exact request.
// Each remaining slot commits one complete evaluation including its trial records.
func correct(ctx context.Context, conn *pgx.Conn, s snapshot, set theory.Set, b correctionBinding, path, digest string, out io.Writer) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var request correctionRequest
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if !json.Valid(raw) || workerplan.Digest(raw) != digest || d.Decode(&request) != nil || request.Version != "stock-correction-v1" || !sameJSON(request.Binding, b) {
		return errors.New("correction request does not match frozen pair")
	}
	if _, err = conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS stock_correction_v1 (
 set_id text NOT NULL, slot int NOT NULL CHECK(slot BETWEEN 0 AND 2),
 request_sha256 text NOT NULL, payload bytea NOT NULL, payload_sha256 text NOT NULL,
 PRIMARY KEY(set_id,slot))`); err != nil {
		return err
	}
	save := func(slot int, data []byte) error {
		_, err := conn.Exec(ctx, `INSERT INTO stock_correction_v1 VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, set.ID, slot, digest, data, workerplan.Digest(data))
		return err
	}
	load := func(slot int) ([]byte, error) {
		var data []byte
		var id, hash string
		err := conn.QueryRow(ctx, `SELECT request_sha256,payload,payload_sha256 FROM stock_correction_v1 WHERE set_id=$1 AND slot=$2`, set.ID, slot).Scan(&id, &data, &hash)
		if err != nil {
			return nil, err
		}
		if id != digest || workerplan.Digest(data) != hash {
			return nil, errors.New("changed correction request or damaged receipt")
		}
		return data, nil
	}
	if err := save(0, raw); err != nil {
		return err
	}
	if pinned, err := load(0); err != nil || !bytes.Equal(raw, pinned) {
		return errors.New("cannot verify original correction request")
	}
	r := correctionReport{RequestSHA256: digest, Binding: b}
	var inputs []theoryhistory.Input
	for _, original := range b.Originals {
		id := workerplan.Digest([]byte(fmt.Sprintf("%s/%d", digest, original.Number)))
		in := theoryhistory.Input{Set: set.Summarize(), Number: original.Number, Attempt: 2, Assets: s.Assets, Bars: s.Bars, Pages: s.Pages, Last: s.Last, ReadAt: s.ReadAt, Cash: "1000", StartedAt: time.Now().UTC()}
		check, err := theoryhistory.Correction(ctx, storage.NewMemory(), in, request.Proofs, id, true)
		if err != nil {
			return err
		}
		result := correctionResult{EvaluationID: id, Original: original}
		if check.Status != "ready" {
			result.Refusal = check.Reason
			r.CoverageStop = true
		}
		r.Evaluations = append(r.Evaluations, result)
		inputs = append(inputs, in)
	}
	// Count both planned tests even before the second result exists.
	tallies := []theory.CheckTally{{SetID: set.ID, Number: 1}, {SetID: set.ID, Number: 2}}
	for i, in := range inputs {
		in.Tallies = tallies
		result := &r.Evaluations[i]
		data, err := load(in.Number)
		if errors.Is(err, pgx.ErrNoRows) {
			if !r.CoverageStop {
				mem := storage.NewMemory()
				check, err := theoryhistory.Correction(ctx, mem, in, request.Proofs, result.EvaluationID, false)
				if err != nil {
					return err
				}
				if err := check.Validate(); err != nil {
					return err
				}
				result.Check = &check
				result.Trials, err = mem.StrategyTrials(ctx, theoryhistory.Family)
				if err != nil {
					return err
				}
			}
			var encoded []byte
			encoded, err = json.Marshal(result)
			if err != nil {
				return err
			}
			if err := save(in.Number, encoded); err != nil {
				return err
			}
			data, err = load(in.Number)
		}
		if err != nil {
			return err
		}
		var saved correctionResult
		if json.Unmarshal(data, &saved) != nil || saved.EvaluationID != result.EvaluationID || saved.Original != result.Original || saved.Refusal != result.Refusal || (saved.Check == nil) != r.CoverageStop {
			return errors.New("inconsistent correction receipt")
		}
		if saved.Check != nil {
			c := saved.Check
			if c.Validate() != nil || c.Attempt != 2 || c.SetID != set.ID || c.Number != in.Number || c.StrategyID != set.Theories[i].StrategyID {
				return errors.New("wrong corrected check")
			}
			if sharpe, ok := c.BaseSharpe(); ok {
				tallies[i].Sharpe = &sharpe
			}
		}
		*result = saved
	}
	return json.NewEncoder(out).Encode(r)
}
