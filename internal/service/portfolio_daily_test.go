package service

import (
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/portfolio"
	pr "git.subcult.tv/subculture-collective/mantik/internal/positionreview"
	tp "git.subcult.tv/subculture-collective/mantik/internal/tradeproposal"
)

func TestDailyPolicyAppliesOnlyToDeclaredBoundStrategy(t *testing.T) {
	declared := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	policy := FeedbackPolicy{Venue: portfolio.Stocks, Book: "book", Sleeve: "main", StrategyID: "alpha", StrategyVersion: "v1", DeclaredAt: declared}
	binding := pr.Binding{Book: "book", Sleeve: "main", Plan: pr.Plan{Market: pr.Market{Venue: "stock"}}, Decision: tp.Decision{At: declared, Proposal: tp.Proposal{Opportunity: tp.Opportunity{StrategyID: "alpha", StrategyVersion: "v1"}}}}
	if !dailyPolicyApplies([]FeedbackPolicy{policy}, binding) {
		t.Fatal("matching declared binding excluded")
	}
	binding.Decision.At = declared.Add(-time.Nanosecond)
	if dailyPolicyApplies([]FeedbackPolicy{policy}, binding) {
		t.Fatal("pre-declaration binding included")
	}
	binding.Decision.At = declared
	binding.Book = "other"
	if dailyPolicyApplies([]FeedbackPolicy{policy}, binding) {
		t.Fatal("foreign book included")
	}
}

func TestDailyReportRefreshesAtEarlyClose(t *testing.T) {
	m := &marketScreen{report: &DailyScreenReport{At: time.Date(2026, 11, 27, 16, 59, 0, 0, time.UTC)}}
	if m.dailyDue(time.Date(2026, 11, 27, 17, 0, 0, 0, time.UTC)) {
		t.Fatal("refreshed before early close")
	}
	if !m.dailyDue(time.Date(2026, 11, 27, 18, 1, 0, 0, time.UTC)) {
		t.Fatal("did not refresh after early close")
	}
}
