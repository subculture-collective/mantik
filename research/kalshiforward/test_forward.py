import datetime
import unittest

import forward

AT = datetime.datetime(2026, 12, 23, 19, 30, tzinfo=datetime.timezone.utc)


def market(ticker, bid="0.40", ask="0.44", opened="2026-12-23T10:00:00Z", closes="2026-12-30T10:00:00Z", **more):
    return {"ticker": ticker, "event_ticker": ticker.rsplit("-", 1)[0], "yes_bid_dollars": bid, "yes_ask_dollars": ask, "open_time": opened, "close_time": closes, **more}


def event(category, *markets):
    return {"event_ticker": markets[0]["event_ticker"], "category": category, "markets": list(markets)}


class Forward(unittest.TestCase):
    def test_quote_needs_both_sides(self):
        self.assertAlmostEqual(forward.quote(market("A-1-X"))[0], 0.42)
        self.assertIsNone(forward.quote(market("A-1-X", bid="0.0000")))
        self.assertIsNone(forward.quote(market("A-1-X", ask="1.0000")))

    def test_votehub_average_uses_the_published_weights(self):
        poll = lambda pct, weight: {"answers": [{"choice": "Approve", "pct": pct}, {"choice": "Disapprove", "pct": 60}], "average_weights": weight}
        self.assertAlmostEqual(forward.votehub_average([poll(40, {"trump_approval": 1}), poll(34, {"trump_approval": 0.5}), poll(90, {})]), 38)
        self.assertIsNone(forward.votehub_average([poll(40, None)]))

    def test_daily_values_leave_out_ranges(self):
        settled = [{"event_ticker": "KXTRUMPAPPROVE-26DEC" + d, "expiration_value": v} for d, v in (("21", "37.6"), ("22", "37.8%"), ("23", "37.7 to 37.9"), ("24", ""))]
        self.assertEqual(forward.daily_values(settled), {datetime.date(2026, 12, 21): 37.6, datetime.date(2026, 12, 22): 37.8})

    def test_walk_counts_past_changes_in_the_range(self):
        day = datetime.date(2026, 12, 1)
        values = {day + datetime.timedelta(i): 37.0 + 0.1 * (i % 2) for i in range(21)}  # ten rises and ten falls of 0.1
        between = {"strike_type": "between", "floor_strike": 37.1, "cap_strike": 37.3}
        self.assertAlmostEqual(forward.walk(between, 37.0, values, 1), 10.5 / 21)
        self.assertAlmostEqual(forward.walk({"strike_type": "greater", "floor_strike": 37.1}, 37.0, values, 1), 0.5 / 21)
        self.assertAlmostEqual(forward.walk({"strike_type": "less", "cap_strike": 37.0}, 37.0, values, 1), 10.5 / 21)
        self.assertIsNone(forward.walk(between, 37.0, dict(list(values.items())[:5]), 1))

    def test_news_markets_are_new_tradable_and_spread_across_events(self):
        events = [
            event("Politics", market("KXA-1-X"), market("KXA-1-Y")),
            event("Politics", market("KXA-2-X")),
            event("Politics", market("KXA-3-X")),
            event("Economics", market("KXOLD-1-X", opened="2026-12-20T10:00:00Z")),
            event("Economics", market("KXWIDE-1-X", bid="0.20", ask="0.44")),
            event("Economics", market("KXSURE-1-X", bid="0.97", ask="0.98")),
            event("Economics", market("KXLONG-1-X", closes="2027-03-01T10:00:00Z")),
            event("Sports", market("KXGAME-1-X")),
            event("Mentions", market("KXEARNINGSMENTIONA-1-X")),
            event("Mentions", market("KXSAY-1-X")),
        ]
        chosen = [m["ticker"] for m in forward.news_markets(events, AT, set(), 10)]
        self.assertEqual(len(chosen), 3)
        self.assertIn("KXSAY-1-X", chosen)
        self.assertEqual(len({t.rsplit("-", 1)[0] for t in chosen}), 3)
        self.assertNotIn("KXSAY-1-X", [m["ticker"] for m in forward.news_markets(events, AT, {"KXSAY-1-X"}, 10)])
        self.assertEqual(len(forward.news_markets(events, AT, set(), 1)), 1)

    def test_probability_is_the_last_one_and_in_range(self):
        self.assertEqual(forward.probability('first {"probability": 0.2}\nso {"probability": 0.35}'), 0.35)
        for answer in ("about 40%", '{"probability": 40}'):
            with self.assertRaises(ValueError):
                forward.probability(answer)

    def scored(self, days, p=0.9, price=0.6, per_day=1):
        forecasts, results = [], []
        for d in range(days):
            for i in range(per_day):
                ticker = f"KXA-{d}-{i}"
                wiggle = 0.01 * (d % 3)
                forecasts.append({"model": "m", "ticker": ticker, "event": f"KXA-{d}", "p": p - wiggle, "market": price})
                results.append({"ticker": ticker, "result": "yes", "settled": (AT + datetime.timedelta(d)).isoformat()})
        return forward.compare(forecasts, results)["m"]

    def test_a_better_model_needs_twenty_days(self):
        self.assertTrue(self.scored(20)["beats_market"])
        self.assertFalse(self.scored(19, per_day=5)["beats_market"])
        self.assertFalse(self.scored(20, p=0.6, price=0.9)["beats_market"])

    def test_only_the_first_forecast_of_a_settled_market_counts(self):
        forecasts = [{"model": "m", "ticker": "T", "event": "E", "p": p, "market": 0.5} for p in (0.1, 0.9)] + [{"model": "m", "ticker": "OPEN", "event": "E2", "p": 0.5, "market": 0.5}]
        got = forward.compare(forecasts, [{"ticker": "T", "result": "yes", "settled": "2026-12-24T00:00:00Z"}])["m"]
        self.assertEqual((got["markets"], got["days"], got["daily_t"]), (1, 1, None))
        self.assertAlmostEqual(got["brier"], 0.81)


if __name__ == "__main__":
    unittest.main()
