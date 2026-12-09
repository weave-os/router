from __future__ import annotations

import json
from pathlib import Path

import pytest

from tests.conftest import TrialWriter
from weave_bench.arms import ARMS
from weave_bench.markdown import render_markdown
from weave_bench.report import build_report
from weave_bench.trials import load_job

THREAD = {"type": "thread.started", "thread_id": "thread-from-stream"}


def test_session_falls_back_to_thread_started_event_when_trajectory_is_missing(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    job = tmp_path / "job"
    write_trial(job, task="t1", trial_name="t1__abc", reward=None, codex_events=(THREAD,))
    (record,) = load_job(ARMS["router"], job)
    assert record.session_id == "thread-from-stream"
    assert record.stream_session_id == "thread-from-stream"
    assert record.trajectory_unreadable is False


@pytest.mark.parametrize(
    "trajectory_text",
    [
        '{"session_id":',
        "{}",
        '{"session_id": ""}',
        '{"session_id": 123}',
        '["not", "an", "object"]',
    ],
)
def test_existing_trajectory_without_usable_session_id_is_flagged(
    tmp_path: Path, write_trial: TrialWriter, trajectory_text: str
) -> None:
    job = tmp_path / "job"
    trial_dir = write_trial(job, task="t1", trial_name="t1__abc", reward=None, codex_events=(THREAD,))
    (trial_dir / "agent" / "trajectory.json").write_text(trajectory_text)
    (record,) = load_job(ARMS["router"], job)
    assert record.session_id is None
    assert record.trajectory_unreadable is True
    assert record.stream_session_id == "thread-from-stream"


def test_unreadable_trajectory_spend_stays_in_arm_totals_as_unattributed(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    job = tmp_path / "run--router"
    trial_dir = write_trial(
        job,
        task="t1",
        trial_name="t1__corrupt",
        reward=1.0,
        beta_output='{"type":"item.completed","text":"Beta enabled. Type /beta again to turn it off."}\n',
        codex_events=(THREAD,),
    )
    (trial_dir / "agent" / "trajectory.json").write_text('{"session_id":')
    analytics = [
        {
            "id": 1,
            "session_id": "thread-from-stream",
            "requested_at": "2026-09-06T12:00:00+00:00",
            "decision_model": "gpt-5.6-sol",
            "decision_provider": "openai",
            "actual_input_cost_usd": 4.0,
            "actual_output_cost_usd": 0.0,
            "input_tokens": 1000,
            "cache_read_tokens": 0,
            "cache_creation_tokens": 0,
            "output_tokens": 50,
        }
    ]
    tap_rows = [{"session_id": "thread-from-stream", "served_model": "openai/gpt-5.6", "cost_usd": 2.5}]
    report = build_report(
        benchmark="terminal-bench-4",
        run_id="run",
        trials_by_arm={ARMS["router"]: load_job(ARMS["router"], job)},
        k=1,
        analytics_rows=analytics,
        tap_rows=tap_rows,
    )
    (summary,) = report.arms
    assert summary.trials_with_unreadable_trajectory == ["t1__corrupt"]
    assert summary.router_billed_usd == pytest.approx(4.0)
    assert summary.unattributed_router_billed_usd == pytest.approx(4.0)
    assert summary.tap_cost_usd == pytest.approx(2.5)
    assert summary.unattributed_tap_cost_usd == pytest.approx(2.5)
    markdown = render_markdown(report)
    assert "unreadable trajectory.json" in markdown
    assert "unattributed router-billed spend" in markdown
