import contextlib
import datetime
import io
import json
import os
import stat
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace

import recovery_drill as drill

T0 = datetime.datetime(2026, 12, 7, 15, 0, tzinfo=datetime.timezone.utc)


def quote(symbol, at, bid='100.00', ask='100.10'):
    return {'Symbol': symbol, 'Bid': bid, 'Ask': ask, 'BidQuantity': '100', 'AskQuantity': '100',
            'SourceSHA256': 'a' * 64, 'EvidenceClass': 'prospective_market_unqualified',
            'OccurredAt': drill.clock(at), 'ReceivedAt': drill.clock(at)}


def identity(**changes):
    value = {'book_id': 'drill', 'config_sha256': 'c' * 64, 'version': 4, 'pending': ['sized-a'],
             'fill_ids': [], 'findings': [],
             'orders': [{'client_order_id': 'sized-a', 'symbol': 'AAPL', 'side': 'buy', 'quantity': '0.1',
                         'limit': '200.10', 'reduce_only': False, 'book': 'reserved', 'adapter': 'intent'}]}
    value.update(changes)
    return value


class Clock:
    def __init__(self, start):
        self.at = start

    def __call__(self):
        return self.at


class CycleTest(unittest.TestCase):
    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.quotes = self.dir / 'quotes.json'
        (self.dir / 'bars.json').write_text(json.dumps({'bars': {'AAPL': [{'Close': '200'}], 'MSFT': [{'Close': '400'}]}}))
        (self.dir / 'calendar.json').write_text(json.dumps({'Sessions': []}))

    def args(self, **changes):
        value = dict(quotes=self.quotes, out=self.dir / 'cycle.json', id_prefix='drill26-r2', protective=False,
                     sleeve='probe-sleeve', gate='probe-gate', assets='MSFT,AAPL',
                     bars=self.dir / 'bars.json', calendar=self.dir / 'calendar.json')
        value.update(changes)
        return SimpleNamespace(**value)

    def test_probe_cycle_waits_for_a_quote_after_the_decision(self):
        clock = Clock(T0)
        self.quotes.write_text(json.dumps({'AAPL': quote('AAPL', T0 - datetime.timedelta(seconds=1)),
                                           'MSFT': quote('MSFT', T0 - datetime.timedelta(seconds=1))}))

        def sleep(_):
            # The collector refreshes the file while the builder waits.
            clock.at += datetime.timedelta(seconds=1)
            later = clock.at
            self.quotes.write_text(json.dumps({'AAPL': quote('AAPL', later, '200.00', '200.10'),
                                               'MSFT': quote('MSFT', later, '400.00', '400.20')}))
        cycle = drill.build_cycle(self.args(), clock, sleep)
        self.assertTrue(cycle['ID'].startswith('drill26-r2-'))
        self.assertLessEqual(len(cycle['ID']), 60)
        self.assertEqual(cycle['Limits'], {'AAPL': '200.21', 'MSFT': '400.41'})
        self.assertEqual(cycle['Strategies'][0]['Assets'], ['AAPL', 'MSFT'])
        self.assertEqual(cycle['Strategies'][0]['Probe'], {'assets': ['AAPL', 'MSFT']})
        self.assertNotIn('Protective', cycle)
        self.assertEqual(stat.S_IMODE(os.stat(self.dir / 'cycle.json').st_mode), 0o600)

    def test_protective_cycle_sells_through_the_bid(self):
        clock = Clock(T0)
        self.quotes.write_text(json.dumps({'AAPL': quote('AAPL', T0, '200.00', '200.10')}))

        def sleep(_):
            clock.at += datetime.timedelta(seconds=1)
            self.quotes.write_text(json.dumps({'AAPL': quote('AAPL', clock.at, '200.00', '200.10')}))
        cycle = drill.build_cycle(self.args(protective=True), clock, sleep)
        self.assertEqual(cycle['Limits'], {'AAPL': '199.90'})
        self.assertTrue(cycle['Protective'])
        self.assertNotIn('Strategies', cycle)

    def test_stale_quotes_are_refused(self):
        self.quotes.write_text(json.dumps({'AAPL': quote('AAPL', T0 - datetime.timedelta(minutes=2))}))
        with self.assertRaises(ValueError):
            drill.build_cycle(self.args(protective=True), Clock(T0), lambda _: None)

    def test_quotes_that_never_advance_are_refused(self):
        clock = Clock(T0)
        self.quotes.write_text(json.dumps({'AAPL': quote('AAPL', T0), 'MSFT': quote('MSFT', T0)}))

        def sleep(_):
            clock.at += datetime.timedelta(seconds=1)
        with self.assertRaises(ValueError):
            drill.build_cycle(self.args(), clock, sleep)


class EvidenceTest(unittest.TestCase):
    def test_pending_order_may_stay_pending_or_resolve(self):
        report = drill.check_obligations(identity(), identity(version=5))
        self.assertTrue(report['passed'])
        self.assertEqual(report['still_pending'], ['sized-a'])
        bound = identity(version=7, pending=[], fill_ids=['fill-1'])
        bound['orders'][0].update(book='released', venue_order_id='venue-a')
        report = drill.check_obligations(identity(), bound)
        self.assertTrue(report['passed'])
        self.assertEqual(report['resolved'], {'sized-a': 'released'})

    def test_lost_or_changed_obligations_fail(self):
        self.assertEqual(drill.check_obligations(identity(), identity(orders=[], pending=[]))['lost'], ['sized-a'])
        changed = identity()
        changed['orders'][0]['quantity'] = '0.2'
        self.assertFalse(drill.check_obligations(identity(), changed)['passed'])
        self.assertTrue(drill.check_obligations(identity(), identity(version=3))['version_regressed'])
        self.assertFalse(drill.check_obligations(identity(fill_ids=['f']), identity())['passed'])
        flagged = identity(findings=[{'code': 'intent_without_reservation', 'client_order_id': 'x', 'detail': ''}])
        self.assertFalse(drill.check_obligations(identity(), flagged)['passed'])
        with self.assertRaises(ValueError):
            drill.check_obligations(identity(), identity(book_id='other'))

    def test_venue_fills_must_be_owned_and_recorded(self):
        after = identity(pending=[], fill_ids=['fill-1'])
        after['orders'][0]['venue_order_id'] = 'venue-a'
        owned = [{'id': 'fill-1', 'order_id': 'venue-a', 'symbol': 'AAPL'}]
        self.assertTrue(drill.check_venue(after, owned)['passed'])
        self.assertTrue(drill.check_venue(after, None)['passed'])
        unrecorded = owned + [{'id': 'fill-2', 'order_id': 'venue-a', 'symbol': 'AAPL'}]
        self.assertEqual(drill.check_venue(after, unrecorded)['unrecorded'], ['fill-2'])
        orphan = owned + [{'id': 'fill-3', 'order_id': 'venue-z', 'symbol': 'MSFT'}]
        report = drill.check_venue(after, orphan)
        self.assertFalse(report['passed'])
        self.assertEqual(report['unowned'][0]['order_id'], 'venue-z')

    def test_cli_exit_status_reports_failure(self):
        folder = Path(tempfile.mkdtemp())
        (folder / 'before.json').write_text(json.dumps(identity()))
        (folder / 'after.json').write_text(json.dumps(identity(orders=[], pending=[])))
        with contextlib.redirect_stdout(io.StringIO()) as out:
            code = drill.main(['obligations', '--before', str(folder / 'before.json'), '--after', str(folder / 'after.json')])
        self.assertEqual(code, 1)
        self.assertEqual(json.loads(out.getvalue())['lost'], ['sized-a'])


if __name__ == '__main__':
    unittest.main()
