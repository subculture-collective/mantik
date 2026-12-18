package cli

import (
	"context"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

func loadPositionHistory(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	v, err := tuiGet[service.PositionHistory](ctx, e, "/v1/position-history", 0)
	if err != nil {
		return tuiPane{}, err
	}
	return positionHistoryPane(v), nil
}

func positionHistoryPane(v service.PositionHistory) tuiPane {
	pane := tuiPane{
		columns: []tuiColumn{{title: "Opportunity"}, {title: "Record", width: 17}, {title: "Last reviewed state", width: 22}, {title: "Market", width: 24, optional: true}, {title: "Time", width: 12, optional: true}},
		empty:   "No finalized position or expired proposal available.",
		head: func(width int) []string {
			out := paragraph(toneDim, "Main paper portfolio · "+v.At.UTC().Format(time.RFC3339Nano), width)
			if v.Notice != "" {
				out = append(out, paragraph(toneWarn, plainText(v.Notice), width)...)
			}
			return out
		},
	}
	for _, p := range v.Positions {
		for _, r := range p.Records {
			pane.rows = append(pane.rows, tuiRow{key: r.Key, cells: []tuiCell{textCell(p.Opportunity), textCell(r.Kind), textCell(p.State), textCell(p.Market), timeCell(r.At)},
				detail: func(width int) []string {
					out := paragraph(toneTitle, plainText(p.Opportunity+" · "+p.Market+" · "+p.State), width)
					facts := func(rows []service.HistoryFact) []string {
						var pairs [][2]string
						for _, f := range rows {
							pairs = append(pairs, [2]string{plainText(f.Label), plainText(f.Value)})
						}
						return factLines(pairs, width)
					}
					out = append(out, headed(plainText(r.Kind), paragraph(toneDim, r.At.UTC().Format(time.RFC3339Nano), width))...)
					out = append(out, facts(r.Facts)...)
					return append(out, headed("Plan and reviewed outcome", facts(p.Summary))...)
				},
			})
		}
	}
	return pane
}
