package kalshi

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

const makerTicker = "KXLS-E1-B1"

// printFixture stores a longshot market whose placement book shows 40
// contracts bid for NO at 0.95 and 50 for YES at 0.03, and opens a $10,000
// book with one $1,000 sleeve.
func printFixture(t *testing.T) (cycleStore, *PaperBook) {
	t.Helper()
	s := cycleStore{storage.NewMemory()}
	recordMarket(t, s, makerTicker, cycleStart.Add(6*time.Hour), cycleStart.Add(-2*time.Minute))
	p := newPaperBook(t, s.Memory, 10000*dollarMicros)
	if err := p.OpenSleeve("rehearsal", storage.KalshiSleeveRehearsal, 1000*dollarMicros, cycleStart.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	return s, p
}

// placeMaker rests a post-only buy placed at cycleStart for an hour,
// decided from the stored book.
func placeMaker(t *testing.T, s cycleStore, p *PaperBook, id, side, limit string, contracts int64) {
	t.Helper()
	ctx := context.Background()
	markets, _ := s.KalshiMarketsAsOf(ctx, cycleStart)
	books, _ := s.KalshiBooksAsOf(ctx, makerTicker, cycleStart)
	e, _, _ := s.KalshiEventAsOf(ctx, "KXLS-E1", cycleStart)
	if len(markets) != 1 || len(books) != 1 {
		t.Fatalf("fixture %d markets, %d books", len(markets), len(books))
	}
	price, _ := micros(limit)
	in := RecipeIntent{Order: SimOrder{ID: id, MarketTicker: makerTicker, Side: side, Action: "buy", Limit: limit, Contracts: contracts, At: cycleStart}, PostOnly: true, ExpiresAt: cycleStart.Add(time.Hour), ReservedMicros: contracts * (price + 10000)}
	if err := p.PlaceIntent("rehearsal", in, markets[0].SHA256, e.SHA256, books[0].SHA256); err != nil {
		t.Fatal(err)
	}
}

// recordPrint stores one public trade print. yes is the YES price; the NO
// price is its complement.
func recordPrint(t *testing.T, s cycleStore, id string, at time.Time, yes, count, taker string) {
	t.Helper()
	y, _ := micros(yes)
	no := big.NewRat(dollarMicros-y, dollarMicros).FloatString(4)
	raw := fmt.Sprintf(`{"trade_id":%q,"ticker":%q,"created_time":%q,"yes_price_dollars":%q,"no_price_dollars":%q,"count_fp":%q,"taker_side":%q}`, id, makerTicker, at.Format(time.RFC3339Nano), yes, no, count, taker)
	trade, err := storage.NewKalshiTrade(raw, "KXLS", simHash("page "+id), at.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordKalshiTrades(context.Background(), []storage.KalshiTrade{trade}); err != nil {
		t.Fatal(err)
	}
}

func fillMakers(t *testing.T, s cycleStore, p *PaperBook, now time.Time) MakerFillOutcome {
	t.Helper()
	out, err := FillMakersFromPrints(context.Background(), s, p, "rehearsal", now)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sleeveReport(p *PaperBook) NotionalReport { return p.Report().Sleeves[0].Report }

// assertReplays saves the book and checks a reload reports the same.
func assertReplays(t *testing.T, s cycleStore, p *PaperBook) {
	t.Helper()
	ctx := context.Background()
	if err := p.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	loaded, err := OpenPaperBook(ctx, s, "kalshi-paper")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(p.Report())
	b, _ := json.Marshal(loaded.Report())
	if string(a) != string(b) {
		t.Fatalf("replay differs:\n%s\n%s", a, b)
	}
}

func TestMakerFillWaitsBehindTheDisplayedQueue(t *testing.T) {
	s, p := printFixture(t)
	placeMaker(t, s, p, "q1", "no", "0.95", 10)

	// A NO buy at 0.95 waits behind the 40 displayed at 0.95. Prints where
	// the taker bought YES at YES 0.05 trade NO bids at 0.95: 30 then 15
	// leave 5 for the order.
	recordPrint(t, s, "t1", cycleStart.Add(time.Minute), "0.05", "30.00", "yes")
	recordPrint(t, s, "t2", cycleStart.Add(2*time.Minute), "0.05", "15.00", "yes")
	out := fillMakers(t, s, p, cycleStart.Add(5*time.Minute))
	r := sleeveReport(p)
	if len(out.Filled) != 1 || r.Positions[makerTicker+"/no"] != 5 || len(r.MakerFills) != 1 {
		t.Fatalf("first fill %+v %+v", out, r)
	}
	f := r.MakerFills[0]
	if f.Contracts != 5 || f.PriceMicros != 950000 || f.FeeMicros != 0 || f.QueueAhead != "40.000000" || len(f.Prints) != 1 || f.Prints[0].TradeID != "t2" || f.Limitation != MakerFillLimitation || f.Model != MakerFillModel || f.FeeType != "quadratic" {
		t.Fatalf("fill %+v", f)
	}
	if r.CashMicros != 1000*dollarMicros-5*950000 || r.ReservedMicros != 5*960000 || !r.Fills[0].Maker {
		t.Fatalf("cash %d reserved %d", r.CashMicros, r.ReservedMicros)
	}
	if state, _ := p.SleeveState("rehearsal"); len(state.Resting) != 1 || state.Resting[0].Contracts != 5 {
		t.Fatalf("resting %+v", state.Resting)
	}

	// The next cycle with no new prints fills nothing: t1 and t2 are not
	// counted again.
	if out := fillMakers(t, s, p, cycleStart.Add(10*time.Minute)); len(out.Filled) != 0 || sleeveReport(p).Positions[makerTicker+"/no"] != 5 {
		t.Fatalf("repeat %+v", out)
	}
	assertReplays(t, s, p)

	// 10 more trade at the level; the order needs 5 of them.
	recordPrint(t, s, "t3", cycleStart.Add(12*time.Minute), "0.05", "10.00", "yes")
	p, _ = OpenPaperBook(context.Background(), s, "kalshi-paper")
	fillMakers(t, s, p, cycleStart.Add(15*time.Minute))
	r = sleeveReport(p)
	if r.Positions[makerTicker+"/no"] != 10 || len(r.MakerFills) != 2 || r.MakerFills[1].Contracts != 5 || r.MakerFills[1].Prints[0].TradeID != "t3" || r.ReservedMicros != 0 {
		t.Fatalf("second fill %+v", r)
	}
	if state, _ := p.SleeveState("rehearsal"); len(state.Resting) != 0 {
		t.Fatalf("filled order still rests %+v", state.Resting)
	}
	assertReplays(t, s, p)
}

func TestMakerFillThroughPriceClearsTheLevel(t *testing.T) {
	s, p := printFixture(t)
	placeMaker(t, s, p, "q1", "no", "0.95", 10)
	// One contract at NO 0.94 means every NO bid at 0.95 traded first.
	recordPrint(t, s, "t1", cycleStart.Add(time.Minute), "0.06", "1.00", "yes")
	fillMakers(t, s, p, cycleStart.Add(5*time.Minute))
	r := sleeveReport(p)
	if r.Positions[makerTicker+"/no"] != 10 || len(r.MakerFills) != 1 || !r.MakerFills[0].Prints[0].Through || r.MakerFills[0].PriceMicros != 950000 {
		t.Fatalf("through fill %+v", r)
	}
	assertReplays(t, s, p)
}

func TestMakerFillIgnoresPrintsThatCannotReachTheOrder(t *testing.T) {
	s, p := printFixture(t)
	placeMaker(t, s, p, "q1", "no", "0.95", 10)
	recordPrint(t, s, "before", cycleStart.Add(-time.Second), "0.06", "100.00", "yes") // before placement
	recordPrint(t, s, "at", cycleStart, "0.06", "100.00", "yes")                       // at placement
	recordPrint(t, s, "side", cycleStart.Add(time.Minute), "0.06", "100.00", "no")     // the taker bought NO: YES bids traded
	recordPrint(t, s, "better", cycleStart.Add(time.Minute), "0.04", "100.00", "yes")  // NO 0.96: a better bid traded
	recordPrint(t, s, "queue", cycleStart.Add(time.Minute), "0.05", "40.00", "yes")    // only the queue ahead
	recordPrint(t, s, "late", cycleStart.Add(time.Hour), "0.06", "100.00", "yes")      // at expiry
	if out := fillMakers(t, s, p, cycleStart.Add(2*time.Hour)); len(out.Filled) != 0 || len(sleeveReport(p).MakerFills) != 0 {
		t.Fatalf("filled from prints that cannot reach it: %+v", sleeveReport(p).MakerFills)
	}
	// A print made before now but after this cycle's clock waits for the next.
	recordPrint(t, s, "next", cycleStart.Add(3*time.Minute), "0.06", "1.00", "yes")
	if out := fillMakers(t, s, p, cycleStart.Add(3*time.Minute)); len(out.Filled) != 0 {
		t.Fatalf("print at the clock counted %+v", out)
	}
}

func TestMakerFillYesBuyIsHitByTakersOfNo(t *testing.T) {
	s, p := printFixture(t)
	// A YES buy at 0.03 waits behind 50: a taker who bought NO at 0.97
	// traded YES bids at 0.03. Fractional counts floor to whole contracts.
	placeMaker(t, s, p, "y1", "yes", "0.03", 5)
	recordPrint(t, s, "t1", cycleStart.Add(time.Minute), "0.03", "51.50", "no")
	recordPrint(t, s, "t2", cycleStart.Add(time.Minute), "0.03", "100.00", "yes")
	fillMakers(t, s, p, cycleStart.Add(5*time.Minute))
	if r := sleeveReport(p); r.Positions[makerTicker+"/yes"] != 1 || r.MakerFills[0].Prints[0].TradeID != "t1" {
		t.Fatalf("partial YES fill %+v", r)
	}
	recordPrint(t, s, "t3", cycleStart.Add(6*time.Minute), "0.03", "1.50", "no")
	fillMakers(t, s, p, cycleStart.Add(10*time.Minute))
	if r := sleeveReport(p); r.Positions[makerTicker+"/yes"] != 3 || r.MakerFills[1].Contracts != 2 {
		t.Fatalf("second YES fill %+v", r)
	}
	assertReplays(t, s, p)
}

func TestMakerFillNetsAgainstTheOppositePosition(t *testing.T) {
	s, p := printFixture(t)
	placeMaker(t, s, p, "y1", "yes", "0.03", 4)
	placeMaker(t, s, p, "n1", "no", "0.95", 10)
	recordPrint(t, s, "t1", cycleStart.Add(time.Minute), "0.02", "1.00", "no")    // clears YES 0.03
	recordPrint(t, s, "t2", cycleStart.Add(2*time.Minute), "0.06", "1.00", "yes") // clears NO 0.95
	fillMakers(t, s, p, cycleStart.Add(5*time.Minute))
	r := sleeveReport(p)
	// 4 YES then 10 NO: 4 pairs return $4, leaving 6 NO.
	if r.Positions[makerTicker+"/no"] != 6 || r.Positions[makerTicker+"/yes"] != 0 || r.NettedMicros != 4*dollarMicros || r.MakerFills[1].NettedContracts != 4 {
		t.Fatalf("netting %+v", r)
	}
	if want := 1000*dollarMicros - 4*30000 - 10*950000 + 4*dollarMicros; r.CashMicros != want {
		t.Fatalf("cash %d, want %d", r.CashMicros, want)
	}
	assertReplays(t, s, p)

	// Settlement NO pays the 6 left; realized counts the netted pairs.
	recordResult(t, s, makerTicker, cycleStart.Add(6*time.Hour), "no")
	p, _ = OpenPaperBook(context.Background(), s, "kalshi-paper")
	at := cycleStart.Add(8 * time.Hour)
	if err := p.SettleResult(context.Background(), s, "rehearsal", makerTicker, at); err != nil {
		t.Fatal(err)
	}
	realized, _ := p.SleeveRealized("rehearsal", cycleStart)
	if want := int64(6*dollarMicros + 4*dollarMicros - 4*30000 - 10*950000); realized != want {
		t.Fatalf("realized %d, want %d", realized, want)
	}
}

func TestMakerFee(t *testing.T) {
	two := big.NewRat(2, 1)
	// A quadratic series charges makers nothing, whatever its multiplier.
	if fee, err := makerFee(950000, 10, "quadratic", two); err != nil || fee != 0 {
		t.Fatalf("quadratic %d %v", fee, err)
	}
	// 0.0175 × 2 × 10 × 0.95 × 0.05 = $0.016625, and the balance change
	// aligns down to $0.0001: $0.0167.
	for _, kind := range []string{"quadratic_with_maker_fees", "quadratic_with_combo_maker_fees"} {
		if fee, err := makerFee(950000, 10, kind, two); err != nil || fee != 16700 {
			t.Fatalf("%s %d %v", kind, fee, err)
		}
	}
	if _, err := makerFee(950000, 10, "flat", two); err == nil {
		t.Fatal("flat fee accepted")
	}
}

func TestMakerFillChargesTheSeriesMakerFee(t *testing.T) {
	s, p := printFixture(t)
	placeMaker(t, s, p, "q1", "no", "0.95", 10)
	// A later event observation overrides the fee type to charge makers.
	raw := `{"event":{"event_ticker":"KXLS-E1","series_ticker":"KXLS","mutually_exclusive":true,"fee_type_override":"quadratic_with_maker_fees","fee_multiplier_override":2}}`
	e := EventObservation{Ticker: "KXLS-E1", Original: raw, SHA256: simHash(raw), ObservedAt: cycleStart.Add(30 * time.Second)}
	record, err := e.StorageRecord()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordKalshiEvents(context.Background(), []storage.KalshiEvent{record}); err != nil {
		t.Fatal(err)
	}
	recordPrint(t, s, "t1", cycleStart.Add(time.Minute), "0.06", "1.00", "yes")
	fillMakers(t, s, p, cycleStart.Add(5*time.Minute))
	r := sleeveReport(p)
	if f := r.MakerFills[0]; f.FeeMicros != 16700 || f.FeeType != "quadratic_with_maker_fees" || f.FeeMultiplier != "2" || f.EventSHA256 != e.SHA256 || r.FeesMicros != 16700 {
		t.Fatalf("maker fee %+v", f)
	}
	assertReplays(t, s, p)
}

func TestMakerFillCancelsWithoutItsPlacementBook(t *testing.T) {
	s, p := printFixture(t)
	ctx := context.Background()
	markets, _ := s.KalshiMarketsAsOf(ctx, cycleStart)
	e, _, _ := s.KalshiEventAsOf(ctx, "KXLS-E1", cycleStart)
	in := RecipeIntent{Order: SimOrder{ID: "q1", MarketTicker: makerTicker, Side: "no", Action: "buy", Limit: "0.95", Contracts: 10, At: cycleStart}, PostOnly: true, ExpiresAt: cycleStart.Add(time.Hour), ReservedMicros: 10 * dollarMicros}
	if err := p.PlaceIntent("rehearsal", in, markets[0].SHA256, e.SHA256, simHash("unknown book")); err != nil {
		t.Fatal(err)
	}
	recordPrint(t, s, "t1", cycleStart.Add(time.Minute), "0.06", "1.00", "yes")
	out := fillMakers(t, s, p, cycleStart.Add(5*time.Minute))
	if !reflect.DeepEqual(out.Cancelled, []CycleCancel{{"q1", "fill_evidence_unavailable"}}) || len(out.Filled) != 0 {
		t.Fatalf("outcome %+v", out)
	}
}

func TestMakerFillReplayRefusesATamperedFill(t *testing.T) {
	s, p := printFixture(t)
	placeMaker(t, s, p, "q1", "no", "0.95", 10)
	recordPrint(t, s, "t1", cycleStart.Add(time.Minute), "0.06", "1.00", "yes")
	fillMakers(t, s, p, cycleStart.Add(5*time.Minute))
	f := sleeveReport(p).MakerFills[0]
	book, err := NewNotionalBook(1000 * dollarMicros)
	if err != nil {
		t.Fatal(err)
	}
	q := p.sleeves["rehearsal"].book.makers["q1"]
	q.Active, q.FilledContracts, q.ReservedMicros = true, 0, 10*960000
	if err := book.restoreMaker(q); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*MakerFill){
		"fee":       func(f *MakerFill) { f.FeeMicros = 1 },
		"price":     func(f *MakerFill) { f.PriceMicros = 940000 },
		"too many":  func(f *MakerFill) { f.Contracts = 11 },
		"taker":     func(f *MakerFill) { f.Prints[0].TakerSide = "no" },
		"no prints": func(f *MakerFill) { f.Prints = nil },
		"limit":     func(f *MakerFill) { f.Limitation = "" },
	} {
		bad := f
		bad.Prints = append([]MakerPrint(nil), f.Prints...)
		change(&bad)
		if err := book.replayMakerFill(bad, bad.evidence()); err == nil {
			t.Fatalf("%s: tampered fill replayed", name)
		}
	}
	if err := book.replayMakerFill(f, f.evidence()[:2]); err == nil {
		t.Fatal("fill with wrong evidence replayed")
	}
	if err := book.replayMakerFill(f, f.evidence()); err != nil {
		t.Fatal(err)
	}
}

func TestCycleRunsTheMakerFillPass(t *testing.T) {
	s := cycleStore{storage.NewMemory()}
	recordMarket(t, s, makerTicker, cycleStart.Add(6*time.Hour), cycleStart.Add(-2*time.Minute))
	opts := cycleBook(t, s, longshotWith(t, "maker", 25*dollarMicros))
	opts.MakerFills = FillMakersFromPrints

	// The maker recipe bids NO at 0.96, one cent above the book, so nothing
	// is displayed ahead of it.
	r, p := cycle(t, s, opts, cycleStart)
	if len(r.Sleeves[0].Placed) != 1 {
		t.Fatalf("maker intent %+v", r.Sleeves[0])
	}
	state, _ := p.SleeveState("rehearsal")
	contracts := state.Resting[0].Contracts
	recordPrint(t, s, "t1", cycleStart.Add(time.Minute), "0.04", "3.00", "yes")
	recordBook(t, s, makerTicker, cycleStart.Add(4*time.Minute))
	r, p = cycle(t, s, opts, cycleStart.Add(5*time.Minute))
	if r.Sleeves[0].MakerFilled != 1 || sleeveReport(p).Positions[makerTicker+"/no"] != min(3, contracts) {
		t.Fatalf("maker fill cycle %+v, report %+v", r.Sleeves[0], sleeveReport(p))
	}
	// A rerun at the same clock repeats nothing.
	version := p.Version()
	if r, p = cycle(t, s, opts, cycleStart.Add(5*time.Minute)); r.Sleeves[0].MakerFilled != 0 || p.Version() != version {
		t.Fatalf("rerun %+v", r.Sleeves[0])
	}
}

func TestMakerFeeIgnoresSeriesChangeAfterPrint(t *testing.T) {
	s, p := printFixture(t)
	placeMaker(t, s, p, "q1", "no", "0.95", 10)
	recordPrint(t, s, "t1", cycleStart.Add(time.Minute), "0.06", "10.00", "yes")
	series := strings.Replace(longshotSeries, "quadratic", "quadratic_with_maker_fees", 1)
	m := longshotMarket(makerTicker, "KXLS-E1", series, cycleStart.Add(6*time.Hour), cycleStart.Add(2*time.Minute))
	if _, err := s.RecordKalshiData(context.Background(), []storage.KalshiMarket{m}, nil); err != nil {
		t.Fatal(err)
	}
	fillMakers(t, s, p, cycleStart.Add(5*time.Minute))
	fills := sleeveReport(p).MakerFills
	if len(fills) != 1 || fills[0].FeeMicros != 0 || fills[0].SeriesSHA256 != simHash(longshotSeries) {
		t.Fatalf("wrong print-time terms: %+v", fills)
	}
	assertReplays(t, s, p)
}

// PostgreSQL keeps microseconds for the command clock while the payload keeps
// nanoseconds. The recorded fill must still replay.
func TestMakerFillReplaysAfterMicrosecondStorage(t *testing.T) {
	s, p := printFixture(t)
	placeMaker(t, s, p, "q1", "no", "0.95", 10)
	recordPrint(t, s, "t1", cycleStart.Add(time.Minute), "0.06", "1.00", "yes")
	fillMakers(t, s, p, cycleStart.Add(5*time.Minute+659*time.Nanosecond))
	if err := p.Save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	log, err := s.KalshiBookLog(t.Context(), p.ID())
	if err != nil {
		t.Fatal(err)
	}
	shift := func(by time.Duration) storage.KalshiBookLog {
		out := log
		out.Commands = slices.Clone(log.Commands)
		for i := range out.Commands {
			out.Commands[i].At = out.Commands[i].At.Truncate(time.Microsecond)
			if out.Commands[i].Kind == storage.KalshiBookFill {
				out.Commands[i].At = out.Commands[i].At.Add(by)
			}
		}
		return out
	}
	if _, err = LoadPaperBook(shift(0)); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadPaperBook(shift(time.Microsecond)); err == nil {
		t.Fatal("fill with another clock replayed")
	}
}
