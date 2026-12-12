package storage

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// TradingRecords lists the retained records of the paper-trading path, newest
// first, for display. It replays nothing: a listing is not a validation, an
// admission or qualification evidence.
type TradingRecords struct {
	Books     []account.CappedConfig         `json:"books"`
	Gates     []GateListing                  `json:"gates"`
	Windows   []forward.Record               `json:"windows"`
	Plans     []forward.AssessmentPlanRecord `json:"plans"`
	Runs      []ProgrammeRun                 `json:"programme_runs"`
	Trials    []TrialListing                 `json:"trials"`
	DailyBars []DailyBarListing              `json:"daily_bars"`
	// DailyBarStocks counts every stock with stored daily bars, and
	// DailyBarLast is the latest stored session; DailyBars lists at most 500.
	DailyBarStocks int64             `json:"daily_bar_stocks"`
	DailyBarLast   string            `json:"daily_bar_last"`
	CashRates      []CashRateListing `json:"cash_rates"`
}

// GateListing is one strategy gate without its retained return series.
type GateListing struct {
	ID         string                 `json:"id"`
	Family     string                 `json:"family"`
	StrategyID string                 `json:"strategy_id"`
	Policy     string                 `json:"policy"`
	Benchmark  string                 `json:"benchmark"`
	Account    string                 `json:"account"`
	Assets     []string               `json:"assets"`
	Spec       json.RawMessage        `json:"spec"`
	DeclaredAt time.Time              `json:"declared_at"`
	Decision   *strategygate.Decision `json:"decision"`
}

// TrialListing counts one family's registered strategy trials.
type TrialListing struct {
	Family string    `json:"family"`
	Starts int64     `json:"starts"`
	Last   time.Time `json:"last"`
}

// DailyBarListing is the retained history of one collected stock.
type DailyBarListing struct {
	Symbol string `json:"symbol"`
	Days   int64  `json:"days"`
	First  string `json:"first"`
	Last   string `json:"last"`
}

// CashRateListing is the newest retained value of one interest-rate series.
type CashRateListing struct {
	Series  string `json:"series"`
	Days    int64  `json:"days"`
	Last    string `json:"last"`
	Percent string `json:"percent"`
}

// TradingRecordStore lists trading records for display.
type TradingRecordStore interface {
	TradingRecords(context.Context) (TradingRecords, error)
}

// maxListedRecords bounds each list.
const maxListedRecords = 500

// TradingRecords reads every list at one point in time.
func (p *Postgres) TradingRecords(ctx context.Context) (TradingRecords, error) {
	out := TradingRecords{}
	err := pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		if out.Books, err = listJSON[account.CappedConfig](ctx, tx, "SELECT config FROM mantik_capped_books ORDER BY id LIMIT $1"); err != nil {
			return err
		}
		if out.Windows, err = listJSON[forward.Record](ctx, tx, "SELECT payload FROM mantik_forward_declarations ORDER BY payload->>'declared_at' DESC, id LIMIT $1"); err != nil {
			return err
		}
		if out.Plans, err = listJSON[forward.AssessmentPlanRecord](ctx, tx, "SELECT payload FROM mantik_forward_assessment_plans ORDER BY payload->>'DeclaredAt' DESC, id LIMIT $1"); err != nil {
			return err
		}
		if out.Gates, err = listRows(ctx, tx, `SELECT g.id, COALESCE(g.declaration->>'Family',''), COALESCE(g.declaration->>'StrategyID',''), COALESCE(g.declaration->>'Policy',''),
			COALESCE(g.declaration->>'Benchmark',''), COALESCE(g.declaration->>'Account',''), g.declaration->'Assets', g.declaration->'Spec', g.declared_at, d.decision
			FROM mantik_strategy_gates g LEFT JOIN mantik_strategy_gate_decisions d USING(id) ORDER BY g.declared_at DESC, g.id LIMIT $1`, func(rows pgx.CollectableRow) (GateListing, error) {
			var g GateListing
			var assets, spec, decision []byte
			if err := rows.Scan(&g.ID, &g.Family, &g.StrategyID, &g.Policy, &g.Benchmark, &g.Account, &assets, &spec, &g.DeclaredAt, &decision); err != nil {
				return g, err
			}
			g.DeclaredAt, g.Spec = g.DeclaredAt.UTC(), spec
			if len(assets) > 0 {
				if err := json.Unmarshal(assets, &g.Assets); err != nil {
					return g, err
				}
			}
			if len(decision) > 0 {
				g.Decision = new(strategygate.Decision)
				return g, json.Unmarshal(decision, g.Decision)
			}
			return g, nil
		}); err != nil {
			return err
		}
		if out.Runs, err = listRows(ctx, tx, `SELECT programme, hypothesis, registry_version, entry_sha256, run_window, gate_id, claimed_at, outcome_status, outcome_error, finished_at
			FROM mantik_programme_runs ORDER BY claimed_at DESC, programme, hypothesis LIMIT $1`, func(rows pgx.CollectableRow) (ProgrammeRun, error) {
			var r ProgrammeRun
			var status, failure *string
			var finished *time.Time
			if err := rows.Scan(&r.Programme, &r.Hypothesis, &r.RegistryVersion, &r.EntrySHA256, &r.Window, &r.GateID, &r.ClaimedAt, &status, &failure, &finished); err != nil {
				return r, err
			}
			r.ClaimedAt = r.ClaimedAt.UTC()
			if status != nil && finished != nil {
				r.Outcome = &ProgrammeOutcome{Status: *status, FinishedAt: finished.UTC()}
				if failure != nil {
					r.Outcome.Error = *failure
				}
			}
			return r, nil
		}); err != nil {
			return err
		}
		if out.Trials, err = listRows(ctx, tx, "SELECT family, count(*), max(started_at) FROM mantik_strategy_trials GROUP BY family ORDER BY family LIMIT $1", pgx.RowToStructByPos[TrialListing]); err != nil {
			return err
		}
		// A ticker belongs to one asset on any date and every stored date has
		// a first revision, so counting first revisions counts dates without
		// sorting a market-sized table.
		if out.DailyBars, err = listRows(ctx, tx, `SELECT symbol, count(*) FILTER (WHERE revision=1), min(bar_date)::text, max(bar_date)::text,
			count(*) OVER (), (max(max(bar_date)) OVER ())::text FROM mantik_daily_bars GROUP BY symbol ORDER BY symbol LIMIT $1`, func(row pgx.CollectableRow) (DailyBarListing, error) {
			var b DailyBarListing
			err := row.Scan(&b.Symbol, &b.Days, &b.First, &b.Last, &out.DailyBarStocks, &out.DailyBarLast)
			return b, err
		}); err != nil {
			return err
		}
		out.CashRates, err = listRows(ctx, tx, `SELECT DISTINCT ON (series) series, count(*) OVER (PARTITION BY series), rate_date::text, percent::text
			FROM mantik_cash_rates ORDER BY series, rate_date DESC, revision DESC LIMIT $1`, pgx.RowToStructByPos[CashRateListing])
		return err
	})
	return out, err
}

func listRows[T any](ctx context.Context, tx pgx.Tx, query string, scan pgx.RowToFunc[T]) ([]T, error) {
	rows, err := tx.Query(ctx, query, maxListedRecords)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scan)
}

func listJSON[T any](ctx context.Context, tx pgx.Tx, query string) ([]T, error) {
	return listRows(ctx, tx, query, func(row pgx.CollectableRow) (T, error) {
		var raw []byte
		var value T
		if err := row.Scan(&raw); err != nil {
			return value, err
		}
		return value, json.Unmarshal(raw, &value)
	})
}
