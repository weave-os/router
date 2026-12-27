#!/usr/bin/env python3
"""Regression tests for the Weave Checks release-tag verification gate."""

import re
import unittest
from pathlib import Path


WORKFLOW = (
    Path(__file__).resolve().parents[1] / ".github" / "workflows" / "weave-checks.yml"
)
SAME_REPOSITORY = "github.event.pull_request.head.repo.full_name == github.repository"


class WeaveChecksPinTests(unittest.TestCase):
    def setUp(self) -> None:
        text = WORKFLOW.read_text()
        self.assertIn("  verify-pin:\n", text)
        self.verify_pin, self.privileged = text.split("\n  weave-checks:\n", maxsplit=1)

    def test_privileged_workflow_waits_for_verified_release_tag(self) -> None:
        tag = re.search(r"^\s+TAG:\s*(\S+)\s*$", self.verify_pin, re.MULTILINE)
        pinned_sha = re.search(
            r"^\s+PINNED_SHA:\s*(\S+)\s*$", self.verify_pin, re.MULTILINE
        )
        self.assertIsNotNone(tag)
        self.assertIsNotNone(pinned_sha)
        self.assertRegex(pinned_sha.group(1), r"^[0-9a-f]{40}$")

        needs = re.search(r"^ {4}needs:\s*(\S+)\s*$", self.privileged, re.MULTILINE)
        self.assertIsNotNone(needs)
        self.assertEqual("verify-pin", needs.group(1))
        self.assertIn(
            f"weave-os/checks/.github/workflows/weave-checks.yml@{tag.group(1)}",
            self.privileged,
        )
        self.assertIn('"refs/tags/${TAG}" "refs/tags/${TAG}^{}"', self.verify_pin)
        self.assertIn('if [[ "${resolved}" != "${PINNED_SHA}" ]]', self.verify_pin)

    def test_pin_verification_is_read_only_and_unprivileged(self) -> None:
        self.assertIn("permissions:\n      contents: read", self.verify_pin)
        self.assertNotIn("id-token: write", self.verify_pin)
        self.assertNotIn("secrets:", self.verify_pin)
        self.assertNotIn("actions/checkout@", self.verify_pin)

    def test_gate_cannot_be_bypassed_or_run_for_forks(self) -> None:
        verify_if = re.search(r"^\s+if:\s*(.+)$", self.verify_pin, re.MULTILINE)
        privileged_if = re.search(r"^\s+if:\s*(.+)$", self.privileged, re.MULTILINE)
        self.assertIsNotNone(verify_if)
        self.assertIsNotNone(privileged_if)
        self.assertEqual(SAME_REPOSITORY, verify_if.group(1).strip())
        self.assertEqual(SAME_REPOSITORY, privileged_if.group(1).strip())
        self.assertNotIn("continue-on-error:", self.verify_pin)
        self.assertNotIn("always()", self.privileged)


if __name__ == "__main__":
    unittest.main()
