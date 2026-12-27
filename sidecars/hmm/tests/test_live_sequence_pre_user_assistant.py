"""Regression tests for pre-user assistant messages in live_sequence."""

from __future__ import annotations

from hmm_sidecar.classifier_package.live_sequence import conversation_sequence_turns
from hmm_sidecar.classifier_package.serving_profile import (
    legacy_gemini_user_agent_turn_window_profile,
)


def test_pre_user_assistant_does_not_leak_into_first_agent_block() -> None:
    profile = legacy_gemini_user_agent_turn_window_profile()
    messages = [
        {"role": "assistant", "text": "PRE_USER_PKG_LEAK"},
        {"role": "user", "text": "First user prompt"},
        {"role": "assistant", "text": "POST_USER_PKG_REPLY"},
        {"role": "user", "text": "Second user prompt"},
    ]

    turns, _ = conversation_sequence_turns(
        messages,
        fallback_text="",
        max_elements=8,
        package_profile=profile,
    )

    assert len(turns) == 3
    agent_doc = turns[1].turn_text
    assert "PRE_USER_PKG_LEAK" not in agent_doc
    assert "POST_USER_PKG_REPLY" in agent_doc


def test_pre_user_assistant_ignored_when_first_turn_has_no_agent_reply() -> None:
    profile = legacy_gemini_user_agent_turn_window_profile()
    messages = [
        {"role": "assistant", "text": "PRE_USER_ONLY_LEAK"},
        {"role": "user", "text": "First user prompt"},
        {"role": "user", "text": "Second user prompt"},
    ]

    turns, _ = conversation_sequence_turns(
        messages,
        fallback_text="",
        max_elements=8,
        package_profile=profile,
    )

    assert len(turns) == 3
    assert all("PRE_USER_ONLY_LEAK" not in turn.turn_text for turn in turns)
