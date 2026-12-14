// Package spec compiles a bounded expression vocabulary into pure strategies.
// The vocabulary is informed by qlib Ref/Mean/Std/Rank and Alpha158 features;
// this is a reviewed subset, not a parser for arbitrary Python or qlib code.
package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/exchangecalendar"
	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy"
	"git.subcult.tv/subculture-collective/mantik/internal/strategy/library"
)

const (
	MaxNodes    = 64
	MaxDepth    = 12
	MaxLookback = 504
	MaxWork     = 200000
)

// Expr is a typed-by-validation tree. Each node has only its operator's fields:
// const uses Value, field, next_session and macro use Field, lag/mean/std/return
// use Window, and all compound operators use Args. cash_rate takes none. No
// symbol strings can name runtime functions.
//
// A macro node reads one accepted RTDSM series (EMPLOY, IPT or PCPI) from the
// vintage known at the decision time. Its offsets count months within that
// one vintage, so windows over a macro-only subtree count months and do not
// add to the bar warm-up.
//
// A cash_rate node reads the run's declared cash-rate series as known at the
// decision time, in percent per year as published. Its offsets count
// observations, so windows over a cash-only subtree count observations and do
// not add to the bar warm-up. A window over a subtree that reads cash_rate
// and any other data is refused.
type Expr struct {
	Op     string  `json:"op"`
	Value  float64 `json:"value,omitempty"`
	Field  string  `json:"field,omitempty"`
	Window int     `json:"window,omitempty"`
	Args   []*Expr `json:"args,omitempty"`
}

// Definition is either an expression recipe or one reviewed library recipe.
// Expression scores normalize to Gross absolute target weight; LongOnly clips
// negative scores to zero. Ineligible/unavailable assets receive zero targets.
//
// The remaining fields are optional and omitted from the identity hash when
// unset, so definitions written before them keep their strategy IDs.
//
//   - Cadence re-targets only on the first decision of each calendar
//     week ("weekly") or month ("monthly"), and holds positions between
//     them. NewYorkCadence uses New York dates. Older definitions use UTC.
//     Empty or "daily" re-targets on every decision.
//   - Top holds the Top highest-scoring assets at score 1 each instead of
//     using the scores as weights, so it needs LongOnly. RankBand, which needs Top, keeps an asset
//     selected at the previous re-target while it still ranks within
//     Top+RankBand; free places go to the best-ranked other assets.
//   - FixedWeight sets each asset's target to its score times FixedWeight,
//     without normalising across assets. The rest of Gross stays in cash. If
//     the absolute targets would exceed Gross, all are scaled down to Gross.
type Definition struct {
	Name           string          `json:"name"`
	Score          *Expr           `json:"score,omitempty"`
	Library        *library.Config `json:"library,omitempty"`
	Gross          float64         `json:"gross"`
	LongOnly       bool            `json:"long_only"`
	Universe       bool            `json:"universe"`
	Cadence        string          `json:"cadence,omitempty"`
	NewYorkCadence bool            `json:"new_york_cadence,omitempty"`
	Top            int             `json:"top,omitempty"`
	RankBand       int             `json:"rank_band,omitempty"`
	FixedWeight    float64         `json:"fixed_weight,omitempty"`
}

// Compiled holds a private copied tree and immutable identity metadata.
type Compiled struct {
	def      Definition
	metadata strategy.Spec
	block    *library.Stock
	cost     int
	cashObs  int
}

// Compile rejects invalid, cyclic, excessive or ill-typed trees with a reason.
// A successful compilation owns a deep copy, so later caller edits have no effect.
// The work budget assumes the largest view, strategy.MaxAssets assets; use
// CompileFor when the run's asset count is known.
func Compile(d Definition) (*Compiled, error) {
	return CompileFor(d, strategy.MaxAssets)
}

// CompileFor compiles for views of at most assets assets: the per-asset work
// budget is MaxWork divided by that count. The count is not part of the
// strategy's identity; Decide still refuses a larger view.
func CompileFor(d Definition, assets int) (*Compiled, error) {
	if assets < 1 || assets > strategy.MaxAssets {
		return nil, errors.New("asset count must be in [1,1000]")
	}
	if !finite(d.Gross) || d.Gross <= 0 || d.Gross > 1 {
		return nil, errors.New("gross must be finite in (0,1]")
	}
	if (d.Score == nil) == (d.Library == nil) {
		return nil, errors.New("choose exactly one expression or library recipe")
	}
	if d.Cadence == "daily" {
		d.Cadence = ""
	}
	if d.Cadence != "" && d.Cadence != "weekly" && d.Cadence != "monthly" {
		return nil, errors.New("cadence must be daily, weekly or monthly")
	}
	if d.NewYorkCadence && d.Cadence == "" {
		return nil, errors.New("New York cadence needs a weekly or monthly expression")
	}
	if d.Top < 0 || d.Top > strategy.MaxAssets || d.RankBand < 0 || d.RankBand > strategy.MaxAssets || d.RankBand > 0 && d.Top == 0 {
		return nil, errors.New("top and rank band must be in [0,1000]; a rank band needs top")
	}
	if d.Top > 0 && !d.LongOnly {
		return nil, errors.New("top holds only long positions; it needs long_only")
	}
	if !finite(d.FixedWeight) || d.FixedWeight < 0 || d.FixedWeight > d.Gross {
		return nil, errors.New("fixed weight must be finite in [0,gross]")
	}
	if d.Library != nil && (d.Cadence != "" || d.Top != 0 || d.FixedWeight != 0) {
		return nil, errors.New("library recipe owns its cadence and weighting")
	}
	data := []string{strategy.KindDailyBars}
	if d.Universe {
		data = append(data, strategy.KindStockUniverse)
	}
	calendar, macro, cash := false, false, false
	count := 0
	path := map[*Expr]bool{}
	warm, cost, cashObs := 0, 1, 0
	var validate func(*Expr, int) (shape, error)
	validate = func(n *Expr, depth int) (shape, error) {
		if n == nil {
			return shape{}, errors.New("nil expression")
		}
		count++
		if depth > MaxDepth || count > MaxNodes || path[n] {
			return shape{}, errors.New("expression exceeds depth/node limit or contains a cycle")
		}
		path[n] = true
		defer delete(path, n)
		arity := 0
		out := shape{kind: "number", work: 1, reads: readsOther}
		window := false
		switch n.Op {
		case "const":
			out.reads = 0
			if !finite(n.Value) || math.Abs(n.Value) > 1e6 {
				return shape{}, errors.New("constant must be finite and bounded")
			}
		case "field":
			if !slices.Contains([]string{"open", "high", "low", "close", "volume"}, n.Field) {
				return shape{}, errors.New("unknown price field")
			}
		case "macro":
			kind, ok := strategy.KindRTDSM(n.Field)
			if !ok {
				return shape{}, errors.New("unknown macro series")
			}
			data = append(data, kind)
			macro = true
			out.reads = readsMacro
		case "cash_rate":
			data = append(data, strategy.KindCashRates)
			cash = true
			out.reads = readsCash
		case "option_iv", "option_delta":
			data = append(data, strategy.KindOptionChains)
		case "next_session":
			if n.Field != "trading_day_of_month" && n.Field != "trading_day_of_month_from_end" {
				return shape{}, errors.New("unknown calendar field")
			}
			calendar = true
		case "lag":
			arity = 1
			window = true
			if n.Window < 1 {
				return shape{}, errors.New("lag must be positive; forward reads are forbidden")
			}
		case "return":
			arity = 1
			window = true
			if n.Window < 1 {
				return shape{}, errors.New("return window must be positive")
			}
		case "mean", "std":
			arity = 1
			window = true
			if n.Window < 2 {
				return shape{}, errors.New("rolling window must be at least 2")
			}
		case "rank", "sign", "abs":
			arity = 1
		case "add", "sub", "mul", "div":
			arity = 2
		case "gt", "lt":
			arity = 2
			out.kind = "bool"
		case "where":
			arity = 3
		default:
			return shape{}, fmt.Errorf("unknown operator %q", n.Op)
		}
		if len(n.Args) != arity || n.Op != "const" && n.Value != 0 || n.Op != "field" && n.Op != "next_session" && n.Op != "macro" && n.Field != "" || !window && n.Window != 0 || window && n.Window > 252 {
			return shape{}, fmt.Errorf("invalid fields/arity/window for %s", n.Op)
		}
		if arity > 0 {
			out.reads = 0
		}
		args := make([]shape, len(n.Args))
		for i, a := range n.Args {
			sh, e := validate(a, depth+1)
			if e != nil {
				return shape{}, e
			}
			want := "number"
			if n.Op == "where" && i == 0 {
				want = "bool"
			}
			if sh.kind != want {
				return shape{}, fmt.Errorf("%s argument %d requires %s", n.Op, i, want)
			}
			args[i] = sh
			out.reads |= sh.reads
			out.work += sh.work
		}
		// A window applies one offset to every leaf below it. Bar sessions
		// and cash observations are both daily but follow different holiday
		// calendars, so a window over cash_rate and other data would pair
		// dates that do not match. It is refused.
		if window && out.reads&readsCash != 0 && out.reads != readsCash {
			return shape{}, fmt.Errorf("%s window mixes cash_rate with other data", n.Op)
		}
		// Bar lookback ignores arguments that read only macro or cash
		// series, and such a node adds none: its offsets count months or
		// observations, not sessions. Month and observation lookback follow
		// only arguments that read a macro series or cash_rate.
		for _, sh := range args {
			if !seriesOnly(sh.reads) {
				out.look = max(out.look, sh.look)
			}
			if sh.reads&readsMacro != 0 {
				out.months = max(out.months, sh.months)
			}
			if sh.reads&readsCash != 0 {
				out.obs = max(out.obs, sh.obs)
			}
		}
		span := 0
		switch n.Op {
		case "lag", "return":
			span = n.Window
		case "mean", "std":
			span = n.Window - 1
			out.work *= n.Window
		}
		if !seriesOnly(out.reads) {
			out.look += span
		}
		if out.reads&readsMacro != 0 {
			out.months += span
		}
		if out.reads&readsCash != 0 {
			out.obs += span
		}
		if out.look > MaxLookback || out.months > MaxLookback || out.obs > MaxLookback || out.work > MaxWork/assets {
			return shape{}, errors.New("expression exceeds lookback or work budget")
		}
		return out, nil
	}
	if d.Score != nil {
		sh, e := validate(d.Score, 1)
		if e != nil {
			return nil, e
		}
		if sh.kind != "number" {
			return nil, errors.New("root score must be numeric")
		}
		warm = sh.look + 1
		cost = sh.work
		if cash {
			cashObs = sh.obs + 1
		}
	}
	var block *library.Stock
	if d.Library != nil {
		var e error
		block, e = library.New(*d.Library)
		if e != nil {
			return nil, e
		}
		s := block.Spec()
		data = s.Data
		warm = s.Warmup
		if d.Gross != d.Library.Gross {
			return nil, errors.New("library and definition gross must match")
		}
		if d.LongOnly || d.Universe {
			return nil, errors.New("library recipe owns its side and universe policy")
		}
	}
	// Validation above bounds encoding and detects cycles before marshaling.
	raw, e := json.Marshal(d)
	if e != nil {
		return nil, e
	}
	sum := sha256.Sum256(raw)
	var owned Definition
	if e := json.Unmarshal(raw, &owned); e != nil {
		return nil, e
	}
	slices.Sort(data)
	data = slices.Compact(data)
	version := "typed-expr-v2"
	if block != nil {
		version += "-" + library.Version
	}
	// A definition that reads the exchange calendar binds its rules.
	if calendar {
		version += "-" + exchangecalendar.Version
	}
	params := map[string]string{"definition_sha256": hex.EncodeToString(sum[:])}
	// A definition that reads RTDSM vintages binds their publication rule. The
	// rule ID is longer than a version may be, so it binds as a parameter,
	// which the strategy ID hashes as it hashes the version.
	if macro {
		params[RTDSMRuleParam] = marketdata.RTDSMMonthlyVintage
	}
	s := strategy.Spec{Name: d.Name, Version: version, Params: params, Data: data, Warmup: warm}
	if e := s.Validate(); e != nil {
		return nil, e
	}
	return &Compiled{def: owned, metadata: s, block: block, cost: cost, cashObs: cashObs}, nil
}

// Spec returns a metadata copy with a content hash of the complete definition.
func (c *Compiled) Spec() strategy.Spec {
	s := c.metadata
	s.Data = slices.Clone(s.Data)
	s.Params = map[string]string{}
	for k, v := range c.metadata.Params {
		s.Params[k] = v
	}
	return s
}

// CashRateObservations is the number of cash-rate observations one decision
// may read: the newest known rate and the ones before it. It is zero when the
// definition does not read cash_rate. A gate uses it to keep enough of the
// series before its first decision.
func (c *Compiled) CashRateObservations() int { return c.cashObs }

// RTDSMRuleParam is the strategy parameter that binds the RTDSM publication
// rule into a definition that reads a macro series.
const RTDSMRuleParam = "rtdsm_rule"

// reads records, as bits, what a subtree reads: macro series, the cash-rate
// series, or bars, calendar or option data. Constants read nothing.
const (
	readsMacro = 1 << iota
	readsCash
	readsOther
)

// seriesOnly reports whether a subtree reads only macro or cash series, whose
// offsets do not count bar sessions.
func seriesOnly(reads int) bool { return reads != 0 && reads&readsOther == 0 }

// shape is a validated subtree: its type, its lookback in bar sessions, macro
// months and cash observations, its work and what it reads.
type shape struct {
	kind              string
	look, months, obs int
	work              int
	reads             int
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

type value struct {
	v  float64
	ok bool
}
type key struct {
	node   *Expr
	asset  string
	offset int
}

// Decide evaluates only the supplied view. The runtime budget also bounds rank
// work across the view's assets. Division by zero and missing data stay missing.
func (c *Compiled) Decide(v strategy.View) (strategy.Decision, error) {
	if c.block != nil {
		return c.block.Decide(v)
	}
	assets := v.Assets()
	if c.def.Universe {
		assets = v.Universe()
	}
	if len(assets)*c.cost > MaxWork {
		return strategy.Decision{}, errors.New("view exceeds expression work budget")
	}
	prior, period, err := c.schedule(v, assets)
	if err != nil {
		return strategy.Decision{}, err
	}
	if c.def.Cadence != "" && prior.Period == period {
		return strategy.Decision{KeepPositions: true, State: v.State()}, nil
	}
	bars := map[string][]bar{}
	for _, a := range assets {
		for _, b := range v.RecentBars(a, c.metadata.Warmup) {
			p := bar{fields: map[string]value{}}
			if b.Raw.AvailableAt.IsZero() || b.Raw.AvailableAt.After(v.At()) || b.Raw.AssetID != a || b.Date > v.At().UTC().Format("2006-01-02") {
				bars[a] = append(bars[a], p)
				continue
			}
			for name, text := range map[string]string{"open": b.Open, "high": b.High, "low": b.Low, "close": b.Close, "volume": b.Volume} {
				n, e := strconv.ParseFloat(text, 64)
				p.fields[name] = value{n, e == nil && finite(n) && (name == "volume" && n >= 0 || name != "volume" && n > 0)}
			}
			bars[a] = append(bars[a], p)
		}
	}
	memo := map[key]value{}
	sessions := &calendarSessions{at: v.At()}
	macros := map[string]*macroSeries{}
	var cash *cashSeries
	var refused error
	steps := 0
	var eval func(*Expr, string, int) value
	eval = func(n *Expr, a string, offset int) value {
		steps++
		if steps > MaxWork || refused != nil {
			return value{}
		}
		k := key{n, a, offset}
		if old, ok := memo[k]; ok {
			return old
		}
		out := value{}
		defer func() { memo[k] = out }()
		arg := func(i int) value { return eval(n.Args[i], a, offset) }
		switch n.Op {
		case "const":
			out = value{n.Value, true}
		case "field":
			idx := len(bars[a]) - 1 - offset
			if idx >= 0 && idx < len(bars[a]) {
				out = bars[a][idx].fields[n.Field]
			}
		case "option_iv", "option_delta":
			if offset != 0 {
				break
			}
			chain, ok := v.OptionChain(a)
			if !ok {
				break
			}
			sum, count := 0.0, 0
			for _, e := range chain.Entries {
				if e.EstimateStatus == "ok" {
					x := e.IV
					if n.Op == "option_delta" {
						x = e.Greeks.Delta
					}
					sum += x
					count++
				}
			}
			if count > 0 {
				out = value{sum / float64(count), true}
			}
		case "next_session":
			out = sessions.value(n.Field, offset)
		case "macro":
			m, ok := macros[n.Field]
			if !ok {
				m = readMacro(v, n.Field)
				macros[n.Field] = m
			}
			out = m.value(offset)
		case "cash_rate":
			if cash == nil {
				cash = readCash(v)
			}
			out, refused = cash.value(offset)
		case "lag":
			out = eval(n.Args[0], a, offset+n.Window)
		case "mean", "std":
			sum := 0.0
			xs := make([]float64, n.Window)
			for i := range xs {
				x := eval(n.Args[0], a, offset+i)
				if !x.ok {
					return value{}
				}
				xs[i] = x.v
				sum += x.v
			}
			mean := sum / float64(n.Window)
			out = value{mean, true}
			if n.Op == "std" {
				variance := 0.0
				for _, x := range xs {
					variance += (x - mean) * (x - mean)
				}
				out.v = math.Sqrt(variance / float64(n.Window))
			}
		case "return":
			x, y := arg(0), eval(n.Args[0], a, offset+n.Window)
			if x.ok && y.ok && y.v != 0 {
				out = value{x.v/y.v - 1, true}
			}
		case "rank":
			// Evaluate and sort the whole cross-section once. Populate memo for
			// every asset, including unavailable values, so later requests for
			// this node/offset do not rescan all assets.
			type ranked struct {
				asset string
				v     float64
			}
			xs := make([]ranked, 0, len(assets))
			for _, other := range assets {
				y := eval(n.Args[0], other, offset)
				memo[key{n, other, offset}] = value{}
				if y.ok {
					xs = append(xs, ranked{other, y.v})
				}
			}
			slices.SortFunc(xs, func(a, b ranked) int {
				steps++
				if a.v < b.v {
					return -1
				}
				if a.v > b.v {
					return 1
				}
				return strings.Compare(a.asset, b.asset)
			})
			if steps > MaxWork {
				return value{}
			}
			for i := 0; i < len(xs); {
				j := i + 1
				for j < len(xs) && xs[j].v == xs[i].v {
					j++
				}
				rank := (float64(i+1) + float64(j)) / 2 / float64(len(xs))
				for _, x := range xs[i:j] {
					steps++
					memo[key{n, x.asset, offset}] = value{rank, true}
				}
				i = j
			}
			out = memo[k]
		case "sign", "abs":
			out = arg(0)
			if n.Op == "abs" {
				out.v = math.Abs(out.v)
			} else if out.v > 0 {
				out.v = 1
			} else if out.v < 0 {
				out.v = -1
			}
		case "where":
			cond := arg(0)
			if cond.ok {
				if cond.v != 0 {
					out = arg(1)
				} else {
					out = arg(2)
				}
			}
		default:
			x, y := arg(0), arg(1)
			if x.ok && y.ok {
				out = value{ok: true}
				switch n.Op {
				case "add":
					out.v = x.v + y.v
				case "sub":
					out.v = x.v - y.v
				case "mul":
					out.v = x.v * y.v
				case "div":
					if y.v == 0 {
						out.ok = false
					} else {
						out.v = x.v / y.v
					}
				case "gt":
					if x.v > y.v {
						out.v = 1
					}
				case "lt":
					if x.v < y.v {
						out.v = 1
					}
				}
			}
		}
		if !finite(out.v) {
			out = value{}
		}
		return out
	}
	scores := map[string]float64{}
	gross := 0.0
	raw := map[string]float64{}
	for _, a := range assets {
		x := eval(c.def.Score, a, 0)
		if x.ok {
			raw[a] = x.v
			if c.def.LongOnly {
				x.v = max(0, x.v)
			}
			scores[a] = x.v
			gross += math.Abs(x.v)
		}
	}
	if refused != nil {
		return strategy.Decision{}, refused
	}
	if steps > MaxWork {
		return strategy.Decision{}, errors.New("expression work budget exhausted")
	}
	next := scheduleState{Period: period}
	if c.def.Top > 0 {
		next.Selected = c.selectTop(raw, prior.Selected)
		scores, gross = map[string]float64{}, float64(len(next.Selected))
		for _, a := range next.Selected {
			scores[a] = 1
		}
		if c.def.RankBand == 0 {
			next.Selected = nil
		}
	}
	d := strategy.Decision{}
	if c.def.FixedWeight > 0 {
		d.Targets = c.fixedTargets(assets, scores)
	} else if gross > 0 && finite(gross) {
		for _, a := range assets {
			w := math.Trunc(scores[a]/gross*c.def.Gross*1e12) / 1e12
			if w != 0 {
				d.Targets = append(d.Targets, strategy.Target{Asset: a, Weight: strconv.FormatFloat(w, 'f', 12, 64)})
			}
		}
	}
	// Definitions without a cadence or rank band keep no state, as before.
	if c.def.Cadence != "" || c.def.RankBand > 0 {
		if d.State, err = json.Marshal(next); err != nil {
			return strategy.Decision{}, err
		}
	}
	return d, nil
}

// scheduleState is the decision state of a definition with a cadence or a
// rank band: the period of the last re-target and the assets it selected.
type scheduleState struct {
	Period   string   `json:"period,omitempty"`
	Selected []string `json:"selected,omitempty"`
}

// schedule reads the previous re-target's state and names the current
// period. A held asset that has left the view forces a re-target, as it does
// for library recipes, so the period is reported as new.
func (c *Compiled) schedule(v strategy.View, assets []string) (scheduleState, string, error) {
	var prior scheduleState
	if c.def.Cadence == "" && c.def.RankBand == 0 {
		return prior, "", nil
	}
	if state := v.State(); len(state) > 0 {
		if err := json.Unmarshal(state, &prior); err != nil || len(prior.Selected) > strategy.MaxAssets {
			return prior, "", errors.New("invalid expression schedule state")
		}
	}
	period := ""
	at := v.At().UTC()
	if c.def.NewYorkCadence {
		at = exchangecalendar.NewYork(at)
	}
	switch c.def.Cadence {
	case "monthly":
		period = at.Format("2006-01")
	case "weekly":
		y, w := at.ISOWeek()
		period = fmt.Sprintf("%04d-W%02d", y, w)
	}
	for _, p := range v.Positions() {
		if q, err := strconv.ParseFloat(p.Quantity, 64); err != nil || q != 0 && !slices.Contains(assets, p.Asset) {
			prior.Period = ""
		}
	}
	return prior, period, nil
}

// selectTop keeps previously selected assets that still rank within
// Top+RankBand, then fills the remaining places in rank order. Higher scores
// rank first; ties go to the lower asset ID. Assets without a score are not
// ranked.
func (c *Compiled) selectTop(raw map[string]float64, previous []string) []string {
	ranked := make([]string, 0, len(raw))
	for a := range raw {
		ranked = append(ranked, a)
	}
	slices.SortFunc(ranked, func(a, b string) int {
		if raw[a] != raw[b] {
			if raw[a] > raw[b] {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	selected := []string{}
	for i, a := range ranked {
		if i < c.def.Top+c.def.RankBand && slices.Contains(previous, a) && len(selected) < c.def.Top {
			selected = append(selected, a)
		}
	}
	for _, a := range ranked {
		if len(selected) >= c.def.Top {
			break
		}
		if !slices.Contains(selected, a) {
			selected = append(selected, a)
		}
	}
	slices.Sort(selected)
	return selected
}

// fixedTargets gives each asset its score times FixedWeight, with no
// normalisation. Only when the absolute targets exceed Gross are they scaled
// down to it. Numbers are read at their shortest decimal form, so a declared
// 0.3 is exactly 0.3; exact arithmetic and truncation keep the rendered sum
// within Gross.
func (c *Compiled) fixedTargets(assets []string, scores map[string]float64) []strategy.Target {
	weight, limit := exact(c.def.FixedWeight), exact(c.def.Gross)
	ws := map[string]*big.Rat{}
	total := new(big.Rat)
	for _, a := range assets {
		if x := scores[a]; x != 0 {
			ws[a] = new(big.Rat).Mul(exact(x), weight)
			total.Add(total, new(big.Rat).Abs(ws[a]))
		}
	}
	scale := big.NewRat(1, 1)
	if total.Cmp(limit) > 0 {
		scale.Quo(limit, total)
	}
	unit := big.NewInt(1_000_000_000_000)
	out := []strategy.Target{}
	for _, a := range assets {
		w, ok := ws[a]
		if !ok {
			continue
		}
		w.Mul(w, scale)
		n := new(big.Int).Mul(w.Num(), unit)
		n.Quo(n, w.Denom()) // truncates toward zero
		if n.Sign() != 0 {
			out = append(out, strategy.Target{Asset: a, Weight: new(big.Rat).SetFrac(n, unit).FloatString(12)})
		}
	}
	return out
}

type bar struct{ fields map[string]value }

// calendarSessions serves next_session values. Offset 0 is the session at
// whose open the decision fills: the first exchange session whose 09:30 New
// York open is after the decision time. Offset k is the k-th session before
// it. Every value comes from the exchange calendar as it stood at the
// decision time, so it is the same for every asset and reads no bar.
type calendarSessions struct {
	at   time.Time
	days []time.Time
	done bool
}

func (c *calendarSessions) value(field string, offset int) value {
	known := exchangecalendar.At(c.at)
	for len(c.days) <= offset && !c.done {
		var d time.Time
		var ok bool
		if len(c.days) == 0 {
			d, ok = exchangecalendar.NextOpen(c.at)
		} else {
			d, ok = known.Previous(c.days[len(c.days)-1])
		}
		if !ok {
			c.done = true
			break
		}
		c.days = append(c.days, d)
	}
	if offset >= len(c.days) {
		return value{}
	}
	start, end := known.InMonth(c.days[offset])
	if field == "trading_day_of_month_from_end" {
		start = end
	}
	return value{float64(start), start > 0}
}

// macroSeries serves macro values from the one vintage of a series known at
// the decision time. Offset 0 is the vintage's latest observation; offset k is
// the observation k months before it in the same vintage. A month the vintage
// does not hold, or a series without a vintage, is missing. Every asset reads
// the same value.
type macroSeries struct {
	latest time.Time
	values map[string]value
}

func readMacro(v strategy.View, series string) *macroSeries {
	m := &macroSeries{values: map[string]value{}}
	vintage, ok := v.MacroVintage(series)
	if !ok || len(vintage.Observations) == 0 {
		return m
	}
	last, err := time.Parse("2006-01", vintage.Observations[len(vintage.Observations)-1].Month)
	if err != nil {
		return m
	}
	m.latest = last
	for _, o := range vintage.Observations {
		x, err := strconv.ParseFloat(o.Value, 64)
		m.values[o.Month] = value{x, err == nil && finite(x) && x > 0}
	}
	return m
}

func (m *macroSeries) value(offset int) value {
	if m.latest.IsZero() {
		return value{}
	}
	return m.values[m.latest.AddDate(0, -offset, 0).Format("2006-01")]
}

// cashSeries serves cash_rate values from the run's cash-rate series as known
// at the decision time. Offset 0 is the newest-dated known rate, which
// marketdata.CashRates.KnownAt refuses when none is known or it is older than
// marketdata.MaxCashRateAge. Offset k is the k-th known rate before it.
// Every asset reads the same value. A read the series cannot serve refuses
// the decision rather than leaving a missing value: with no target, a
// strategy that holds cash in one state would act on a gap.
type cashSeries struct {
	cash marketdata.CashRates
	err  error
}

func readCash(v strategy.View) *cashSeries {
	c, ok := v.CashRates()
	if !ok {
		return &cashSeries{err: fmt.Errorf("%w: cash_rate needs the run's cash-rate series", marketdata.ErrCashRate)}
	}
	if _, err := c.KnownAt(v.At()); err != nil {
		return &cashSeries{err: err}
	}
	return &cashSeries{cash: c}
}

func (c *cashSeries) value(offset int) (value, error) {
	if c.err != nil {
		return value{}, c.err
	}
	i := len(c.cash.Rates) - 1 - offset
	if i < 0 {
		return value{}, fmt.Errorf("%w: %s has %d rates known at the decision; the expression reads %d", marketdata.ErrCashRate, c.cash.Series, len(c.cash.Rates), offset+1)
	}
	r := c.cash.Rates[i]
	x, err := strconv.ParseFloat(r.Percent, 64)
	if err != nil || !finite(x) {
		return value{}, fmt.Errorf("%w: %s %s percent %q", marketdata.ErrCashRate, c.cash.Series, r.Date, r.Percent)
	}
	return value{x, true}, nil
}

// exact reads a finite float at its shortest decimal representation.
func exact(x float64) *big.Rat {
	r, _ := new(big.Rat).SetString(strconv.FormatFloat(x, 'g', -1, 64))
	return r
}

// Parse accepts only a bounded JSON definition with no unknown fields.
func Parse(raw []byte) (*Compiled, error) {
	if len(raw) > strategy.MaxStateBytes {
		return nil, errors.New("spec exceeds 64 KiB")
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	var d Definition
	if e := decoder.Decode(&d); e != nil {
		return nil, e
	}
	if decoder.More() {
		return nil, errors.New("trailing spec content")
	}
	var extra any
	if e := decoder.Decode(&extra); e != io.EOF {
		return nil, errors.New("trailing or malformed spec content")
	}
	return Compile(d)
}
