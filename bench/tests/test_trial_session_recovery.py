from __future__ import annotations

from pathlib import Path

import pytest

from tests.conftest import TrialWriter
from weave_bench.arms import ARMS
from weave_bench.markdown import render_markdown
from weave_bench.report import arm_spend_usd, build_report
from weave_bench.trials import load_job

THREAD = {"type": "thread.started", "thread_id": "thread-from-stream"}
BETA_ACK = '{"type":"item.completed","text":"Beta enabled. Type /beta again to turn it off."}\n'


def _analytics(session: str, cost: float) -> dict[str, object]:
    return {
        "id": hash((session, cost)) & 0xFFFF,
        "session_id": session,
        "requested_at": "2026-09-06T12:00:00+00:00",
        "decision_model": "gpt-5.6-sol",
        "decision_provider": "openai",
        "actual_input_cost_usd": cost,
        "actual_output_cost_usd": 0.0,
        "input_tokens": 1000,
        "cache_read_tokens": 0,
        "cache_creation_tokens": 0,
        "output_tokens": 50,
    }


def test_session_falls_back_to_thread_started_event_when_trajectory_is_missing(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    job = tmp_path / "job"
    write_trial(job, task="t1", trial_name="t1__abc", reward=None, codex_events=(THREAD,))
    (record,) = load_job(ARMS["router"], job)
    assert record.session_id == "thread-from-stream"
    assert record.stream_session_id == "thread-from-stream"
    assert record.untrusted_session is False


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
    assert record.untrusted_session is True
    assert record.stream_session_id == "thread-from-stream"


def test_untrusted_session_spend_stays_in_arm_totals_as_unattributed(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    job = tmp_path / "run--router"
    trial_dir = write_trial(
        job,
        task="t1",
        trial_name="t1__corrupt",
        reward=1.0,
        beta_output=BETA_ACK,
        codex_events=(THREAD,),
    )
    (trial_dir / "agent" / "trajectory.json").write_text('{"session_id":')
    report = build_report(
        benchmark="terminal-bench-4",
        run_id="run",
        trials_by_arm={ARMS["router"]: load_job(ARMS["router"], job)},
        k=1,
        analytics_rows=[_analytics("thread-from-stream", 4.0)],
        tap_rows=[{"session_id": "thread-from-stream", "served_model": "openai/gpt-5.6", "cost_usd": 2.5}],
    )
    (summary,) = report.arms
    assert summary.trials_with_untrusted_session == ["t1__corrupt"]
    assert summary.router_billed_usd == pytest.approx(4.0)
    assert summary.unattributed_router_billed_usd == pytest.approx(4.0)
    assert summary.tap_cost_usd is None
    assert summary.suppress_list_price_fallback is False
    assert arm_spend_usd(summary) == pytest.approx(4.0)
    markdown = render_markdown(report)
    assert "trusted trajectory session_id" in markdown
    assert "unattributed router-billed spend" in markdown


def test_untrusted_collision_with_other_arm_trusted_session_is_flagged(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    router_job = tmp_path / "run--router"
    force_job = tmp_path / "run--router-sol"
    write_trial(
        router_job,
        task="t1",
        trial_name="t1__owner",
        reward=1.0,
        session_id="shared-sess",
        beta_output=BETA_ACK,
    )
    corrupt = write_trial(
        force_job,
        task="t1",
        trial_name="t1__thief",
        reward=1.0,
        codex_events=({"type": "thread.started", "thread_id": "shared-sess"},),
    )
    (corrupt / "agent" / "trajectory.json").write_text("{}")
    report = build_report(
        benchmark="terminal-bench-4",
        run_id="run",
        trials_by_arm={
            ARMS["router"]: load_job(ARMS["router"], router_job),
            ARMS["router-sol"]: load_job(ARMS["router-sol"], force_job),
        },
        k=1,
        analytics_rows=[_analytics("shared-sess", 7.0)],
        tap_rows=[],
    )
    by_arm = {s.arm: s for s in report.arms}
    markdown = render_markdown(report)
    assert by_arm["router"].router_billed_usd == pytest.approx(7.0)
    assert arm_spend_usd(by_arm["router"]) == pytest.approx(7.0)
    assert by_arm["router-sol"].router_billed_usd is None
    assert "t1__thief" in by_arm["router-sol"].trials_with_spend_claimed_elsewhere
    assert "t1__thief" not in by_arm["router-sol"].sessions_without_router_rows
    assert by_arm["router-sol"].suppress_list_price_fallback is True
    assert arm_spend_usd(by_arm["router-sol"]) is None
    assert "incomplete" in markdown
    assert "spend was recovered by another arm" in markdown
    assert "t1__thief" in markdown


def test_direct_arm_session_id_does_not_block_router_recovery(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    router_job = tmp_path / "run--router"
    sol_job = tmp_path / "run--sol"
    corrupt = write_trial(
        router_job,
        task="t1",
        trial_name="t1__router",
        reward=1.0,
        beta_output=BETA_ACK,
        codex_events=({"type": "thread.started", "thread_id": "shared-sess"},),
    )
    (corrupt / "agent" / "trajectory.json").write_text("{}")
    write_trial(sol_job, task="t1", trial_name="t1__sol", reward=1.0, session_id="shared-sess")
    for order in (
        {ARMS["router"]: load_job(ARMS["router"], router_job), ARMS["sol"]: load_job(ARMS["sol"], sol_job)},
        {ARMS["sol"]: load_job(ARMS["sol"], sol_job), ARMS["router"]: load_job(ARMS["router"], router_job)},
    ):
        report = build_report(
            benchmark="terminal-bench-4",
            run_id="run",
            trials_by_arm=order,
            k=1,
            analytics_rows=[_analytics("shared-sess", 9.0)],
            tap_rows=[],
        )
        by_arm = {s.arm: s for s in report.arms}
        assert by_arm["router"].router_billed_usd == pytest.approx(9.0)
        assert by_arm["router"].unattributed_router_billed_usd == pytest.approx(9.0)
        assert arm_spend_usd(by_arm["router"]) == pytest.approx(9.0)


def test_conflicting_untrusted_stream_ids_are_owned_deterministically(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    router_job = tmp_path / "run--router"
    force_job = tmp_path / "run--router-sol"
    for job, arm_name, trial_name in (
        (router_job, "router", "z__late"),
        (force_job, "router-sol", "a__early"),
    ):
        corrupt = write_trial(
            job,
            task="t1",
            trial_name=trial_name,
            reward=1.0,
            beta_output=BETA_ACK if arm_name == "router" else None,
            codex_events=({"type": "thread.started", "thread_id": "shared-stream"},),
        )
        (corrupt / "agent" / "trajectory.json").write_text("{}")

    for order in (
        {
            ARMS["router"]: load_job(ARMS["router"], router_job),
            ARMS["router-sol"]: load_job(ARMS["router-sol"], force_job),
        },
        {
            ARMS["router-sol"]: load_job(ARMS["router-sol"], force_job),
            ARMS["router"]: load_job(ARMS["router"], router_job),
        },
    ):
        report = build_report(
            benchmark="terminal-bench-4",
            run_id="run",
            trials_by_arm=order,
            k=1,
            analytics_rows=[_analytics("shared-stream", 7.0)],
            tap_rows=[],
        )
        by_arm = {s.arm: s for s in report.arms}
        assert by_arm["router"].router_billed_usd == pytest.approx(7.0)
        assert arm_spend_usd(by_arm["router"]) == pytest.approx(7.0)
        assert by_arm["router-sol"].router_billed_usd is None
        assert "a__early" in by_arm["router-sol"].trials_with_spend_claimed_elsewhere
        assert "a__early" not in by_arm["router-sol"].sessions_without_router_rows
        assert arm_spend_usd(by_arm["router-sol"]) is None
        assert "spend was recovered by another arm" in render_markdown(report)


def test_partial_recovery_publishes_billed_spend_as_incomplete(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    job = tmp_path / "run--router"
    write_trial(
        job,
        task="t1",
        trial_name="t1__ok",
        reward=1.0,
        session_id="sess-ok",
        beta_output=BETA_ACK,
    )
    corrupt = write_trial(
        job,
        task="t2",
        trial_name="t2__corrupt",
        reward=1.0,
        beta_output=BETA_ACK,
        codex_events=(),
    )
    (corrupt / "agent" / "trajectory.json").write_text("{}")
    report = build_report(
        benchmark="terminal-bench-4",
        run_id="run",
        trials_by_arm={ARMS["router"]: load_job(ARMS["router"], job)},
        k=1,
        analytics_rows=[_analytics("sess-ok", 5.0)],
        tap_rows=[],
    )
    (summary,) = report.arms
    assert summary.router_billed_usd == pytest.approx(5.0)
    assert summary.suppress_list_price_fallback is True
    assert arm_spend_usd(summary) == pytest.approx(5.0)
    markdown = render_markdown(report)
    assert "$5.00 router-billed" in markdown
    assert "(incomplete)" in markdown


def test_claimed_elsewhere_requires_matching_rows(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    router_job = tmp_path / "run--router"
    force_job = tmp_path / "run--router-sol"
    write_trial(
        router_job,
        task="t1",
        trial_name="t1__owner",
        reward=1.0,
        session_id="shared-sess",
        beta_output=BETA_ACK,
    )
    corrupt = write_trial(
        force_job,
        task="t1",
        trial_name="t1__thief",
        reward=1.0,
        codex_events=({"type": "thread.started", "thread_id": "shared-sess"},),
    )
    (corrupt / "agent" / "trajectory.json").write_text("{}")
    report = build_report(
        benchmark="terminal-bench-4",
        run_id="run",
        trials_by_arm={
            ARMS["router"]: load_job(ARMS["router"], router_job),
            ARMS["router-sol"]: load_job(ARMS["router-sol"], force_job),
        },
        k=1,
        analytics_rows=[],
        tap_rows=[],
    )
    by_arm = {s.arm: s for s in report.arms}
    assert by_arm["router-sol"].trials_with_spend_claimed_elsewhere == []
    assert "t1__thief" in by_arm["router-sol"].sessions_without_router_rows


def test_direct_arm_does_not_take_openrouter_tap_spend(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    sol_job = tmp_path / "run--sol"
    openrouter_job = tmp_path / "run--openrouter-beta"
    corrupt = write_trial(
        sol_job,
        task="t1",
        trial_name="t1__sol",
        reward=1.0,
        codex_events=(
            THREAD,
            {"type": "turn.completed", "usage": {"input_tokens": 1000, "cached_input_tokens": 0, "output_tokens": 50}},
        ),
    )
    (corrupt / "agent" / "trajectory.json").write_text("{}")
    write_trial(
        openrouter_job,
        task="t1",
        trial_name="t1__or",
        reward=1.0,
        session_id="thread-from-stream",
    )
    tap_rows = [{"session_id": "thread-from-stream", "served_model": "openai/gpt-5.6", "cost_usd": 2.5}]
    report = build_report(
        benchmark="terminal-bench-4",
        run_id="run",
        trials_by_arm={
            ARMS["sol"]: load_job(ARMS["sol"], sol_job),
            ARMS["openrouter-beta"]: load_job(ARMS["openrouter-beta"], openrouter_job),
        },
        k=1,
        analytics_rows=None,
        tap_rows=tap_rows,
    )
    by_arm = {s.arm: s for s in report.arms}
    assert by_arm["sol"].tap_cost_usd is None
    assert by_arm["sol"].unattributed_tap_cost_usd is None
    assert by_arm["sol"].agent_cost_usd is not None
    assert by_arm["openrouter-beta"].tap_cost_usd == pytest.approx(2.5)


def test_openrouter_untrusted_tap_spend_is_recovered_once(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    job = tmp_path / "run--openrouter-beta"
    trial_dir = write_trial(job, task="t1", trial_name="t1__corrupt", reward=1.0, codex_events=(THREAD,))
    (trial_dir / "agent" / "trajectory.json").write_text("{}")
    report = build_report(
        benchmark="terminal-bench-4",
        run_id="run",
        trials_by_arm={ARMS["openrouter-beta"]: load_job(ARMS["openrouter-beta"], job)},
        k=1,
        analytics_rows=None,
        tap_rows=[{"session_id": "thread-from-stream", "served_model": "openai/gpt-5.6", "cost_usd": 2.5}],
    )
    (summary,) = report.arms
    assert summary.tap_cost_usd == pytest.approx(2.5)
    assert summary.unattributed_tap_cost_usd == pytest.approx(2.5)
    assert arm_spend_usd(summary) == pytest.approx(2.5)


def test_conflicting_openrouter_tap_recovery_is_deterministic(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    auto_job = tmp_path / "run--openrouter"
    beta_job = tmp_path / "run--openrouter-beta"
    for job, trial_name in ((auto_job, "z__late"), (beta_job, "a__early")):
        corrupt = write_trial(job, task="t1", trial_name=trial_name, reward=1.0, codex_events=(THREAD,))
        (corrupt / "agent" / "trajectory.json").write_text("{}")
    tap_rows = [{"session_id": "thread-from-stream", "served_model": "openai/gpt-5.6", "cost_usd": 6.0}]
    for order in (
        {
            ARMS["openrouter"]: load_job(ARMS["openrouter"], auto_job),
            ARMS["openrouter-beta"]: load_job(ARMS["openrouter-beta"], beta_job),
        },
        {
            ARMS["openrouter-beta"]: load_job(ARMS["openrouter-beta"], beta_job),
            ARMS["openrouter"]: load_job(ARMS["openrouter"], auto_job),
        },
    ):
        report = build_report(
            benchmark="terminal-bench-4",
            run_id="run",
            trials_by_arm=order,
            k=1,
            analytics_rows=None,
            tap_rows=tap_rows,
        )
        by_arm = {s.arm: s for s in report.arms}
        assert by_arm["openrouter"].tap_cost_usd == pytest.approx(6.0)
        assert arm_spend_usd(by_arm["openrouter"]) == pytest.approx(6.0)
        assert by_arm["openrouter-beta"].tap_cost_usd is None
        assert "a__early" in by_arm["openrouter-beta"].trials_with_spend_claimed_elsewhere
        assert arm_spend_usd(by_arm["openrouter-beta"]) is None


def test_same_arm_trusted_tap_collision_without_rows_marks_incomplete(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    job = tmp_path / "run--openrouter-beta"
    write_trial(
        job,
        task="t0",
        trial_name="t0__billed",
        reward=1.0,
        session_id="billed-sess",
    )
    write_trial(
        job,
        task="t1",
        trial_name="t1__owner",
        reward=1.0,
        session_id="shared-sess",
    )
    corrupt = write_trial(
        job,
        task="t2",
        trial_name="t2__thief",
        reward=1.0,
        codex_events=({"type": "thread.started", "thread_id": "shared-sess"},),
    )
    (corrupt / "agent" / "trajectory.json").write_text("{}")
    report = build_report(
        benchmark="terminal-bench-4",
        run_id="run",
        trials_by_arm={ARMS["openrouter-beta"]: load_job(ARMS["openrouter-beta"], job)},
        k=1,
        analytics_rows=None,
        tap_rows=[{"session_id": "billed-sess", "served_model": "openai/gpt-5.6", "cost_usd": 5.0}],
    )
    (summary,) = report.arms
    # Trusted billed rows remain and stay visible, marked incomplete after the drop.
    assert summary.tap_cost_usd == pytest.approx(5.0)
    assert summary.suppress_list_price_fallback is True
    assert arm_spend_usd(summary) == pytest.approx(5.0)
    markdown = render_markdown(report)
    assert "$5.00 OpenRouter-billed" in markdown
    assert "(incomplete)" in markdown


def test_same_arm_duplicate_untrusted_stream_ids_mark_incomplete(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    job = tmp_path / "run--router"
    for trial_name in ("z__late", "a__early"):
        corrupt = write_trial(
            job,
            task="t1" if trial_name.startswith("a") else "t2",
            trial_name=trial_name,
            reward=1.0,
            beta_output=BETA_ACK,
            codex_events=(THREAD,),
        )
        (corrupt / "agent" / "trajectory.json").write_text("{}")
    report = build_report(
        benchmark="terminal-bench-4",
        run_id="run",
        trials_by_arm={ARMS["router"]: load_job(ARMS["router"], job)},
        k=1,
        analytics_rows=[_analytics("thread-from-stream", 3.0)],
        tap_rows=[],
    )
    (summary,) = report.arms
    # Winner still recovers the rows once; loser flags Cost as incomplete, not blank.
    assert summary.router_billed_usd == pytest.approx(3.0)
    assert summary.unattributed_router_billed_usd == pytest.approx(3.0)
    assert "z__late" in summary.trials_with_spend_claimed_elsewhere
    assert summary.suppress_list_price_fallback is True
    assert arm_spend_usd(summary) == pytest.approx(3.0)
    markdown = render_markdown(report)
    assert "$3.00 router-billed" in markdown
    assert "(incomplete)" in markdown


def test_claimed_stream_id_is_not_listed_as_missing_router_rows(
    tmp_path: Path, write_trial: TrialWriter
) -> None:
    job = tmp_path / "run--router"
    write_trial(
        job,
        task="t1",
        trial_name="t1__ok",
        reward=1.0,
        session_id="sess-ok",
        beta_output=BETA_ACK,
    )
    corrupt = write_trial(
        job,
        task="t2",
        trial_name="t2__corrupt",
        reward=1.0,
        beta_output=BETA_ACK,
        codex_events=({"type": "thread.started", "thread_id": "sess-ok"},),
    )
    (corrupt / "agent" / "trajectory.json").write_text("{}")
    report = build_report(
        benchmark="terminal-bench-4",
        run_id="run",
        trials_by_arm={ARMS["router"]: load_job(ARMS["router"], job)},
        k=1,
        analytics_rows=[_analytics("sess-ok", 1.0)],
        tap_rows=[],
    )
    (summary,) = report.arms
    assert summary.trials_with_untrusted_session == ["t2__corrupt"]
    assert "t2__corrupt" not in summary.sessions_without_router_rows
    assert summary.trials_with_spend_claimed_elsewhere == []
    assert summary.router_billed_usd == pytest.approx(1.0)
    assert summary.suppress_list_price_fallback is False
    assert arm_spend_usd(summary) == pytest.approx(1.0)
