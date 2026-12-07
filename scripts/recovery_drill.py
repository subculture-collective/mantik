#!/usr/bin/env python3
"""Local helpers for the paper recovery drill (docs/runbooks/paper-recovery-drill.md).

None of these commands contacts a broker, a provider or a database. `cycle`
and `sync-input` build incubation inputs from files the quote collector keeps
current. `obligations` and `venue` check retained drill evidence and exit 1
when an obligation was lost or a venue effect is not owned by the book.
"""
import argparse
import datetime
import decimal
import json
import os
from pathlib import Path
import sys
import time

QUOTE_AGE = datetime.timedelta(seconds=60)
WAIT_SECONDS = 10
FEE = '0.05'
SLIPPAGE = decimal.Decimal('0.0005')
CENT = decimal.Decimal('0.01')


def now():
    return datetime.datetime.now(datetime.timezone.utc)


def clock(t):
    return t.isoformat().replace('+00:00', 'Z')


def instant(s):
    return datetime.datetime.fromisoformat(s.replace('Z', '+00:00'))


def load(path):
    return json.loads(Path(path).read_bytes())


def write_private(path, value):
    """Write JSON with mode 0600 and replace the target in one step."""
    path = Path(path)
    temp = path.with_name(path.name + '.tmp-' + str(os.getpid()))
    fd = os.open(temp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, 'w') as stream:
        stream.write(json.dumps(value, indent=2) + '\n')
        stream.flush()
        os.fsync(stream.fileno())
    os.replace(temp, path)


def fresh_quotes(path, at):
    quotes = load(path)
    if not quotes:
        raise ValueError('quote file is empty')
    for symbol, q in quotes.items():
        if q.get('Symbol') != symbol:
            raise ValueError('quote misbound for ' + symbol)
        if instant(q['ReceivedAt']) > at or at - instant(q['OccurredAt']) > QUOTE_AGE:
            raise ValueError('quote for ' + symbol + ' is not current')
    return quotes


def limit(q, sell):
    """A day limit 5 bps through the touch, on the cent tick, never less conservative."""
    if sell:
        price = decimal.Decimal(q['Bid']) * (1 - SLIPPAGE)
        rounding = decimal.ROUND_DOWN
    else:
        price = decimal.Decimal(q['Ask']) * (1 + SLIPPAGE)
        rounding = decimal.ROUND_UP
    if price < 1:
        raise ValueError('sub-dollar prices use a finer tick; the drill uses stocks above $1')
    return str(price.quantize(CENT, rounding=rounding))


def build_cycle(args, clock_now=now, sleep=time.sleep):
    if len(args.id_prefix) > 36:
        raise ValueError('id prefix must leave room for the timestamp within 60 characters')
    decided = clock_now()
    deadline = decided + datetime.timedelta(seconds=WAIT_SECONDS)
    # Wait for quotes observed after the decision; never reuse an older one.
    while True:
        quotes = fresh_quotes(args.quotes, clock_now())
        if all(instant(q['OccurredAt']) > decided for q in quotes.values()):
            break
        if clock_now() >= deadline:
            raise ValueError('no quote newer than the decision within 10 seconds; check the collector')
        sleep(0.1)
    executed = clock_now()
    cycle = {'ID': args.id_prefix + '-' + executed.strftime('%Y%m%dT%H%M%S%fZ'),
             'DecidedAt': clock(decided), 'ExecuteAt': clock(executed), 'Quotes': quotes,
             'Limits': {s: limit(q, args.protective) for s, q in quotes.items()},
             'Fees': {s: FEE for s in quotes}}
    if args.protective:
        cycle['Protective'] = True
    else:
        assets = sorted(args.assets.split(','))
        bars = load(args.bars)['bars']
        if any(not bars.get(a) for a in assets) or any(a not in quotes for a in assets):
            raise ValueError('every probe asset needs completed bars and a quote')
        cycle['Calendar'] = load(args.calendar)
        cycle['Strategies'] = [{'SleeveID': args.sleeve, 'GateID': args.gate, 'Probe': {'assets': assets},
                                'Assets': assets, 'Bars': {a: bars[a] for a in assets}, 'Risk': '1'}]
    write_private(args.out, cycle)
    return cycle


def build_sync_input(args, clock_now=now):
    at = clock_now()
    value = {'At': clock(at), 'Quotes': fresh_quotes(args.quotes, at)}
    write_private(args.out, value)
    return value


def check_obligations(before, after):
    """Every order the earlier identity knew must survive with its terms.

    A pending reservation may stay pending (an unknown outcome) or be resolved
    by a recorded bind, fill, release or rejection; it may never disappear.
    """
    report = {'lost': [], 'changed': [], 'resolved': {}, 'still_pending': [], 'lost_fills': [],
              'findings': after.get('findings', []), 'version_regressed': after['version'] < before['version']}
    if before['book_id'] != after['book_id'] or before['config_sha256'] != after['config_sha256']:
        raise ValueError('identities describe different books')
    later = {o['client_order_id']: o for o in after['orders']}
    terms = ('symbol', 'side', 'quantity', 'limit', 'reduce_only')
    for o in before['orders']:
        now_o = later.get(o['client_order_id'])
        if now_o is None:
            report['lost'].append(o['client_order_id'])
        elif any(o[k] != now_o[k] for k in terms):
            report['changed'].append(o['client_order_id'])
    for cid in before['pending']:
        if cid in after['pending']:
            report['still_pending'].append(cid)
        elif cid in later:
            report['resolved'][cid] = later[cid]['book']
    report['lost_fills'] = sorted(set(before['fill_ids']) - set(after['fill_ids']))
    report['passed'] = not (report['lost'] or report['changed'] or report['lost_fills'] or report['findings'] or report['version_regressed'])
    return report


def check_venue(identity, fills):
    """Every venue fill must belong to an order this book bound, and be recorded.

    An unowned fill is a venue effect no book protects; an unrecorded fill of
    an owned order is an acknowledgement still owed. Run after a final sync.
    """
    bound = {o['venue_order_id']: o['client_order_id'] for o in identity['orders'] if o.get('venue_order_id')}
    recorded = set(identity['fill_ids'])
    report = {'unowned': [], 'unrecorded': [], 'orders': {}}
    # alpaca-paper --action fills prints null when there are no fills.
    for raw in fills or []:
        order = raw.get('order_id')
        if order not in bound:
            report['unowned'].append({'id': raw.get('id'), 'order_id': order, 'symbol': raw.get('symbol')})
            continue
        report['orders'].setdefault(bound[order], []).append(raw.get('id'))
        if raw.get('id') not in recorded:
            report['unrecorded'].append(raw.get('id'))
    report['passed'] = not (report['unowned'] or report['unrecorded'])
    return report


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    commands = parser.add_subparsers(dest='command', required=True)
    cycle = commands.add_parser('cycle', help='build a probe entry or protective incubation cycle')
    cycle.add_argument('--quotes', required=True)
    cycle.add_argument('--out', required=True)
    cycle.add_argument('--id-prefix', required=True)
    cycle.add_argument('--protective', action='store_true')
    cycle.add_argument('--sleeve')
    cycle.add_argument('--gate')
    cycle.add_argument('--assets')
    cycle.add_argument('--bars')
    cycle.add_argument('--calendar')
    sync = commands.add_parser('sync-input', help='build an incubation sync input')
    sync.add_argument('--quotes', required=True)
    sync.add_argument('--out', required=True)
    obligations = commands.add_parser('obligations', help='compare identities taken before and after a recovery')
    obligations.add_argument('--before', required=True)
    obligations.add_argument('--after', required=True)
    venue = commands.add_parser('venue', help='check venue fills against the book identity')
    venue.add_argument('--identity', required=True)
    venue.add_argument('--fills', required=True)
    args = parser.parse_args(argv)
    if args.command == 'cycle':
        if not args.protective and not all([args.sleeve, args.gate, args.assets, args.bars, args.calendar]):
            parser.error('a probe cycle needs --sleeve, --gate, --assets, --bars and --calendar')
        result = build_cycle(args)
        print(json.dumps({'cycle': result['ID'], 'out': args.out}))
        return 0
    if args.command == 'sync-input':
        build_sync_input(args)
        print(json.dumps({'out': args.out}))
        return 0
    if args.command == 'obligations':
        report = check_obligations(load(args.before), load(args.after))
    else:
        report = check_venue(load(args.identity), load(args.fills))
    print(json.dumps(report, indent=2, sort_keys=True))
    return 0 if report['passed'] else 1


if __name__ == '__main__':
    try:
        sys.exit(main())
    except (ValueError, KeyError, OSError) as error:
        print('recovery drill helper refused: ' + str(error), file=sys.stderr)
        sys.exit(2)
