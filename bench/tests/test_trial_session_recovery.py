from __future__ import annotations

from pathlib import Path

from tests.conftest import TrialWriter
from weave_bench.arms import ARMS
from weave_bench.trials import load_job

THREAD = {"type": "thread.started", "thread_id": "thread-from-stream"}


def test_session_falls_back_to_thread_started_event_when_trajectory_is_missing(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    job = tmp_path / "job"
    write_trial(job, task="t1", trial_name="t1__abc", reward=None, codex_events=(THREAD,))
    (record,) = load_job(ARMS["router"], job)
    assert record.session_id == "thread-from-stream"
    assert record.trajectory_unreadable is False


def test_truncated_trajectory_is_flagged_and_does_not_use_stream_session(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    job = tmp_path / "job"
    trial_dir = write_trial(job, task="t1", trial_name="t1__abc", reward=None, codex_events=(THREAD,))
    (trial_dir / "agent" / "trajectory.json").write_text('{"session_id":')
    (record,) = load_job(ARMS["router"], job)
    assert record.session_id is None
    assert record.trajectory_unreadable is True
