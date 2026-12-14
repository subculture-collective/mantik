import json
import unittest
from decimal import Decimal as D

from replay import replay


class ReplayTest(unittest.TestCase):
    def test_priority_and_fees(self):
        ticker = "CITY-DAY-T70"

        def row(kind, minute, *fields):
            return json.dumps(
                [
                    kind,
                    ticker if kind != "event" else "CITY-DAY",
                    f"2026-12-14T00:{minute:02}:00Z",
                    *fields,
                ]
            )

        book = {"yes_dollars": [["0.60", "2.50"]], "no_dollars": [["0.39", "4"]]}
        rows = [
            row("market", 0, "CITY-DAY", "quadratic", "1", "2026-12-14T01:00:00Z"),
            row("event", 0, "", ""),
            row("book", 1, book),
            row("trade", 2, "a", "no", "0.60", "3"),
            row("trade", 2, "a", "no", "0.60", "3"),
        ]
        stats, _ = replay(rows)
        self.assertEqual(stats["CITY"]["queue_crossings"], 0)
        rows += [
            row("trade", 3, "b", "no", "0.60", "0.50"),
            row("event", 4, "quadratic_with_maker_fees", "2"),
        ]
        stats, marks = replay(rows)
        self.assertEqual(stats["CITY"]["prints"], 2)
        self.assertEqual(stats["CITY"]["eligible"], 1)
        self.assertFalse(marks["CITY"]["bid_exit"])
        rows += [row("book", 18, book), row("result", 42, "yes")]
        _, marks = replay(reversed(rows))
        self.assertEqual(marks["CITY"]["queued_mid"], [D(".005")])
        self.assertEqual(marks["CITY"]["bid_exit"], [D("-.0336")])
        self.assertEqual(marks["CITY"]["settled"], [D(".40")])
        _, marks = replay(rows[1:])
        self.assertFalse(marks["CITY"]["maker"])
