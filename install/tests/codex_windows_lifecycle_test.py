#!/usr/bin/env python3
"""Lifecycle suite for the native-Windows Codex hook install.

Install -> config/wrapper state -> reinstall/uninstall coverage. Runs only
on Windows with Git for Windows; settings coverage (feature forms, jq
bootstrap, review records) lives in codex_windows_settings_test.py, smoke
and parity in codex_windows_hooks_test.py.
"""

import json
import os
import subprocess
import unittest

from codex_windows_fixture import (
    CMD_EXE, GIT_BASH, PREREQS, USER_ARGS,
    CodexWindowsCase, to_posix, toml_basic,
)


@unittest.skipUnless(PREREQS, "needs Windows, Git for Windows, cmd.exe, PowerShell 5.1, cygpath")
class CodexWindowsLifecycleTest(CodexWindowsCase):
    def create_test_symlink(self, target, link):
        try:
            os.symlink(target, link)
        except OSError as exc:
            if getattr(exc, "winerror", None) == 1314 \
                    and not (os.environ.get("CI") or os.environ.get("GITHUB_ACTIONS")):
                self.skipTest(f"Windows symlink privilege unavailable: {exc}")
            raise

    def test_user_scope_wrappers_and_registration(self):
        home, res = self.install("user", USER_ARGS)
        self.assertEqual(res.returncode, 0, res.stderr[-800:])
        status_cmd = self.expected_command(to_posix(home / ".weave/codex-status.cmd"))
        directive_cmd = self.expected_command(to_posix(home / ".weave/codex-directive.cmd"))
        self.assert_wrapper(home / ".weave/codex-status.cmd", "status", "codex-status.sh")
        self.assert_wrapper(home / ".weave/codex-directive.cmd", "directive", "codex-directive.sh")
        self.assertTrue((home / ".weave/codex-status.sh").is_file())
        self.assertTrue((home / ".weave/codex-directive.sh").is_file())
        self.assert_registered(home / ".codex/config.toml", status_cmd, directive_cmd)

    def test_project_dir_scope_wrappers(self):
        project = self.work / "project space"
        project.mkdir()
        home, res = self.install("pdir",
            ["--codex", "--scope", "project", "--dir", to_posix(project), "--quiet",
             "--base-url", "http://127.0.0.1:9"])
        self.assertEqual(res.returncode, 0, res.stderr[-800:])
        self.assert_wrapper(project / ".codex/weave-status.cmd", "status", "weave-status.sh")
        self.assert_wrapper(project / ".codex/weave-directive.cmd", "directive", "weave-directive.sh")
        self.assertTrue((project / ".codex/weave-status.sh").is_file())
        self.assertTrue((project / ".codex/weave-directive.sh").is_file())
        status_cmd = self.expected_command(to_posix(project / ".codex/weave-status.cmd"))
        directive_cmd = self.expected_command(to_posix(project / ".codex/weave-directive.cmd"))
        self.assert_registered(project / ".codex/config.toml", status_cmd, directive_cmd)
        self.assertIn("weave-status.cmd", status_cmd)
        self.assertIn("weave-directive.cmd", directive_cmd)

        # --dir uninstall reverses the whole project install.
        res = self.uninstall(["--codex", "--scope", "project", "--dir", to_posix(project)],
                             home)
        self.assertEqual(res.returncode, 0, res.stderr[-800:] + res.stdout[-800:])
        for name in ("weave-status.sh", "weave-directive.sh",
                     "weave-status.cmd", "weave-directive.cmd"):
            self.assertFalse((project / ".codex" / name).exists(), f"{name} survived")
        config_path = project / ".codex/config.toml"
        if config_path.is_file():
            config = self.load_config(config_path)
            commands = self.all_commands(config)
            self.assertFalse(any("weave-status" in c or "weave-directive" in c
                                 for c in commands), f"owned hooks survived: {commands}")
            self.assertNotIn("weave", config.get("model_providers", {}))

    def test_project_gitignore_covers_wrappers(self):
        repo = self.work / "proj repo"
        repo.mkdir()
        git = str(GIT_BASH.parent.parent / "cmd" / "git.exe")
        env = self.env_for(self.work / "home")
        subprocess.run([git, "init", "-q", "."], cwd=repo, env=env, check=True, timeout=30)
        _, res = self.install("repo", ["--codex", "--scope", "project", "--quiet",
                                     "--base-url", "http://127.0.0.1:9"], cwd=repo)
        self.assertEqual(res.returncode, 0, res.stderr[-800:])
        lines = (repo / ".gitignore").read_text(encoding="utf-8").splitlines()
        for entry in (".codex/weave-status.sh", ".codex/weave-directive.sh",
                      ".codex/weave-status.cmd", ".codex/weave-directive.cmd"):
            self.assertIn(entry, lines)

    def test_unowned_wrappers_are_never_touched(self):
        # A foreign file or a near-match marker (whole-line match required)
        # must survive: status aborts the install, directive only loses its hook.
        for label in ("foreign", "near-match"):
            for kind in ("status", "directive"):
                with self.subTest(label=label, kind=kind):
                    home = self.work / f"home {label} {kind}"
                    (home / ".weave").mkdir(parents=True)
                    target = home / ".weave" / f"codex-{kind}.cmd"
                    if label == "foreign":
                        original = b"@echo off\r\necho foreign\r\n"
                    else:
                        original = (f"@echo off\r\n:: weave-router managed codex {kind} wrapper \r\n").encode()
                    target.write_bytes(original)
                    _, res = self.install(f"{label}-{kind}", USER_ARGS, home=home)
                    self.assertEqual(target.read_bytes(), original)
                    config = home / ".codex" / "config.toml"
                    commands = [cmd for _, cmd in self.hook_commands(config)] if config.is_file() else []
                    if kind == "status":
                        self.assertNotEqual(res.returncode, 0, "unowned status wrapper must abort")
                        if config.is_file():
                            self.assertNotIn("weave", self.load_config(config).get("model_providers", {}))
                    else:
                        self.assertEqual(res.returncode, 0, res.stderr[-800:])
                        self.assertFalse(any("codex-directive.cmd" in c for c in commands),
                                         f"unowned directive wrapper registered: {commands}")
                        status_cmd = self.expected_command(to_posix(home / ".weave/codex-status.cmd"))
                        self.assertEqual(commands.count(status_cmd), 4)

    def test_markerless_migration_reinstall_and_uninstall(self):
        # The "t home mig" segment keeps a backslash-t sequence in the Win32
        # spelling, proving the strip decodes \\t as backslash+t, never tab.
        home = self.work / "t home mig"
        _, res = self.install("mig", USER_ARGS, home=home)
        self.assertEqual(res.returncode, 0, res.stderr[-800:])
        config_path = home / ".codex" / "config.toml"
        sh_status = to_posix(home / ".weave/codex-status.sh")
        sh_directive = to_posix(home / ".weave/codex-directive.sh")
        cmd_status = self.expected_command(to_posix(home / ".weave/codex-status.cmd"))
        cmd_directive = self.expected_command(to_posix(home / ".weave/codex-directive.cmd"))
        foreign_basename = "/unrelated/place/codex-status.sh"
        foreign_prefix = cmd_status + " --extra"
        foreign_child = "echo third-party"
        # A foreign command that differs from an owned one only by a TOML
        # escape: json.dumps emits a valid basic string whose \t must decode
        # to a real tab, never collapse onto the owned path.
        foreign_escaped = sh_status + "\t"

        # Markerless legacy layout: owned .sh and wrapper commands in basic and
        # literal strings, plus foreign registrations that must survive.
        seed = f'''model = "gpt-5.1-contributor"
model_provider = "weave"

[features]
unified_exec = true

[model_providers.weave]
name = "Weave Router"
base_url = "http://127.0.0.1:9/v1"
wire_api = "responses"

[model_providers.foreign]
name = "Foreign"

[[hooks.SessionStart]]
[[hooks.SessionStart.hooks]]
type = "command"
command = {toml_basic(sh_status)}

[[hooks.SessionStart.hooks]]
type = "command"
command = {toml_basic(cmd_status)}

[[hooks.UserPromptSubmit]]
[[hooks.UserPromptSubmit.hooks]]
type = "command"
command = {toml_basic(sh_directive)}

[[hooks.UserPromptSubmit.hooks]]
type = "command"
command = '{cmd_directive}'

[[hooks.UserPromptSubmit.hooks]]
type = "command"
command = {toml_basic(foreign_basename)}

[[hooks.UserPromptSubmit.hooks]]
type = "command"
command = {toml_basic(foreign_prefix)}

[[hooks.UserPromptSubmit.hooks]]
type = "command"
command = {json.dumps(foreign_escaped)}

[[hooks.Stop]]
[[hooks.Stop.hooks]]
type = "command"
command = {toml_basic(cmd_status)}

[[hooks.PreToolUse]]
matcher = "spawn_agent"
[[hooks.PreToolUse.hooks]]
type = "command"
command = {toml_basic(cmd_status)}

[[hooks.PreToolUse.hooks]]
type = "command"
command = {toml_basic(foreign_child)}

[[hooks.Notification]]
'''
        config_path.write_text(seed, encoding="utf-8")

        # Reinstall: every owned registration collapses to one fresh set.
        _, res = self.install("mig2", USER_ARGS, home=home)
        self.assertEqual(res.returncode, 0, res.stderr[-800:])
        config = self.load_config(config_path)
        commands = self.all_commands(config)
        self.assertEqual(commands.count(cmd_status), 4, f"status cmds: {commands}")
        self.assertEqual(commands.count(cmd_directive), 1, f"directive cmds: {commands}")
        for owned in (sh_status, sh_directive):
            self.assertNotIn(owned, commands)
        for foreign in (foreign_basename, foreign_prefix, foreign_child, foreign_escaped):
            self.assertIn(foreign, commands)
        pre_tool_use = [g for g in config["hooks"]["PreToolUse"]
                        if g.get("matcher") == "spawn_agent"]
        self.assertEqual(len(pre_tool_use), 1)
        self.assertEqual([h["command"] for h in pre_tool_use[0]["hooks"]], [foreign_child])
        self.assertIn("Notification", config["hooks"])
        self.assertTrue(config["features"]["hooks"])
        self.assertTrue(config["features"]["unified_exec"])
        self.assertIn("weave", config["model_providers"])
        self.assertIn("foreign", config["model_providers"])

        # Serializer pass: markers gone, layout kept. Uninstall must still
        # remove everything owned and preserve everything else.
        self.simulate_serializer(config_path)
        res = self.uninstall(["--codex", "--scope", "user"], home)
        self.assertEqual(res.returncode, 0, res.stderr[-800:] + res.stdout[-800:])
        self.assertTrue(config_path.is_file())
        config = self.load_config(config_path)
        commands = self.all_commands(config)
        for owned in (sh_status, sh_directive, cmd_status, cmd_directive):
            self.assertNotIn(owned, commands, f"owned command survived: {owned}")
        for foreign in (foreign_basename, foreign_prefix, foreign_child, foreign_escaped):
            self.assertIn(foreign, commands)
        self.assertNotIn("weave", config.get("model_providers", {}))
        self.assertIn("foreign", config["model_providers"])
        self.assertNotEqual(config.get("model_provider"), "weave")
        self.assertNotIn("hooks", config.get("features", {}))
        self.assertTrue(config["features"]["unified_exec"])
        pre_tool_use = [g for g in config["hooks"]["PreToolUse"]
                        if g.get("matcher") == "spawn_agent"]
        self.assertEqual(len(pre_tool_use), 1)
        self.assertEqual([h["command"] for h in pre_tool_use[0]["hooks"]], [foreign_child])
        self.assertIn("Notification", config["hooks"])
        for name in ("codex-status.sh", "codex-directive.sh",
                     "codex-status.cmd", "codex-directive.cmd"):
            self.assertFalse((home / ".weave" / name).exists(), f"{name} survived")
        self.assertFalse((home / ".weave").exists(), ".weave dir not cleaned")

    def test_wrapper_ownership_edges(self):
        foreign_bytes = b"@echo off\r\necho foreign\r\n"

        # A missing wrapper counts as ours: reinstall recreates it and keeps
        # exactly the registrations this version ships.
        for kind in ("status", "directive"):
            with self.subTest(kind=kind):
                home = self.work / f"edge missing-{kind}"
                _, res = self.install(f"edge-m-{kind}1", USER_ARGS, home=home)
                self.assertEqual(res.returncode, 0, res.stderr[-800:])
                cmd_path = home / ".weave" / f"codex-{kind}.cmd"
                cmd_path.unlink()
                _, res = self.install(f"edge-m-{kind}2", USER_ARGS, home=home)
                self.assertEqual(res.returncode, 0, res.stderr[-800:])
                self.assertTrue(cmd_path.is_file())
                self.assertIn(f"weave-router managed codex {kind} wrapper",
                              cmd_path.read_bytes().decode("utf-8"))
                commands = self.all_commands(self.load_config(home / ".codex/config.toml"))
                needle = f"codex-{kind}.cmd"
                self.assertEqual(sum(needle in c for c in commands),
                                 4 if kind == "status" else 1)

        # A foreign or linked directive wrapper is never modified and never
        # registered anew, while a markerless registration already pointing at
        # it is the user's and survives reinstall exactly once. The group is
        # moved out of the managed markers first: inside them the registration
        # is ours and the block rewrite simply drops it.
        for link in ("foreign", "symlink", "dangling"):
            with self.subTest(link=link):
                home = self.work / f"edge {link}-directive"
                _, res = self.install(f"edge-{link}-d1", USER_ARGS, home=home)
                self.assertEqual(res.returncode, 0, res.stderr[-800:])
                config_path = home / ".codex/config.toml"
                cmd_path = home / ".weave" / "codex-directive.cmd"
                payload = home / ".weave" / f"foreign-{link}.txt"
                payload.write_bytes(b"foreign payload\r\n")
                if link == "foreign":
                    cmd_path.write_bytes(foreign_bytes)
                else:
                    cmd_path.unlink()
                    self.create_test_symlink(
                        payload if link == "symlink" else home / "no-such-target",
                        cmd_path)
                self.move_managed_hook_group(config_path, "codex-directive.cmd")
                _, res = self.install(f"edge-{link}-d2", USER_ARGS, home=home)
                self.assertEqual(res.returncode, 0, res.stderr[-800:])
                if link == "foreign":
                    self.assertEqual(cmd_path.read_bytes(), foreign_bytes)
                else:
                    self.assertTrue(os.path.islink(cmd_path))
                    if link == "symlink":
                        self.assertEqual(payload.read_bytes(), b"foreign payload\r\n")
                    else:
                        self.assertFalse(cmd_path.exists())
                        self.assertFalse((home / "no-such-target").exists())
                commands = self.all_commands(self.load_config(config_path))
                self.assertEqual(sum("codex-directive.cmd" in c for c in commands), 1,
                                 f"markerless directive registration must be kept once: {commands}")
                status_cmd = self.expected_command(to_posix(home / ".weave/codex-status.cmd"))
                self.assertEqual(commands.count(status_cmd), 4)

        # The reverse edge: the .sh helper turns foreign while the wrapper
        # stays ours. The wrapper command is still owned, so its markerless
        # registration is stripped and none is re-added -- an old managed
        # wrapper must not keep executing a now-foreign helper.
        home = self.work / "edge foreign-sh"
        _, res = self.install("edge-fsh1", USER_ARGS, home=home)
        self.assertEqual(res.returncode, 0, res.stderr[-800:])
        config_path = home / ".codex/config.toml"
        sh_path = home / ".weave" / "codex-directive.sh"
        sh_path.write_bytes(b"foreign helper\n")
        self.move_managed_hook_group(config_path, "codex-directive.cmd")
        _, res = self.install("edge-fsh2", USER_ARGS, home=home)
        self.assertEqual(res.returncode, 0, res.stderr[-800:])
        self.assertEqual(sh_path.read_bytes(), b"foreign helper\n")
        commands = self.all_commands(self.load_config(config_path))
        self.assertEqual(sum("codex-directive.cmd" in c for c in commands), 0,
                         f"foreign helper must not stay registered: {commands}")
        status_cmd = self.expected_command(to_posix(home / ".weave/codex-status.cmd"))
        self.assertEqual(commands.count(status_cmd), 4)

        # A linked status wrapper is refused before any config write: the
        # install aborts, the registration set is untouched, and the link,
        # payload and absent target all survive.
        for link in ("symlink", "dangling"):
            with self.subTest(kind="status", link=link):
                home = self.work / f"edge {link}-status"
                _, res = self.install(f"edge-{link}-s1", USER_ARGS, home=home)
                self.assertEqual(res.returncode, 0, res.stderr[-800:])
                config_path = home / ".codex/config.toml"
                before = config_path.read_bytes()
                cmd_path = home / ".weave" / "codex-status.cmd"
                payload = home / ".weave" / f"foreign-{link}-status.txt"
                payload.write_bytes(b"foreign payload\r\n")
                cmd_path.unlink()
                self.create_test_symlink(
                    payload if link == "symlink" else home / "no-such-target-status",
                    cmd_path)
                _, res = self.install(f"edge-{link}-s2", USER_ARGS, home=home)
                self.assertNotEqual(res.returncode, 0, "linked status wrapper must abort")
                self.assertTrue(os.path.islink(cmd_path))
                if link == "symlink":
                    self.assertEqual(payload.read_bytes(), b"foreign payload\r\n")
                else:
                    self.assertFalse(cmd_path.exists())
                    self.assertFalse((home / "no-such-target-status").exists())
                self.assertEqual(config_path.read_bytes(), before,
                                 "aborted install must not rewrite config.toml")
                commands = self.all_commands(self.load_config(config_path))
                self.assertEqual(sum("codex-status.cmd" in c for c in commands), 4)

        # A dangling status .sh is refused before any write; the link and its
        # (absent) target are left exactly as found.
        home = self.work / "edge dangling-sh"
        (home / ".weave").mkdir(parents=True)
        sh_path = home / ".weave" / "codex-status.sh"
        self.create_test_symlink(home / "no-such-target.sh", sh_path)
        _, res = self.install("edge-dsh", USER_ARGS, home=home)
        self.assertNotEqual(res.returncode, 0, "dangling status helper must abort")
        self.assertTrue(os.path.islink(sh_path))
        self.assertFalse(sh_path.exists())
        self.assertFalse((home / "no-such-target.sh").exists())

    def test_missing_pinned_launcher_falls_back_without_npx(self):
        home, res = self.install("missing", USER_ARGS)
        self.assertEqual(res.returncode, 0, res.stderr[-800:])
        marker = self.work / "missing-npx.marker"
        env_extra = {"WEAVE_NPX_MARKER": str(marker)}
        for kind, script in (("directive", "codex-directive.cmd"), ("status", "codex-status.cmd")):
            with self.subTest(kind=kind):
                src = home / ".weave" / script
                lines = src.read_bytes().split(b"\r\n")
                for i, line in enumerate(lines):
                    if line.startswith(b'set "GIT_BASH='):
                        lines[i] = b'set "GIT_BASH=C:\\missing\\no bash\\bash.exe"'
                probe = home / ".weave" / f"probe-{kind}.cmd"
                probe.write_bytes(b"\r\n".join(lines))
                payload = json.dumps({"prompt": "$router-status" if kind == "directive"
                                      else "hi", "hook_event_name": "UserPromptSubmit",
                                      "session_id": "s"}).encode()
                r = subprocess.run([str(CMD_EXE), "/d", "/c", str(probe)], input=payload,
                                   capture_output=True, env=self.env_for(home, path=self.smoke_path) | env_extra,
                                   cwd=str(self.work), timeout=30)
                self.assertEqual(r.returncode, 0, r.stderr[-300:])
                if kind == "directive":
                    self.assertEqual(r.stdout.decode().strip(), '{"continue":true}')
                else:
                    self.assertEqual(r.stdout, b"")
        self.assertFalse(marker.exists(), "stub npx ran despite the missing pinned launcher")
