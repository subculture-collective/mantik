package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theoryrecord"
)

// theoryCount is "1 theory" or "n theories".
func theoryCount(n int) string {
	if n == 1 {
		return "1 theory"
	}
	return strconv.Itoa(n) + " theories"
}

// theorySubmission is what the service needs to check a note's theories:
// the evidence the model read, who proposed them and the proposals.
func theorySubmission(v stockNote) theory.Submission {
	w := v.WriteUp
	sub := theory.Submission{Symbol: v.Symbol, Question: truncateRunes(v.Question, 600), NoteAt: v.At, Summary: truncateRunes(w.Summary, 1500), Proposals: w.Theories,
		Proposer: theory.Proposer{Provider: string(w.Provider), Model: w.Model, PromptSHA256: w.PromptSHA256}, Evidence: []theory.Fact{}}
	// A fact the service would refuse is tidied rather than left out, so the
	// theories citing it keep their evidence.
	for _, e := range v.Evidence[:min(len(v.Evidence), theory.MaxFacts)] {
		f := theory.Fact{ID: e.ID, Kind: e.Kind, At: truncateRunes(plainText(e.At), 40), Source: cmp.Or(truncateRunes(plainText(e.Source), 200), "unknown"), Text: cmp.Or(truncateRunes(plainText(e.Text), 2000), "(empty)")}
		if u := plainText(e.URL); len(u) <= 2048 {
			f.URL = u
		}
		sub.Evidence = append(sub.Evidence, f)
	}
	return sub
}

// recordTheories sends a note's theories to the service, which checks and
// keeps them, and notes the result. A failure leaves the note's own
// proposals in place.
func recordTheories(ctx context.Context, base string, v *stockNote) {
	if v.WriteUp == nil || len(v.WriteUp.Theories) == 0 {
		return
	}
	var set theory.Set
	if err := request(ctx, base, "/v1/theories", theorySubmission(*v), &set); err != nil {
		v.TheoriesFailure = err.Error()
		return
	}
	summary := set.Summarize()
	v.Theories = &summary
}

// theoryLine is one theory in a sentence or two.
func theoryLine(t theory.Theory) string {
	if t.Status == theory.Dropped {
		return fmt.Sprintf("%d. Dropped, because %s. %s", t.Number, t.Dropped, t.Reason)
	}
	return fmt.Sprintf("%d. %s, %s %s on %s: %s [%s]", t.Number, t.Name, t.Cadence, theoryKind(t.Kind), strings.Join(t.Symbols, ", "), t.Reason, strings.Join(t.Evidence, ", "))
}

func theoryKind(kind string) string {
	if kind == "expression" {
		return "rule"
	}
	return kind + " recipe"
}

// loadTheories shows the theories investigations proposed, newest first, one
// row per theory.
func loadTheories(ctx context.Context, e *tuiEnv) (tuiPane, error) {
	list, err := tuiGet[struct {
		Sets []theory.Summary `json:"sets"`
	}](ctx, e, "/v1/theories", tuiSlower)
	if err != nil {
		return tuiPane{}, err
	}
	// The checks are extra: without them every kept theory reads as waiting.
	checks := map[string]*theory.Check{}
	if got, err := tuiGet[struct {
		Checks []theory.Check `json:"checks"`
	}](ctx, e, "/v1/theory-checks", tuiSlower); err == nil {
		for i := range got.Checks {
			c := &got.Checks[i]
			if k := theoryCheckKey(c.SetID, c.Number); checks[k] == nil || checks[k].Attempt < c.Attempt {
				checks[k] = c
			}
		}
	}
	// So are the records: each theory's trial, outcome or repeat.
	records := map[string]*theoryrecord.Record{}
	if got, err := tuiGet[service.TheoryRecords](ctx, e, "/v1/theory-records", tuiSlower); err == nil {
		for i := range got.Records {
			records[theoryRecordKey(got.Records[i])] = &got.Records[i]
		}
	}
	pane := tuiPane{columns: []tuiColumn{{title: "Proposed", width: 13}, {title: "From", width: 7}, {title: "Status", width: 8}, {title: "Stage", width: 18}, {title: "Theory", width: 24}, {title: "Trades", width: 16, optional: true}, {title: "Why", optional: true}},
		empty: "No investigation has proposed a theory yet. Research asks for up to three with each write-up."}
	kept := 0
	for _, s := range list.Sets {
		for _, t := range s.Theories {
			name, status := t.Name+" ("+t.Cadence+")", toneCell("kept", toneGood)
			if t.Status == theory.Dropped {
				name, status = t.Dropped, toneCell("dropped", toneDim)
			} else {
				kept++
			}
			id, key := s.ID, theoryCheckKey(s.ID, t.Number)
			check, record := checks[key], records[key]
			pane.rows = append(pane.rows, tuiRow{key: key, value: t,
				cells: []tuiCell{timeCell(s.NoteAt), textCell(s.Symbol), status, theoryStageCell(t, check, record), textCell(name), textCell(strings.Join(t.Symbols, " ")), textCell(t.Reason)},
				detail: func(width int) []string {
					return append(append(theoryLines(s.Symbol, s.Proposer, t, nil, width), theoryCheckLines(t, check, width)...), theoryRecordLines(record, width)...)
				},
				load: func() (func(int) []string, error) {
					full, err := tuiGet[theory.Set](e.ctx, e, "/v1/theories/"+id, tuiSlower)
					if err != nil {
						return nil, err
					}
					latest := check
					if t.Status == theory.Kept {
						got, err := tuiGet[theory.Check](e.ctx, e, "/v1/theory-checks/"+id+"/"+strconv.Itoa(t.Number), tuiSlower)
						switch {
						case err == nil:
							latest = &got
						case !isStatus(err, 404):
							return nil, err
						}
					}
					return func(width int) []string {
						return append(append(theoryLines(s.Symbol, s.Proposer, t, full.Evidence, width), theoryCheckLines(t, latest, width)...), theoryRecordLines(record, width)...)
					}, nil
				}})
		}
	}
	pane.head = func(width int) []string {
		return paragraph(toneDim, fmt.Sprintf("%s kept from %s. A kept theory compiled and reads only prices and volume; the history check then tests it on five years of daily bars and keeps it as a lead or drops it, and the best leads go to forward paper trials. A lead passed a filter and nothing more. A theory that repeats one already tried on the same stocks is dropped. None of these can place an order.", theoryCount(kept), plural(len(list.Sets), "investigation")), width)
	}
	return pane, nil
}

// theoryLines draws one theory with the evidence it cites.
func theoryLines(symbol string, p theory.Proposer, t theory.Theory, evidence []theory.Fact, width int) []string {
	title := "Theory " + strconv.Itoa(t.Number) + " from " + symbol
	if t.Name != "" {
		title += ": " + t.Name
	}
	out := []string{titleLine(title), ""}
	out = append(out, wrapText(t.Reason, width)...)
	who := p.Provider
	if p.Model != "" {
		who += " (" + p.Model + ")"
	}
	facts := [][2]string{{"Status", t.Status}, {"Trades", strings.Join(t.Symbols, ", ")}, {"Proposed by", who}}
	if t.Status == theory.Dropped {
		facts = append(facts, [2]string{"Dropped because", t.Dropped})
	} else {
		facts = append(facts, [2]string{"Kind", theoryKind(t.Kind)}, [2]string{"Cadence", t.Cadence}, [2]string{"Warm-up", plural(t.Warmup, "session")}, [2]string{"Strategy", t.StrategyID})
	}
	out = append(append(out, ""), factLines(facts, width)...)
	var spec bytes.Buffer
	if json.Indent(&spec, t.Spec, "", "  ") == nil {
		out = append(out, "", "SPEC")
		out = append(out, strings.Split(spec.String(), "\n")...)
	}
	if len(t.Evidence) > 0 {
		out = append(out, "", "EVIDENCE CITED")
		for _, id := range t.Evidence {
			text := id
			for _, f := range evidence {
				if f.ID == id {
					text = strings.TrimSpace(id + "  " + f.At + "  " + f.Source + ": " + f.Text)
				}
			}
			out = append(out, wrapText(text, width-2)...)
		}
	}
	return out
}
