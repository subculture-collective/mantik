package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// KalshiOpportunity is one logged arbitrage opportunity: a mutually exclusive
// event's whole set seen below its payout after fees. Sets is the size the
// visible depth offered at a positive edge, with its cost, fees, payout and
// edge; TakenSets is what the recipe bought, and Reason is "taken" or why it
// bought none. Legs is the JSON list of leg details. Amounts are microdollars.
type KalshiOpportunity struct {
	ID             string    `json:"id"`
	RecipeIdentity string    `json:"recipe_identity"`
	RecipeLabel    string    `json:"recipe_label"`
	EventTicker    string    `json:"event_ticker"`
	Side           string    `json:"side"`
	Markets        int       `json:"markets"`
	AsOf           time.Time `json:"as_of"`
	Sets           int64     `json:"sets"`
	TakenSets      int64     `json:"taken_sets"`
	CostMicros     int64     `json:"cost_micros"`
	FeeMicros      int64     `json:"fee_micros"`
	PayoutMicros   int64     `json:"payout_micros"`
	EdgeMicros     int64     `json:"edge_micros"`
	MarginMicros   int64     `json:"margin_micros"`
	Reason         string    `json:"reason"`
	Legs           string    `json:"-"`
}

// MarshalJSON writes Legs as JSON rather than as a string.
func (v KalshiOpportunity) MarshalJSON() ([]byte, error) {
	type plain KalshiOpportunity
	return json.Marshal(struct {
		plain
		Legs json.RawMessage `json:"legs"`
	}{plain(v), json.RawMessage(v.Legs)})
}

// KalshiOpportunityID identifies an opportunity by recipe, event, side and
// snapshot clock, so a repeated run of the same snapshot logs it once.
func KalshiOpportunityID(recipeIdentity, eventTicker, side string, asOf time.Time) string {
	sum := sha256.Sum256([]byte(recipeIdentity + "\n" + eventTicker + "\n" + side + "\n" + asOf.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)))
	return hex.EncodeToString(sum[:])
}

var (
	opportunityHex    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	opportunityReason = regexp.MustCompile(`^[a-z][a-z_]{0,63}$`)
)

// ValidateKalshiOpportunity refuses a row whose identity, amounts or reason
// do not hold together, and returns it with its clock in UTC microseconds.
func ValidateKalshiOpportunity(v KalshiOpportunity) (KalshiOpportunity, error) {
	v.AsOf = v.AsOf.UTC().Truncate(time.Microsecond)
	bad := func() (KalshiOpportunity, error) { return v, ErrInvalidKalshiRecord }
	if v.AsOf.IsZero() || !opportunityHex.MatchString(v.RecipeIdentity) || v.RecipeLabel == "" || len(v.RecipeLabel) > 128 || !kalshiTicker.MatchString(v.EventTicker) || !slices.Contains([]string{"yes", "no"}, v.Side) || v.ID != KalshiOpportunityID(v.RecipeIdentity, v.EventTicker, v.Side, v.AsOf) {
		return bad()
	}
	if v.Markets < 2 || v.Markets > 1000 || v.Sets < 1 || v.TakenSets < 0 || v.CostMicros <= 0 || v.FeeMicros < 0 || v.FeeMicros > v.CostMicros || v.PayoutMicros <= v.CostMicros || v.EdgeMicros != v.PayoutMicros-v.CostMicros || v.MarginMicros <= 0 {
		return bad()
	}
	if !opportunityReason.MatchString(v.Reason) || (v.Reason == "taken") != (v.TakenSets > 0) {
		return bad()
	}
	var legs []json.RawMessage
	if json.Unmarshal([]byte(v.Legs), &legs) != nil || len(legs) != v.Markets {
		return bad()
	}
	return v, nil
}

func validateKalshiOpportunities(rows []KalshiOpportunity) ([]KalshiOpportunity, error) {
	out := make([]KalshiOpportunity, len(rows))
	seen := map[string]KalshiOpportunity{}
	for i, v := range rows {
		var err error
		if out[i], err = ValidateKalshiOpportunity(v); err != nil {
			return nil, err
		}
		if old, ok := seen[v.ID]; ok && old != out[i] {
			return nil, fmt.Errorf("%w: conflicting opportunity identity", ErrInvalidKalshiRecord)
		}
		seen[v.ID] = out[i]
	}
	return out, nil
}

// MaxKalshiOpportunityPage bounds one page of the opportunity log.
const MaxKalshiOpportunityPage = 1000

// RecordKalshiOpportunities appends logged opportunities and returns how many
// were new. An identical retry is a no-op; changed content at a stored
// identity is refused with its whole batch.
func (m *Memory) RecordKalshiOpportunities(ctx context.Context, rows []KalshiOpportunity) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	rows, err := validateKalshiOpportunities(rows)
	if err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.kalshi.opportunities == nil {
		m.kalshi.opportunities = map[string]KalshiOpportunity{}
	}
	for _, v := range rows {
		if old, ok := m.kalshi.opportunities[v.ID]; ok && old != v {
			return 0, fmt.Errorf("%w: conflicting opportunity identity", ErrInvalidKalshiRecord)
		}
	}
	added := 0
	for _, v := range rows {
		if _, ok := m.kalshi.opportunities[v.ID]; !ok {
			m.kalshi.opportunities[v.ID] = v
			added++
		}
	}
	return added, nil
}

func checkOpportunityLimit(limit int) error {
	if limit < 1 || limit > MaxKalshiOpportunityPage {
		return errors.New("opportunity page size must be 1 to 1000")
	}
	return nil
}

// KalshiOpportunities returns the newest logged opportunities, newest first.
func (m *Memory) KalshiOpportunities(ctx context.Context, limit int) ([]KalshiOpportunity, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkOpportunityLimit(limit); err != nil {
		return nil, err
	}
	m.mu.Lock()
	rows := make([]KalshiOpportunity, 0, len(m.kalshi.opportunities))
	for _, v := range m.kalshi.opportunities {
		rows = append(rows, v)
	}
	m.mu.Unlock()
	slices.SortFunc(rows, func(a, b KalshiOpportunity) int {
		if c := b.AsOf.Compare(a.AsOf); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return rows[:min(limit, len(rows))], nil
}

const kalshiOpportunityColumns = "id,recipe_identity,recipe_label,event_ticker,side,markets,as_of,sets,taken_sets,cost_micros,fee_micros,payout_micros,edge_micros,margin_micros,reason,legs"

func scanKalshiOpportunity(row pgx.Row) (KalshiOpportunity, error) {
	var v KalshiOpportunity
	err := row.Scan(&v.ID, &v.RecipeIdentity, &v.RecipeLabel, &v.EventTicker, &v.Side, &v.Markets, &v.AsOf, &v.Sets, &v.TakenSets, &v.CostMicros, &v.FeeMicros, &v.PayoutMicros, &v.EdgeMicros, &v.MarginMicros, &v.Reason, &v.Legs)
	v.AsOf = v.AsOf.UTC()
	return v, err
}

func (p *Postgres) RecordKalshiOpportunities(ctx context.Context, rows []KalshiOpportunity) (int, error) {
	rows, err := validateKalshiOpportunities(rows)
	if err != nil {
		return 0, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('mantik_kalshi_data',0))"); err != nil {
		return 0, err
	}
	added := 0
	for _, v := range rows {
		old, err := scanKalshiOpportunity(tx.QueryRow(ctx, "SELECT "+kalshiOpportunityColumns+" FROM mantik_kalshi_opportunities WHERE id=$1", v.ID))
		if err == nil {
			if old != v {
				return 0, fmt.Errorf("%w: conflicting opportunity identity", ErrInvalidKalshiRecord)
			}
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO mantik_kalshi_opportunities("+kalshiOpportunityColumns+") VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)", v.ID, v.RecipeIdentity, v.RecipeLabel, v.EventTicker, v.Side, v.Markets, v.AsOf, v.Sets, v.TakenSets, v.CostMicros, v.FeeMicros, v.PayoutMicros, v.EdgeMicros, v.MarginMicros, v.Reason, v.Legs); err != nil {
			return 0, err
		}
		added++
	}
	return added, tx.Commit(ctx)
}

func (p *Postgres) KalshiOpportunities(ctx context.Context, limit int) ([]KalshiOpportunity, error) {
	if err := checkOpportunityLimit(limit); err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, "SELECT "+kalshiOpportunityColumns+" FROM mantik_kalshi_opportunities ORDER BY as_of DESC, id LIMIT $1", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KalshiOpportunity{}
	for rows.Next() {
		v, err := scanKalshiOpportunity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
