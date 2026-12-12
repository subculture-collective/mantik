package admit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

// compile reads a lead's theory as the history check did and returns its
// definition and identity. It refuses a theory whose identity changed.
func compile(t theory.Theory) (spec.Definition, strategy.Spec, error) {
	var d spec.Definition
	decoder := json.NewDecoder(bytes.NewReader(t.Spec))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&d); err != nil {
		return d, strategy.Spec{}, err
	}
	if len(t.Symbols) == 0 || len(t.Symbols) > theory.MaxSymbols {
		return d, strategy.Spec{}, errors.New("a theory trades 1 to 20 stocks")
	}
	c, err := spec.CompileFor(d, len(t.Symbols))
	if err != nil {
		return d, strategy.Spec{}, err
	}
	meta := c.Spec()
	id, err := meta.ID()
	if err != nil {
		return d, meta, err
	}
	if id != t.StrategyID {
		return d, meta, fmt.Errorf("strategy identity %s differs from the recorded %s", id, t.StrategyID)
	}
	return d, meta, nil
}

// Selection is what one admission run decided, before any record is written.
type Selection struct {
	Admit     []forwardtrial.Lead
	Decisions []forwardtrial.Decision
	// Waiting counts the leads with no trial before the run.
	Waiting int
	Running int
	Symbols []string
}

// Select decides which leads a run on book admits. trials are every trial
// ever admitted, on any book; active lists the book's sleeves that still hold
// shares or open orders; last is each lead's last recorded decision, keyed by
// set and number. repeats, keyed the same way, says why a lead repeats an
// earlier theory with the same rule on the same stocks; such a lead is
// skipped. A lead already admitted gets no decision.
func Select(leads []forwardtrial.Lead, trials []forwardtrial.Trial, book string, active map[string]bool, last map[string]forwardtrial.Decision, repeats map[string]string, at time.Time) Selection {
	leads = slices.Clone(leads)
	forwardtrial.Rank(leads)
	admitted, owned, onBook := map[string]bool{}, map[string]bool{}, []forwardtrial.Trial{}
	running := 0
	for _, t := range trials {
		admitted[forwardtrial.Key(t.SetID, t.Number)], owned[t.StrategyID] = true, true
		if t.BookID == book {
			onBook = append(onBook, t)
			if t.Running(at, active) {
				running++
			}
		}
	}
	covered := map[string]bool{}
	for _, s := range forwardtrial.Covered(onBook) {
		covered[s] = true
	}
	out := Selection{Admit: []forwardtrial.Lead{}, Decisions: []forwardtrial.Decision{}}
	for _, l := range leads {
		k := forwardtrial.Key(l.Check.SetID, l.Check.Number)
		if admitted[k] {
			continue
		}
		out.Waiting++
		d := forwardtrial.Decision{SetID: l.Check.SetID, Number: l.Check.Number, Attempt: l.Check.Attempt, StrategyID: l.Theory.StrategyID, Symbols: slices.Clone(l.Theory.Symbols), Score: l.Check.Score, Status: forwardtrial.Skipped}
		_, meta, err := compile(l.Theory)
		fresh := []string{}
		for _, s := range l.Theory.Symbols {
			if !covered[s] && !slices.Contains(fresh, s) {
				fresh = append(fresh, s)
			}
		}
		switch {
		case err != nil:
			d.Reason = forwardtrial.ReasonCompile
		case slices.Contains(meta.Data, strategy.KindStockUniverse):
			d.Reason = forwardtrial.ReasonUniverse
		case repeats[k] != "":
			d.Reason = repeats[k]
		case owned[l.Theory.StrategyID]:
			d.Reason = forwardtrial.ReasonOwned
		case running >= forwardtrial.MaxRunning:
			d.Reason = forwardtrial.ReasonFull
		case len(covered)+len(fresh) > forwardtrial.MaxSymbols:
			d.Reason = forwardtrial.ReasonSymbols
		default:
			d.Status, d.Reason, d.TrialID = forwardtrial.Admitted, forwardtrial.ReasonAdmitted, forwardtrial.TrialIDs(l.Check.SetID, l.Check.Number, at).Trial
			admitted[k], owned[l.Theory.StrategyID] = true, true
			running++
			for _, s := range fresh {
				covered[s] = true
			}
			out.Admit = append(out.Admit, l)
		}
		if prev, ok := last[k]; d.Status == forwardtrial.Admitted || !ok || prev.Status != d.Status || prev.Reason != d.Reason || prev.Attempt != d.Attempt {
			out.Decisions = append(out.Decisions, d)
		}
	}
	out.Running = running
	for s := range covered {
		out.Symbols = append(out.Symbols, s)
	}
	slices.Sort(out.Symbols)
	if out.Symbols == nil {
		out.Symbols = []string{}
	}
	return out
}
