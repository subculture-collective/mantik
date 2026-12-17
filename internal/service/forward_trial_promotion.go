package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
)

// Research loop step 5: a trial whose forward-only assessment passes is
// promoted on its own trial book. Its sleeve becomes qualified, sizes from
// the qualified share, and is reviewed daily by the same overseer as every
// other qualified sleeve, which can cut, demote or retire it.
const (
	// MinTrialRisk is the least daily volatility a promoted sleeve sizes
	// with, so a sleeve that barely moved cannot take the whole qualified
	// share by inverse volatility.
	MinTrialRisk = "0.001"
	// TrialReviewDrawdownBudget is a promoted sleeve's review loss budget:
	// the overseer cuts at 15%, demotes at 22.5% and retires at 30%, the
	// trial's declared drawdown ceiling.
	TrialReviewDrawdownBudget = "0.15"
	// TrialReviewBenchmark is the review's benchmark, the trial's own.
	TrialReviewBenchmark = "spy"
)

// PromotedSleeves returns the book's sleeves that hold a forward-only pass no
// review has withdrawn, with the grant. A demoted or retired sleeve is not
// promoted, though it keeps trading until it is flat.
func PromotedSleeves(state account.CappedState) (map[string]*forward.Assessment, error) {
	roster, err := account.PortfolioRoster(state)
	if err != nil {
		return nil, err
	}
	out := map[string]*forward.Assessment{}
	for id := range roster {
		if q := account.Qualification(state, id); account.ForwardOnlyGrant(q) {
			out[id] = q
		}
	}
	return out, nil
}

// TrialRisk is a promoted sleeve's sizing risk: its forward window's daily
// volatility, at least MinTrialRisk.
func TrialRisk(q *forward.Assessment) string {
	floor, _ := new(big.Rat).SetString(MinTrialRisk)
	if q == nil {
		return MinTrialRisk
	}
	v, ok := new(big.Rat).SetString(q.Volatility)
	if !ok || v.Cmp(floor) < 0 {
		return MinTrialRisk
	}
	return v.FloatString(12)
}

// DueTrialAssessments returns the book's trials whose outcome deadline has
// passed at at and that have no recorded outcome, oldest deadline first.
func DueTrialAssessments(trials []forwardtrial.Trial, outcomes []forwardtrial.Outcome, book string, at time.Time) []forwardtrial.Trial {
	done := map[string]bool{}
	for _, o := range outcomes {
		done[o.TrialID] = true
	}
	var out []forwardtrial.Trial
	for _, t := range trials {
		if t.BookID == book && !at.Before(t.OutcomeDeadline) && !done[t.ID] {
			out = append(out, t)
		}
	}
	slices.SortStableFunc(out, func(a, b forwardtrial.Trial) int { return a.OutcomeDeadline.Compare(b.OutcomeDeadline) })
	return out
}

// TrialReviewDeclarationID names a promoted sleeve's frozen review comparison.
func TrialReviewDeclarationID(sleeve string) string { return sleeve }

// TrialReviewDeclaration freezes a promoted sleeve's review comparison. Its
// reference returns are the forward window's daily returns that passed the
// assessment, bound to the assessment's digest: the overseer's decay rule
// compares the sleeve's later returns with them.
func TrialReviewDeclaration(t forwardtrial.Trial, q forward.Assessment) account.ReviewDeclaration {
	d := account.ReviewDeclaration{ID: TrialReviewDeclarationID(t.SleeveID), SleeveID: t.SleeveID, StrategyID: t.StrategyID, GateID: t.GateID, Policy: account.ReviewPolicy, Benchmark: TrialReviewBenchmark, DrawdownBudget: TrialReviewDrawdownBudget}
	var refs []strategygate.ReferenceReturn
	var end time.Time
	for _, v := range q.Daily {
		day, err := time.Parse(time.DateOnly, v.Date)
		n, ok := new(big.Rat).SetString(v.Net)
		if err != nil || !ok || n.Cmp(big.NewRat(-1, 1)) <= 0 || n.Cmp(big.NewRat(1, 1)) > 0 || len(refs) > 0 && v.Date <= refs[len(refs)-1].Date {
			d.BacktestUnavailable = "forward_window_returns_unusable"
			return d
		}
		refs, end = append(refs, strategygate.ReferenceReturn{Date: v.Date, Return: v.Net}), day
	}
	if len(refs) == 0 || len(refs) > 2520 || q.SHA256 == "" {
		d.BacktestUnavailable = "forward_window_returns_unusable"
		return d
	}
	d.Backtest, d.BacktestSourceSHA256, d.BacktestEnd = refs, q.SHA256, end
	return d
}

// TrialReviewID names a promoted sleeve's review on a New York day.
func TrialReviewID(sleeve string, at time.Time) string {
	return fmt.Sprintf("review-%s-%s", sleeve, strings.ReplaceAll(NewYorkDay(at), "-", ""))
}

// NewYorkDay is at's New York date; the overseer reviews a sleeve at most
// once a New York day.
func NewYorkDay(at time.Time) string {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		zone = time.UTC
	}
	return at.In(zone).Format(time.DateOnly)
}

// TrialReviewStatement is the original evidence of one review: the quotes it
// marks with and the benchmark index at both ends of its interval. Its digest
// is the review's mark and benchmark source.
type TrialReviewStatement struct {
	Sleeve       string                             `json:"sleeve"`
	At           time.Time                          `json:"at"`
	Quotes       map[string]account.IncubationQuote `json:"quotes"`
	Benchmark    string                             `json:"benchmark"`
	PreviousAt   time.Time                          `json:"previous_at,omitzero"`
	PreviousMark string                             `json:"previous_mark,omitempty"`
	StartIndex   string                             `json:"start_index,omitempty"`
	EndIndex     string                             `json:"end_index,omitempty"`
}

// TrialReview builds one daily review of a promoted sleeve from fresh quotes,
// read after every retained book event. previous is the sleeve's last review,
// or nil. The benchmark return is the hold-SPY index's change since the last
// review, each end read with the dividends known then; without a previous
// review there is no interval, and the overseer records its baseline.
func TrialReview(sleeve, benchmark string, quotes map[string]account.IncubationQuote, bars []storage.DailyBar, actions []marketdata.CorporateAction, previous *account.StrategyReview, at time.Time) (account.ReviewInput, []byte, error) {
	marks := incubationMarks(quotes)
	if len(marks) != len(quotes) || len(quotes) == 0 {
		return account.ReviewInput{}, nil, errors.New("review quotes have no usable price")
	}
	observed := time.Time{}
	for _, q := range quotes {
		if observed.IsZero() || q.OccurredAt.Before(observed) {
			observed = q.OccurredAt
		}
	}
	statement := TrialReviewStatement{Sleeve: sleeve, At: at, Quotes: quotes, Benchmark: benchmark}
	var bench *account.ReviewBenchmark
	if previous != nil {
		statement.PreviousAt = previous.Input.At
		if prevMark, ok := previous.Input.Mark.Prices[benchmark]; ok {
			start, err1 := qualIndexAt(benchmark, bars, actions, prevMark, previous.Input.At)
			end, err2 := qualIndexAt(benchmark, bars, actions, marks[benchmark], at)
			if err1 == nil && err2 == nil {
				statement.PreviousMark, statement.StartIndex, statement.EndIndex = prevMark, start.FloatString(18), end.FloatString(18)
				ret := new(big.Rat).Sub(new(big.Rat).Quo(end, start), big.NewRat(1, 1))
				bench = &account.ReviewBenchmark{Return: ret.FloatString(12), EvidenceClass: "prospective_market_unqualified", StartAt: previous.Input.At, EndAt: at, ReceivedAt: at}
			}
		}
	}
	raw, err := json.Marshal(statement)
	if err != nil {
		return account.ReviewInput{}, nil, err
	}
	digest := forward.SourceDigest(raw)
	if bench != nil {
		bench.SourceSHA256 = digest
	}
	in := account.ReviewInput{DeclarationID: TrialReviewDeclarationID(sleeve), At: at, Benchmark: bench,
		Mark: account.ReviewMark{Prices: marks, SourceSHA256: digest, EvidenceClass: "prospective_market_unqualified", ObservedAt: observed, ReceivedAt: at}}
	return in, raw, nil
}

// LastReview is the sleeve's latest strategy review in the book, or nil.
func LastReview(state account.CappedState, sleeve string) *account.StrategyReview {
	var out *account.StrategyReview
	for _, e := range state.Events {
		if e.Kind == "strategy_review" && e.Review != nil && e.Review.SleeveID == sleeve {
			out = e.Review
		}
	}
	return out
}

// SizedQualified reports whether the book's latest strategy plan sized the
// sleeve as qualified. A review without that budget would freeze the
// sleeve's dollar ceiling at nothing (account.BuildStrategyReview), so a
// promoted sleeve's first review waits for its first qualified cycle.
func SizedQualified(state account.CappedState, sleeve string) bool {
	for i := len(state.Events) - 1; i >= 0; i-- {
		e := state.Events[i]
		if e.Incubation == nil || !account.IsStrategyPlan(e) {
			continue
		}
		for _, s := range e.Incubation.Rebalance.Sleeves {
			if s.ID == sleeve {
				return s.Stage == "qualified"
			}
		}
		return false
	}
	return false
}

// ReviewDeclared reports whether the sleeve's review comparison is frozen.
func ReviewDeclared(state account.CappedState, sleeve string) bool {
	for _, e := range state.Events {
		if e.ReviewDeclaration != nil && e.ReviewDeclaration.SleeveID == sleeve {
			return true
		}
	}
	return false
}

// TrialStanding is a trial sleeve's concluded assessment and its promotion,
// read from the trial book, where the assessment is the sleeve's
// qualification event. A pass is forward evidence on paper, not proof of
// profit.
type TrialStanding struct {
	NetReturn       string    `json:"net_return,omitempty"`
	BenchmarkReturn string    `json:"benchmark_return,omitempty"`
	Status          string    `json:"status"`
	Reason          string    `json:"reason"`
	At              time.Time `json:"at"`
	AlphaT          string    `json:"alpha_t,omitempty"`
	CriticalT       string    `json:"critical_t,omitempty"`
	ProgrammeTotal  int       `json:"programme_total"`
	// Promotion is "promoted" while a pass stands, "demoted" or "retired"
	// once a review withdrew it, and empty for a trial that did not pass.
	Promotion string `json:"promotion,omitempty"`
	// Review is the sleeve's latest daily review: its action and reasons.
	Review     string    `json:"review,omitempty"`
	ReviewedAt time.Time `json:"reviewed_at,omitzero"`
}

// TrialStandings returns the standing of every sleeve in the book whose
// forward-only assessment concluded.
func TrialStandings(state account.CappedState) map[string]TrialStanding {
	out := map[string]TrialStanding{}
	for _, e := range state.Events {
		q := e.Qualification
		if e.Kind != "qualification" || q == nil || q.Policy != forward.AssessmentPolicyForwardOnly {
			continue
		}
		out[q.SleeveID] = TrialStanding{NetReturn: q.NetReturn, BenchmarkReturn: q.BenchmarkReturn, Status: q.Status, Reason: q.Reason, At: q.At, AlphaT: q.AlphaT, CriticalT: q.CriticalT, ProgrammeTotal: q.ProgrammeTotal}
	}
	for sleeve, v := range out {
		if r := LastReview(state, sleeve); r != nil {
			v.Review, v.ReviewedAt = r.Action+": "+strings.Join(r.Reasons, ", "), r.Input.At
		}
		if v.Status == "passed" {
			switch v.Promotion = "promoted"; {
			case account.Qualification(state, sleeve) != nil:
			case lastWithdrawal(state, sleeve) == "retire":
				v.Promotion = "retired"
			default:
				v.Promotion = "demoted"
			}
		}
		out[sleeve] = v
	}
	return out
}

// lastWithdrawal is the action of the sleeve's latest review that demoted or
// retired it.
func lastWithdrawal(state account.CappedState, sleeve string) string {
	out := ""
	for _, e := range state.Events {
		if e.Review != nil && e.Review.SleeveID == sleeve && (e.Review.Action == "demote" || e.Review.Action == "retire") {
			out = e.Review.Action
		}
	}
	return out
}

// TrialStateWith is TrialState for a trial with its standing: a promoted
// trial trades on as a qualified sleeve.
func TrialStateWith(t forwardtrial.Trial, r account.SleeveRecord, s TrialStanding, at time.Time) string {
	if s.Promotion == "promoted" {
		return "qualified"
	}
	return TrialState(t, r, at)
}
