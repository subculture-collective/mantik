package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/marketscan"
	"git.subcult.tv/subculture-collective/mantik/internal/model"
	"git.subcult.tv/subculture-collective/mantik/internal/routing"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// researchMove is the move, in percent, that research asks about.
const researchMove = 5

// researchTask is one stock that is due an investigation.
type researchTask struct {
	Symbol, Question string
	// Cases are the research cases the saved note answers.
	Cases []domain.RoutingCase
}

// researchDue lists the stocks to investigate, most wanted first: the ones a
// followed post or an insider filing opened a case about, then the ones held,
// watched or followed, largest move first, then the top picks of the latest
// market scan. A stock with a note from the last `again` is not due, unless a
// post came after it.
func researchDue(ctx context.Context, e *tuiEnv, now time.Time, again time.Duration, picks int) ([]researchTask, error) {
	return researchQueue(ctx, e, now, again, picks, &researchRun{})
}

func researchQueue(ctx context.Context, e *tuiEnv, now time.Time, again time.Duration, picks int, run *researchRun) ([]researchTask, error) {
	run.Scan = "unknown"
	notes, err := e.notes()
	if err != nil {
		return nil, err
	}
	last := map[string]time.Time{}
	for _, n := range notes { // newest first
		if last[n.Symbol].IsZero() {
			last[n.Symbol] = n.At
		}
	}
	var due []researchTask
	catalog, err := tuiGet[domain.CaseCatalog](ctx, e, "/v1/cases", tuiFresh)
	if err != nil {
		return nil, err
	}
	var filed map[string]string // insider-filing case ID to its question
	for _, c := range catalog.Routing {
		if c.Behavior != "research" || c.Status != "open" {
			continue
		}
		var question string
		switch c.Owner {
		case routing.OwnedSocialResearchSource:
			question = "An account you follow posted about this stock. Does the other evidence support what it said?"
		case routing.OwnedSECMarketSource:
			if filed == nil {
				filed = map[string]string{}
				// A service without market-wide SEC intake has no list; the
				// case still gets the general question below.
				if opened, err := tuiGet[storage.SECMarketResearchCatalog](ctx, e, "/v1/sec-market-research", tuiFresh); err == nil {
					for _, r := range opened.Records {
						filed[r.CaseID] = r.Command.Question
					}
				}
			}
			question = cmp.Or(filed[c.ID], "An insider bought this stock on the open market. What in the other evidence explains the purchase?")
		default:
			continue
		}
		detail, err := tuiGet[domain.CaseInspection](ctx, e, "/v1/cases/"+c.ID, tuiFresh)
		if err != nil {
			return nil, err
		}
		if detail.LastDefinition == nil || !stockSymbol.MatchString(detail.LastDefinition.Requirements.Symbol) {
			continue
		}
		symbol := detail.LastDefinition.Requirements.Symbol
		if i := slices.IndexFunc(due, func(t researchTask) bool { return t.Symbol == symbol }); i >= 0 {
			due[i].Cases = append(due[i].Cases, c)
			continue
		}
		due = append(due, researchTask{Symbol: symbol, Question: question, Cases: []domain.RoutingCase{c}})
	}

	u, err := e.stocks(ctx)
	if err != nil {
		return nil, err
	}
	social, err := e.social(ctx)
	if err != nil {
		return nil, err
	}
	var followed []string
	for _, w := range social.Watches {
		if p := w.Policy.Command.Policy; p.Enabled {
			followed = append(followed, p.Symbols...)
		}
	}
	slices.Sort(followed)
	others := slices.DeleteFunc(uniqueSymbols(slices.Concat(sortedKeys(u.held), u.watched, followed)), func(s string) bool {
		return now.Sub(last[s]) < again || slices.ContainsFunc(due, func(t researchTask) bool { return t.Symbol == s })
	})
	move := map[string]float64{}
	if quotes, err := e.quotes(ctx, others); err == nil { // without prices the order is only less useful
		for _, s := range others {
			if q, ok := quotes[s]; ok {
				if m := percentMove(q.PreviousClose, q.Price); known(m) {
					move[s] = m
				}
			}
		}
	}
	rank := func(s string) int {
		switch _, held := u.held[s]; {
		case held:
			return 0
		case slices.Contains(u.watched, s):
			return 1
		}
		return 2
	}
	slices.SortStableFunc(others, func(a, b string) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(math.Abs(move[b]), math.Abs(move[a])))
	})
	for _, s := range others {
		task := researchTask{Symbol: s}
		if math.Abs(move[s]) >= researchMove {
			task.Question = "It moved " + percent(move[s]) + " since the last close. What in the evidence explains that?"
		}
		due = append(due, task)
	}
	if picks == 0 {
		run.Scan = "disabled"
		return due, nil
	}
	scan, ok, err := e.marketScan(ctx)
	if err == nil && !ok {
		run.Scan = "unavailable"
	}
	if err != nil || !ok {
		return due, err
	}
	run.Scan = scan.SessionDate
	run.ObservedAt = &scan.ObservedAt
	total, considered := len(scan.Picks), min(picks, len(scan.Picks))
	run.Picks, run.Considered = &total, &considered
	for _, r := range scan.Picks[:min(picks, len(scan.Picks))] {
		if stockSymbol.MatchString(r.Symbol) && now.Sub(last[r.Symbol]) >= again && !slices.ContainsFunc(due, func(t researchTask) bool { return t.Symbol == r.Symbol }) {
			due = append(due, researchTask{Symbol: r.Symbol, Question: r.Question()})
		}
	}
	return due, nil
}

// closeResearchCase records that research answered a case.
func closeResearchCase(ctx context.Context, base string, c domain.RoutingCase, at time.Time) error {
	if at.Before(c.UpdatedAt) {
		return nil
	}
	input := struct {
		Owner string    `json:"owner"`
		At    time.Time `json:"at"`
	}{c.Owner, at.UTC()}
	var reply json.RawMessage
	return request(ctx, base, "/v1/routing-cases/"+c.ID+"/close", input, &reply)
}

// autoResearch is one run of automatic research.
type autoResearch struct {
	env   *tuiEnv
	write func(context.Context, stockNote) (noteWriteUp, error) // nil writes nothing up
	again time.Duration
	max   int
	picks int // market-scan picks to consider
	now   func() time.Time
	out   io.Writer
}

// run investigates the stocks that are due, at most max of them. It saves no
// note when the model cannot be called, so the next run tries again.
func (r autoResearch) run(ctx context.Context) (result error) {
	run := researchRun{Started: r.now(), Notes: map[string]noteCounts{}}
	defer func() { result = errors.Join(result, run.save(r.env.dir, r.out)) }()
	due, err := researchQueue(ctx, r.env, run.Started, r.again, r.picks, &run)
	if err != nil {
		return err
	}
	done := 0
	var problems []error
	for _, task := range due {
		if done == r.max {
			break
		}
		// A stock whose facts cannot be gathered costs no model call, so it
		// does not count against max.
		run.Investigations++
		note, err := gatherInvestigation(ctx, r.env.base, task.Symbol, task.Question, r.now())
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", task.Symbol, err))
			continue
		}
		done++
		if r.write != nil {
			w, err := r.write(ctx, note)
			unusable := (*replyError)(nil)
			switch {
			case err == nil:
				note.WriteUp = &w
				recordTheories(ctx, r.env.base, &note)
			case errors.Is(err, errCallsUsedUp):
				_, err = fmt.Fprintln(r.out, sentence(err.Error()))
				return errors.Join(append(problems, err)...)
			case errors.As(err, &unusable): // asking again would use up the calls
				note.WriteUpFailure = err.Error()
			default:
				return errors.Join(append(problems, fmt.Errorf("%s: %w", task.Symbol, err))...)
			}
		}
		if _, err = saveInvestigation(filepath.Join(r.env.dir, "investigations"), note); err != nil {
			return errors.Join(append(problems, err)...)
		}
		run.saved(note)
		for _, c := range task.Cases {
			if err := closeResearchCase(ctx, r.env.base, c, r.now()); err != nil {
				problems = append(problems, fmt.Errorf("case %s: %w", c.ID, err))
			}
		}
		_, _ = fmt.Fprintf(r.out, "Investigated %s from %s.\n", task.Symbol, plural(len(note.Evidence), "fact"))
	}
	run.Complete = true
	_, _ = fmt.Fprintf(r.out, "%s still due.\n", plural(len(due)-done, "stock"))
	return errors.Join(problems...)
}

func runResearch(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("research", flag.ContinueOnError)
	fs.SetOutput(errOut)
	base := fs.String("api-url", defaultURL, "service HTTP origin")
	writer := fs.String("writer", "claude", "who writes it up: claude, codex or none")
	modelName := fs.String("model", "", "model the writer uses; its own default when empty")
	limit := fs.Int("max", 2, "stocks to investigate, 1..10")
	again := fs.Duration("again", 20*time.Hour, "how long a stock's note lasts")
	picks := fs.Int("scan-picks", 10, "top picks of the latest market scan to add after held, watched and followed stocks, 0..25")
	funnel := fs.String("funnel", "", "inspect one saved research run by filename")
	show := fs.Bool("show", false, "only list what is due")
	dir := fs.String("dir", "", "private state directory (default ~/.local/state/mantik)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *show && *funnel != "" || fs.NArg() != 0 || !slices.Contains([]string{"claude", "codex", "none"}, *writer) || *modelName != "" && !model.ValidModel(*modelName) || *limit < 1 || *limit > 10 || *again < time.Hour || *picks < 0 || *picks > marketscan.DefaultListLength {
		return errors.New("usage: mantik research [--max 1..10] [--scan-picks 0..25] [--writer claude|codex|none] [--show | --funnel FILE]")
	}
	if *dir == "" {
		state, err := mantikStateDir()
		if err != nil {
			return err
		}
		*dir = state
	}
	if err := adoptInstallToken(*base); err != nil {
		return err
	}
	env := &tuiEnv{ctx: ctx, base: strings.TrimSuffix(*base, "/"), dir: *dir}
	if *funnel != "" {
		return showFunnel(ctx, env, *funnel, out)
	}
	r := autoResearch{env: env, again: *again, max: *limit, picks: *picks, now: time.Now, out: out}
	if *writer != "none" {
		r.write = func(ctx context.Context, v stockNote) (noteWriteUp, error) {
			return writeUpInvestigation(ctx, filepath.Join(*dir, "model-journal"), model.Provider(*writer), *modelName, v)
		}
	}
	if !*show {
		return r.run(ctx)
	}
	due, err := researchDue(ctx, env, time.Now(), *again, *picks)
	if err != nil {
		return err
	}
	for _, t := range due {
		if _, err := fmt.Fprintln(out, strings.TrimSpace(clip(t.Symbol, 8)+" "+t.Question)); err != nil {
			return err
		}
	}
	return nil
}

// adoptInstallToken uses the token of the service this machine runs, unless
// the caller set one. Commands started from here get it too.
func adoptInstallToken(base string) error {
	if os.Getenv("MANTIK_API_TOKEN") != "" {
		return nil
	}
	if token := serviceToken(base); token != "" {
		return os.Setenv("MANTIK_API_TOKEN", token)
	}
	return nil
}
