package cli

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

// kalshiTrialState is where a Kalshi trial is in its life: running until its
// window ends, closing while its markets settle, then finished, or
// qualified while its promotion stands. The web app's kalshiTrialState
// (web/src/sections/forwardTrials.ts) copies it.
func kalshiTrialState(t forwardtrial.KalshiTrial, s forwardtrial.KalshiStanding, now time.Time) string {
	switch {
	case s.Promotion == "promoted":
		return "qualified"
	case now.Before(t.WindowStart):
		return "waiting"
	case now.Before(t.WindowEnd):
		return "running"
	case s.Outcome == nil:
		return "closing"
	}
	return "finished"
}

// kalshiTrialRows lists the Kalshi trials, newest declaration first, after
// the stock trials in Forward trials. The web app's kalshiTrialRows copies
// it, and TestWebForwardTrialsFixture keeps the two the same.
func kalshiTrialRows(r service.ForwardTrialListing, now time.Time) []tuiRow {
	trials := slices.Clone(r.KalshiTrials)
	slices.SortFunc(trials, func(a, b forwardtrial.KalshiTrial) int { return b.DeclaredAt.Compare(a.DeclaredAt) })
	var rows []tuiRow
	for _, t := range trials {
		standing := r.KalshiStandings[t.ID]
		state := kalshiTrialState(t, standing, now)
		detail := func(width int) []string {
			out := []string{titleLine(plainText(t.RecipeLabel) + " on Kalshi"), paint(trialStateCell(state).tone, state)}
			out = append(out, factLines([][2]string{
				{"Venue", "Kalshi"}, {"Series", strings.Join(t.Series, ", ")}, {"Paper book", plainText(t.BookID)}, {"Sleeve", plainText(t.SleeveID)},
				{"Budget", kalshiMoney(t.BudgetMicros)}, {"Policy", t.Policy + ", at least " + plural(t.MinimumEvents, "settled event")},
				{"Declared", t.DeclaredAt.Local().Format("2 Jan 2006 15:04")}, {"Ends", t.WindowEnd.Local().Format("2 Jan 2006 15:04")},
				{"Assessed after", t.OutcomeDeadline.Local().Format("2 Jan 2006 15:04")},
			}, width)...)
			if standing.Outcome != nil {
				out = append(out, headed("Assessment", factLines(kalshiStandingFacts(standing), width))...)
			}
			note := "A Kalshi trial trades paper money from its own $1,000 sleeve. Its record is evidence for its assessment, not proof that the recipe works."
			if standing.Promotion == "promoted" {
				note = "A promoted Kalshi recipe trades paper money from the qualified share, up to 20% of the Kalshi book. Its pass is forward evidence on paper, not proof that it makes money."
			}
			return append(append(out, ""), paragraph(toneDim, note, width)...)
		}
		rows = append(rows, tuiRow{key: t.ID, value: t, detail: detail,
			cells: []tuiCell{textCell(t.RecipeLabel), trialStateCell(state), textCell(strings.Join(t.Series, " ")), textCell("Kalshi"), textCell(""), timeCell(t.WindowStart)}})
	}
	return rows
}

// kalshiStandingFacts describes a Kalshi trial's assessment and what came of
// it. The web app's kalshiStandingFacts copies it.
func kalshiStandingFacts(s forwardtrial.KalshiStanding) [][2]string {
	o := s.Outcome
	a := o.Assessment
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }
	pct := func(v float64) string { return strconv.FormatFloat(v*100, 'f', 1, 64) + "%" }
	out := [][2]string{
		{"Result", plainText(o.Status) + " (" + plainText(o.Reason) + ")"}, {"Assessed", o.At.Local().Format("2 Jan 2006 15:04")},
		{"Events", strconv.Itoa(a.Events) + " settled with a fill, at least " + strconv.Itoa(a.MinimumEvents) + " needed; " + strconv.Itoa(a.UnsettledEvents) + " unsettled"},
		{"Mean return", pct(a.Mean) + " of what was at risk, per event"},
		{"Event t", f(a.T) + ", needed " + f(a.CriticalT) + " with " + plural(a.ProgrammeTotal, "trial") + " in the programme"},
		{"Drawdown", pct(a.MaximumDrawdown) + ", at most " + pct(a.DrawdownCeiling)},
		{"Net after fees", kalshiMoney(a.NetMicros) + ", fees " + kalshiMoney(a.FeeMicros)},
		{"Cycled sessions", strconv.Itoa(a.CycledSessions) + " of " + strconv.Itoa(a.WindowSessions)},
	}
	if a.Brier.Market != nil {
		brier := "market " + f(*a.Brier.Market) + " over " + plural(a.Brier.Markets, "market")
		if a.Brier.Forecast != nil && a.Brier.MarketOnForecast != nil {
			brier += "; forecast " + f(*a.Brier.Forecast) + " against the market's " + f(*a.Brier.MarketOnForecast) + " over " + plural(a.Brier.ForecastMarkets, "market")
		}
		out = append(out, [2]string{"Brier (diagnostic)", brier})
	}
	promotion := "not promoted"
	switch s.Promotion {
	case "promoted":
		promotion = "promoted to " + plainText(s.PromotedSleeve) + " in the qualified share"
	case "waiting":
		promotion = "passed; " + plainText(s.PromotedSleeve) + " waits for $1,000 unallocated in the book"
	case "demoted", "retired":
		promotion = s.Promotion + " by a daily review"
	}
	out = append(out, [2]string{"Promotion", promotion})
	if r := s.Review; r != nil {
		out = append(out, [2]string{"Last review", plainText(r.Action) + ": " + plainText(strings.Join(r.Reasons, ", ")) + ", " + r.Day})
	}
	return out
}
