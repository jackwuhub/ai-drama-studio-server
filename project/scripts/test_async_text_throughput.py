import contextlib
from datetime import datetime, timedelta, timezone
import io
import json
import sys
import unittest
from unittest.mock import patch

import check_async_text_throughput as throughput


class ThroughputTest(unittest.TestCase):
    def test_preflight_only_contacts_status(self):
        argv = ['script', '--preflight', '--run-id', 'fixture-check']
        with patch.object(sys, 'argv', argv), \
                patch.dict(throughput.os.environ, {'ADS_BATCH_TEST_API_KEY': 'fixture-only'}), \
                patch.object(throughput.urllib.request, 'build_opener') as opener, \
                contextlib.redirect_stdout(io.StringIO()) as capture:
            opener.return_value.open.return_value = io.BytesIO(b'{"items":[]}')
            self.assertEqual(throughput.main(), 0)
        opener.return_value.open.assert_called_once()
        self.assertTrue(opener.return_value.open.call_args.args[0].full_url.endswith('/status'))
        self.assertEqual(json.loads(capture.getvalue())['submitted_items'], 0)

    def test_one_submission_and_independent_server_timing(self):
        ids = [str(i) for i in range(200)]
        start = datetime(2026, 12, 23, tzinfo=timezone.utc)

        def respond(req, timeout):
            payload = json.loads(req.data)
            if req.full_url.endswith('/status'):
                self.assertEqual(payload['task_ids'], ids)
                # Return 100 completions per second; the single status poll
                # must not make them look like a burst of 200.
                rows = [{'task_id': i, 'status': 'succeeded', 'delivered': True,
                         'delivered_at': (start + timedelta(milliseconds=10 * int(i))).isoformat()} for i in ids]
            else:
                self.assertEqual(len({item['idempotency_key'] for item in payload['items']}), 200)
                self.assertTrue(all(item['body']['messages'] == [{'role': 'user', 'content': '你好'}]
                                    and item['body']['model'] == 'gpt-6-luna' for item in payload['items']))
                rows = [{'task_id': i} for i in ids]
            return io.BytesIO(json.dumps({'items': rows}).encode())

        with patch.object(sys, 'argv', ['script', '--execute', '--run-id', 'fixture-0001']), \
                patch.dict(throughput.os.environ, {'ADS_BATCH_TEST_API_KEY': 'fixture-only'}), \
                patch.object(throughput.urllib.request, 'build_opener') as opener, \
                contextlib.redirect_stdout(io.StringIO()) as capture:
            opener.return_value.open.side_effect = respond
            self.assertEqual(throughput.main(), 0)
        self.assertEqual(opener.return_value.open.call_count, 2)
        intake, final = map(json.loads, capture.getvalue().splitlines())
        self.assertEqual(intake['accepted'], 200)
        self.assertEqual(final['delivered'], 200)
        self.assertEqual(final['peak_deliveries_in_one_second'], 100)
        self.assertEqual(final['delivery_span_seconds'], 1.99)

    def test_500_items_in_three_paced_waves(self):
        clock = [0.0]
        waves, queries, keys = [], [], []

        def respond(req, timeout):
            payload = json.loads(req.data)
            if req.full_url.endswith('/status'):
                queries.append(len(payload['task_ids']))
                rows = [{'task_id': i, 'status': 'succeeded', 'delivered': True} for i in payload['task_ids']]
            else:
                waves.append((clock[0], len(payload['items'])))
                rows = []
                for item in payload['items']:
                    keys.append(item['idempotency_key'])
                    rows.append({'task_id': str(len(keys))})
                clock[0] += 0.1
            return io.BytesIO(json.dumps({'items': rows}).encode())

        argv = ['script', '--execute', '--run-id', 'fixture-0500', '--items', '500', '--wave-size', '230']
        with patch.object(sys, 'argv', argv), \
                patch.dict(throughput.os.environ, {'ADS_BATCH_TEST_API_KEY': 'fixture-only'}), \
                patch.object(throughput.time, 'monotonic', side_effect=lambda: clock[0]), \
                patch.object(throughput.time, 'sleep', side_effect=lambda seconds: clock.__setitem__(0, clock[0] + seconds)), \
                patch.object(throughput.urllib.request, 'build_opener') as opener, \
                contextlib.redirect_stdout(io.StringIO()):
            opener.return_value.open.side_effect = respond
            self.assertEqual(throughput.main(), 0)
        self.assertEqual(waves, [(0, 230), (1, 230), (2, 40)])
        self.assertEqual(len(set(keys)), 500)
        self.assertEqual(queries, [256, 244])

    def test_lost_second_response_stops_submission_but_checks_first_wave(self):
        sent, checked = [], []

        def respond(req, timeout):
            data = json.loads(req.data)
            if req.full_url.endswith('/status'):
                checked.extend(data['task_ids'])
                rows = [{'task_id': i, 'status': 'succeeded', 'delivered': True} for i in checked]
            else:
                sent.append(len(data['items']))
                if len(sent) == 2:
                    raise TimeoutError()
                rows = [{'task_id': str(i)} for i in range(sent[0])]
            return io.BytesIO(json.dumps({'items': rows}).encode())

        argv = ['script', '--execute', '--run-id', 'fixture-loss', '--items', '500', '--wave-size', '230']
        with patch.object(sys, 'argv', argv), \
                patch.dict(throughput.os.environ, {'ADS_BATCH_TEST_API_KEY': 'fixture-only'}), \
                patch.object(throughput.time, 'sleep'), \
                patch.object(throughput.urllib.request, 'build_opener') as opener, \
                contextlib.redirect_stdout(io.StringIO()) as capture:
            opener.return_value.open.side_effect = respond
            self.assertEqual(throughput.main(), 1)
        self.assertEqual(sent, [230, 230])
        self.assertEqual(checked, [str(i) for i in range(230)])
        intake, final = map(json.loads, capture.getvalue().splitlines())
        self.assertEqual(intake['unconfirmed_items'], 230)
        self.assertEqual(intake['not_attempted'], 40)
        self.assertEqual(final['delivered'], 230)
