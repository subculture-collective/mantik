"""Reject empty/skipped readback proofs and non-owned replay targets."""
import json
import re
from pathlib import Path
import runpy
import unittest

MODULE = runpy.run_path(str(Path(__file__).with_name('test-integration.py')))


class OwnerReplayProofTests(unittest.TestCase):
    def test_owned_runner_must_have_finished_successfully(self):
        check = MODULE['require_runner_exit']
        complete = {'Status': 'exited', 'Running': False, 'ExitCode': 0, 'OOMKilled': False}
        check(json.dumps(complete))
        for state in [[], {}, complete | {'Status': 'running', 'Running': True},
                      complete | {'Status': 'created'}, complete | {'ExitCode': 1},
                      complete | {'ExitCode': False}, complete | {'OOMKilled': True},
                      complete | {'Running': True}]:
            with self.subTest(state=state), self.assertRaises(RuntimeError):
                check(json.dumps(state))

    def test_complete_integration_scope_has_one_recovery_producer(self):
        scope = MODULE['test_scope']
        command, producer = scope([])
        self.assertTrue(producer)
        self.assertEqual(command[-4:], ['./internal/storage', './internal/cli', './internal/research', './internal/service'])
        self.assertIn('-first-only=TestPostgresContractsRecoverySeed', command)
        dedicated = '-dedicated=TestPostgresContractsFeedRotationCrossesActiveCapacity'
        self.assertIn(dedicated, command)
        producers = []
        for package in ('storage', 'cli'):
            for shard in range(3 if package == 'storage' else 2):
                command, producer = scope(['--package', package, '--shard', str(shard)])
                packages = (['./internal/storage'] if package == 'storage' else
                            ['./internal/cli', './internal/research', './internal/service'])
                self.assertEqual(command[-len(packages):], packages)
                self.assertIn('-index=' + str(shard), command)
                self.assertIn('-race', command)
                self.assertIn('-parts=2', command)
                self.assertIn('-run=^TestPostgresContracts|Postgres$', command)
                self.assertEqual(dedicated in command, package == 'storage')
                if producer:
                    producers.append((package, shard))
        self.assertEqual(producers, [('storage', 0)])

    def test_every_postgres_named_test_is_selected(self):
        selected = re.compile(MODULE['POSTGRES_TESTS'])
        root = Path(__file__).resolve().parents[1] / 'internal'
        names = [name for path in root.rglob('*_test.go')
                 for name in re.findall(r'^func (Test\w*Postgres\w*)\(', path.read_text(), re.M)]
        self.assertIn('TestReview92RejectForgedCollectionPostgres', names)
        self.assertEqual([name for name in names if not selected.search(name)], [])

    def test_four_part_ci_scope_covers_each_test_and_storage_capacity_group(self):
        scope = MODULE['test_scope']
        producers = []
        for package, last_shard in (('storage', 4), ('cli', 3)):
            for shard in range(last_shard + 1):
                argv = ['--package', package, '--parts', '4', '--shard', str(shard)]
                if package == 'storage' and shard == 4:
                    argv.append('--no-race')
                command, producer = scope(argv)
                self.assertIn('-parts=4', command)
                self.assertIn('-index=' + str(shard), command)
                self.assertEqual('-race' in command, not (package == 'storage' and shard == 4))
                self.assertEqual('-dedicated=TestPostgresContractsFeedRotationCrossesActiveCapacity' in command,
                                 package == 'storage')
                if producer:
                    producers.append((package, shard))
        self.assertEqual(producers, [('storage', 0)])

    def test_invalid_scopes_fail_before_creating_containers(self):
        for argv in (['--shard', '0'], ['--package', 'other'],
                     ['--package', 'storage', '--shard', '3'],
                     ['--package', 'cli', '--shard', '2'],
                     ['--package', 'cli', '--parts', '4', '--shard', '4'],
                     ['--package', 'storage', '--parts', '0'],
                     ['--package', 'storage', '--parts', '4', '--shard', '0', '--no-race'],
                     ['--package', 'cli', '--parts', '4', '--shard', '3', '--no-race']):
            with self.subTest(argv=argv), self.assertRaises(SystemExit):
                MODULE['test_scope'](argv)

    def test_actual_test_execution_required(self):
        name = 'TestPostgresContractsRecoveryReplay'
        check = MODULE['require_replay_pass']
        good = [{'Test': name, 'Action': 'run'}, {'Test': name, 'Action': 'pass'}, {'Action': 'pass'}]
        check('\n'.join(map(json.dumps, good)))
        for events in [[], [{'Action': 'pass'}], [{'Test': name, 'Action': 'skip'}],
                       good + [good[1]], [{'Test': 'Other', 'Action': 'run'}, {'Test': 'Other', 'Action': 'pass'}],
                       good + [{'Action': 'fail'}]]:
            with self.subTest(events=events), self.assertRaises(ValueError):
                check('\n'.join(map(json.dumps, events)))

    def test_replay_target_must_match_disposable_owner(self):
        replay = MODULE['replay_restored_owner']
        base = 'mantik-test-123456abcdef'
        target = 'mantik_test_123456abcdef_restore'
        for container, source, database in [('existing', base + '-go', target),
                                             (base, 'foreign-go', target),
                                             (base, base + '-go', 'production'),
                                             (base, base + '-go', 'mantik_test_abcdef123456_restore')]:
            with self.subTest(database=database), self.assertRaises(ValueError):
                replay(container, source, database)


class TestContainerCleanupTests(unittest.TestCase):
    def test_labels_name_the_ci_run_and_job(self):
        from unittest import mock
        env = {'GITHUB_REPOSITORY': 'subculture-collective/mantik', 'GITHUB_RUN_ID': '24152',
               'GITHUB_RUN_ATTEMPT': '2', 'GITHUB_JOB': 'integration_storage_a'}
        with mock.patch.dict('os.environ', env, clear=True):
            self.assertEqual(MODULE['ci_labels'](), {'mantik.test': 'integration',
                                                     'mantik.ci.run': 'subculture-collective/mantik#24152.2',
                                                     'mantik.ci.job': 'integration_storage_a'})
        with mock.patch.dict('os.environ', {}, clear=True):
            self.assertEqual(MODULE['ci_labels']()['mantik.ci.run'], 'local')

    def test_only_old_harness_containers_are_stale(self):
        from datetime import datetime, timezone
        pick = MODULE['pick_test_containers']
        now = datetime(2026, 12, 6, 21, 0, tzinfo=timezone.utc)
        inspected = '\n'.join([
            'a1 /mantik-test-d23f0348fe3b 2026-12-06T18:54:23.123456789Z',
            'a2 /mantik-test-d23f0348fe3b-go 2026-12-06T18:54:26Z',
            'a3 /mantik-test-0123456789ab-replay-owner 2026-12-06T19:00:00.5Z',
            'a4 /mantik-test-0123456789ab-reject-owner 2026-12-06T20:30:00Z',
            'a5 /mantik-test-0123456789ab 2026-12-06T20:00:00Z',
            'a6 /mantik-test-production 2026-12-01T00:00:00Z',
            'a7 /mantik-test-0123456789ab-backup 2026-12-01T00:00:00Z',
            ''])
        self.assertEqual(pick(inspected, now, 65), [('a1', 'mantik-test-d23f0348fe3b'),
                                                    ('a2', 'mantik-test-d23f0348fe3b-go'),
                                                    ('a3', 'mantik-test-0123456789ab-replay-owner')])
        self.assertEqual([i for i, _ in pick(inspected, now)], ['a1', 'a2', 'a3', 'a4', 'a5'])

    def test_cleanup_takes_no_test_scope(self):
        for argv in (['--remove-job-containers', '--package', 'storage'],
                     ['--remove-stale-containers', '65', '--shard', '0'],
                     ['--remove-job-containers', '--remove-stale-containers', '65']):
            with self.subTest(argv=argv), self.assertRaises(SystemExit):
                MODULE['main'](argv)


if __name__ == '__main__':
    unittest.main()
