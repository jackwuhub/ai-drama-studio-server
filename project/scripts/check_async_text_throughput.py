#!/usr/bin/env python3
"""Submit bounded waves of short prompts; never retry submissions."""

import argparse
from collections import Counter
from datetime import datetime, timedelta
import json
import os
import re
import sys
import time
import urllib.error
import urllib.request


def delivery_metrics(delivered_at):
    """Measure completions using server timestamps, not the polling cadence."""
    times = sorted(delivered_at.values())
    if not times:
        return {}
    left = peak = 0
    for right, stamp in enumerate(times):
        while stamp - times[left] >= timedelta(seconds=1):
            left += 1
        peak = max(peak, right - left + 1)
    span = (times[-1] - times[0]).total_seconds()
    return {'timestamped_deliveries': len(times), 'delivery_span_seconds': round(span, 3),
            'peak_deliveries_in_one_second': peak}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--run-id', required=True, help='Stable unique ID for this run; retain it if the response is lost.')
    parser.add_argument('--items', type=int, choices=range(1, 501), metavar='1..500', default=200)
    parser.add_argument('--wave-size', type=int, choices=range(1, 231), metavar='1..230', default=200)
    parser.add_argument('--preflight', action='store_true', help='Check the authenticated status route without creating jobs.')
    parser.add_argument('--execute', action='store_true', help='Authorize the requested number of potentially billable jobs.')
    args = parser.parse_args()
    if args.execute == args.preflight or not re.fullmatch(r'[a-zA-Z0-9_-]{8,64}', args.run_id):
        parser.error('Choose exactly one of --preflight or --execute and provide a valid run ID.')
    key = os.getenv('ADS_BATCH_TEST_API_KEY', '').strip()
    if not key:
        parser.error('Set ADS_BATCH_TEST_API_KEY to a dedicated, budget-limited platform key.')

    class NoRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, req, fp, code, msg, headers, newurl):
            return None

    opener = urllib.request.build_opener(NoRedirect())

    def post(path, payload):
        req = urllib.request.Request('https://api.yuchuangworks.com/v1/text/batches' + path,
                                     data=json.dumps(payload).encode(),
                                     headers={'Authorization': 'Bearer ' + key, 'Content-Type': 'application/json'})
        with opener.open(req, timeout=30) as response:
            return json.load(response)

    if args.preflight:
        # The status endpoint requires auth and accepts absent UUIDs. No
        # submission path is contacted, even if the server is misconfigured.
        result = post('/status', {'task_ids': ['00000000-0000-4000-8000-000000000000']})
        if not isinstance(result.get('items'), list):
            raise ValueError('unexpected status response')
        print(json.dumps({'read_route_authenticated': True, 'submitted_items': 0}))
        return 0

    items = [{'idempotency_key': f'{args.run_id}-{i}', 'protocol': 'chat_completions',
              'body': {'model': 'gpt-6-luna', 'stream': False, 'messages': [{'role': 'user', 'content': '你好'}]}}
             for i in range(args.items)]
    started = time.monotonic()
    rows = []
    attempted = 0
    intake_error = None
    last_start = None
    for offset in range(0, len(items), args.wave_size):
        if last_start is not None:
            time.sleep(max(0, last_start + 1 - time.monotonic()))
        last_start = time.monotonic()
        wave = items[offset:offset + args.wave_size]
        attempted += len(wave)
        try:
            result = post('', {'items': wave})['items']
            if not isinstance(result, list) or len(result) != len(wave) or any(not isinstance(row, dict) for row in result):
                raise ValueError('unexpected batch response')
        except (urllib.error.URLError, TimeoutError, ValueError, KeyError) as exc:
            intake_error = f'HTTP {exc.code}' if isinstance(exc, urllib.error.HTTPError) else type(exc).__name__
            break  # Don't send later waves after a possibly committed submission.
        rows.extend(result)
    elapsed = time.monotonic() - started
    ids = list(dict.fromkeys(row['task_id'] for row in rows if row.get('task_id')))
    failures = Counter(row.get('error', {}).get('code', 'unknown') for row in rows if not row.get('task_id'))
    print(json.dumps({'run_id': args.run_id, 'planned_items': args.items, 'submitted_items': attempted,
                      'unconfirmed_items': attempted - len(rows), 'not_attempted': args.items - attempted,
                      'submission_error': intake_error, 'accepted': len(ids),
                      'replayed': sum(bool(r.get('replayed')) for r in rows), 'intake_seconds': round(elapsed, 3),
                      'intake_items_per_second': round(len(ids) / elapsed, 2), 'rejected_by_code': failures}), flush=True)
    if not ids:
        return 1
    deadline = started + 300
    delivered = set()
    delivered_at = {}
    requested = set(ids)
    status = []
    while time.monotonic() < deadline:
        status = [row for i in range(0, len(ids), 256)
                  for row in post('/status', {'task_ids': ids[i:i + 256]})['items'] if row['task_id'] in requested]
        delivered.update(row['task_id'] for row in status if row.get('delivered'))
        for row in status:
            if row.get('delivered') and row.get('delivered_at'):
                stamp = datetime.fromisoformat(row['delivered_at'].replace('Z', '+00:00'))
                if stamp.tzinfo is not None:
                    delivered_at[row['task_id']] = stamp
        terminal = {row['task_id'] for row in status if row.get('delivered') or row['status'] in ('failed', 'expired')}
        if len(terminal) == len(ids):
            break
        time.sleep(1)
    elapsed = time.monotonic() - started
    print(json.dumps({'delivered': len(delivered), 'pending_or_failed': len(ids) - len(delivered),
                      'elapsed_seconds': round(elapsed, 3), 'end_to_end_items_per_second': round(len(delivered) / elapsed, 2),
                      'observed_status': Counter(row['status'] for row in status),
                      'failure_codes': Counter(row['failure_code'] for row in status if row.get('failure_code')),
                      **delivery_metrics(delivered_at)}))
    return 0 if len(delivered) == args.items else 1


if __name__ == '__main__':
    try:
        sys.exit(main())
    except (urllib.error.URLError, TimeoutError, ValueError, KeyError) as exc:
        message = f'HTTP {exc.code}' if isinstance(exc, urllib.error.HTTPError) else type(exc).__name__
        sys.exit(f'{message}: stopped without automatically resubmitting the batch. Retain the original run ID.')
