package cli

import (
	"cmp"
	"context"
	"strconv"
	"strings"

	"git.subcult.tv/subculture-collective/mantik/internal/secfilings"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// insiderOutcomes says what became of a market-wide insider filing.
var insiderOutcomes = map[string]string{
	"case_opened":             "started research",
	"daily_limit":             "over the day's case limit",
	"case_capacity":           "case room full",
	"below_threshold":         "bought too little",
	"not_insider":             "buyer not an insider",
	"ten_percent_owner_only":  "10% owner only",
	"sale_recorded":           "sale",
	"no_open_market_purchase": "no market purchase",
	"amendment_recorded":      "amendment",
	"unmapped_issuer":         "no ticker",
	"multi_ticker_issuer":     "several tickers",
	"symbol_mismatch":         "ticker differs",
	"stale_disclosure":        "filed over a day ago",
	"unreadable":              "unreadable",
}

// loadInsiderFilings shows the insider filings the market-wide SEC intake
// read, newest first, and the research cases they started.
func loadInsiderFilings(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	f, err := tuiGet[service.SecMarketFilings](ctx, e, "/v1/sec-market-filings", tuiFresh)
	if err != nil {
		return tuiPane{}, err
	}
	pane := tuiPane{columns: []tuiColumn{{title: "Filed", width: 13}, {title: "Stock", width: 8}, {title: "Bought", width: 9, right: true}, {title: "What happened", width: 26}, {title: "Who", optional: true}}}
	if !f.Configured {
		pane.empty = "Insider filings for all stocks are off. Start the service with --sec-market-filings to read them."
		return pane, nil
	}
	pane.empty = "No insider filing has been read yet."
	opened, err := tuiGet[storage.SECMarketResearchCatalog](ctx, e, "/v1/sec-market-research", tuiFresh)
	if err != nil {
		return tuiPane{}, err
	}
	pane.head = func(width int) []string {
		rule := "An open-market buy of " + service.ShortDollars(f.ThresholdCents) + " or more by an officer or director starts research, at most " +
			plural(f.MaxCasesPerDay, "case") + " a day. " + strconv.Itoa(len(opened.Records)) + " of " + strconv.Itoa(opened.Capacity) + " cases used."
		if opened.Archived > 0 {
			rule += " " + strconv.FormatInt(opened.Archived, 10) + " finished and archived."
		}
		return paragraph(toneDim, rule, width)
	}
	for i := len(f.Filings) - 1; i >= 0; i-- {
		m := f.Filings[i]
		outcome, t := insiderOutcomes[m.Outcome], toneDim
		if outcome == "" {
			outcome = strings.ReplaceAll(m.Outcome, "_", " ")
		}
		switch m.Outcome {
		case "case_opened":
			t = toneGood
		case "case_capacity", "unreadable":
			t = toneWarn
		}
		bought := "—"
		if m.PurchaseCents > 0 {
			bought = service.ShortDollars(m.PurchaseCents)
		}
		pane.rows = append(pane.rows, tuiRow{key: m.Accession, value: m, detail: func(width int) []string { return insiderLines(m, width) },
			cells: []tuiCell{timeCell(m.AcceptedAt), textCell(cmp.Or(m.Symbol, "—")), numCell(bought, float64(m.PurchaseCents)/100), toneCell(outcome, t), textCell(ownerNames(m.Owners))}})
	}
	if opened.Archived > 0 {
		// Finished cases are in the archive. The newest page of it is enough
		// here; the service reads further pages with before=.
		page, err := tuiGet[storage.SECMarketArchivePage](ctx, e, "/v1/sec-market-research/archive", tuiSlower)
		if err == nil {
			shown := map[string]bool{}
			for _, m := range f.Filings {
				shown[m.Accession] = true
			}
			for _, c := range page.Cases {
				if !shown[c.Dispatch.Command.Accession] {
					pane.rows = append(pane.rows, archivedInsiderRow(c))
				}
			}
		}
	}
	return pane, nil
}

// archivedInsiderRow shows a finished case the recent filings no longer list.
func archivedInsiderRow(c storage.ArchivedSECMarketCase) tuiRow {
	cmd := c.Dispatch.Command
	return tuiRow{key: cmd.Accession, value: c, detail: func(width int) []string { return archivedInsiderLines(c, width) },
		cells: []tuiCell{timeCell(cmd.AcceptedAt), textCell(cmp.Or(cmd.Symbol, "—")), numCell(service.ShortDollars(cmd.PurchaseCents), float64(cmd.PurchaseCents)/100), toneCell("research finished", toneDim), textCell("")}}
}

func archivedInsiderLines(c storage.ArchivedSECMarketCase, width int) []string {
	cmd := c.Dispatch.Command
	out := []string{titleLine("Insider purchase of " + cmd.Symbol), ""}
	out = append(out, wrapText(cmd.Question, width)...)
	out = append(out, "")
	facts := [][2]string{{"Stock", cmd.Symbol}, {"Filed", cmd.AcceptedAt.Local().Format("2 Jan 2006 15:04:05")}, {"Case opened", c.Dispatch.At.Local().Format("2 Jan 2006 15:04:05")},
		{"Case closed", c.Case.UpdatedAt.Local().Format("2 Jan 2006 15:04:05")}, {"Archived", c.ArchivedAt.Local().Format("2 Jan 2006 15:04:05")},
		{"Bought", service.ShortDollars(cmd.PurchaseCents)}, {"Accession", cmd.Accession}, {"Document SHA-256", cmd.DocumentSHA256}, {"Case", c.Dispatch.CaseID}}
	if link := filingLink(secfilings.MarketFiling{IssuerCIK: cmd.IssuerCIK, Accession: cmd.Accession}); link != "" {
		facts = append(facts, [2]string{"Link", link})
	}
	return append(out, factLines(facts, width)...)
}

func ownerNames(owners []secfilings.MarketOwner) string {
	names := make([]string, 0, len(owners))
	for _, o := range owners {
		names = append(names, o.Name)
	}
	return strings.Join(names, ", ")
}

func insiderLines(m secfilings.MarketFiling, width int) []string {
	out := []string{titleLine(cmp.Or(m.IssuerName, "Form "+m.Form+" "+m.Accession)), ""}
	if m.Question != "" {
		out = append(out, wrapText(m.Question, width)...)
		out = append(out, "")
	}
	facts := [][2]string{{"Stock", cmp.Or(m.Symbol, "—")}, {"Form", m.Form}, {"Filed", m.AcceptedAt.Local().Format("2 Jan 2006 15:04:05")}, {"Read", m.ProcessedAt.Local().Format("2 Jan 2006 15:04:05")},
		{"What happened", cmp.Or(insiderOutcomes[m.Outcome], m.Outcome)}}
	for _, o := range m.Owners {
		who := strings.ReplaceAll(strings.Join(o.Roles, ", "), "_", " ")
		if o.OfficerTitle != "" {
			who += " (" + o.OfficerTitle + ")"
		}
		facts = append(facts, [2]string{"Owner", strings.TrimSpace(o.Name + ", " + who)})
	}
	if m.PurchaseCents > 0 {
		facts = append(facts, [2]string{"Bought", service.ShortDollars(m.PurchaseCents) + " in " + plural(int(m.PurchaseShares), "share")})
	}
	facts = append(facts, [2]string{"Sales", plural(m.Sales, "transaction")}, [2]string{"Other", plural(m.Other, "transaction")})
	if m.CaseID != "" {
		facts = append(facts, [2]string{"Case", m.CaseID})
	}
	if link := filingLink(m); link != "" {
		facts = append(facts, [2]string{"Link", link})
	}
	return append(out, factLines(facts, width)...)
}

// filingLink is the filing's index page on EDGAR.
func filingLink(m secfilings.MarketFiling) string {
	cik := strings.TrimLeft(m.IssuerCIK, "0")
	if cik == "" || len(m.Accession) != 20 {
		return ""
	}
	return "https://www.sec.gov/Archives/edgar/data/" + cik + "/" + strings.ReplaceAll(m.Accession, "-", "") + "/" + m.Accession + "-index.htm"
}
