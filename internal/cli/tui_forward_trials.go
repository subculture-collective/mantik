package cli

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/account"
	"git.subcult.tv/subculture-collective/mantik/internal/forward"
	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

func (e *tuiEnv) forwardTrials(ctx context.Context) (service.ForwardTrialListing, error) {
	return tuiGet[service.ForwardTrialListing](ctx, e, "/v1/forward-trials", tuiSlower)
}

// trialStateCell colours a trial's state.
func trialStateCell(state string) tuiCell {
	switch state {
	case "running", "qualified":
		return toneCell(state, toneGood)
	case "closing":
		return toneCell(state, toneWarn)
	case "finished", "waiting":
		return toneCell(state, toneDim)
	}
	return toneCell(state, toneBad)
}

func holdingsText(h map[string]string) string {
	if len(h) == 0 {
		return "nothing"
	}
	var parts []string
	for _, s := range sortedKeys(h) {
		parts = append(parts, trimDecimal(h[s])+" "+s)
	}
	return strings.Join(parts, ", ")
}

func scoreText(v *float64) string {
	if v == nil {
		return "no score"
	}
	return strconv.FormatFloat(*v, 'f', 3, 64)
}

// trialTargetText says what the sleeve's last cycle aimed for.
func trialTargetText(r account.SleeveRecord) string {
	switch t := r.Target; {
	case t == nil:
		return "no cycle yet"
	case t.HoldExposure:
		return "keep what it holds"
	case len(t.Targets) == 0 && !t.KeepPositions:
		return "hold nothing"
	default:
		var parts []string
		for _, w := range t.Targets {
			parts = append(parts, w.Asset+" "+trimDecimal(w.Weight))
		}
		if t.KeepPositions {
			parts = append(parts, "keep other positions")
		}
		return strings.Join(parts, ", ")
	}
}

func loadForwardTrials(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	r, err := e.forwardTrials(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	return forwardTrialsPane(e, r, time.Now()), nil
}

// forwardTrialsPane lists the stock trials, newest admission first, then
// the Kalshi trials (kalshiTrialRows). e is used only
// when a row's next-cycle detail loads. The web app's Trading › Forward trials
// (web/src/sections/forwardTrials.ts) copies it; TestWebForwardTrialsFixture
// keeps the two the same.
func forwardTrialsPane(e *tuiEnv, r service.ForwardTrialListing, now time.Time) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Trial"}, {title: "State", width: 9}, {title: "Stocks", width: 18}, {title: "Holds", width: 20, optional: true}, {title: "Cycles", width: 7, right: true}, {title: "Opens", width: 12, optional: true}},
		empty: "No forward trial is admitted. Admission takes history-check leads onto a trial book; see docs/reference/forward-trials.md."}
	trials := slices.Clone(r.Trials)
	slices.SortFunc(trials, func(a, b forwardtrial.Trial) int { return b.AdmittedAt.Compare(a.AdmittedAt) })
	for _, t := range trials {
		book := r.Books[t.BookID]
		rec := book.Sleeves[t.SleeveID]
		standing, concluded := book.Standings[t.SleeveID]
		state := service.TrialStateWith(t, rec, standing, now)
		if book.Unavailable != "" {
			state = "unknown"
		}
		base := func(width int) []string {
			out := []string{titleLine(plainText(t.Name) + " on " + strings.Join(t.Symbols, ", ")), paint(trialStateCell(state).tone, state)}
			out = append(out, factLines([][2]string{
				{"Theory", plainText(t.SetID) + " #" + strconv.Itoa(t.Number) + ", proposed from " + plainText(t.Symbol)}, {"History score", scoreText(t.Score)},
				{"Trial book", plainText(t.BookID)}, {"Sleeve", plainText(t.SleeveID)}, {"Strategy", plainText(t.StrategyID)},
				{"Admitted", t.AdmittedAt.Local().Format("2 Jan 2006 15:04")}, {"Opens", t.WindowStart.Local().Format("2 Jan 2006 15:04")},
				{"Ends", t.WindowEnd.Local().Format("2 Jan 2006 15:04")}, {"All sold by", t.OutcomeDeadline.Local().Format("2 Jan 2006 15:04")},
			}, width)...)
			record := [][2]string{{"Holds", holdingsText(rec.Holdings)}, {"Last target", trialTargetText(rec)}, {"Cycles", strconv.Itoa(rec.Cycles)}, {"Orders", fmt.Sprintf("%d, %d still open, %s", rec.Orders, rec.OpenOrders, plural(rec.Fills, "fill"))}}
			for _, d := range r.Decisions {
				if d.TrialID == t.ID && d.StrategyID == t.StrategyID && d.Reason != "" {
					record = append(record, [2]string{"Admission", plainText(d.Reason)})
					break
				}
			}
			if rec.Allocation != nil {
				if rec.Allocation.Reason != "" {
					record = append(record, [2]string{"Sizing reason", plainText(rec.Allocation.Reason)})
				}
				record = append(record, [2]string{"Budget", usd(rec.Allocation.Budget) + " (" + plainText(rec.Allocation.Status) + ")"})
			}
			if !rec.LastCycle.IsZero() {
				record = append(record, [2]string{"First cycle", rec.FirstCycle.Local().Format("2 Jan 2006 15:04")}, [2]string{"Last cycle", rec.LastCycle.Local().Format("2 Jan 2006 15:04")})
			}
			if book.Unavailable != "" {
				record = [][2]string{{"Book", "unavailable (" + plainText(book.Unavailable) + ")"}}
			}
			out = append(out, headed("Forward record", factLines(record, width))...)
			if concluded {
				out = append(out, headed("Assessment", factLines(trialStandingFacts(standing), width))...)
			}
			out = append(out, headed("Records", factLines([][2]string{{"Gate", plainText(t.GateID)}, {"Window", plainText(t.DeclarationID)}, {"Assessment plan", plainText(t.PlanID)}, {"Admission run", plainText(t.RunID)}}, width))...)
			if book.Unavailable == "" {
				out = append(out, headed("Paper execution", factLines(trialExecutionFacts(rec.Attribution, standing), width))...)
			}
			note := "A trial trades paper money with at most 1% of the trial account. Its record is evidence for a later assessment, not proof that the rule works."
			if standing.Promotion == "promoted" {
				note = "A promoted trial trades paper money from the qualified share, up to 20% of the trial account. Its pass is forward evidence on paper, not proof that the rule makes money."
			}
			return append(append(out, ""), paragraph(toneDim, note, width)...)
		}
		pane.rows = append(pane.rows, tuiRow{key: t.ID, value: t, detail: base,
			cells: []tuiCell{textCell(t.Name), trialStateCell(state), textCell(strings.Join(t.Symbols, " ")), textCell(holdingsText(rec.Holdings)), numCell(strconv.Itoa(rec.Cycles), float64(rec.Cycles)), timeCell(t.WindowStart)},
			load: func() (func(int) []string, error) {
				v, err := tuiGet[forward.Eligibility](e.ctx, e, "/v1/forward-declarations/"+t.DeclarationID+"/eligibility", tuiSlower)
				if err != nil {
					return nil, err
				}
				return func(width int) []string {
					return append(headed("Next cycle", factLines(trialNextCycle(standing, v), width)), append([]string{""}, base(width)...)...)
				}, nil
			}})
	}
	pane.rows = append(pane.rows, kalshiTrialRows(r, now)...)
	return pane
}

// trialNextCycle says what a trial's next cycle does, from its standing and
// what its window's declaration allows now. The web app's trialNextCycle
// (web/src/sections/forwardTrials.ts) copies it, and
// TestWebForwardTrialsFixture keeps the two the same.
func trialNextCycle(standing service.TrialStanding, v forward.Eligibility) [][2]string {
	next := "may buy or sell toward its rule"
	switch {
	case standing.Promotion == "promoted":
		next = "trades toward its rule as a qualified sleeve, sized from the qualified share"
	case standing.Promotion != "":
		next = "sells everything it holds; a review withdrew its promotion"
	case v.ExitDue || v.HoldExpired:
		next = "sells everything it holds"
	case !v.EntryEligible && v.OutcomeOpen:
		next = "buys nothing new; keeps what it holds until its exit"
	case !v.EntryEligible:
		next = "takes no part"
	}
	return [][2]string{{"Plan", next}, {"When", "the trial collector's next weekday run, 20 minutes after the open"}}
}

// trialStandingFacts describes a trial's concluded assessment and what came
// of it.
func trialStandingFacts(s service.TrialStanding) [][2]string {
	out := [][2]string{{"Result", plainText(s.Status) + " (" + plainText(s.Reason) + ")"}, {"Assessed", s.At.Local().Format("2 Jan 2006 15:04")}}
	if s.AlphaT != "" && s.CriticalT != "" {
		out = append(out, [2]string{"Forward t", plainText(s.AlphaT) + ", needed " + plainText(s.CriticalT) + " with " + plural(s.ProgrammeTotal, "trial") + " in the programme"})
	}
	promotion := "not promoted"
	switch s.Promotion {
	case "promoted":
		promotion = "promoted to a qualified sleeve on the trial book"
	case "demoted", "retired":
		promotion = s.Promotion + " by a daily review"
	}
	out = append(out, [2]string{"Promotion", promotion})
	if s.Review != "" {
		out = append(out, [2]string{"Last review", plainText(s.Review) + ", " + s.ReviewedAt.Local().Format("2 Jan 2006 15:04")})
	}
	return out
}

func loadTrialAdmissions(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	r, err := e.forwardTrials(ctx)
	if err != nil {
		return tuiPane{}, err
	}
	return trialAdmissionsPane(r), nil
}

// trialAdmissionsPane lists each admission run. The web app's Trading › Trial
// admissions (web/src/sections/forwardTrials.ts) copies it.
func trialAdmissionsPane(r service.ForwardTrialListing) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Run", width: 13}, {title: "Book", width: 16, optional: true}, {title: "Admitted", width: 9, right: true}, {title: "Skipped", width: 8, right: true}, {title: "Running", width: 8, right: true}, {title: "Stocks", width: 7, right: true}},
		empty: "Admission has not run. It runs once a weekday before the trial collector."}
	for _, run := range r.Runs {
		admitted, skipped := 0, 0
		for _, d := range run.Decisions {
			if d.Status == forwardtrial.Admitted {
				admitted++
			} else {
				skipped++
			}
		}
		pane.rows = append(pane.rows, tuiRow{key: run.ID, value: run, detail: func(width int) []string {
			out := []string{titleLine("Admission run " + plainText(run.ID))}
			out = append(out, factLines([][2]string{{"Book", plainText(run.BookID)}, {"Ran", run.At.Local().Format("2 Jan 2006 15:04")}, {"Windows open", run.WindowStart.Local().Format("2 Jan 2006 15:04")},
				{"Leads waiting", strconv.Itoa(run.Leads)}, {"Trials running after", strconv.Itoa(run.Running)}, {"Book's stocks", strings.Join(run.Symbols, " ")}}, width)...)
			var lines []string
			for _, d := range run.Decisions {
				score := ""
				if d.Score != nil {
					score = " (score " + scoreText(d.Score) + ")"
				}
				lines = append(lines, wrapText(fmt.Sprintf("%s %s #%d on %s%s: %s", d.Status, plainText(d.SetID), d.Number, strings.Join(d.Symbols, ", "), score, plainText(d.Reason)), width)...)
			}
			if len(lines) == 0 {
				lines = []string{"No new decision: every lead's last recorded decision still stands."}
			}
			return append(out, headed("Decisions", lines)...)
		}, cells: []tuiCell{timeCell(run.At), textCell(run.BookID), numCell(strconv.Itoa(admitted), float64(admitted)), numCell(strconv.Itoa(skipped), float64(skipped)), numCell(strconv.Itoa(run.Running), float64(run.Running)), numCell(strconv.Itoa(len(run.Symbols)), float64(len(run.Symbols)))}})
	}
	return pane
}

func trialExecutionFacts(a *account.SleeveAttribution, s service.TrialStanding) [][2]string {
	comparison := "unavailable without assessed returns"
	if s.NetReturn != "" && s.BenchmarkReturn != "" {
		comparison = fmt.Sprintf("net %s vs exposure-matched SPY %s (fractions)", trimDecimal(s.NetReturn), trimDecimal(s.BenchmarkReturn))
	}
	facts := [][2]string{{"Trial window", comparison}}
	if a == nil {
		return append(facts, [2]string{"Execution", "no order detail recorded"})
	}
	facts = append(facts, [2]string{"Fill fees", usd(a.Fees)}, [2]string{"Realized", usd(a.Realized)}, [2]string{"Unrealized", usd(a.Unrealized)})
	if a.Gap != "" {
		facts = append(facts, [2]string{"P&L gap", plainText(a.Gap)})
	}
	if len(a.Marks) > 0 {
		facts = append(facts, [2]string{"Marks", holdingsText(a.Marks) + " USD at " + a.MarkedAt.Format(time.RFC3339)})
	}
	facts = append(facts, [2]string{"Decision", "Recorded target only. No narrative reason retained."})
	for i := len(a.Orders) - 1; i >= 0; i-- {
		row := a.Orders[i]
		o := row.Order
		target := "unavailable"
		if row.Target != nil {
			target = trialTargetText(account.SleeveRecord{Target: row.Target})
		}
		facts = append(facts, [2]string{"Order", plainText(o.ID) + " at " + o.At.Format(time.RFC3339)}, [2]string{"Strategy", plainText(o.StrategyID)}, [2]string{"Allocation", plainText(o.AllocationID)}, [2]string{"Target", plainText(target)}, [2]string{"Terms", fmt.Sprintf("%s %s %s at limit %s USD, fee reserve %s USD", o.Side, trimDecimal(o.Quantity), o.Symbol, o.Limit, o.Fee)}, [2]string{"Filled", row.Filled + " (" + row.Status + ")"})
		for _, f := range row.Fills {
			facts = append(facts, [2]string{"Fill", fmt.Sprintf("%s at %s USD, fee %s USD, %s (%s)", f.Quantity, f.Price, f.Fee, f.At.Format(time.RFC3339), plainText(f.ID))})
		}
	}
	return facts
}
