import json
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory

from weave_bench.arms import ARMS
from weave_bench.trials import load_job


class TrialSessionRecoveryTest(unittest.TestCase):
    def test_truncated_trajectory_falls_back_to_codex_thread(self):
        with TemporaryDirectory() as directory:
            job = Path(directory)
            trial = job / "example__1"
            agent = trial / "agent"
            agent.mkdir(parents=True)
            (trial / "result.json").write_text(json.dumps({
                "task_name": "example",
                "trial_name": trial.name,
                "started_at": "2026-01-01T00:00:00Z",
                "finished_at": "2026-01-01T00:01:00Z",
            }))
            (agent / "trajectory.json").write_text('{"session_id":')
            (agent / "codex.txt").write_text('{"type":"thread.started","thread_id":"thread-1"}\n')

            record, = load_job(ARMS["router"], job)
            self.assertEqual(record.session_id, "thread-1")
