package portfolio

import "errors"

// RiskPolicy expresses paper budget limits in basis points of current equity,
// except daily loss (day opening equity) and drawdown (high-water equity).
type RiskPolicy struct {
	ReserveBPS, StockBPS, KalshiBPS         int64
	StockPositionBPS, KalshiPositionBPS     int64
	TradeRiskBPS, DailyLossBPS, DrawdownBPS int64
}

// RiskInput describes one reconciled portfolio in USD micros. OpenRiskMicros
// includes fees and all outstanding worst-case exposure across both venues.
type RiskInput struct {
	EquityMicros, DayOpeningMicros, HighWaterMicros, OpenRiskMicros int64
}

// RiskLimits reports actual losses and caps on new exposure in USD micros.
// A nonempty Reason halts increases across both venues.
type RiskLimits struct {
	ReserveMicros, StockMicros, KalshiMicros  int64
	StockPositionMicros, KalshiPositionMicros int64
	TradeRiskMicros, RemainingRiskMicros      int64
	DailyLossMicros, DrawdownMicros           int64
	Reason                                    string
}

// EvaluateRisk computes ceilings only. It cannot authorize an order, reserve
// funds, or restrict protective reductions. Invalid inputs yield no limits.
func EvaluateRisk(p RiskPolicy, in RiskInput) (RiskLimits, error) {
	for _, rate := range [...]int64{p.ReserveBPS, p.StockBPS, p.KalshiBPS, p.StockPositionBPS,
		p.KalshiPositionBPS, p.TradeRiskBPS, p.DailyLossBPS, p.DrawdownBPS} {
		if rate < 0 || rate > 10_000 {
			return RiskLimits{}, errors.New("managed risk rate outside 0 to 10000 basis points")
		}
	}
	if p.TradeRiskBPS == 0 || p.DailyLossBPS == 0 || p.DrawdownBPS == 0 {
		return RiskLimits{}, errors.New("missing managed trade or loss limit")
	}
	equity := in.EquityMicros
	if equity <= 0 || in.DayOpeningMicros <= 0 || in.HighWaterMicros < max(equity, in.DayOpeningMicros) || in.OpenRiskMicros < 0 {
		return RiskLimits{}, errors.New("invalid managed portfolio risk evidence")
	}

	// Rounding spendable equity down rounds the reserve up.
	spendable := riskShare(equity, 10_000-p.ReserveBPS)
	limits := RiskLimits{
		ReserveMicros:   equity - spendable,
		StockMicros:     min(spendable, riskShare(equity, p.StockBPS)),
		KalshiMicros:    min(spendable, riskShare(equity, p.KalshiBPS)),
		DailyLossMicros: max(0, in.DayOpeningMicros-equity),
		DrawdownMicros:  in.HighWaterMicros - equity,
	}
	limits.StockPositionMicros = min(limits.StockMicros, riskShare(equity, p.StockPositionBPS))
	limits.KalshiPositionMicros = min(limits.KalshiMicros, riskShare(equity, p.KalshiPositionBPS))

	daily := riskShare(in.DayOpeningMicros, p.DailyLossBPS) - limits.DailyLossMicros
	drawdown := riskShare(in.HighWaterMicros, p.DrawdownBPS) - limits.DrawdownMicros
	room := min(daily, drawdown)
	trade := riskShare(equity, p.TradeRiskBPS)
	switch {
	case daily <= 0 && limits.DailyLossMicros > 0:
		limits.Reason = "daily_loss_limit"
	case drawdown <= 0 && limits.DrawdownMicros > 0:
		limits.Reason = "drawdown_limit"
	case room <= 0 || trade == 0 || max(limits.StockPositionMicros, limits.KalshiPositionMicros) == 0:
		limits.Reason = "insufficient_capital"
	case in.OpenRiskMicros >= room:
		limits.Reason = "open_risk_limit"
	default:
		limits.RemainingRiskMicros = room - in.OpenRiskMicros
		limits.TradeRiskMicros = min(trade, limits.RemainingRiskMicros)
	}
	return limits, nil
}

// Splitting the nonnegative amount keeps both products and their sum in
// range for every validated rate, even at the largest int64 balance.
func riskShare(amount, rate int64) int64 {
	return amount/10_000*rate + amount%10_000*rate/10_000
}
