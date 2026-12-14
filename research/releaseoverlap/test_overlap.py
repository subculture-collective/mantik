import unittest
from datetime import date, timedelta

from overlap import advance_clock, depth


class ReleaseTest(unittest.TestCase):
    def test_advance(self):
        self.assertIsNone(advance_clock(date(2026, 11, 26)))
        # Synthetic Wednesday holiday shift and summer daylight time.
        self.assertEqual(
            advance_clock(date(2027, 11, 24)).isoformat(), "2027-11-24T13:30:00+00:00"
        )
        self.assertEqual(advance_clock(date(2027, 6, 10)).hour, 12)
        at = advance_clock(date(2026, 12, 17))
        books = [
            (at - timedelta(seconds=90), 50, 5),
            (at + timedelta(seconds=2), 50, 2),
        ]
        self.assertIsNone(depth(at, at, at - timedelta(minutes=1), books))

    def test_weather(self):
        at = advance_clock(date(2026, 12, 17))
        close = at + timedelta(hours=3)
        books = [
            (at - timedelta(seconds=30), 50, 5),
            (at + timedelta(seconds=3), 50, 2),
        ]
        received = at + timedelta(seconds=2)
        self.assertEqual(depth(at, received, close, books), 2)
        self.assertIsNone(depth(None, received, close, books))
        self.assertIsNone(
            depth(
                at,
                at + timedelta(minutes=20),
                close,
                books + [(at + timedelta(minutes=20, seconds=1), 50, 2)],
            )
        )
        self.assertIsNone(
            depth(
                at, received, close, books + [(at + timedelta(seconds=1), None, None)]
            )
        )
