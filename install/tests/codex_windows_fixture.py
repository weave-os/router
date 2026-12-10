#!/usr/bin/env python3
"""Shared fixture for the native-Windows Codex hook tests.

Not a test module (the name keeps it out of the ``codex_windows*_test.py``
discovery glob): it holds the disposable-HOME harness -- fake curl/npx stubs,
restricted PATH, isolated git config, dead-proxy env -- that the lifecycle and
orchestration suites subclass. ``CodexWindowsCase`` intentionally contains no
test methods.
"""

import hashlib
import os
import re
import shutil
import subprocess
import sys
import tempfile
import tomllib
import unittest
from pathlib import Path

REPO = Path(__file__).resolve().parents[2]
INSTALL = REPO / "install" / "install.sh"
UNINSTALL = REPO / "install" / "uninstall.sh"
STUB = "stub-router-status-ran"
USER_ARGS = ["--codex", "--scope", "user", "--quiet", "--base-url", "http://127.0.0.1:9"]
PS_SUFFIX = "\nif ($?) { exit 0 }\nif ($LASTEXITCODE) { exit $LASTEXITCODE }\nexit 1"
OS_VARS = {
    "SYSTEMROOT", "SYSTEMDRIVE", "COMSPEC", "PATHEXT", "PROGRAMFILES",
    "PROGRAMFILES(X86)", "PROGRAMW6432", "PROCESSOR_ARCHITECTURE",
    "PROCESSOR_IDENTIFIER", "NUMBER_OF_PROCESSORS", "COMPUTERNAME",
    "USERNAME", "USERDOMAIN", "OS", "OSVERSION", "WINDIR", "PUBLIC",
    "PROGRAMDATA", "COMMONPROGRAMFILES", "COMMONPROGRAMFILES(X86)",
    "COMMONPROGRAMW6432", "DRIVERDATA", "ALLUSERSPROFILE", "PSMODULEPATH",
    "ONEDRIVE", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA",
    "CLIENTNAME", "SESSIONNAME",
}
JQ_WINDOWS_SHA256 = "23cb60a1354eed6bcc8d9b9735e8c7b388cd1fdcb75726b93bc299ef22dd9334"
MANAGED_BEGIN = "# >>> weave-router managed (do not edit between markers) >>>"
MANAGED_END = "# <<< weave-router managed <<<"


def to_posix(path):
    s = str(path)
    if len(s) >= 3 and s[1] == ":":
        return "/" + s[0].lower() + s[2:].replace("\\", "/")
    return s.replace("\\", "/")


SHARED_FUNCTIONS = [
    "warn_if_symlink", "weave_owns_codex_helper", "weave_owned_codex_helpers",
    "codex_windows_host", "codex_windows_path_ok", "codex_windows_hook_command",
    "codex_owns_windows_wrapper", "strip_weave_codex_hooks",
]


def find_git_bash():
    cands = [Path(os.environ[v]) / "Git" / "bin" / "bash.exe"
             for v in ("ProgramFiles", "ProgramFiles(x86)") if os.environ.get(v)]
    if local := os.environ.get("LocalAppData"):
        cands.append(Path(local) / "Programs" / "Git" / "bin" / "bash.exe")
    which = shutil.which("bash")
    if which:
        cands.append(Path(which))
    return next((c for c in cands if c.is_file()), None)


def find_tool(*names):
    for name in names:
        found = shutil.which(name)
        if found:
            return Path(found)
    return None


GIT_BASH = find_git_bash()
WIN = Path(os.environ.get("SystemRoot", r"C:\Windows")) / "System32"
CMD_EXE = WIN / "cmd.exe"
PS5 = WIN / "WindowsPowerShell" / "v1.0" / "powershell.exe"
PWSH = Path(os.environ.get("ProgramFiles", r"C:\Program Files")) / "PowerShell" / "7" / "pwsh.exe"
CYGPATH = GIT_BASH.parent.parent / "usr" / "bin" / "cygpath.exe" if GIT_BASH else None
PREREQS = (sys.platform == "win32" and GIT_BASH and CMD_EXE.is_file()
           and PS5.is_file() and CYGPATH and CYGPATH.is_file())


def extract_function(source, name):
    match = re.search(rf"^{re.escape(name)}\(\) \{{\n.*?^\}}", source, re.M | re.S)
    return match.group(0) if match else None


def toml_basic(value):
    return '"' + value.replace("\\", "\\\\").replace('"', '\\"') + '"'


def sha256_file(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


class CodexWindowsCase(unittest.TestCase):
    """Disposable-HOME harness; subclasses add the actual test methods."""

    @classmethod
    def setUpClass(cls):
        cls.work = Path(tempfile.mkdtemp(prefix="weave hooks "))
        cls.addClassCleanup(shutil.rmtree, cls.work, ignore_errors=True)
        cls.fake_bin = cls.work / "fake bin"
        cls.fake_bin.mkdir()
        for name in ("home", "xdg", "appdata", "localappdata", "tmp"):
            (cls.work / name).mkdir()
        (cls.fake_bin / "npx").write_bytes(cls.npx_stub_body())
        cls.npx_marker = cls.work / "npx-ran.marker"
        # Every fixture call gets a BASH_ENV that fails curl with exit 22:
        # MSYS bash prepends its own bin dirs to PATH, so a PATH-placed curl
        # stub is shadowed by Git's real curl.exe and never runs.
        cls.offline_bashenv = cls.work / "bashenv-offline.sh"
        cls.offline_bashenv.write_bytes(b"curl() { return 22; }\n")
        cls.jq = find_tool("jq", "jq.exe") or next(
            (p for p in (Path.home() / ".weave/bin/jq.exe", Path.home() / ".weave/bin/jq")
             if p.is_file()), None)
        if cls.jq is not None:
            shutil.copy2(cls.jq, cls.fake_bin / "jq.exe")
        (cls.work / "gitconfig").write_bytes(b"")
        git = GIT_BASH.parent.parent
        cls.installer_path = os.pathsep.join(
            [str(cls.fake_bin), str(git / "bin"), str(git / "cmd"), str(git / "usr" / "bin"),
             str(git / "mingw64" / "bin"), str(WIN), str(WIN.parent), str(PS5.parent)])
        cls.smoke_path = os.pathsep.join([str(cls.fake_bin), str(WIN), str(WIN.parent), str(PS5.parent)])
        cls.git_dirs = [str(git / "bin"), str(git / "cmd"), str(git / "usr" / "bin"),
                        str(git / "mingw64" / "bin")]
        cls.system_dirs = [str(WIN), str(WIN.parent), str(PS5.parent)]

    # ---------- environment ----------

    def env_for(self, home, path=None, extra=None):
        env = {k: os.environ[k] for k in OS_VARS if k in os.environ}
        env.update(
            HOME=to_posix(home), USERPROFILE=str(home),
            CODEX_HOME=to_posix(home / ".codex"),
            XDG_CONFIG_HOME=to_posix(self.work / "xdg"),
            APPDATA=str(self.work / "appdata"), LOCALAPPDATA=str(self.work / "localappdata"),
            TEMP=str(self.work / "tmp"), TMP=str(self.work / "tmp"),
            TMPDIR=to_posix(self.work / "tmp"), PATH=path or self.installer_path,
            WEAVE_ROUTER_KEY="rk_test_key", NO_COLOR="1",
            WEAVE_CODEX_STATUS_UPDATE="0", WEAVE_STATUSLINE_UPDATE="0",
            GIT_TERMINAL_PROMPT="0", GIT_CONFIG_NOSYSTEM="1",
            GIT_CONFIG_GLOBAL=str(self.work / "gitconfig"),
            BASH_ENV=to_posix(self.offline_bashenv),
            HTTP_PROXY="http://127.0.0.1:9", HTTPS_PROXY="http://127.0.0.1:9",
            ALL_PROXY="http://127.0.0.1:9", NO_PROXY="localhost,127.0.0.1",
            WEAVE_NPX_MARKER=str(self.npx_marker))
        env.pop("WEAVE_CAPTURE_LLM_CLASSIFIER", None)
        if extra:
            env.update(extra)
        return env

    def run_script(self, script, args, home, path=None, extra=None, timeout=240, cwd=None):
        return subprocess.run(
            [str(GIT_BASH), to_posix(script), *args],
            cwd=str(cwd or self.work), env=self.env_for(home, path=path, extra=extra),
            capture_output=True, text=True, timeout=timeout)

    def install(self, tag, args, cwd=None, home=None, path=None, extra=None):
        home = home or self.work / f"home {tag}"
        home.mkdir(exist_ok=True)
        result = self.run_script(INSTALL, args, home, path=path, extra=extra, cwd=cwd)
        return home, result

    def uninstall(self, args, home, path=None, extra=None):
        return self.run_script(UNINSTALL, args, home, path=path, extra=extra, timeout=120)

    # ---------- per-case stub bins ----------

    def case_bin(self, name, curl_body=None, npx_body=None):
        """An isolated stub directory for one test case; never touches fake_bin."""
        directory = self.work / f"bin {name}"
        directory.mkdir(exist_ok=True)
        if curl_body is not None:
            (directory / "curl").write_bytes(curl_body)
        if npx_body is not None:
            (directory / "npx").write_bytes(npx_body)
        return directory

    def path_with(self, *dirs):
        return os.pathsep.join([str(d) for d in dirs] + self.git_dirs + self.system_dirs)

    @staticmethod
    def npx_stub_body():
        return (b'#!/usr/bin/env bash\nprintf ran >> "${WEAVE_NPX_MARKER:-/dev/null}"\n'
                b'printf "%s\\n" "' + STUB.encode() + b'"\n')

    def jq_asset(self):
        """Return the verified jq fixture; an invalid explicit override is a
        test failure."""
        override = os.environ.get("WEAVE_TEST_JQ_ASSET")
        candidate = Path(override) if override is not None else self.jq
        if candidate is not None and candidate.is_file() \
                and sha256_file(candidate) == JQ_WINDOWS_SHA256:
            return candidate
        if override is not None:
            self.fail(f"WEAVE_TEST_JQ_ASSET must name a file matching the "
                      f"pinned SHA-256: {override!r}")
        return None

    def bash_env_curl(self, name, serve_jq=False, validate=False):
        """Write a BASH_ENV file defining curl() for every non-interactive bash
        the installer spawns. MSYS bash prepends /mingw64/bin:/usr/bin to PATH,
        so Git's own curl.exe always shadows a PATH-placed stub; a shell
        function is the only reliable interception. The function logs every
        call to CURL_LOG, serves JQ_ASSET only for the pinned release URL with
        -o, and exits 22 for everything else. validate=True also answers the
        fixture router's /validate probe with 200 so update-mode key checks
        pass offline."""
        serve = ""
        if serve_jq:
            serve = ("""  if [ "$url" = "https://github.com/jqlang/jq/releases/download/jq-1.8.1/jq-windows-amd64.exe" ] \\
     && [ -n "$out" ] && [ -n "${JQ_ASSET:-}" ]; then
    cp "$JQ_ASSET" "$out" && return 0
  fi
""")
        validation = ("  if [ \"$url\" = \"http://127.0.0.1:9/validate\" ]; then\n"
                      "    printf 200; return 0\n"
                      "  fi\n") if validate else ""
        path = self.work / f"bashenv-{name}.sh"
        path.write_bytes(("curl() {\n"
                          "  printf '%s\\n' \"$*\" >> \"${CURL_LOG:?}\"\n"
                          "  local url=\"\" out=\"\" prev=\"\" arg\n"
                          "  for arg in \"$@\"; do\n"
                          "    [ \"$prev\" = \"-o\" ] && out=\"$arg\"\n"
                          "    case \"$arg\" in http://*|https://*) url=\"$arg\" ;; esac\n"
                          "    prev=\"$arg\"\n"
                          "  done\n" + serve + validation + "  return 22\n}\n").encode())
        return path

    # ---------- config helpers ----------

    def cygpath_w(self, posix_path, system=False):
        args = [str(CYGPATH)] + (["-wS"] if system else ["-w", "--", str(posix_path)])
        out = subprocess.run(args, capture_output=True, text=True, timeout=15)
        self.assertEqual(out.returncode, 0, out.stderr)
        return out.stdout.strip().rstrip("/\\") if system else out.stdout.strip()

    def expected_command(self, posix_wrapper):
        return f'{self.cygpath_w("", system=True)}\\cmd.exe /d /c "{self.cygpath_w(posix_wrapper)}"'

    @staticmethod
    def iter_hook_commands(config):
        hooks = config.get("hooks", {})
        if not isinstance(hooks, dict):
            return
        for event, groups in hooks.items():
            for group in (groups if isinstance(groups, list) else []):
                for hook in group.get("hooks", []):
                    yield event, hook.get("command", "")

    def hook_commands(self, config_path):
        with open(config_path, "rb") as handle:
            config = tomllib.load(handle)
        return list(self.iter_hook_commands(config))

    def assert_wrapper(self, path, kind, script_name):
        self.assertTrue(path.is_file(), f"missing wrapper {path}")
        raw = path.read_bytes()
        self.assertIn(b"\r\n", raw, f"{path.name} is not CRLF")
        self.assertEqual(raw.count(b"\n"), raw.count(b"\r\n"), f"{path.name} has LF-only lines")
        text = raw.decode("utf-8")
        self.assertIn(f":: weave-router managed codex {kind} wrapper", text)
        self.assertIn('set "GIT_BASH=', text)
        self.assertIn('if not exist "%GIT_BASH%" (', text)
        self.assertIn(f'"%~dp0{script_name}"', text)
        for banned in ("where git.exe", "%ProgramFiles%", "%LocalAppData%", "for /f"):
            self.assertNotIn(banned, text, f"{path.name} still does runtime discovery")

    def assert_registered(self, config_path, status_cmd, directive_cmd):
        commands = [cmd for _, cmd in self.hook_commands(config_path)]
        self.assertEqual(commands.count(status_cmd), 4, f"status registrations: {commands}")
        self.assertEqual(commands.count(directive_cmd), 1, f"directive registrations: {commands}")
        self.assertEqual(len(commands), 5, f"unexpected hook commands: {commands}")
        for cmd in commands:
            self.assertIn("cmd.exe /d /c", cmd)
            self.assertFalse(cmd.endswith(".sh"), f"bare .sh registered: {cmd}")

    def directive_command(self, config_path, needle):
        hits = [cmd for _, cmd in self.hook_commands(config_path) if needle in cmd]
        self.assertEqual(len(hits), 1, f"expected one {needle} registration: {hits}")
        return hits[0]

    def smoke(self, command, payload, shell="cmd", home=None, env_extra=None, path=None):
        env = self.env_for(home or self.work / "home", path=path or self.smoke_path)
        env["WEAVE_TOGGLE_TIMEOUT"] = "3"
        env.update(env_extra or {})
        if shell == "cmd":
            return subprocess.run(command, input=payload, capture_output=True,
                                  env=env, cwd=str(self.work), timeout=40)
        exe = {"ps5": PS5, "ps7": PWSH}.get(shell)
        if exe is None or not exe.is_file():
            self.skipTest(f"{shell} not installed")
        return subprocess.run([str(exe), "-NoProfile", "-Command", command + PS_SUFFIX],
                              input=payload, capture_output=True, env=env,
                              cwd=str(self.work), timeout=40)

    def load_config(self, config_path):
        with open(config_path, "rb") as handle:
            return tomllib.load(handle)

    def all_commands(self, config):
        return [cmd for _, cmd in self.iter_hook_commands(config)]

    def state_root(self, home):
        return home / ".cache" / "weave-router" / "codex"

    def review_key_spellings(self, config_path):
        """Every quoting/path spelling Codex may use for a Stop review record
        key: the posix path plus the Windows-only cygpath -w/-m variants, each
        as a TOML literal and a TOML basic (escaped) string."""
        posix = to_posix(config_path)
        variants = [posix]
        if PREREQS:
            for flag in ("-w", "-m"):
                out = subprocess.run([str(CYGPATH), flag, "--", posix],
                                     capture_output=True, text=True, timeout=15)
                if out.returncode == 0 and out.stdout.strip():
                    variants.append(out.stdout.strip())
        spellings = []
        for variant in dict.fromkeys(variants):
            spellings.append(("literal", "'" + variant + ":stop:0:0'"))
            spellings.append(("basic", toml_basic(variant + ":stop:0:0")))
        return spellings

    @staticmethod
    def simulate_serializer(config_path):
        # Codex persists state through a TOML serializer that drops comments:
        # the managed-block markers are gone, everything else keeps its layout.
        lines = config_path.read_text(encoding="utf-8").splitlines()
        kept = [line for line in lines if line not in (MANAGED_BEGIN, MANAGED_END)]
        config_path.write_text("\n".join(kept) + "\n", encoding="utf-8")

    def move_managed_hook_group(self, config_path, needle):
        # The markerless state a serializer leaves behind, scoped to one
        # registration: relocate the in-marker hook group whose command
        # mentions `needle` to end-of-file, where it reads as an ordinary
        # user registration the installer does not own.
        lines = config_path.read_text(encoding="utf-8").splitlines()
        end_i = lines.index(MANAGED_END)
        group_re = re.compile(r"\[\[hooks\.[A-Za-z]+\]\]")
        starts = [i for i in range(end_i) if group_re.fullmatch(lines[i])]
        for k, start in enumerate(starts):
            stop = starts[k + 1] if k + 1 < len(starts) else end_i
            group = lines[start:stop]
            while group and group[-1] == "":
                group.pop()
            if any(needle in line for line in group):
                del lines[start:stop]
                if start > 0 and lines[start - 1] == "":
                    del lines[start - 1]
                lines += [""] + group
                config_path.write_text("\n".join(lines) + "\n", encoding="utf-8")
                return
        self.fail(f"no managed hook group mentions {needle}")
