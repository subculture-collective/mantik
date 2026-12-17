// Command stockrecipes emits a research submission. It has no service client.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theorycheck"
)

const question = "The goal is a strategy that wins on evidence that was not used to choose it."

// Keep the rules literal so a change to a window or sizing is reviewable.
const momentum = `{"name":"skip_month_v1","long_only":true,"new_york_cadence":true,"gross":0.9,"cadence":"monthly","top":4,"rank_band":1,"fixed_weight":0.225,"score":{"op":"lag","window":21,"args":[{"op":"return","window":231,"args":[{"op":"field","field":"close"}]}]}}`
const reversal = `{"name":"weekly_reversal_v1","long_only":true,"new_york_cadence":true,"gross":0.9,"cadence":"weekly","top":4,"rank_band":1,"fixed_weight":0.225,"score":{"op":"sub","args":[{"op":"const","value":0},{"op":"return","window":5,"args":[{"op":"field","field":"close"}]}]}}`

func submission(symbols []string, at time.Time) (theory.Submission, error) {
	if len(symbols) < 8 || len(symbols) > theory.MaxSymbols {
		return theory.Submission{}, fmt.Errorf("supply 8 to %d distinct stock symbols", theory.MaxSymbols)
	}
	symbols = slices.Sorted(slices.Values(symbols))
	sub := theory.Submission{Symbol: symbols[0], NoteAt: at.UTC(), Question: question,
		Proposer: theory.Proposer{Provider: "codex", Model: "gpt-6.3-astra", PromptSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(question)))},
		Summary:  "Fixed research proposals for a frozen liquid stock basket. The prompt digest covers the research question only. No stock-specific news or performance is asserted.",
		Evidence: []theory.Fact{
			{ID: "N1", Kind: "news", Source: "Jegadeesh and Titman (2001)", URL: "https://doi.org/10.1111/0022-1082.00342", Text: "Momentum continued in the 1990s follow-up sample."},
			{ID: "N2", Kind: "news", Source: "de Groot, Huij and Zhou (2012)", URL: "https://www.sciencedirect.com/science/article/pii/S0378426611002263", Text: "Large stocks and lower turnover reduced reversal trading costs."},
		},
		Proposals: []theory.Proposal{
			{Spec: json.RawMessage(momentum), Symbols: symbols, Reason: "Delayed reaction to information may sustain relative winners after skipping the most recent month.", Evidence: []string{"N1"}},
			{Spec: json.RawMessage(reversal), Symbols: symbols, Reason: "Temporary liquidity pressure may reverse in the prior week's relative losers.", Evidence: []string{"N2"}},
		}}
	set, err := theorycheck.Build(sub, at)
	if err != nil {
		return theory.Submission{}, err
	}
	for _, rule := range set.Theories {
		if rule.Status != theory.Kept {
			return theory.Submission{}, fmt.Errorf("proposal %d: %s", rule.Number, rule.Dropped)
		}
	}
	return sub, nil
}

func run(args []string, out io.Writer) error {
	if len(args) > 0 {
		switch args[0] {
		case "--history":
			return offline(args[1:], out)
		case "--correct":
			if len(args) != 10 {
				return fmt.Errorf("usage: --correct snapshot digest selection declaration port original-report report-sha256 request request-sha256")
			}
			return history(args[1:6], out, args[6:])
		case "--correction-preflight":
			if len(args) != 8 {
				return fmt.Errorf("usage: --correction-preflight snapshot digest selection declaration port original-report report-sha256")
			}
			return history(args[1:6], out, args[6:])
		case "--freeze":
			if len(args) != 3 {
				return fmt.Errorf("usage: stockrecipes --freeze input.json receipt.json")
			}
			return freezeFile(args[1], args[2])
		case "--submission":
			if len(args) != 2 {
				return fmt.Errorf("usage: stockrecipes --submission receipt.json")
			}
			return emitFrozen(args[1], out)
		}
	}
	sub, err := submission(args, time.Now())
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(sub)
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
