package storage

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/migrations"
)

type kalshiOutcomeBackend interface {
	KalshiForwardTrialStore
	KalshiTrialOutcomeStore
	CreateKalshiBook(context.Context, KalshiBook) (KalshiBook, error)
}

func TestMemoryKalshiTrialOutcomes(t *testing.T) { kalshiOutcomeContracts(t, NewMemory()) }

func TestPostgresContractsKalshiTrialOutcomes(t *testing.T) {
	p := timerPostgres(t, "kalshi_trial_outcomes")
	kalshiOutcomeContracts(t, p)
	ctx := context.Background()
	for range 2 {
		if _, err := p.pool.Exec(ctx, migrations.KalshiTrialOutcomes); err != nil {
			t.Fatal("Kalshi outcome migration replay", err)
		}
	}
	for _, sql := range []string{
		"UPDATE mantik_kalshi_forward_trial_outcomes SET concluded_at=now()", "DELETE FROM mantik_kalshi_forward_trial_outcomes", "TRUNCATE mantik_kalshi_forward_trial_outcomes",
		"UPDATE mantik_kalshi_sleeve_reviews SET reviewed_at=now()", "DELETE FROM mantik_kalshi_sleeve_reviews", "TRUNCATE mantik_kalshi_sleeve_reviews",
		"DELETE FROM mantik_kalshi_cycle_days", "TRUNCATE mantik_kalshi_cycle_days",
	} {
		if _, err := p.pool.Exec(ctx, sql); err == nil {
			t.Fatal("immutable table operation admitted", sql)
		}
	}
}

// kalshiOutcome is a concluded outcome of trial at at.
func kalshiOutcome(trial forwardtrial.KalshiTrial, status, reason string, at time.Time) forwardtrial.KalshiOutcome {
	return forwardtrial.KalshiOutcome{Schema: forwardtrial.KalshiOutcomeSchema, TrialID: trial.ID, Venue: forwardtrial.VenueKalshi, BookID: trial.BookID, SleeveID: trial.SleeveID,
		RecipeIdentity: trial.RecipeIdentity, RecipeLabel: trial.RecipeLabel, Status: status, Reason: reason, At: at,
		Assessment: forwardtrial.KalshiAssessment{Policy: forwardtrial.KalshiEventPolicy, Programme: []string{trial.ID}, ProgrammeTotal: 1, Returns: []forwardtrial.KalshiEventReturn{}}}
}

func kalshiOutcomeContracts(t *testing.T, s kalshiOutcomeBackend) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	if _, err := s.CreateKalshiBook(ctx, KalshiBook{ID: "kalshi-outcomes", InitialMicros: 10000 * 1_000_000}); err != nil {
		t.Fatal(err)
	}
	pass := kalshiTrial("kalshi-outcomes", strings.Repeat("a", 64), at)
	fail := kalshiTrial("kalshi-outcomes", strings.Repeat("b", 64), at)
	for _, tr := range []forwardtrial.KalshiTrial{pass, fail} {
		if _, _, err := s.RecordKalshiForwardTrial(ctx, tr); err != nil {
			t.Fatal(err)
		}
	}
	early := kalshiOutcome(pass, "passed", "passed", pass.OutcomeDeadline.Add(-time.Hour))
	if _, _, err := s.RecordKalshiTrialOutcome(ctx, early); !errors.Is(err, ErrKalshiOutcomeTrial) {
		t.Fatal("outcome before its deadline admitted", err)
	}
	stranger := kalshiOutcome(kalshiTrial("kalshi-outcomes", strings.Repeat("c", 64), at), "failed", "mean_not_positive", pass.OutcomeDeadline)
	if _, _, err := s.RecordKalshiTrialOutcome(ctx, stranger); !errors.Is(err, ErrKalshiOutcomeTrial) {
		t.Fatal("outcome of an unknown trial admitted", err)
	}
	passed := kalshiOutcome(pass, "passed", "passed", pass.OutcomeDeadline)
	stored, created, err := s.RecordKalshiTrialOutcome(ctx, passed)
	if err != nil || !created || stored.Status != "passed" {
		t.Fatal(stored, created, err)
	}
	other := kalshiOutcome(pass, "failed", "mean_not_positive", pass.OutcomeDeadline.Add(time.Hour))
	if again, created, err := s.RecordKalshiTrialOutcome(ctx, other); err != nil || created || again.Status != "passed" {
		t.Fatal("a concluded outcome changed", again, created, err)
	}
	failed := kalshiOutcome(fail, "failed", "too_few_forward_trades", fail.OutcomeDeadline)
	if _, created, err := s.RecordKalshiTrialOutcome(ctx, failed); err != nil || !created {
		t.Fatal(created, err)
	}
	outcomes, err := s.KalshiTrialOutcomes(ctx)
	if err != nil || len(outcomes) != 2 || outcomes[0].TrialID != pass.ID {
		t.Fatal(outcomes, err)
	}

	review := func(trial forwardtrial.KalshiTrial, day, action string) forwardtrial.KalshiReview {
		sleeve := forwardtrial.KalshiPromotedSleeveID(trial.RecipeIdentity)
		return forwardtrial.KalshiReview{Schema: forwardtrial.KalshiReviewSchema, ID: forwardtrial.KalshiReviewID(sleeve, day), Rule: forwardtrial.KalshiReviewRule, BookID: trial.BookID,
			SleeveID: sleeve, TrialID: trial.ID, Day: day, At: pass.OutcomeDeadline, Action: action, Scale: 1, Reasons: []string{"no_threshold_crossed"}, CapitalMicros: 2000 * 1_000_000}
	}
	if _, _, err := s.RecordKalshiSleeveReview(ctx, review(fail, "2027-07-01", "hold")); !errors.Is(err, ErrKalshiOutcomeTrial) {
		t.Fatal("review of a failed trial admitted", err)
	}
	if _, created, err := s.RecordKalshiSleeveReview(ctx, review(pass, "2027-07-01", "hold")); err != nil || !created {
		t.Fatal(created, err)
	}
	if again, created, err := s.RecordKalshiSleeveReview(ctx, review(pass, "2027-07-01", "cut")); err != nil || created || again.Action != "hold" {
		t.Fatal("a day's review changed", again, created, err)
	}
	if _, created, err := s.RecordKalshiSleeveReview(ctx, review(pass, "2027-07-02", "cut")); err != nil || !created {
		t.Fatal(created, err)
	}
	reviews, err := s.KalshiSleeveReviews(ctx, "kalshi-outcomes")
	if err != nil || len(reviews) != 2 || reviews[0].Day != "2027-07-01" || reviews[1].Action != "cut" {
		t.Fatal(reviews, err)
	}
	if all, err := s.KalshiSleeveReviews(ctx, ""); err != nil || len(all) != 2 {
		t.Fatal(all, err)
	}

	if err := s.MarkKalshiCycleDay(ctx, "no-such-book", "2026-12-15", at); !errors.Is(err, ErrKalshiBookNotFound) {
		t.Fatal("cycle day of a missing book admitted", err)
	}
	if err := s.MarkKalshiCycleDay(ctx, "kalshi-outcomes", "2026-12-32", at); err == nil {
		t.Fatal("bad date admitted")
	}
	for _, day := range []string{"2026-12-16", "2026-12-15", "2026-12-16"} {
		if err := s.MarkKalshiCycleDay(ctx, "kalshi-outcomes", day, at); err != nil {
			t.Fatal(err)
		}
	}
	days, err := s.KalshiCycleDays(ctx, "kalshi-outcomes")
	if err != nil || !slices.Equal(days, []string{"2026-12-15", "2026-12-16"}) {
		t.Fatal(days, err)
	}
}
