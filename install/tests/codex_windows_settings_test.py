#!/usr/bin/env python3
"""Settings suite for the native-Windows Codex hook install.

Hook feature forms (dotted/table true/false, conflicts), jq bootstrap and
request gating, and Stop-review-record discrimination. Runs only on Windows
with Git for Windows; the portable parity check lives in
codex_windows_hooks_test.py, lifecycle coverage in
codex_windows_lifecycle_test.py.
"""

import json
import subprocess
import unittest

from codex_windows_fixture import (
    CMD_EXE, INSTALL, JQ_WINDOWS_SHA256, MANAGED_BEGIN, MANAGED_END, PREREQS,
    STUB, USER_ARGS, CodexWindowsCase, sha256_file, to_posix, toml_basic,
)


@unittest.skipUnless(PREREQS, "needs Windows, Git for Windows, cmd.exe, PowerShell 5.1, cygpath")
class CodexWindowsSettingsTest(CodexWindowsCase):
    # ---------- hook feature forms ----------

    def seed_config(self, home, body):
        config_path = home / ".codex" / "config.toml"
        config_path.parent.mkdir(parents=True, exist_ok=True)
        config_path.write_text(body, encoding="utf-8")
        return config_path

    def test_hook_feature_forms(self):

        def install_seed(label, seed, installs=1):
            home = self.work / f"feat {label}"
            home.mkdir()
            config_path = self.seed_config(home, seed)
            for i in range(installs):
                _, res = self.install(f"feat-{label}-{i}", USER_ARGS, home=home)
                self.assertEqual(res.returncode, 0, res.stderr[-800:])
            return home, config_path

        # features.hooks = false as a markerless dotted key: preserved, no
        # hook registrations, no managed feature line, file still parses.
        home, config_path = install_seed(
            "dotted-false", 'model = "gpt-5.1"\nfeatures.hooks = false\n')
        config = self.load_config(config_path)
        self.assertIs(config["features"]["hooks"], False)
        self.assertFalse(self.all_commands(config), f"hooks registered: {config.get('hooks')}")
        text = config_path.read_text(encoding="utf-8")
        self.assertNotIn("weave-router managed codex hooks", text)
        self.assertIn("features.hooks = false", text)
        self.assertIn("weave", config["model_providers"])

        # [features] hooks = false: same outcome through the table form; the
        # tagged insertion must not add a managed true beside it.
        home, config_path = install_seed(
            "table-false", 'model = "gpt-5.1"\n\n[features]\nhooks = false\nunified_exec = true\n')
        config = self.load_config(config_path)
        self.assertIs(config["features"]["hooks"], False)
        self.assertIs(config["features"]["unified_exec"], True)
        self.assertFalse(self.all_commands(config))
        self.assertNotIn("weave-router managed codex hooks",
                         config_path.read_text(encoding="utf-8"))

        # A markerless features.hooks = true is the user's line: reinstall
        # keeps exactly one copy, outside the markers, and emits no duplicate.
        home, config_path = install_seed(
            "dotted-true", 'model = "gpt-5.1"\nfeatures.hooks = true\n', installs=2)
        text = config_path.read_text(encoding="utf-8")
        self.assertEqual(text.count("features.hooks"), 1,
                         f"features.hooks duplicated:\n{text}")
        lines = text.splitlines()
        begin = lines.index(MANAGED_BEGIN)
        end = lines.index(MANAGED_END, begin + 1)
        self.assertIn("features.hooks = true", lines[:begin])
        self.assertFalse(any("features.hooks" in line for line in lines[begin + 1:end]))
        config = self.load_config(config_path)
        self.assertIs(config["features"]["hooks"], True)
        self.assertEqual(sum("codex-status.cmd" in c for c in self.all_commands(config)), 4)

        # A [features] table without the key gets the tagged managed line --
        # including spaced/commented header spellings a literal grep misses.
        home, config_path = install_seed(
            "table-missing", 'model = "gpt-5.1"\n\n[ features ] # preferences\nunified_exec = true\n')
        text = config_path.read_text(encoding="utf-8")
        self.assertIn("hooks = true # weave-router managed codex hooks", text)
        config = self.load_config(config_path)
        self.assertIs(config["features"]["hooks"], True)
        self.assertIs(config["features"]["unified_exec"], True)

        # Unrecognized hooks settings conflict: preserved verbatim, no managed
        # hook groups, routing config still written.
        for label, seed in (
            ("conflict-array", 'model = "gpt-5.1"\nhooks = []\n'),
            ("conflict-table", 'model = "gpt-5.1"\n\n[hooks]\n'),
        ):
            with self.subTest(label=label):
                home, config_path = install_seed(label, seed)
                config = self.load_config(config_path)
                commands = self.all_commands(config)
                self.assertFalse(any("codex-status" in c or "codex-directive" in c
                                     or "weave-status" in c or "weave-directive" in c
                                     for c in commands),
                                 f"managed hooks registered despite conflict: {commands}")
                self.assertIn("weave", config["model_providers"])

    # ---------- jq bootstrap ----------

    def test_jq_bootstrap_install_update_and_status(self):
        asset = self.jq_asset()
        if asset is None:
            self.skipTest("no checksum-verified jq asset (set WEAVE_TEST_JQ_ASSET)")
        case = self.case_bin("jq", npx_body=self.npx_stub_body())
        curl_log = self.work / "jq-curl.log"
        bashenv = self.bash_env_curl("jq", serve_jq=True)
        extra = {"CURL_LOG": to_posix(curl_log), "JQ_ASSET": to_posix(asset),
                 "BASH_ENV": to_posix(bashenv)}
        # PATH carries stubs and system dirs only: no jq anywhere, so the
        # helpers can only find it through the bootstrapped ~/.weave/bin.
        jq_path = self.path_with(case)
        home = self.work / "home jq"
        home.mkdir()
        _, res = self.install("jq", USER_ARGS, home=home, path=jq_path, extra=extra)
        self.assertEqual(res.returncode, 0, res.stderr[-1200:])
        jq_exe = home / ".weave" / "bin" / "jq.exe"
        self.assertTrue(jq_exe.is_file(), "ensure_jq did not install jq.exe")
        self.assertEqual(sha256_file(jq_exe), JQ_WINDOWS_SHA256)
        fetched = [line for line in curl_log.read_text().splitlines() if "jqlang" in line]
        self.assertTrue(fetched, "jq asset was never requested")
        self.assertTrue(all("jq-windows-amd64.exe" in line for line in fetched),
                        f"unexpected jq fetches: {fetched}")

        # SessionStart writes generation state only when jq parses the payload.
        payload = json.dumps({"hook_event_name": "SessionStart",
                              "session_id": "fixture-jq-1"}).encode()
        status_wrapper = home / ".weave" / "codex-status.cmd"
        r = subprocess.run([str(CMD_EXE), "/d", "/c", str(status_wrapper)], input=payload,
                           capture_output=True, env=self.env_for(home, path=jq_path, extra=extra),
                           cwd=str(self.work), timeout=40)
        self.assertEqual(r.returncode, 0, r.stderr[-300:])
        state = self.state_root(home)
        self.assertTrue(list(state.glob("active-*fixture-jq-1")),
                        f"no SessionStart generation state under {state}")

        # $router-status decides through the fixture npx on a jq-free PATH.
        command = self.directive_command(home / ".codex/config.toml", "codex-directive.cmd")
        self.assertTrue(command)
        marker = self.work / "jq-npx.marker"
        r = self.smoke(command, json.dumps({"prompt": "$router-status"}).encode(),
                       home=home, path=jq_path,
                       env_extra={"WEAVE_NPX_MARKER": str(marker)})
        self.assertEqual(r.returncode, 0, r.stderr[-300:])
        decision = json.loads(r.stdout.decode().strip().splitlines()[-1])
        self.assertEqual(decision.get("decision"), "block")
        self.assertIn(STUB, str(decision.get("reason", "")))
        self.assertTrue(marker.exists(), "stub npx did not run")

        # Update reacquires a deleted jq even though later offline checks fail.
        jq_exe.unlink()
        res = self.run_script(
            INSTALL,
            ["update", "--codex", "--scope", "user", "--quiet",
             "--base-url", "http://127.0.0.1:9"],
            home, path=jq_path, extra=extra, timeout=240)
        self.assertTrue(jq_exe.is_file(),
                        f"update did not reacquire jq.exe: {res.stderr[-600:]}")
        self.assertEqual(sha256_file(jq_exe), JQ_WINDOWS_SHA256)

    # ---------- jq is never requested without Windows hooks ----------

    def test_no_jq_request_when_hooks_cannot_install(self):
        asset = self.jq_asset()
        case = self.case_bin("nojq", npx_body=self.npx_stub_body())
        curl_log = self.work / "nojq-curl.log"
        bashenv = self.bash_env_curl("nojq", serve_jq=True)
        extra = {"CURL_LOG": to_posix(curl_log),
                 "JQ_ASSET": to_posix(asset) if asset else "",
                 "BASH_ENV": to_posix(bashenv)}
        jq_path = self.path_with(case)

        def jqlang_fetches():
            if not curl_log.exists():
                return []
            return [line for line in curl_log.read_text().splitlines()
                    if "jqlang" in line or "jq-1.8.1" in line]

        # Explicit features.hooks = false, both spellings, plus an
        # incompatible hooks table: installs succeed offline and never ask
        # for jq because no hook can be registered.
        seeds = {
            "dotted-false": 'model = "gpt-5.1"\nfeatures.hooks = false\n',
            "table-false": 'model = "gpt-5.1"\n\n[features]\nhooks = false\n',
            "conflict": 'model = "gpt-5.1"\nhooks = []\n',
        }
        for label, seed in seeds.items():
            with self.subTest(seed=label):
                if curl_log.exists():
                    curl_log.unlink()
                home = self.work / f"home nojq {label}"
                home.mkdir()
                self.seed_config(home, seed)
                _, res = self.install(f"nojq-{label}", USER_ARGS, home=home,
                                      path=jq_path, extra=extra)
                self.assertEqual(res.returncode, 0, res.stderr[-800:])
                self.assertEqual(jqlang_fetches(), [],
                                 f"jq requested despite {label}: {jqlang_fetches()}")
                config = self.load_config(home / ".codex/config.toml")
                self.assertIn("weave", config["model_providers"])

        # off/on/status on the disabled install: still no jq request and no
        # private jq is acquired.
        home = self.work / "home nojq dotted-false"
        if curl_log.exists():
            curl_log.unlink()
        for verb in ("off", "on", "status"):
            with self.subTest(verb=verb):
                res = self.run_script(
                    INSTALL,
                    [verb, "--codex", "--scope", "user", "--quiet",
                     "--base-url", "http://127.0.0.1:9"],
                    home, path=jq_path, extra=extra, timeout=120)
                self.assertEqual(res.returncode, 0, res.stderr[-800:])
                self.assertEqual(jqlang_fetches(), [],
                                 f"jq requested by '{verb}': {jqlang_fetches()}")
        self.assertFalse((home / ".weave" / "bin" / "jq.exe").exists(),
                         "jq.exe materialized without an install that needs it")

    # ---------- optional jq download vs fatal integrity ----------

    def test_jq_download_unavailable_keeps_routing(self):
        # Optional jq must never fail routing: with the download denied, both
        # a fresh install and an update of an already-hooked home keep the
        # provider config, drop only the managed hooks, and keep the foreign
        # registration. /validate is answered so update's key check passes.
        home = self.work / "home jqunavail"
        home.mkdir()
        foreign = "echo foreign-notification"
        config_path = self.seed_config(home, 'model = "gpt-5.1"\n\n'
                           '[[hooks.Notification]]\n[[hooks.Notification.hooks]]\n'
                           'type = "command"\n'
                           f'command = "{foreign}"\n')
        curl_log = self.work / "jq-unavailable.log"
        path = self.path_with()
        extra = {"CURL_LOG": to_posix(curl_log),
                 "BASH_ENV": to_posix(
                     self.bash_env_curl("jq-unavailable", validate=True))}
        for verb in ("install", "update"):
            with self.subTest(verb=verb):
                if verb == "update":
                    # Seed managed hook groups first: a version-only jq stub
                    # satisfies the minimum check so no download is needed.
                    stub_case = self.case_bin("jqunavail-stub")
                    (stub_case / "jq").write_bytes(
                        b'#!/usr/bin/env bash\n'
                        b'if [ "$1" = "--version" ]; then echo "jq-1.8.1"; exit 0; fi\n'
                        b'echo "jq stub: unsupported" >&2\nexit 1\n')
                    _, res = self.install("jqunavail-setup", USER_ARGS, home=home,
                                          path=self.path_with(stub_case), extra=extra)
                    self.assertEqual(res.returncode, 0, res.stderr[-800:])
                    seeded = self.load_config(config_path)
                    self.assertTrue(any("codex-status.cmd" in c
                                        for c in self.all_commands(seeded)),
                                    "setup install did not register managed hooks")
                args = USER_ARGS if verb == "install" else ["update", *USER_ARGS]
                if curl_log.exists():
                    curl_log.unlink()
                res = self.run_script(INSTALL, args, home, path=path, extra=extra)
                self.assertEqual(res.returncode, 0, res.stderr[-1200:])
                self.assertIn("Could not obtain jq", res.stderr)
                self.assertIn("skipping hook registration", res.stderr)
                config = self.load_config(config_path)
                self.assertEqual(config.get("model_provider"), "weave")
                self.assertIn("weave", config.get("model_providers", {}))
                self.assertEqual(self.all_commands(config), [foreign])
                features = config.get("features", {})
                self.assertNotIn("hooks",
                                 features if isinstance(features, dict) else {})
                bin_dir = home / ".weave" / "bin"
                self.assertFalse((bin_dir / "jq.exe").exists())
                self.assertEqual(list(bin_dir.glob(".jq.*")), [])
                logged = curl_log.read_text().splitlines()
                self.assertTrue(any("jq-windows-amd64.exe" in line for line in logged),
                                f"pinned jq download was never attempted: {logged}")

    def test_jq_bootstrap_failures_that_must_stop(self):
        # Availability is optional; integrity is not: classifier opt-in aborts
        # when jq cannot be obtained, and a checksum mismatch stays fatal.
        bad_asset = self.work / "bad-jq-asset.bin"
        bad_asset.write_bytes(b"not the pinned jq release")
        for tag, classifier, expected in (
            ("classifier", True, "Classifier opt-in"),
            ("bad-sha", False, "checksum verification"),
        ):
            with self.subTest(case=tag):
                log = self.work / f"jqfail-{tag}.log"
                extra = {"CURL_LOG": to_posix(log),
                         "BASH_ENV": to_posix(
                             self.bash_env_curl(tag, serve_jq=not classifier)),
                         "JQ_ASSET": to_posix(bad_asset)}
                if classifier:
                    extra["WEAVE_CAPTURE_LLM_CLASSIFIER"] = "1"
                home, res = self.install(tag, USER_ARGS, path=self.path_with(),
                                         extra=extra)
                self.assertNotEqual(res.returncode, 0, res.stdout[-600:])
                self.assertIn(expected, res.stderr)
                if classifier:
                    self.assertIn("jq 1.6 or newer", res.stderr)
                self.assertFalse((home / ".codex/config.toml").exists())
                self.assertFalse((home / ".weave/bin/jq.exe").exists())
                self.assertEqual(list((home / ".weave/bin").glob(".jq.*")), [])
                logged = log.read_text().splitlines()
                self.assertTrue(any("jq-windows-amd64.exe" in line for line in logged),
                                f"pinned jq download was never attempted: {logged}")

    def test_unrepresentable_hook_path_keeps_routing(self):
        # The registered command rejects these characters in the wrapper path,
        # independently of whether Git Bash itself can run from such a path.
        for classifier in (False, True):
            with self.subTest(classifier=classifier):
                tag = "R&D (classifier)" if classifier else "R&D (ordinary)"
                project = self.work / tag
                project.mkdir()
                name = "unrep-cls" if classifier else "unrep"
                case = self.case_bin(name, npx_body=self.npx_stub_body())
                curl_log = self.work / f"{name}-curl.log"
                bashenv = self.bash_env_curl(name)  # logs every call, always denies
                extra = {"BASH_ENV": to_posix(bashenv),
                         "CURL_LOG": to_posix(curl_log),
                         "WEAVE_CAPTURE_LLM_CLASSIFIER": "1" if classifier else "0"}
                _, res = self.install(
                    name,
                    ["--codex", "--scope", "project", "--dir", to_posix(project),
                     "--quiet", "--base-url", "http://127.0.0.1:9"],
                    home=self.work / f"home {name}", path=self.path_with(case),
                    extra=extra)
                output = res.stdout + res.stderr
                jq_fetches = []
                if curl_log.exists():
                    jq_fetches = [line for line in curl_log.read_text().splitlines()
                                  if "jqlang" in line or "jq-1.8.1" in line]
                config_path = project / ".codex" / "config.toml"
                if classifier:
                    self.assertNotEqual(res.returncode, 0,
                                        f"classifier opt-in must abort: {res.stdout[-600:]}")
                    self.assertIn("Classifier opt-in", res.stderr)
                    self.assertIn("status wrapper path", res.stderr)
                    self.assertFalse(config_path.exists(),
                                     "classifier abort must not write config.toml")
                else:
                    self.assertEqual(res.returncode, 0, res.stderr[-1200:])
                    self.assertIn("skipping hook registration", output)
                    self.assertIn("status wrapper path", output)
                    self.assertTrue(config_path.is_file(),
                                    "routing config missing after hook skip")
                    config = self.load_config(config_path)
                    self.assertEqual(config.get("model_provider"), "weave")
                    self.assertIn("weave", config.get("model_providers", {}))
                    self.assertFalse(self.all_commands(config),
                                     f"hook commands registered: {config.get('hooks')}")
                    features = config.get("features", {})
                    self.assertNotIn("hooks", features if isinstance(features, dict) else {})
                    self.assertEqual(list(project.glob(".codex/*.cmd")), [],
                                     "wrapper generated despite skipped hooks")
                self.assertEqual(jq_fetches, [],
                                 f"jq requested despite skipped hooks: {jq_fetches}")

    # ---------- Stop review record discrimination ----------

    def status_output(self, home):
        return self.run_script(
            INSTALL,
            ["status", "--codex", "--scope", "user", "--quiet",
             "--base-url", "http://127.0.0.1:9"], home, timeout=90)

    def review_fixture(self, home, command="codex-status", records=""):
        config_path = home / ".codex" / "config.toml"
        config_path.parent.mkdir(parents=True, exist_ok=True)
        config_path.write_text(f'''model_provider = "weave"

[model_providers.weave]
name = "Weave Router"
base_url = "http://127.0.0.1:9/v1"
wire_api = "responses"
http_headers = {{ "X-Weave-Router-Key" = "rk_test_key" }}

[[hooks.Stop]]
[[hooks.Stop.hooks]]
type = "command"
command = {toml_basic(command + ".cmd")}
{records}''', encoding="utf-8")
        return config_path

    def test_stop_review_record_discrimination(self):
        found = "Stop hook review record found"
        missing = "No enabled Stop hook review record was found"

        # No records at all: the status hint asks for a /hooks review.
        home = self.work / "home rev none"
        home.mkdir()
        self.review_fixture(home)
        res = self.status_output(home)
        self.assertIn(missing, res.stdout, res.stdout[-1200:] + res.stderr[-400:])
        self.assertNotIn(found, res.stdout)
        self.assertNotIn("hasn't trusted", res.stdout)

        # Every spelling Codex may use for this config's Stop record counts:
        # posix plus Windows path variants, literal and basic quoting.
        config_path = home / ".codex/config.toml"
        for kind, quoted in self.review_key_spellings(config_path):
            with self.subTest(spelling=kind, key=quoted[:60]):
                self.review_fixture(home, records=(
                    f"\n[hooks.state.{quoted}]\nenabled = true\ntrusted_hash = \"abc123\"\n"))
                res = self.status_output(home)
                self.assertIn(found, res.stdout,
                              f"{kind} {quoted} not recognized:\n{res.stdout[-1200:]}")
                self.assertNotIn(missing, res.stdout)

        # A record that exists but is disabled, unhashed, for another path,
        # another event, or non-numeric indices does not count.
        posix_key = to_posix(config_path) + ":stop:0:0"
        bad_records = {
            "disabled": f"[hooks.state.'{posix_key}']\nenabled = false\ntrusted_hash = \"abc\"\n",
            "empty-hash": f"[hooks.state.'{posix_key}']\nenabled = true\ntrusted_hash = \"\"\n",
            "wrong-path": f"[hooks.state.'{to_posix(self.work)}/other/config.toml:stop:0:0']\nenabled = true\ntrusted_hash = \"abc\"\n",
            "wrong-event": f"[hooks.state.'{to_posix(config_path)}:userpromptsubmit:0:0']\nenabled = true\ntrusted_hash = \"abc\"\n",
            "non-numeric": f"[hooks.state.'{posix_key[:-1]}x:0']\nenabled = true\ntrusted_hash = \"abc\"\n",
        }
        for label, record in bad_records.items():
            with self.subTest(record=label):
                self.review_fixture(home, records="\n" + record)
                res = self.status_output(home)
                self.assertIn(missing, res.stdout,
                              f"{label} record wrongly counted:\n{res.stdout[-1200:]}")
                self.assertNotIn(found, res.stdout)

        # The weave-status spelling used by project installs guards the check too.
        self.review_fixture(home, command="weave-status",
                            records=f"\n[hooks.state.'{posix_key}']\nenabled = true\ntrusted_hash = \"abc\"\n")
        res = self.status_output(home)
        self.assertIn(found, res.stdout, res.stdout[-1200:] + res.stderr[-400:])
