#!/usr/bin/env python3
"""Orchestration suite for the native-Windows Codex hook install.

Runtime smoke of the generated .cmd wrappers across cmd.exe and PowerShell,
plus the portable install.sh/uninstall.sh shared-function parity check.
Install/uninstall lifecycle coverage lives in codex_windows_lifecycle_test.py;
the disposable-HOME harness lives in codex_windows_fixture.py.
"""

import json
import unittest

from codex_windows_fixture import (
    INSTALL, PREREQS, SHARED_FUNCTIONS, STUB, UNINSTALL, USER_ARGS,
    CodexWindowsCase, extract_function, to_posix,
)


class SharedFunctionParityTest(unittest.TestCase):
    """install.sh and uninstall.sh ship standalone, so the hook helpers they
    share must stay byte-identical; this runs everywhere, not just Windows."""

    def test_shared_function_bodies_identical(self):
        install = INSTALL.read_text(encoding="utf-8")
        uninstall = UNINSTALL.read_text(encoding="utf-8")
        for name in SHARED_FUNCTIONS:
            with self.subTest(fn=name):
                ours = extract_function(install, name)
                theirs = extract_function(uninstall, name)
                self.assertIsNotNone(ours, f"{name} missing from install.sh")
                self.assertIsNotNone(theirs, f"{name} missing from uninstall.sh")
                self.assertEqual(ours, theirs, f"{name} drifted between the scripts")


@unittest.skipUnless(PREREQS, "needs Windows, Git for Windows, cmd.exe, PowerShell 5.1, cygpath")
class CodexWindowsHooksTest(CodexWindowsCase):
    def test_utf8_passthrough_across_shells(self):
        home, res = self.install("smoke", USER_ARGS)
        self.assertEqual(res.returncode, 0, res.stderr[-800:])
        config = home / ".codex/config.toml"
        command = self.directive_command(config, "codex-directive.cmd")
        # Only this test swaps the managed sibling .sh for a probe that tees
        # stdin to a marker: the .cmd wrapper and registration stay untouched,
        # and the bytes Codex pipes through cmd/PowerShell must arrive intact.
        helper = home / ".weave/codex-directive.sh"
        helper.write_bytes(
            b"cat > \"$WEAVE_PAYLOAD_MARKER\"\n"
            b"printf '{\"continue\":true}\\n'\n")
        payload = json.dumps({"prompt": "café — naïve ✓"}, ensure_ascii=False).encode("utf-8")
        for shell in ("cmd", "ps5", "ps7"):
            with self.subTest(shell=shell):
                marker = self.work / f"utf8-{shell}.marker"
                r = self.smoke(command, payload, shell=shell, home=home,
                               env_extra={"WEAVE_PAYLOAD_MARKER": to_posix(marker)})
                self.assertEqual(r.returncode, 0, r.stderr[-300:])
                self.assertEqual(r.stdout.decode("utf-8").strip(), '{"continue":true}')
                self.assertTrue(marker.is_file(), f"{shell} never ran the helper")
                self.assertEqual(marker.read_bytes(), payload,
                                 f"{shell} corrupted the UTF-8 payload")

    def test_router_status_block_user_and_project(self):
        if self.jq is None:
            self.skipTest("jq required for the directive decision smoke")
        (self.work / "rstatus project").mkdir()
        cases = [("user", USER_ARGS, "home rstatus", "codex-directive.cmd"),
                 ("project", ["--codex", "--scope", "project", "--dir",
                              to_posix(self.work / "rstatus project"), "--quiet",
                              "--base-url", "http://127.0.0.1:9"], "home rstatusp", "weave-directive.cmd")]
        for tag, args, home_name, needle in cases:
            with self.subTest(scope=tag):
                home = self.work / home_name
                home.mkdir()
                _, res = self.install(f"rstatus-{tag}", args, home=home)
                self.assertEqual(res.returncode, 0, res.stderr[-800:])
                config = (home / ".codex/config.toml") if tag == "user" else \
                    (self.work / "rstatus project" / ".codex/config.toml")
                command = self.directive_command(config, needle)
                marker = self.work / f"npx-{tag}.marker"
                r = self.smoke(command, json.dumps({"prompt": "$router-status"}).encode(),
                               home=home, env_extra={"WEAVE_NPX_MARKER": str(marker)})
                self.assertEqual(r.returncode, 0, r.stderr[-300:])
                decision = json.loads(r.stdout.decode().strip().splitlines()[-1])
                self.assertEqual(decision.get("decision"), "block")
                self.assertIn(STUB, str(decision.get("reason", "")))
                self.assertTrue(marker.exists(), "stub npx did not run")


if __name__ == "__main__":
    unittest.main(verbosity=2)
