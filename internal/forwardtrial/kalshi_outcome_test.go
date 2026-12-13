package forwardtrial

import (
	"fmt"
	"math"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
)

// allCycleDays is every date of the trial's window, as if no cycle was missed.
func allCycleDays(t KalshiTrial) []string {
	var out []string
	for d := t.WindowStart.AddDate(0, 0, -1); d.Before(t.WindowEnd.AddDate(0, 0, 1)); d = d.AddDate(0, 0, 1) {
		out = append(out, d.Format(time.DateOnly))
	}
	return out
}

// eventReturns makes n settled events: each risks $10 and returns the net
// result of the pattern, in turn.
func eventReturns(t KalshiTrial, n int, nets ...int64) []KalshiEventReturn {
	out := make([]KalshiEventReturn, n)
	for i := range out {
		net := nets[i%len(nets)]
		out[i] = KalshiEventReturn{Event: fmt.Sprintf("KXHIGHNY-%03d", i), SettledAt: t.WindowStart.Add(time.Duration(i+1) * time.Hour), Markets: 1, Fills: 1,
			NetMicros: net, FeeMicros: 10_000, AtRiskMicros: 10_000_000, Return: float64(net) / 10_000_000}
	}
	return out
}

func TestKalshiCycledSessionsCountsTheWindow(t *testing.T) {
	trial := validKalshiTrial()
	window, cycled := KalshiCycledSessions(trial, allCycleDays(trial))
	if window != KalshiWindowSessions || cycled != KalshiWindowSessions {
		t.Fatal(window, cycled)
	}
	// Missing a weekend day costs nothing; missing a session does.
	var days []string
	missed := 0
	for _, d := range allCycleDays(trial) {
		day, _ := time.Parse(time.DateOnly, d)
		if missed < 3 && day.After(trial.WindowStart) && exchangecalendar.Session(day) {
			missed++
			continue
		}
		days = append(days, d)
	}
	if _, cycled = KalshiCycledSessions(trial, days); cycled != KalshiWindowSessions-3 {
		t.Fatal(cycled)
	}
}

func TestAssessKalshiTrialRules(t *testing.T) {
	trial := validKalshiTrial()
	at := trial.OutcomeDeadline
	days := allCycleDays(trial)
	programme := []string{trial.ID, "ft-0000000000000001"}
	good := eventReturns(trial, 80, 3_000_000, 2_000_000, -1_000_000)
	// $350 lost on a $1,000 budget before 90 winning events.
	deep := eventReturns(trial, 35, -10_000_000)
	for _, e := range eventReturns(trial, 90, 9_000_000, 8_000_000) {
		e.Event, e.SettledAt = "W"+e.Event, e.SettledAt.Add(100*time.Hour)
		deep = append(deep, e)
	}

	o, err := AssessKalshiTrial(trial, good, 2, KalshiBrier{}, programme, days, true, at)
	if err != nil || o.Status != KalshiStatusPassed || o.Reason != KalshiReasonPassed {
		t.Fatal(o, err)
	}
	a := o.Assessment
	if a.Events != 80 || a.UnsettledEvents != 2 || a.ProgrammeTotal != 2 || a.Level != KalshiLevel/2 || a.CriticalT != forward.CriticalTAt(KalshiLevel, 2) || !(a.T > a.CriticalT) || a.MaximumDrawdown <= 0 {
		t.Fatal(a)
	}

	cases := []struct {
		name, status, reason string
		events               []KalshiEventReturn
		days                 []string
		open                 bool
	}{
		{"too few events", KalshiStatusFailed, KalshiReasonTooFew, good[:59], days, true},
		{"no events", KalshiStatusFailed, KalshiReasonTooFew, nil, days, true},
		{"losing mean", KalshiStatusFailed, KalshiReasonMeanNotPositive, eventReturns(trial, 80, 1_000_000, -2_000_000), days, true},
		{"weak t", KalshiStatusFailed, KalshiReasonBelowCritical, eventReturns(trial, 60, 5_000_000, -4_900_000), days, true},
		{"deep drawdown", KalshiStatusFailed, KalshiReasonDrawdown, deep, days, true},
		{"missed cycles", KalshiStatusAbortedOperation, KalshiReasonMissedCycles, good, days[:len(days)/2], true},
		{"no sleeve", KalshiStatusAbortedOperation, KalshiReasonNoSleeve, nil, days, false},
	}
	for _, c := range cases {
		o, err := AssessKalshiTrial(trial, c.events, 0, KalshiBrier{}, programme, c.days, c.open, at)
		if err != nil || o.Status != c.status || o.Reason != c.reason {
			t.Fatal(c.name, o.Status, o.Reason, o.Assessment.T, o.Assessment.MaximumDrawdown, err)
		}
	}
}

func TestAssessKalshiTrialNeedsItsOwnTrialInK(t *testing.T) {
	trial := validKalshiTrial()
	if _, err := AssessKalshiTrial(trial, nil, 0, KalshiBrier{}, []string{"ft-0000000000000001"}, nil, true, trial.OutcomeDeadline); err == nil {
		t.Fatal("a programme without the trial was accepted")
	}
}

func TestReviewKalshiSleeve(t *testing.T) {
	trial := validKalshiTrial()
	capital := int64(2000 * 1_000_000)
	at := time.Date(2027, 7, 1, 14, 0, 0, 0, time.UTC)
	review := func(prev *KalshiReview, events []KalshiEventReturn) KalshiReview {
		t.Helper()
		r, err := ReviewKalshiSleeve("kalshi", "promoted-0123456789abcdef", trial.ID, capital, events, prev, "2027-07-01", at)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	loss := func(dollars int64) []KalshiEventReturn {
		return []KalshiEventReturn{{Event: "E", SettledAt: at, NetMicros: -dollars * 1_000_000, AtRiskMicros: dollars * 1_000_000, Return: -1}}
	}
	if r := review(nil, nil); r.Action != KalshiReviewHold || r.Scale != 1 {
		t.Fatal(r)
	}
	if r := review(nil, loss(300)); r.Action != KalshiReviewCut || r.Scale != .5 {
		t.Fatal(r)
	}
	if r := review(nil, loss(450)); r.Action != KalshiReviewDemote || r.Scale != 0 {
		t.Fatal(r)
	}
	if r := review(nil, loss(600)); r.Action != KalshiReviewRetire || r.Scale != 0 {
		t.Fatal(r)
	}
	if r := review(nil, eventReturns(trial, 25, 100_000, -200_000)); r.Action != KalshiReviewDemote || r.Reasons[0] != "negative_mean_since_promotion" {
		t.Fatal(r)
	}
	cut := review(nil, loss(300))
	if r := review(&cut, nil); r.Action != KalshiReviewHold || r.Scale != .5 {
		t.Fatal("a cut was undone", r)
	}
	retired := review(nil, loss(600))
	if r := review(&retired, nil); r.Action != KalshiReviewRetire {
		t.Fatal("a retirement was undone", r)
	}
	demoted := review(nil, loss(450))
	if r := review(&demoted, nil); r.Action != KalshiReviewDemote {
		t.Fatal("a demotion was undone", r)
	}
}

func TestKalshiStandings(t *testing.T) {
	trial := validKalshiTrial()
	o, err := AssessKalshiTrial(trial, eventReturns(trial, 80, 3_000_000, 2_000_000, -1_000_000), 0, KalshiBrier{}, []string{trial.ID}, allCycleDays(trial), true, trial.OutcomeDeadline)
	if err != nil {
		t.Fatal(err)
	}
	sleeve := KalshiPromotedSleeveID(trial.RecipeIdentity)
	none := func(string, string) bool { return false }
	if s := KalshiStandings([]KalshiTrial{trial}, nil, nil, none); len(s) != 0 {
		t.Fatal("an open trial has a standing", s)
	}
	if s := KalshiStandings([]KalshiTrial{trial}, []KalshiOutcome{o}, nil, none)[trial.ID]; s.Promotion != "waiting" || s.PromotedSleeve != sleeve {
		t.Fatal(s)
	}
	open := func(book, id string) bool { return book == trial.BookID && id == sleeve }
	if s := KalshiStandings([]KalshiTrial{trial}, []KalshiOutcome{o}, nil, open)[trial.ID]; s.Promotion != "promoted" {
		t.Fatal(s)
	}
	reviews := []KalshiReview{{BookID: trial.BookID, SleeveID: sleeve, Day: "2027-07-02", Action: KalshiReviewRetire}, {BookID: trial.BookID, SleeveID: sleeve, Day: "2027-07-01", Action: KalshiReviewHold}}
	if s := KalshiStandings([]KalshiTrial{trial}, []KalshiOutcome{o}, reviews, open)[trial.ID]; s.Promotion != "retired" || s.Review.Day != "2027-07-02" {
		t.Fatal(s)
	}
}

func TestMeanSDT(t *testing.T) {
	mean, sd, tt := meanSDT([]float64{1, 2, 3})
	if mean != 2 || sd != 1 || math.Abs(tt-2*math.Sqrt(3)) > 1e-12 {
		t.Fatal(mean, sd, tt)
	}
	if _, _, tt = meanSDT([]float64{1, 1}); tt != 0 {
		t.Fatal("no spread gave a t", tt)
	}
}
