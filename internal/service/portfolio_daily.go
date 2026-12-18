package service

import (
	"context"
	"math"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// DailyScreenReport is a redacted, advisory paper-performance summary. It
// contains no account, order, opportunity, book, sleeve, or evidence IDs and
// cannot grant capacity or change a standing policy.
type DailyScreenReport struct {
	At                                  time.Time
	Status                              string
	Strategies                          []DailyStrategyReport
	Closed, ClosedNetMicros, FeesMicros int64
}

// DailyStrategyReport groups one declared strategy version and reports only
// aggregate paper outcomes and its non-increasing future-entry recommendation.
type DailyStrategyReport struct {
	Strategy, Version, Venue, Recommendation   string
	Closed, ConsecutiveLosses, ConsecutiveWins int
	ClosedNetMicros, DrawdownMicros            int64
	FutureEntryCapMicros                       int64
	RecoveryReview                             bool
}

// daily retains the most recent immutable-history report. It first reports at
// startup, then refreshes after each New York regular-session close (including
// the published 13:00 closes). A report is never cleared at a date rollover.
func (m *marketScreen) daily(ctx context.Context, store PortfolioRuntimeStore, s PortfolioSchedule, clock Clock) {
	for ctx.Err() == nil {
		at := clock.Now().UTC()
		if m.dailyDue(at) {
			if report, err := dailyScreenReport(ctx, store, s, at); err == nil {
				m.mu.Lock()
				m.report = &report
				m.mu.Unlock()
			}
		}
		if clock.Wait(ctx, s.Interval) != nil {
			return
		}
	}
}

func (m *marketScreen) dailyDue(at time.Time) bool {
	m.mu.Lock()
	report := m.report
	m.mu.Unlock()
	if report == nil {
		return true
	}
	if report.Status == "unavailable" {
		return at.Sub(report.At) >= time.Minute
	}
	local := exchangecalendar.NewYork(at)
	previous := exchangecalendar.NewYork(report.At)
	if local.Year() != previous.Year() || local.YearDay() != previous.YearDay() {
		return true
	}
	if !exchangecalendar.At(at).Session(time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)) {
		return false
	}
	closeHour := 16
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	if nyseEarlyClose(day) {
		closeHour = 13
	}
	closedAt := time.Date(local.Year(), local.Month(), local.Day(), closeHour, 0, 0, 0, local.Location())
	return !local.Before(closedAt) && previous.Before(closedAt)
}

func dailyScreenReport(ctx context.Context, store PortfolioRuntimeStore, s PortfolioSchedule, at time.Time) (DailyScreenReport, error) {
	report := DailyScreenReport{At: at, Status: "unavailable"}
	if store == nil || s.Screen == nil {
		return report, nil
	}
	for _, policy := range s.Screen.Feedback {
		if !policy.valid(at) {
			return report, nil
		}
	}
	var books storage.PortfolioBooks
	if _, err := store.PortfolioReservations(ctx, s.Binding.Budget.ID, s.Binding.StockBookID, s.Binding.KalshiBookID, func(_ []portfolio.Record, current storage.PortfolioBooks) (portfolio.Record, error) {
		books = current
		return portfolio.Record{}, nil
	}); err != nil {
		return report, nil
	}
	bindings, err := store.PositionBindings(ctx)
	if err != nil {
		return report, nil
	}
	histories := make([]pr.History, 0, len(bindings))
	allocations := map[string]portfolio.Allocation{}
	for _, binding := range bindings {
		if !dailyPolicyApplies(s.Screen.Feedback, binding) {
			continue
		}
		history, err := store.ReviewPosition(ctx, binding, 0, nil)
		if err != nil || history.Binding != binding {
			return report, nil
		}
		histories = append(histories, history)
		review, err := ReadPortfolioReview(ctx, store, s.Binding, screenReviewID(binding.Decision.At))
		if err != nil {
			return report, nil
		}
		for _, allocation := range review.Plan.Decisions {
			if allocation.Check == binding.Decision {
				allocations[binding.Allocation] = allocation
				break
			}
		}
		if _, ok := allocations[binding.Allocation]; !ok {
			return report, nil
		}
	}
	for _, policy := range s.Screen.Feedback {
		feedback, err := ReviewPaperBudget(at, policy, storage.PositionBook{Stock: books.Stock, Kalshi: books.Kalshi}, histories, allocations)
		if err != nil {
			return report, nil
		}
		if int64(feedback.Closed) > math.MaxInt64-report.Closed ||
			feedback.ClosedNetMicros > 0 && report.ClosedNetMicros > math.MaxInt64-feedback.ClosedNetMicros ||
			feedback.ClosedNetMicros < 0 && report.ClosedNetMicros < math.MinInt64-feedback.ClosedNetMicros {
			return report, nil
		}
		report.Closed += int64(feedback.Closed)
		report.ClosedNetMicros += feedback.ClosedNetMicros
		for _, position := range feedback.Positions {
			if position.FeesMicros > 0 && report.FeesMicros > math.MaxInt64-position.FeesMicros {
				return DailyScreenReport{At: at, Status: "unavailable"}, nil
			}
			report.FeesMicros += position.FeesMicros
		}
		report.Strategies = append(report.Strategies, dailyStrategyReport(feedback))
	}
	slices.SortFunc(report.Strategies, func(a, b DailyStrategyReport) int {
		if a.Strategy != b.Strategy {
			if a.Strategy < b.Strategy {
				return -1
			}
			return 1
		}
		if a.Version < b.Version {
			return -1
		}
		if a.Version > b.Version {
			return 1
		}
		return 0
	})
	report.Status = "ready"
	return report, nil
}

func dailyPolicyApplies(policies []FeedbackPolicy, binding pr.Binding) bool {
	for _, policy := range policies {
		venue := "kalshi"
		if policy.Venue == portfolio.Stocks {
			venue = "stock"
		}
		o := binding.Decision.Proposal.Opportunity
		if binding.Plan.Market.Venue == venue && binding.Book == policy.Book && binding.Sleeve == policy.Sleeve &&
			o.StrategyID == policy.StrategyID && o.StrategyVersion == policy.StrategyVersion && !binding.Decision.At.Before(policy.DeclaredAt) {
			return true
		}
	}
	return false
}

func dailyStrategyReport(feedback BudgetFeedback) DailyStrategyReport {
	return DailyStrategyReport{
		Strategy: feedback.Policy.StrategyID, Version: feedback.Policy.StrategyVersion,
		Venue: string(feedback.Policy.Venue), Recommendation: feedback.Recommendation,
		Closed: feedback.Closed, ConsecutiveLosses: feedback.ConsecutiveLosses,
		ConsecutiveWins: feedback.ConsecutiveWins, ClosedNetMicros: feedback.ClosedNetMicros,
		DrawdownMicros: feedback.MaxDrawdownMicros, FutureEntryCapMicros: feedback.FutureEntryCapMicros,
		RecoveryReview: feedback.RecoveryReview,
	}
}
