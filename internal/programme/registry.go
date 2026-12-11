// Package programme holds the versioned registry of a research programme's
// hypotheses (#163) and turns a registered hypothesis into one
// backtest-gate-v3 walk-forward input.
//
// A programme fixes its hypothesis budget K, its single search family and its
// gate policy when it is registered. Each hypothesis is frozen before any of
// its data is read: an entry's digest is pinned by a test, and a run records
// the registry version and entry digest it used. Hypotheses that ran before
// the registry existed are recorded as spent and count toward K.
//
// The registry is data, not evidence: nothing in it says a hypothesis is
// profitable or will pass.
package programme

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/backtest"
	"git.subcult.tv/subculture-collective/mantik/internal/engine"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	strategyspec "git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/strategygate"
	"git.subcult.tv/subculture-collective/mantik/internal/strategytrial"
)

// RegistryFile is the first programme's checked-in source.
//
//go:embed k8.json
var RegistryFile []byte

// RegistryFileV2 is the second programme's checked-in source (#166-#169 path).
//
//go:embed k4.json
var RegistryFileV2 []byte

// RegistryFileV3 is the third programme's checked-in source: a runnable
// replacement for each held entry of the second.
//
//go:embed k4r.json
var RegistryFileV3 []byte

// Programmes lists the checked-in programmes, oldest first.
var Programmes = []string{"k8-2026-12", "k4-2026-12", "k4r-2026-12"}

// Proposer kinds. Unrecorded is allowed only on a spent hypothesis that ran
// before proposers were recorded.
const (
	ProposerOwner      = "owner"
	ProposerAgent      = "agent"
	ProposerModel      = "model"
	ProposerUnrecorded = "unrecorded"
)

// Registry is one research programme. Programme, K, Family, Policy and the
// scoring settings are fixed at registration; Version increases each time a
// hypothesis is added.
type Registry struct {
	Programme string `json:"programme"`
	Version   int    `json:"version"`
	// Decided is the date of the owner decision that set K.
	Decided string `json:"decided"`
	K       int    `json:"k"`
	// Family is the programme's single search family. Every run uses it.
	Family string `json:"family"`
	Policy string `json:"policy"`
	// Lag is the Newey-West lag of the alpha test.
	Lag int `json:"lag"`
	// CashSeries names the retained T-bill series idle cash earns.
	CashSeries string `json:"cash_series"`
	// DailyReturnBound is the integrity bound on a one-day trial return.
	DailyReturnBound string       `json:"daily_return_bound"`
	Hypotheses       []Hypothesis `json:"hypotheses"`
}

// Hypothesis is one registered entry. Text fields imported from a plan note
// keep the note's wording.
type Hypothesis struct {
	Number int    `json:"number"`
	Name   string `json:"name"`
	// Registered is the date the entry was frozen, before its data was read.
	Registered string   `json:"registered"`
	Source     string   `json:"source"`
	Statement  string   `json:"statement"`
	Citation   Citation `json:"citation"`
	Proposer   Proposer `json:"proposer"`
	Universe   Universe `json:"universe"`
	Signal     string   `json:"signal"`
	Weights    string   `json:"weights,omitempty"`
	Cadence    string   `json:"cadence"`
	Benchmark  string   `json:"benchmark"`
	// Neighbours names every configuration the hypothesis searches, base
	// first.
	Neighbours  []Neighbour `json:"neighbours"`
	Policy      string      `json:"policy"`
	TestWindow  string      `json:"test_window"`
	ForwardPlan string      `json:"forward_plan"`
	// Open lists questions still open at registration.
	Open []string `json:"open,omitempty"`
	// Spent records a hypothesis that ran before the registry existed.
	Spent *Spent `json:"spent,omitempty"`
	// Hold says why the entry may not run. It is not part of the frozen
	// hypothesis, so it is not in the digest, and a held entry's recipes,
	// benchmark and citation dates are not checked until it is lifted.
	Hold string `json:"hold,omitempty"`
	// ReplacedBy names the programme and entry tested instead of a held entry,
	// as "programme/entry". Like Hold, it is not in the digest.
	ReplacedBy string `json:"replaced_by,omitempty"`
	// Gate is the executable part of an unspent hypothesis.
	Gate *Gate `json:"gate,omitempty"`
}

// Citation is the publication a hypothesis relies on. Date is the latest
// date consistent with the publication's stated date, so a test window that
// starts after it starts after publication.
type Citation struct {
	Text      string `json:"text"`
	Date      string `json:"date,omitempty"`
	DateBasis string `json:"date_basis,omitempty"`
}

// Proposer records who proposed the hypothesis: the owner, an agent or a
// model, with the model when one was involved.
type Proposer struct {
	Kind  string `json:"kind"`
	Model string `json:"model,omitempty"`
	Note  string `json:"note,omitempty"`
}

// Universe is the rule and the symbols it selects.
type Universe struct {
	Rule    string   `json:"rule"`
	Symbols []string `json:"symbols"`
}

// Neighbour is one configuration and what distinguishes it.
type Neighbour struct {
	Name   string `json:"name"`
	Change string `json:"change"`
}

// Spent is the recorded run of a hypothesis that ran outside the registry.
type Spent struct {
	GateID string `json:"gate_id"`
	Family string `json:"family"`
	Policy string `json:"policy"`
	Ran    string `json:"ran"`
	Result string `json:"result"`
	Record string `json:"record"`
}

// Gate is everything a run needs from the hypothesis itself. Data facts
// (asset IDs, read clock, publication rule, capital and minimum plans) come
// from the run input.
type Gate struct {
	Account   string `json:"account"`
	Unlevered bool   `json:"unlevered"`
	// BorrowRate is the annual rate charged on a short in any universe asset
	// and FinancingRate the one charged on a margin debit. A long and short
	// margin gate needs both.
	BorrowRate    string                            `json:"borrow_rate,omitempty"`
	FinancingRate string                            `json:"financing_rate,omitempty"`
	BaseCost      engine.CostModel                  `json:"base_cost"`
	StressCost    engine.CostModel                  `json:"stress_cost"`
	Benchmark     strategygate.BenchmarkDeclaration `json:"benchmark"`
	// Candidates are the neighbours' recipes, in the Neighbours order.
	Candidates []Candidate `json:"candidates"`
	Windows    []Window    `json:"windows"`
}

// Candidate is one neighbour's expression recipe.
type Candidate struct {
	Name       string                  `json:"name"`
	Expression strategyspec.Definition `json:"expression"`
}

// Window is one declared test window. The first scored session is the first
// calendar-month start on or after ScoredFrom that has the warm-up's worth of
// sessions before it, from HistoryFrom when set. PlannedSessions is the
// estimated scored count before any bar is read, and Power is computed from
// it.
type Window struct {
	Name            string             `json:"name"`
	Condition       string             `json:"condition"`
	HistoryFrom     string             `json:"history_from,omitempty"`
	ScoredFrom      string             `json:"scored_from"`
	To              string             `json:"to"`
	PlannedSessions int                `json:"planned_sessions"`
	Power           strategygate.Power `json:"power"`
}

var name = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// Load parses and validates the checked-in registry.
func Load() (Registry, error) { return Parse(RegistryFile) }

// LoadProgramme parses and validates a named checked-in programme. The
// empty name is the first programme (k8-2026-12), preserving prior calls.
func LoadProgramme(name string) (Registry, error) {
	switch name {
	case "", "k8-2026-12":
		return Parse(RegistryFile)
	case "k4-2026-12":
		return Parse(RegistryFileV2)
	case "k4r-2026-12":
		return Parse(RegistryFileV3)
	default:
		return Registry{}, fmt.Errorf("unknown programme %q", name)
	}
}

// Parse decodes one registry strictly and validates it.
func Parse(raw []byte) (Registry, error) {
	var r Registry
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&r); err != nil {
		return r, err
	}
	if d.More() {
		return r, errors.New("registry must be one JSON value")
	}
	return r, r.Validate()
}

// Validate checks the programme and every entry.
func (r Registry) Validate() error {
	if !name.MatchString(r.Programme) || r.Version < 1 || !date(r.Decided) || r.K < 1 || r.K > backtest.MaxPooledK || !strategytrial.ValidFamily(r.Family) || r.Policy != strategygate.PolicyV3 || r.Lag < 0 || r.Lag > backtest.SessionsPerYear || r.CashSeries == "" || r.DailyReturnBound == "" {
		return errors.New("programme needs a name, version, decision date, K, one search family, backtest-gate-v3, a lag, a cash series and a daily return bound")
	}
	if len(r.Hypotheses) > r.K {
		return fmt.Errorf("programme registers %d hypotheses against a budget of %d", len(r.Hypotheses), r.K)
	}
	seen := map[string]bool{}
	for i, h := range r.Hypotheses {
		if h.Number != i+1 || seen[h.Name] {
			return fmt.Errorf("hypothesis %d must be numbered in order with a distinct name", i+1)
		}
		seen[h.Name] = true
		if err := r.validHypothesis(h); err != nil {
			return fmt.Errorf("hypothesis %s: %w", h.Name, err)
		}
	}
	return nil
}

func (r Registry) validHypothesis(h Hypothesis) error {
	if !name.MatchString(h.Name) || !date(h.Registered) || h.Source == "" || h.Statement == "" || h.Citation.Text == "" || h.Signal == "" || h.Cadence == "" || h.Benchmark == "" || h.Policy == "" || h.TestWindow == "" || h.ForwardPlan == "" || h.Universe.Rule == "" || len(h.Universe.Symbols) == 0 || len(h.Neighbours) < 3 {
		return errors.New("entry needs a name, registration date, source, statement, citation, universe, signal, cadence, benchmark, base and two neighbours, policy, test window and forward plan")
	}
	if h.Citation.Date != "" && (!date(h.Citation.Date) || h.Citation.DateBasis == "") {
		return errors.New("a citation date needs its basis")
	}
	switch h.Proposer.Kind {
	case ProposerOwner, ProposerAgent, ProposerModel:
	case ProposerUnrecorded:
		if h.Spent == nil {
			return errors.New("only a spent hypothesis may have an unrecorded proposer")
		}
	default:
		return errors.New("proposer must be owner, agent or model")
	}
	if (h.Spent == nil) == (h.Gate == nil) {
		return errors.New("entry is either spent or carries a gate")
	}
	if s := h.Spent; s != nil {
		if s.GateID == "" || !strategytrial.ValidFamily(s.Family) || s.Policy == "" || !date(s.Ran) || s.Result == "" || s.Record == "" {
			return errors.New("a spent entry records its gate, family, policy, date, result and record")
		}
		return nil
	}
	if h.Policy != r.Policy {
		return errors.New("entry policy differs from the programme's")
	}
	if h.Proposer.Kind == ProposerModel && h.Proposer.Model == "" {
		return errors.New("a model proposer names the model")
	}
	g := h.Gate
	if len(g.Candidates) != len(h.Neighbours) {
		return errors.New("every neighbour needs exactly one recipe")
	}
	for i, c := range g.Candidates {
		if c.Name != h.Neighbours[i].Name {
			return errors.New("recipes must follow the neighbours, base first")
		}
	}
	if h.ReplacedBy != "" && h.Hold == "" {
		return errors.New("only a held entry is replaced")
	}
	if h.Hold == "" {
		if _, err := g.warmup(len(h.Universe.Symbols)); err != nil {
			return err
		}
		if err := backtest.ValidBenchmark(g.Benchmark); err != nil {
			return err
		}
		for _, w := range g.Windows {
			if err := HistoricalTest(h, w); err != nil {
				return err
			}
		}
	}
	if g.Account == "" || len(g.Windows) == 0 || !backtest.HarsherCost(g.BaseCost, g.StressCost) {
		return errors.New("gate needs an account, a stress cost no better than base and a test window")
	}
	syms := map[string]bool{}
	for _, s := range h.Universe.Symbols {
		syms[s] = true
	}
	for _, c := range g.Benchmark.Components {
		if c.Asset == "" {
			return errors.New("benchmark component needs a symbol")
		}
	}
	windows := map[string]bool{}
	for _, w := range g.Windows {
		if !name.MatchString(w.Name) || windows[w.Name] || w.Condition == "" || !date(w.ScoredFrom) || !date(w.To) || w.ScoredFrom >= w.To || w.HistoryFrom != "" && (!date(w.HistoryFrom) || w.HistoryFrom > w.ScoredFrom) {
			return errors.New("window needs a distinct name, condition and ordered dates")
		}
		windows[w.Name] = true
		if w.PlannedSessions < backtest.MinPooledSessions || w.Power != backtest.DeclaredPower(w.PlannedSessions, r.K) {
			return fmt.Errorf("window %s must record the power computed for its planned sessions and K", w.Name)
		}
	}
	return nil
}

// warmup is the largest warm-up of the candidates compiled for n assets: a
// pooled gate scores every candidate on the same sessions.
func (g Gate) warmup(n int) (int, error) {
	w := 0
	for _, c := range g.Candidates {
		compiled, err := strategyspec.CompileFor(c.Expression, n)
		if err != nil {
			return 0, fmt.Errorf("candidate %s: %w", c.Name, err)
		}
		if slices.Contains(compiled.Spec().Data, strategy.KindOptionChains) {
			return 0, fmt.Errorf("candidate %s reads option chains, which a run input cannot supply", c.Name)
		}
		w = max(w, compiled.Spec().Warmup)
	}
	return w, nil
}

// Hypothesis returns the named entry.
func (r Registry) Hypothesis(n string) (Hypothesis, error) {
	for _, h := range r.Hypotheses {
		if h.Name == n {
			return h, nil
		}
	}
	return Hypothesis{}, fmt.Errorf("hypothesis %s is not registered in %s", n, r.Programme)
}

// Window returns the named window.
func (g Gate) Window(n string) (Window, error) {
	for _, w := range g.Windows {
		if w.Name == n {
			return w, nil
		}
	}
	return Window{}, fmt.Errorf("window %s is not declared", n)
}

// Digest is the SHA-256 of the entry's canonical JSON without its hold and
// replacement. A run records it.
func (h Hypothesis) Digest() string {
	h.Hold, h.ReplacedBy = "", ""
	raw, _ := json.Marshal(h)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Header is the part of the registry fixed at registration: the programme,
// its decision, K, family, policy and scoring settings.
func (r Registry) Header() string {
	raw, _ := json.Marshal(struct {
		Programme, Decided, Family, Policy, CashSeries, DailyReturnBound string
		K, Lag                                                           int
	}{r.Programme, r.Decided, r.Family, r.Policy, r.CashSeries, r.DailyReturnBound, r.K, r.Lag})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// GateID is the gate and experiment ID a hypothesis runs under.
func (r Registry) GateID(h Hypothesis) string { return r.Programme + "-" + h.Name }

// Budget counts the programme's slots. Spent hypotheses ran before the
// registry; Ran counts runs through it; Open is K less both. Unregistered is
// K less the registered entries.
type Budget struct {
	K            int `json:"k"`
	Registered   int `json:"registered"`
	Unregistered int `json:"unregistered"`
	Spent        int `json:"spent"`
	Ran          int `json:"ran"`
	Open         int `json:"open"`
}

// Budget counts slots given the names of hypotheses that already ran through
// the registry.
func (r Registry) Budget(ran []string) Budget {
	b := Budget{K: r.K, Registered: len(r.Hypotheses), Unregistered: r.K - len(r.Hypotheses)}
	for _, h := range r.Hypotheses {
		switch {
		case h.Spent != nil:
			b.Spent++
		case slices.Contains(ran, h.Name):
			b.Ran++
		}
	}
	b.Open = b.K - b.Spent - b.Ran
	return b
}

// HistoricalTest refuses a historical test of an entry proposed by an agent
// or a model unless it cites a publication dated before the window's first
// scored session (owner decision 9, 2026-12-03). An owner's entry needs no
// citation date. Spent entries never run again, and held entries do not run.
func HistoricalTest(h Hypothesis, w Window) error {
	if h.Spent != nil || h.Gate == nil {
		return fmt.Errorf("hypothesis %s is spent; it never runs again", h.Name)
	}
	if h.Hold != "" {
		return fmt.Errorf("hypothesis %s is on hold: %s", h.Name, h.Hold)
	}
	if h.Proposer.Kind == ProposerOwner {
		return nil
	}
	if h.Citation.Date == "" || h.Citation.Date >= w.ScoredFrom {
		return fmt.Errorf("hypothesis %s was proposed by an %s and has no citation dated before its test window from %s; it may not use historical data", h.Name, h.Proposer.Kind, w.ScoredFrom)
	}
	return nil
}

func date(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}
