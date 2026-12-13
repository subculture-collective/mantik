package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// The Kalshi tab shows the collected markets, the weather forecasts and how
// they scored, the paper book by sleeve and the arbitrage log. Kalshi paper
// money is its own: nothing here is added to the portfolio or compared with
// SPY, and a rehearsal sleeve earns no credit.

// kalshiNote ends every Kalshi head: what these numbers are not.
const kalshiNote = "Paper money in a separate book. It is not in the portfolio totals or the SPY comparison, and nothing here reaches Kalshi."

// kalshiMoney writes microdollars as dollars, with at least two decimals.
func kalshiMoney(micros int64) string {
	sign := ""
	if micros < 0 {
		sign, micros = "-", -micros
	}
	s := fmt.Sprintf("%d.%06d", micros/1000000, micros%1000000)
	s = strings.TrimRight(s, "0")
	if i := strings.IndexByte(s, '.'); len(s)-i-1 < 2 {
		s += strings.Repeat("0", 2-(len(s)-i-1))
	}
	return sign + "$" + s
}

func kalshiTimeCell(s string) tuiCell {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return timeCell(t)
	}
	return textCell(s)
}

func kalshiUnavailable(err error, empty string) (tuiPane, bool) {
	if isStatus(err, 404) {
		return tuiPane{columns: []tuiColumn{{title: "Record"}}, empty: empty}, true
	}
	return tuiPane{}, false
}

// loadKalshiMarkets lists the newest stored record of each market.
func loadKalshiMarkets(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	r, err := tuiGet[service.KalshiMarkets](ctx, e, "/v1/kalshi/markets?limit=5000", tuiSlower)
	if err != nil {
		if p, ok := kalshiUnavailable(err, "The service has no Kalshi markets route."); ok {
			return p, nil
		}
		return tuiPane{}, err
	}
	return kalshiMarketsPane(r), nil
}

func kalshiMarketsPane(r service.KalshiMarkets) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Market"}, {title: "Status", width: 9}, {title: "Closes", width: 13}, {title: "Event", width: 24, optional: true}, {title: "Title", optional: true}},
		empty: "No Kalshi market is collected. Run the service with --kalshi-collect."}
	pane.head = func(width int) []string {
		text := plural(r.Total, "market") + " collected, each as last seen."
		if r.Total > len(r.Markets) {
			text += fmt.Sprintf(" The first %d are listed, newest first.", len(r.Markets))
		}
		return paragraph(toneDim, text, width)
	}
	for _, m := range r.Markets {
		pane.rows = append(pane.rows, tuiRow{key: m.Ticker, cells: []tuiCell{textCell(m.Ticker), textCell(m.Status), kalshiTimeCell(m.CloseTime), textCell(m.EventTicker), textCell(m.Title)},
			detail: func(width int) []string {
				return append([]string{titleLine(plainText(m.Title)), ""}, factLines([][2]string{{"Market", m.Ticker}, {"Series", m.SeriesTicker}, {"Event", m.EventTicker}, {"Status", m.Status},
					{"Closes", m.CloseTime}, {"Expires", m.ExpirationTime}, {"Resolves from", m.ResolutionSource}, {"Last seen", m.ObservedAt.Local().Format("2 Jan 2006 15:04")}, {"Record", m.SHA256}}, width)...)
			}})
	}
	return pane
}

// loadKalshiForecasts lists the weather forecasts with their scores.
func loadKalshiForecasts(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	r, err := tuiGet[service.KalshiForecasts](ctx, e, "/v1/kalshi/forecasts?limit=2000", tuiSlower)
	if err != nil {
		if p, ok := kalshiUnavailable(err, "The service has no Kalshi forecasts route."); ok {
			return p, nil
		}
		return tuiPane{}, err
	}
	return kalshiForecastsPane(r), nil
}

func kalshiForecastsPane(r service.KalshiForecasts) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Forecast", width: 13}, {title: "Market"}, {title: "Chance yes", width: 10, right: true}, {title: "Outcome", width: 9}, {title: "Brier", width: 7, right: true}, {title: "Model", width: 26, optional: true}},
		empty: "No Kalshi forecast is stored. Run the service with --kalshi-weather."}
	pane.head = func(width int) []string {
		settled := 0
		for _, f := range r.Forecasts {
			if f.Settled {
				settled++
			}
		}
		return paragraph(toneDim, fmt.Sprintf("%s stored, %d settled of the %d listed. The Brier score is the squared gap between the chance and what happened: 0 is perfect, 0.25 is a coin flip. A forecast earns no credit until the calibration holds up.", plural(r.Total, "forecast"), settled, len(r.Forecasts)), width)
	}
	for _, f := range r.Forecasts {
		outcome, brier := toneCell("pending", toneDim), numCell("—", 0)
		if f.Settled && f.Yes != nil {
			outcome = toneCell("no", toneNone)
			if *f.Yes {
				outcome = toneCell("yes", toneGood)
			}
			if f.Brier != nil {
				brier = numCell(strconv.FormatFloat(*f.Brier, 'f', 3, 64), *f.Brier)
			}
		}
		pane.rows = append(pane.rows, tuiRow{key: f.ID, cells: []tuiCell{timeCell(f.RecordedAt), textCell(f.MarketTicker), numCell(percent(f.Probability*100), f.Probability), outcome, brier, textCell(f.ModelVersion)},
			detail: func(width int) []string {
				facts := [][2]string{{"Market", f.MarketTicker}, {"Model", f.ModelVersion}, {"Chance yes", percent(f.Probability * 100)}, {"Forecast for", f.AsOf.Local().Format("2 Jan 2006 15:04")},
					{"Market closes", f.CloseTime.Local().Format("2 Jan 2006 15:04")}, {"Stored", f.RecordedAt.Local().Format("2 Jan 2006 15:04")}, {"Record", f.ID}}
				if f.Settled && f.Yes != nil {
					facts = append(facts, [2]string{"Outcome", map[bool]string{true: "yes", false: "no"}[*f.Yes]})
					if f.Brier != nil {
						facts = append(facts, [2]string{"Brier score", strconv.FormatFloat(*f.Brier, 'f', 4, 64)})
					}
				} else {
					facts = append(facts, [2]string{"Outcome", "not settled yet"})
				}
				return factLines(facts, width)
			}})
	}
	return pane
}

// loadKalshiCalibration shows each model version's calibration report.
func loadKalshiCalibration(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	versions := []struct{ version, path string }{
		{kalshi.WeatherModelVersion, "/v1/kalshi/calibration"},
		{kalshi.WeatherModelVersionV2, "/v1/kalshi/calibration/daily-high-normal-v2"},
	}
	reports := make([]*kalshi.WeatherCalibration, len(versions))
	var first error
	for i, v := range versions {
		r, err := tuiGet[kalshi.WeatherCalibration](ctx, e, v.path, tuiSlower)
		if err != nil {
			if first == nil && !isStatus(err, 404) {
				first = err
			}
			continue
		}
		reports[i] = &r
	}
	if first != nil && reports[0] == nil && reports[1] == nil {
		return tuiPane{}, first
	}
	return tuiPane{page: func(width int) []string { return kalshiCalibrationLines(versions[0].version, reports, width) }}, nil
}

func kalshiCalibrationLines(first string, reports []*kalshi.WeatherCalibration, width int) []string {
	out := []string{titleLine("Weather model calibration")}
	out = append(out, paragraph(toneDim, "Each report scores a model version on its earliest stored forecast per market, once Kalshi settled it. Versions are never pooled. "+kalshiNote, width)...)
	any := false
	for _, r := range reports {
		if r == nil {
			continue
		}
		any = true
		brier := "no settled forecast yet"
		if r.BrierScore != nil {
			brier = strconv.FormatFloat(*r.BrierScore, 'f', 4, 64)
		}
		out = append(out, headed(r.ModelVersion, factLines([][2]string{{"Forecasts", strconv.Itoa(r.Predictions)}, {"Settled", strconv.Itoa(r.Settled)}, {"Pending", strconv.Itoa(r.Pending)},
			{"Brier score", brier}, {"As of", r.AsOf.Local().Format("2 Jan 2006 15:04")}}, width))...)
		for _, b := range r.Buckets {
			if b.Count == 0 {
				continue
			}
			text := fmt.Sprintf("%3.0f%% to %3.0f%%  %s", b.Lower*100, b.Upper*100, plural(b.Count, "forecast"))
			if b.MeanProbability != nil && b.ObservedFrequency != nil {
				text += fmt.Sprintf(", said %s, came true %s", percent(*b.MeanProbability*100), percent(*b.ObservedFrequency*100))
			}
			out = append(out, text)
		}
	}
	if !any {
		out = append(out, "", "The service has no calibration route. "+first)
	}
	return out
}

// loadKalshiBook shows the paper book by sleeve.
func loadKalshiBook(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	v, err := tuiGet[service.KalshiBookView](ctx, e, "/v1/kalshi/book", tuiFresh)
	if err != nil {
		if p, ok := kalshiUnavailable(err, "No Kalshi paper book is set up. Create one with mantik kalshi-book, then run the service with --kalshi-cycle --kalshi-cycle-book <book>."); ok {
			return p, nil
		}
		return tuiPane{}, err
	}
	return kalshiBookPane(v), nil
}

func kalshiBookPane(v service.KalshiBookView) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Sleeve"}, {title: "Label", width: 10}, {title: "Capital", width: 11, right: true}, {title: "Cash", width: 11, right: true}, {title: "Held", width: 5, right: true},
		{title: "Intents", width: 8, right: true}, {title: "Fills", width: 6, right: true}, {title: "Settled", width: 8, right: true}, {title: "Recipe", width: 14, optional: true}},
		empty: "The book has no sleeve. Open one with mantik kalshi-book --action add-rehearsal."}
	pane.head = func(width int) []string {
		state, t := "running", toneGood
		if v.Paused {
			state, t = "paused: no new orders or quotes", toneWarn
		}
		out := []string{titleLine("Kalshi paper book "+plainText(v.BookID)) + "  " + paint(t, state)}
		out = append(out, factLines([][2]string{{"Paper balance", kalshiMoney(v.InitialMicros)}, {"Not given to a sleeve", kalshiMoney(v.UnallocatedMicros)}, {"Changes recorded", strconv.FormatInt(v.Version, 10)}}, width)...)
		return append(out, paragraph(toneDim, kalshiNote+" p pauses the book, u resumes it.", width)...)
	}
	for _, s := range v.Sleeves {
		pane.rows = append(pane.rows, tuiRow{key: s.ID, cells: []tuiCell{textCell(s.ID), kalshiLabelCell(s), textCell(kalshiMoney(s.CapitalMicros)), textCell(kalshiMoney(s.CashMicros)),
			numCell(strconv.Itoa(len(s.Positions)), float64(len(s.Positions))), numCell(strconv.Itoa(len(s.Intents)), float64(len(s.Intents))), numCell(strconv.Itoa(len(s.Fills)), float64(len(s.Fills))),
			numCell(strconv.Itoa(len(s.Settlements)), float64(len(s.Settlements))), textCell(kalshiRecipe(s.Recipe))},
			detail: func(width int) []string { return kalshiSleeveLines(s, width) }})
	}
	return pane
}

func kalshiLabelCell(s service.KalshiSleeveView) tuiCell {
	if s.EarnsCredit {
		return toneCell(s.Label, toneGood)
	}
	return toneCell(s.Label, toneWarn)
}

func kalshiRecipe(identity string) string {
	if identity == "" {
		return "none"
	}
	return truncateRunes(identity, 12)
}

func kalshiSleeveLines(s service.KalshiSleeveView, width int) []string {
	out := []string{titleLine("Sleeve " + plainText(s.ID)), ""}
	out = append(out, factLines([][2]string{{"Label", s.Label}, {"Credit", s.Credit}, {"Recipe", s.Recipe}, {"Capital", kalshiMoney(s.CapitalMicros)}, {"Cash", kalshiMoney(s.CashMicros)},
		{"Reserved by intents", kalshiMoney(s.ReservedMicros)}, {"Fees paid", kalshiMoney(s.FeesMicros)}, {"Paid out at settlement", kalshiMoney(s.PayoutMicros)}}, width)...)
	out = append(out, headed("Positions", nil)...)
	if len(s.Positions) == 0 {
		out = append(out, "Nothing held.")
	}
	for _, k := range sortedKeys(s.Positions) {
		out = append(out, fmt.Sprintf("%s  %s", k, plural(int(s.Positions[k]), "contract")))
	}
	out = append(out, headed("Intents", nil)...)
	if len(s.Intents) == 0 {
		out = append(out, "None resting.")
	}
	for _, q := range s.Intents {
		kind := "taker"
		if q.PostOnly {
			kind = "maker quote"
		}
		state := "ended"
		if q.Active {
			state = "resting"
		}
		out = append(out, wrapText(fmt.Sprintf("%s %s %s %s at %s on %s, %s, until %s (%s)", q.Action, plural(int(q.Contracts), "contract"), q.Side, "limit", "$"+q.Limit, q.MarketTicker, kind, q.ExpiresAt.Local().Format("2 Jan 15:04"), state), width)...)
	}
	out = append(out, headed("Fills", nil)...)
	if len(s.Fills) == 0 {
		out = append(out, "None.")
	}
	for _, f := range s.Fills {
		out = append(out, wrapText(fmt.Sprintf("%s  %s %s %s on %s at %s, fee %s", f.At.Local().Format("2 Jan 15:04"), f.Action, plural(int(f.Contracts), "contract"), f.Side, f.MarketTicker, kalshiMoney(f.PriceMicros), kalshiMoney(f.FeeMicros)), width)...)
	}
	out = append(out, headed("Settlements", nil)...)
	if len(s.Settlements) == 0 {
		out = append(out, "None.")
	}
	for _, x := range s.Settlements {
		result := "no"
		if x.Yes {
			result = "yes"
		}
		out = append(out, fmt.Sprintf("%s  %s settled %s", x.SettledAt.Local().Format("2 Jan 15:04"), x.MarketTicker, result))
	}
	return out
}

// loadKalshiOpportunities lists the arbitrage log, newest first.
func loadKalshiOpportunities(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	r, err := tuiGet[struct {
		Opportunities []storage.KalshiOpportunity `json:"opportunities"`
	}](ctx, e, "/v1/kalshi/opportunities?limit=1000", tuiSlower)
	if err != nil {
		if p, ok := kalshiUnavailable(err, "The service has no Kalshi opportunities route."); ok {
			return p, nil
		}
		return tuiPane{}, err
	}
	return kalshiOpportunitiesPane(r.Opportunities), nil
}

func kalshiOpportunitiesPane(rows []storage.KalshiOpportunity) tuiPane {
	pane := tuiPane{columns: []tuiColumn{{title: "Seen", width: 13}, {title: "Event"}, {title: "Side", width: 5}, {title: "Sets", width: 5, right: true}, {title: "Taken", width: 6, right: true}, {title: "Edge", width: 10, right: true}, {title: "Why", width: 16}},
		empty: "No arbitrage opportunity is logged. The bucket recipe logs each set seen below its payout after fees."}
	pane.head = func(width int) []string {
		return paragraph(toneDim, "Mutually exclusive events whose whole set was seen below its payout after fees, and whether the recipe bought any. "+kalshiNote, width)
	}
	for _, o := range rows {
		why := toneCell(o.Reason, toneDim)
		if o.Reason == "taken" {
			why = toneCell("taken", toneGood)
		}
		pane.rows = append(pane.rows, tuiRow{key: o.ID, cells: []tuiCell{timeCell(o.AsOf), textCell(o.EventTicker), textCell(o.Side), numCell(strconv.FormatInt(o.Sets, 10), float64(o.Sets)), numCell(strconv.FormatInt(o.TakenSets, 10), float64(o.TakenSets)),
			numCell(kalshiMoney(o.EdgeMicros), float64(o.EdgeMicros)), why},
			detail: func(width int) []string {
				out := factLines([][2]string{{"Event", o.EventTicker}, {"Side", o.Side}, {"Recipe", o.RecipeLabel}, {"Seen", o.AsOf.Local().Format("2 Jan 2006 15:04:05")}, {"Markets in the set", strconv.Itoa(o.Markets)},
					{"Sets offered", strconv.FormatInt(o.Sets, 10)}, {"Sets taken", strconv.FormatInt(o.TakenSets, 10)}, {"Cost", kalshiMoney(o.CostMicros)}, {"Fees", kalshiMoney(o.FeeMicros)},
					{"Payout", kalshiMoney(o.PayoutMicros)}, {"Edge after fees", kalshiMoney(o.EdgeMicros)}, {"Margin asked", kalshiMoney(o.MarginMicros)}, {"Reason", o.Reason}}, width)
				var legs bytes.Buffer
				if json.Indent(&legs, []byte(o.Legs), "", "  ") == nil {
					out = append(out, headed("Legs", strings.Split(legs.String(), "\n"))...)
				}
				return out
			}})
	}
	return pane
}

// tuiKalshiBookMsg is the answer to a pause or resume of the Kalshi book.
type tuiKalshiBookMsg struct {
	action string
	err    error
}

// kalshiBookActions pause and resume the book through the service, which
// saves the change at the book's version like `mantik kalshi-book` does.
func kalshiBookActions() []tuiAction {
	ask := func(action, title, warning string) func(*tuiModel, *tuiRow) tea.Cmd {
		return func(m *tuiModel, _ *tuiRow) tea.Cmd {
			m.overlay = &confirmOverlay{title: title + "?", lines: []string{warning}, yes: func(m *tuiModel) tea.Cmd {
				env := m.env
				m.say(toneNone, title+"…")
				return func() tea.Msg {
					var out service.KalshiBookView
					err := requestBoundedWithTimeout(env.ctx, env.base, "/v1/kalshi/book/"+action, struct{}{}, &out, nil, 8<<20, false, 30*time.Second)
					return tuiKalshiBookMsg{action: action, err: readable(err)}
				}
			}}
			return nil
		}
	}
	return []tuiAction{
		{"p", "pause the book", ask("pause", "Pause the Kalshi book", "A paused book refuses new orders and maker quotes. Cancels, expiry and settlement still apply. Paper money only.")},
		{"u", "resume the book", ask("resume", "Resume the Kalshi book", "The cycle may place intents again at its next run. Paper money only.")},
	}
}

func (m *tuiModel) kalshiBookDone(msg tuiKalshiBookMsg) tea.Cmd {
	switch {
	case msg.err == nil:
		m.say(toneGood, map[string]string{"pause": "The Kalshi book is paused.", "resume": "The Kalshi book is running."}[msg.action])
	case isStatus(msg.err, 409):
		m.say(toneNone, "Nothing to do: "+plainText(msg.err.Error()))
	default:
		m.say(toneBad, "The Kalshi book was not changed: "+plainText(msg.err.Error()))
	}
	m.env.forget()
	return m.refresh(true)
}
