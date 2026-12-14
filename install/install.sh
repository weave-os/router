#!/usr/bin/env bash
#
# Weave Router installer for Claude Code, Codex, opencode, pi, and GitHub Copilot CLI.
#
# Configures Claude Code (default), the OpenAI Codex CLI (`--codex`),
# opencode (`--opencode`), or pi (`--pi`) to permanently route through the
# Weave Router. For Claude Code this writes the router base URL, router auth
# header, and a status line into Claude Code's settings.json unless Claude Code
# already has an active statusline configured. For Codex it writes a
# `model_providers.weave` entry plus `model_provider = "weave"` into
# ~/.codex/config.toml (managed block delimited by markers). For opencode it
# merges a Responses-format `provider.weave` block into opencode.json — since
# the file is JSON, install/uninstall are structural (jq) rather than
# marker-delimited. For pi it merges a `weave` provider into
# ~/.pi/agent/models.json, sets it as the default in settings.json, and adds
# the @weave-os/router extension (which also adds a parallel subagent
# `dispatch` tool) — all structural (jq) merges.
#
# Two scopes (apply to all targets):
#   --context-window 1m  Opt Claude Code into its selected model's 1M variant.
#                        Preserves the prior setting for off/uninstall; never disables compaction.
#
#   - user (default):  ~/.claude/settings.json  + ~/.weave/cc-statusline.sh
#                      ~/.codex/config.toml                       (with --codex)
#                      ~/.config/opencode/opencode.json           (with --opencode)
#                      ~/.pi/agent/{models,settings}.json         (with --pi)
#   - project:         <repo>/.claude/settings.json + <repo>/.claude/cc-statusline.sh
#                      <repo>/.codex/config.toml                  (with --codex)
#                      <repo>/opencode.json                       (with --opencode)
#                      <repo>/.pi/ (run: PI_CODING_AGENT_DIR=<repo>/.pi pi)  (with --pi)
#
# Or pass --dir to install into any directory:
#   - dir:              <dir>/.claude/settings.json + <dir>/.claude/cc-statusline.sh
#                       <dir>/.codex/config.toml                  (with --codex)
#                       <dir>/opencode.json                       (with --opencode)
#                       <dir>/.pi/ (run: PI_CODING_AGENT_DIR=<dir>/.pi pi)   (with --pi)
#
# Usage:
#   npx @weave-os/router                                  # open the hosted setup page to get a key
#   npx @weave-os/router --claude                         # install for Claude Code
#   npx @weave-os/router --codex                          # install for Codex
#   npx @weave-os/router setup --claude --codex            # configure both native clients
#   npx @weave-os/router login claude                      # enroll Claude Pro/Max
#   npx @weave-os/router login codex [token|sign-in]       # enroll ChatGPT (Codex)
#   npx @weave-os/router accounts list                     # inspect enrolled accounts
#   npx @weave-os/router status                            # router + native client status
#   npx @weave-os/router --opencode                       # install for opencode
#   npx @weave-os/router --pi                              # install for pi
#   npx @weave-os/router --copilot                         # add Weave Router to GitHub Copilot CLI's /model picker
#   npx @weave-os/router --copilot --wire openai           # same, over the OpenAI Responses API
#   npx @weave-os/router --pi --lsp go,typescript          # also install language servers for pi's lsp tool
#                                                             (go/typescript/python/rust; needs that language's toolchain)
#   npx @weave-os/router --scope project                  # commit-with-team install
#   npx @weave-os/router --dir /tmp/my-sandbox            # isolated throwaway install
#   npx @weave-os/router --local                          # local router on localhost:8080
#   npx @weave-os/router --base-url http://localhost:8080 # self-hosted, custom port
#   npx @weave-os/router --email you@example.com          # set the router identity email without prompting
#   npx @weave-os/router --return-url https://example.com # open a URL after a verified install (or WEAVE_ROUTER_RETURN_URL)
#   npx @weave-os/router --non-interactive                # require WEAVE_ROUTER_KEY env var (defaults target to claude)
#   npx @weave-os/router --quiet                          # suppress banner, ping check, and trailing tips (return-url still verifies)
#   npx @weave-os/router --claude --no-attribution        # don't credit Weave Router in Claude Code commits/PRs (kept on reinstall)
#   npx @weave-os/router --rotate-key                     # ignore the installed key and prompt for a new one
#   npx @weave-os/router --uninstall                      # remove a previous install (delegates to uninstall.sh)
#
# Re-running the installer reuses the key already on disk, so you only paste it
# once — for every client, not just Claude Code. `update` is the scriptable form
# of that: it never prompts, refreshes the managed config + assets in place, and
# errors (rather than asking) when no key can be found:
#   npx @weave-os/router update --claude                  # refresh the Claude Code install in place
#   npx @weave-os/router update --codex                   # same for Codex / opencode / pi
#
# Toggle an existing install on/off without losing the router config (so
# switching back is instant). These never prompt for a key and require an
# explicit client (--claude / --codex / --opencode); they only flip config
# that install.sh already wrote:
#   npx @weave-os/router off --claude                     # route directly to Anthropic again (Claude Code)
#   npx @weave-os/router on --codex                       # route through the Weave Router again (Codex)
#   npx @weave-os/router status --opencode                # report whether opencode is on the router or direct
#   npx @weave-os/router disable-routing                   # Codex shortcut: use Codex's normal provider again
# Claude Code reads env at launch, so an off/on takes effect on the next
# `claude` start; Codex and opencode re-read config every invocation.
# Cursor's base URL lives in its own settings UI (no file we own), so there's
# nothing to toggle here — flip "Override OpenAI Base URL" in Cursor settings.
#
# Which router integrations each client gets is declared once in
# install/directives.tsv and installed from there: Claude Code and opencode get
# Markdown slash commands, Codex gets native `$name` skills, pi registers /fm
# and /ufm in its extension, and Cursor is manual. See install/README.md for
# the full matrix.
#
# Inspect and edit which models this installation lets the router pick from —
# the same lists the router dashboard's settings page renders. The endpoint and
# router key both come from the install already on disk, so nothing is prompted
# and no key is ever passed on the command line:
#   npx @weave-os/router models                                     # every model, for the installed client
#   npx @weave-os/router models --claude                            # same, for one client
#   npx @weave-os/router models disable gpt-5.6 --claude            # take a model out of rotation
#   npx @weave-os/router models enable gpt-5.6 --claude             # put it back
#   npx @weave-os/router models providers --claude                  # same, one row per provider
#   npx @weave-os/router models providers disable openai --claude   # drop a whole provider
#   npx @weave-os/router models prefer claude-opus-5 --claude       # set the preferred-model ranking
#   npx @weave-os/router models list --json --claude                # machine-readable, for scripts
# Editing needs a router that mounts the model-selection API (self-hosted and
# local routers do). The Weave-hosted router keeps model selection with the
# organization, in the Weave dashboard — there `models` lists and points you at
# it rather than editing.

set -euo pipefail
# The caller's own PATH, before this process adds ~/.weave/bin to it. A hint
# about running something from ~/.weave/bin has to check this one.
caller_path="$PATH"
export PATH="$PATH:$HOME/.weave/bin"

# ---------- release signing key ----------
#
# PLACEHOLDER — release signing key is installed by the release pipeline.
# Verify-only RSA-2048 public key (SPKI PEM) for install/MANIFEST.sig.b64,
# the signature over install/MANIFEST. Fetched code is admitted only when
# MANIFEST verifies under this key and the body's SHA-256 matches its row.
# Nobody holds the private half of the placeholder, so until the pipeline
# stamps the real key every verification fails closed. See
# install/RELEASE_SIGNING.md.
IFS= read -r -d '' WEAVE_RELEASE_PUBKEY_PEM <<'WEAVE_RELEASE_PUBKEY_EOF' || true
-----BEGIN PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAqGz9B3LhWVSNpBZ1cck6
EGUcKmUuAickojEl+En+d2ZtcD3pl63A3Yk0CpfpsFd0TF1/ALseyfNfkYRXl6B1
CZJcbJ8+MTSM4XzCNp3ELLwPqDmVGd0xGnB4e6aTYi63DJrUC5q9gmn5lLQLM1NW
AWPzXlOH/+goGDRcycuqjZxdpAhdsPKbkzCquEmdsT2/ftbqskcmAOTMwWsKR5Tf
GH3LCbInZUgVi64Y5wqgMy3jlooPAVZXa5GqwOgV2fXwWT+UJRf4MKtx80DzWhGk
E56DB1TSwErC9jp6jTWqKgdcdgMBTykjN58gD/7AIDbUhcgdIx9+tF6yoezyjuoE
jQIDAQAB
-----END PUBLIC KEY-----
WEAVE_RELEASE_PUBKEY_EOF

# ---------- release manifest verification ----------
#
# Shared by every fetched-code path: a downloaded body may replace an
# installed file only after weave_verify_manifest accepts the fetched MANIFEST
# and weave_verify_file matches the body against that MANIFEST's row. These
# helpers are duplicated verbatim in cc-statusline.sh, codex-status.sh and
# install.sh (and the copies install.sh embeds); keep them identical.
#
# They add the first openssl call to the installed statusline and Codex hook;
# before this only install.sh needed openssl. Both return 0 when verified,
# 1 when verification fails, and WEAVE_VERIFY_UNAVAILABLE (2) when openssl or
# a SHA-256 tool is missing. Callers refuse the swap on any non-zero status,
# so a machine without openssl never auto-updates (fail closed);
# WEAVE_STATUSLINE_UPDATE=0 remains the way to turn the refresh off.
WEAVE_VERIFY_UNAVAILABLE=2

# weave_verify_manifest <manifest> <sig.b64> <pubkey-pem>
# Checks the base64 RSA/SHA-256 signature in <sig.b64> over <manifest> with
# `openssl dgst -sha256 -verify`, using the PEM text in <pubkey-pem>.
weave_verify_manifest() {
  local manifest="${1:-}" sig_b64="${2:-}" pubkey_pem="${3:-}" dir out rc=1
  command -v openssl >/dev/null 2>&1 || return "$WEAVE_VERIFY_UNAVAILABLE"
  [[ -f "$manifest" && -s "$manifest" && -f "$sig_b64" && -s "$sig_b64" ]] || return 1
  [[ "$pubkey_pem" == *"-----BEGIN PUBLIC KEY-----"* ]] || return 1
  dir="$(mktemp -d "${TMPDIR:-/tmp}/weave-verify.XXXXXX")" || return 1
  if printf '%s\n' "$pubkey_pem" >"$dir/pub.pem" \
     && tr -d ' \t\r\n' <"$sig_b64" >"$dir/sig.b64" \
     && [[ -s "$dir/sig.b64" ]] \
     && openssl base64 -d -A -in "$dir/sig.b64" -out "$dir/sig" 2>/dev/null \
     && [[ -s "$dir/sig" ]]; then
    if out="$(openssl dgst -sha256 -verify "$dir/pub.pem" -signature "$dir/sig" "$manifest" 2>/dev/null)" \
       && [[ "$out" == "Verified OK" ]]; then
      rc=0
    fi
  fi
  rm -rf "$dir"
  return "$rc"
}

# weave_sha256 <file>: print the lowercase hex SHA-256 of <file>.
weave_sha256() {
  local out
  if command -v sha256sum >/dev/null 2>&1; then
    out="$(sha256sum <"$1")" || return 1
  elif command -v shasum >/dev/null 2>&1; then
    out="$(shasum -a 256 <"$1")" || return 1
  else
    return "$WEAVE_VERIFY_UNAVAILABLE"
  fi
  printf '%s\n' "${out%% *}"
}

# weave_verify_file <manifest> <path-in-manifest> <candidate>
# Succeeds only when <manifest> has exactly one well-formed row for
# <path-in-manifest> (e.g. install/cc-statusline.sh) and its digest equals the
# SHA-256 of <candidate>. Call only after weave_verify_manifest accepted
# <manifest>.
weave_verify_file() {
  local manifest="${1:-}" path_in_manifest="${2:-}" candidate="${3:-}" rows got rc
  [[ -n "$path_in_manifest" && -f "$manifest" && -f "$candidate" ]] || return 1
  rows="$(awk -v n="$path_in_manifest" 'NF == 2 && $2 == n { print $1 }' "$manifest")" || return 1
  [[ "$rows" =~ ^[0-9a-f]{64}$ ]] || return 1
  got="$(weave_sha256 "$candidate")" && rc=0 || rc=$?
  [[ "$rc" -eq 0 ]] || return "$rc"
  [[ "$got" =~ ^[0-9a-f]{64}$ && "$got" == "$rows" ]]
}

# ---------- unsigned self-hoster opt-in ----------
#
# WEAVE_STATUSLINE_TRUST_UNSIGNED=1 lets a self-hoster fork that serves its own
# copies skip the signed-manifest check, so the fork does not need a signing
# pipeline of its own. It is honored only for a source URL the user overrode
# to a host other than raw.githubusercontent.com; the default publisher always
# verifies. It provides no security property: a tampered replacement can
# remove this gate along with everything else. These helpers are duplicated
# verbatim in cc-statusline.sh, codex-status.sh and install.sh (and the copies
# install.sh embeds); keep them identical.
WEAVE_TRUST_UNSIGNED_WARNING='WEAVE_STATUSLINE_TRUST_UNSIGNED=1: skipping signature verification. This is advisory only — a tampered replacement script can remove this gate. The real trust boundary is the signed manifest on the default publisher.'

# weave_trust_unsigned <url>: succeeds when WEAVE_STATUSLINE_TRUST_UNSIGNED=1
# and <url>'s host is set and is not the default publisher.
weave_trust_unsigned() {
  [ "${WEAVE_STATUSLINE_TRUST_UNSIGNED:-}" = "1" ] || return 1
  local host_pattern='^[A-Za-z][A-Za-z0-9+.-]*://([^/?#@]*@)?(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9.-]+)(:[0-9]*)?([/?#].*)?$'
  [[ "${1:-}" =~ $host_pattern ]] || return 1
  local host
  host="$(printf '%s' "${BASH_REMATCH[2]}" | tr '[:upper:]' '[:lower:]')"
  host="${host%.}"
  [ "$host" != "raw.githubusercontent.com" ]
}

# weave_warn_trust_unsigned <url>...: prints WEAVE_TRUST_UNSIGNED_WARNING to
# stderr once when any <url> is trusted unsigned.
weave_warn_trust_unsigned() {
  local url
  for url in "$@"; do
    if weave_trust_unsigned "$url"; then
      printf '%s\n' "$WEAVE_TRUST_UNSIGNED_WARNING" >&2
      return 0
    fi
  done
  return 0
}

# ---------- defaults ----------

# The public hosted Weave Router URL. Override with --base-url for self-hosted.
HOSTED_BASE_URL="https://router.weaveos.com"
# Pre-rebrand hosted endpoint; still vouched for in settings written by older installs.
LEGACY_HOSTED_BASE_URL="https://router.workweave.ai"
# Where a hosted user gets a key; the same page the no-argument npx command opens.
HOSTED_KEY_SETUP_URL="https://router.workweave.ai/start"
# The Weave app that signs a machine in for a hosted router. WEAVE_APP_URL
# overrides it, and also turns sign-in on for a self-hosted Weave app.
HOSTED_APP_URL="https://app.weaveos.com"
DEFAULT_BASE_URL="${WEAVE_ROUTER_URL:-$HOSTED_BASE_URL}"
# The hosted beta channel. Sessions sent here run the beta release; the router
# still admits only installations granted beta access. WEAVE_ROUTER_BETA_URL
# overrides it (and turns beta on for a self-hosted router that runs one).
BETA_HOSTED_BASE_URL="https://beta.router.workweave.ai"
# npm package name is supplied by the Node wrapper; direct shell installs keep
# the current package name; WEAVE_ROUTER_NPM_PACKAGE remains an escape hatch for
# compatibility with wrappers that explicitly select another package.
npm_package_name="${WEAVE_ROUTER_NPM_PACKAGE:-@weave-os/router}"


scope="user"
context_window=""
scope_explicit="false"
install_dir=""
base_url=""
base_url_explicit="false"
email=""
email_explicit="false"
return_url=""
non_interactive="false"
quiet="false"
attribution="true"
router_key_header="X-Weave-Router-Key"
# Target tool whose config we patch. "claude" (default) writes Claude Code
# settings.json; "codex" writes ~/.codex/config.toml; "opencode" merges a
# provider block into opencode.json. Each target carries its own
# credential-passthrough story in the router: Claude Code's logged-in
# Anthropic key flows through unchanged, Codex's ChatGPT credential flows
# through its native provider, and opencode uses the Responses API. target_explicit tracks whether
# --claude / --codex / --opencode was passed so an interactive run can
# prompt for the choice.
target="claude"
target_explicit="false"
# Wire format the Copilot CLI provider speaks to the router: anthropic
# (/v1/messages) or openai (/v1/responses).
copilot_wire="anthropic"
copilot_wire_explicit="false"

# Operation mode. "install" (default) writes/refreshes config. "update" is a
# never-prompting install that reuses the key already on disk. "off"/"on"/
# "status" toggle or report an existing install without touching the router
# key/identity — see the toggle_* helpers and the dispatch block below.
# "models" reads and edits the installation's model selection over the router's
# admin API; it touches no local config at all.
mode="install"
disable_routing_alias="false"
setup_claude="false"
setup_codex="false"

# `models` sub-verb plus its operands (model / provider ids), newline-delimited
# in argument order. Catalog ids and provider names never contain whitespace,
# so a newline-delimited string stays readable where a bash 3.2 array under
# `set -u` would not. --json switches the output to the raw API payload.
models_args=""
models_json="false"
beta_action=""
models_auto_target="false"

# --lsp <langs>: comma-separated languages whose language servers to install
# for the pi extension's `lsp` tool (pi target only). Empty = don't install any.
lsp_langs=""

# --rotate-key forces the interactive key prompt even when a usable key is
# already installed, so a rotated key can replace it.
rotate_key="false"
# Where $api_key came from: env | disk | prompt. Drives the fallback re-prompt
# when /validate rejects a key we read back off disk.
api_key_source=""
sign_in_app_url=""
sign_in_interrupted="false"
# Set by verify_install; a return URL is opened only after both probes pass.
install_verification_succeeded="false"
# Exit status of a non-interactive install whose key the router refused. It is
# its own status so `setup` can tell it from a failed write and still install
# the next client, which may hold a different key.
EXIT_KEY_REJECTED=3
# Set by verify_install: valid | rejected | unverified (router unreachable),
# or empty when there was no key to check.
key_verdict=""
# Holds the HTTP status of the last /validate probe ("000" when unreachable).
validate_status_file=""

# ---------- helpers ----------

# trim_router_key prints $1 without the whitespace and quotes pasted around it.
# Chat apps and notes turn 'rk_...' into curly quotes, which a shell keeps as
# part of the value.
trim_router_key() {
  local key="$1" before="" quote
  while [ "$key" != "$before" ]; do
    before="$key"
    key="${key#"${key%%[![:space:]]*}"}"
    key="${key%"${key##*[![:space:]]}"}"
    # shellcheck disable=SC1112 # the curly quotes are the characters to strip.
    for quote in "'" '"' '`' '‘' '’' '“' '”'; do
      key="${key#"$quote"}"
      key="${key%"$quote"}"
    done
  done
  printf '%s' "$key"
}

# Detect whether stdout is a real terminal that grokks ANSI escapes. Pipes,
# CI logs, and `curl ... | sh` redirects all fail this check, so we degrade
# to plain ASCII output instead of leaking raw escape bytes.
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
  tty_out="true"
else
  tty_out="false"
fi

# Brand color (#FF6C47) plus a few supporting shades. Truecolor escapes work
# on every modern terminal (iTerm2, Apple Terminal, vscode, ghostty, alacritty,
# wezterm, kitty); on TTY-less output we blank them out.
if [ "$tty_out" = "true" ]; then
  C_BRAND=$'\033[38;2;255;108;71m'
  C_DIM=$'\033[2m'
  C_BOLD=$'\033[1m'
  C_RED=$'\033[31m'
  C_YELLOW=$'\033[33m'
  C_GREEN=$'\033[32m'
  C_CYAN=$'\033[36m'
  C_RESET=$'\033[0m'
else
  C_BRAND=""; C_DIM=""; C_BOLD=""; C_RED=""; C_YELLOW=""; C_GREEN=""; C_CYAN=""; C_RESET=""
fi

err()  { printf "%serror:%s %s\n" "$C_RED" "$C_RESET" "$*" >&2; }
warn() { printf "%swarning:%s %s\n" "$C_YELLOW" "$C_RESET" "$*" >&2; }
info() { printf "%s==>%s %s\n" "$C_CYAN" "$C_RESET" "$*"; }
ok()   { printf "%s✓%s %s\n" "$C_GREEN" "$C_RESET" "$*"; }
skip() { printf "%s⊙%s %s%s%s\n" "$C_DIM" "$C_RESET" "$C_DIM" "$*" "$C_RESET"; }

# tty_openable succeeds only when /dev/tty can actually be opened. A readable
# device node is not enough without a controlling terminal.
tty_openable() { { : </dev/tty; } 2>/dev/null; }

# uninstall_cmd echoes the npx one-liner that reverses the current install,
# matching the target (--codex/--opencode), scope, and --dir so the hint we
# print after a successful install is copy-paste-correct. Kept in sync with
# uninstall.sh's flag surface.
uninstall_cmd() {
  # --package + `--` is load-bearing: npm <= 6's bundled npx treats an
  # undeclared `-y` as consuming the NEXT token, so `npx -y @weave-os/router`
  # loses the package name and resolves whatever follows as the command.
  local cmd="npx --package $npm_package_name -y -- weave-router --uninstall"
  case "$target" in
    codex)    cmd="$cmd --codex" ;;
    opencode) cmd="$cmd --opencode" ;;
    pi)       cmd="$cmd --pi" ;;
    copilot)  cmd="$cmd --copilot" ;;
    antigravity) cmd="$cmd --antigravity" ;;
    claude-desktop) cmd="$cmd --claude-desktop" ;;
  esac
  [ "$scope" = "project" ] && cmd="$cmd --scope project"
  [ -n "$install_dir" ] && cmd="$cmd --dir $(printf '%q' "$install_dir")"
  printf '%s' "$cmd"
}

# print_uninstall_hint prints the reverse command on its own labeled line so
# every successful install ends by telling the user exactly how to undo it.
print_uninstall_hint() {
  [ "$quiet" = "true" ] && return 0
  printf "%sTo uninstall:%s %s%s%s\n" \
    "$C_BOLD" "$C_RESET" "$C_CYAN" "$(uninstall_cmd)" "$C_RESET"
}

# ---------- banner ----------
#
# Print the WEAVE wordmark in brand orange. Skipped under --quiet or when
# stdout isn't a TTY so log captures don't get junk box-drawing chars.
print_banner() {
  [ "$quiet" = "true" ] && return 0
  [ "$tty_out" = "true" ] || return 0
  local target_label
  case "$target" in
    codex)    target_label="Codex installer" ;;
    opencode) target_label="opencode installer" ;;
    pi)       target_label="pi installer" ;;
    copilot)  target_label="GitHub Copilot CLI installer" ;;
    antigravity) target_label="Antigravity CLI installer" ;;
    claude-desktop) target_label="Claude Desktop installer" ;;
    *)        target_label="Claude Code installer" ;;
  esac
  printf '\n'
  printf '%s  ╦ ╦╔═╗╔═╗╦  ╦╔═╗%s\n' "$C_BRAND" "$C_RESET"
  printf '%s  ║║║║╣ ╠═╣╚╗╔╝║╣ %s\n' "$C_BRAND" "$C_RESET"
  printf '%s  ╚╩╝╚═╝╩ ╩ ╚╝ ╚═╝%s\n' "$C_BRAND" "$C_RESET"
  printf '  %sWeave Router · %s%s\n\n' "$C_DIM" "$target_label" "$C_RESET"
}

# ---------- spinner ----------
#
# Pure-bash spinner. `spin "label" cmd args...` runs cmd in the background,
# cycles dots frames in place while it runs, then replaces the line with
# ✓ or ✗ depending on exit status. Skipped (synchronous fallback) when
# stdout is not a TTY — pipes and CI logs would otherwise eat the carriage
# returns and leave a blob of frames. The command's own stdout/stderr is
# captured to $spin_log so we can echo it on failure for debugging.
#
# Frame set is `dots` from sindresorhus/cli-spinners.
SPIN_FRAMES='⠋ ⠙ ⠹ ⠸ ⠼ ⠴ ⠦ ⠧ ⠇ ⠏'
SPIN_INTERVAL=0.08
spin_pid=""
spin_log=""
jq_download_tmp=""

_spin_cleanup() {
  # Kill any active spinner child and restore the cursor. Called from the
  # global EXIT/INT/TERM/HUP trap so Ctrl-C never leaves a dangling spinner
  # process or a hidden cursor behind.
  if [ -n "$spin_pid" ] && kill -0 "$spin_pid" 2>/dev/null; then
    kill "$spin_pid" 2>/dev/null || true
    wait "$spin_pid" 2>/dev/null || true
  fi
  spin_pid=""
  if [ -n "$jq_download_tmp" ]; then
    rm -f "$jq_download_tmp" 2>/dev/null || true
    jq_download_tmp=""
  fi
  if [ "$tty_out" = "true" ]; then
    printf '\033[?25h' # show cursor
  fi
  if [ -n "$spin_log" ]; then
    rm -f "$spin_log" 2>/dev/null || true
  fi
  if [ -n "${validate_status_file:-}" ]; then
    rm -f "$validate_status_file" 2>/dev/null || true
  fi
  # Also restore stty echo in case we died mid-keypaste prompt. macOS
  # `[ -r /dev/tty ]` returns true even when the underlying device errors
  # on open (ENXIO "Device not configured") under `curl | sh` and CI, so
  # we gate on stdin being an actual tty before touching it.
  if [ -t 0 ]; then
    stty echo 2>/dev/null || true
  fi
}
trap _spin_cleanup EXIT INT TERM HUP

spin() {
  local label="$1"; shift
  if [ "$tty_out" != "true" ] || [ "$quiet" = "true" ]; then
    # No spinner — just run the command and emit a single check line after.
    if "$@" >/dev/null 2>&1; then
      ok "$label"
      return 0
    else
      local rc=$?
      printf "%s✗%s %s\n" "$C_RED" "$C_RESET" "$label" >&2
      return $rc
    fi
  fi

  spin_log="$(mktemp -t weave-install.XXXXXX)"
  ( "$@" >"$spin_log" 2>&1 ) &
  spin_pid=$!

  printf '\033[?25l' # hide cursor
  local i=0
  # shellcheck disable=SC2206
  local frames=($SPIN_FRAMES)
  local n=${#frames[@]}
  while kill -0 "$spin_pid" 2>/dev/null; do
    printf '\r%s%s%s %s' "$C_BRAND" "${frames[i]}" "$C_RESET" "$label"
    i=$(( (i + 1) % n ))
    sleep "$SPIN_INTERVAL"
  done

  wait "$spin_pid"
  local rc=$?
  spin_pid=""
  printf '\033[?25h' # show cursor
  printf '\r\033[2K' # clear line

  if [ $rc -eq 0 ]; then
    printf '%s✓%s %s\n' "$C_GREEN" "$C_RESET" "$label"
    rm -f "$spin_log"
    spin_log=""
    return 0
  else
    printf '%s✗%s %s\n' "$C_RED" "$C_RESET" "$label" >&2
    if [ -s "$spin_log" ]; then
      printf '%s' "$C_DIM" >&2
      sed 's/^/    /' "$spin_log" >&2
      printf '%s' "$C_RESET" >&2
    fi
    rm -f "$spin_log"
    spin_log=""
    return $rc
  fi
}

# usage is the short, task-grouped help. The comment block at the top of this
# file is the full reference.
usage() {
  print_banner
  local npx="npx $npm_package_name"
  cat <<USAGE
Set up
  $npx                          open the setup page to get a key
  $npx --claude | --codex       install for Claude Code or Codex
  $npx setup --claude --codex   install for both (one key prompt)
  $npx --opencode | --pi        install for opencode or pi
  $npx --antigravity      install a router launcher for the Antigravity CLI (agy)
  $npx --copilot                add Weave Router to Copilot CLI's /model picker
  $npx --copilot --vscode       add Weave Router to VS Code Copilot Chat
  $npx --copilot --app          add Weave Router to the GitHub Copilot app
  $npx --claude-desktop         route Claude Desktop's Code tab and Cowork (local proxy)

Every day
  $npx status                   is each tool routed, signed in, working?
  $npx off --claude             go direct to Anthropic (on --claude to undo)
  $npx beta on | off            send Claude Code to the beta channel (restart after)
  $npx models                   which models the router can pick
  $npx update --claude          refresh an install without prompting

Accounts
  $npx login claude | codex     use your Claude or ChatGPT subscription
  $npx login codex token        connect Codex with a workspace access token
  $npx accounts list            show enrolled subscriptions

Options
  --scope project | --dir <path>   install for a repo or a throwaway dir
  --base-url <url> | --local       self-hosted or local router
  --rotate-key                     replace the saved key
  --no-attribution                 don't credit Weave Router in commits
  --uninstall                      remove the router from every tool

Full reference: https://github.com/weave-os/router/blob/main/install/README.md
USAGE
  exit "${1:-0}"
}

ensure_jq() {
  if command -v jq >/dev/null 2>&1; then
    jq_meets_minimum jq && return 0
    if jq_meets_minimum "$HOME/.weave/bin/jq"; then
      export PATH="$HOME/.weave/bin:$PATH"
      return 0
    fi
  fi
  local asset checksum destination temporary actual_checksum
  case "$(uname -s):$(uname -m)" in
    Darwin:arm64) asset=jq-macos-arm64; checksum=a9fe3ea2f86dfc72f6728417521ec9067b343277152b114f4e98d8cb0e263603 ;;
    Darwin:x86_64) asset=jq-macos-amd64; checksum=e80dbe0d2a2597e3c11c404f03337b981d74b4a8504b70586c354b7697a7c27f ;;
    Linux:x86_64) asset=jq-linux-amd64; checksum=020468de7539ce70ef1bceaf7cde2e8c4f2ca6c3afb84642aabc5c97d9fc2a0d ;;
    Linux:aarch64|Linux:arm64) asset=jq-linux-arm64; checksum=6bc62f25981328edd3cfcfe6fe51b073f2d7e7710d7ef7fcdac28d4e384fc3d4 ;;
    MINGW*:x86_64|MSYS*:x86_64|CYGWIN*:x86_64) asset=jq-windows-amd64.exe; checksum=23cb60a1354eed6bcc8d9b9735e8c7b388cd1fdcb75726b93bc299ef22dd9334 ;;
    *) err "Automatic jq installation is unavailable for $(uname -s)/$(uname -m). Install jq 1.6 or newer and retry."; exit 1 ;;
  esac
  require_cmd curl "curl is required to download jq."
  destination="$HOME/.weave/bin"
  mkdir -p "$destination"
  temporary="$(mktemp "$destination/.jq.XXXXXX")"
  jq_download_tmp="$temporary"
  info "Downloading jq 1.8.1 ($asset)."
  if ! curl --fail --location --silent --show-error --connect-timeout 15 --max-time 120 \
    "https://github.com/jqlang/jq/releases/download/jq-1.8.1/$asset" -o "$temporary"; then
    err "Could not download jq. Check access to github.com or install jq and retry."
    exit 1
  fi
  if command -v sha256sum >/dev/null 2>&1; then
    actual_checksum="$(sha256sum "$temporary" | awk '{print $1}')"
  else
    require_cmd shasum "shasum or sha256sum is required to verify jq."
    actual_checksum="$(shasum -a 256 "$temporary" | awk '{print $1}')"
  fi
  if [ "$actual_checksum" != "$checksum" ]; then
    err "Downloaded jq failed checksum verification. Retry or install jq manually."
    exit 1
  fi
  chmod 755 "$temporary"
  case "$asset" in
    *.exe) mv -f "$temporary" "$destination/jq.exe" ;;
    *) mv -f "$temporary" "$destination/jq" ;;
  esac
  jq_download_tmp=""
  export PATH="$destination:$PATH"
  jq --version >/dev/null
}

jq_meets_minimum() {
  local version
  version="$("$1" --version 2>/dev/null)" || return 1
  [[ "$version" =~ ^jq-([0-9]+)\.([0-9]+) ]] || return 1
  [ "${BASH_REMATCH[1]}" -gt 1 ] || { [ "${BASH_REMATCH[1]}" -eq 1 ] && [ "${BASH_REMATCH[2]}" -ge 6 ]; }
}

require_cmd() {
  local cmd="$1" hint="$2"
  if ! command -v "$cmd" >/dev/null 2>&1; then
    err "$cmd is required but not installed."
    printf "  install: %s\n" "$hint" >&2
    exit 1
  fi
}

# Refuse to write through a symlink. Project scope reads the install path from
# the user's git repo; a malicious checkout could ship `.claude/settings.json`
# (or `.claude/` itself) as a symlink to e.g. `~/.ssh/authorized_keys`, and
# the installer's mkdir/chmod/cp/jq>file would silently follow that link.
refuse_if_symlink() {
  local target="$1"
  if [ -L "$target" ]; then
    err "$target is a symlink (-> $(readlink "$target")). Refusing to write through it."
    exit 1
  fi
}

# The marker is part of the installed script, so a user-owned script at the
# same conventional path can be distinguished from one managed by the router.
CLAUDE_STATUSLINE_MARKER="# Claude Code statusline for the Weave Router."

# claude_statusline_configured reports whether Claude Code has a non-null
# statusline setting in a settings file.
claude_statusline_configured() {
  local settings_path="$1"
  [ -f "$settings_path" ] || return 1
  jq -e 'has("statusLine") and (.statusLine != null)' "$settings_path" >/dev/null 2>&1
}

# Git Bash rewrites $HOME's /c/... form to C:/... in arguments to native
# executables such as jq.exe, so the stored command can use either form.
statusline_commands_match() {
  local first_mixed second_mixed
  [ "$1" = "$2" ] && return 0
  command -v cygpath >/dev/null 2>&1 || return 1
  first_mixed="$(cygpath -m -- "$1" 2>/dev/null)" && [ -n "$first_mixed" ] || return 1
  second_mixed="$(cygpath -m -- "$2" 2>/dev/null)" && [ -n "$second_mixed" ] || return 1
  [ "$first_mixed" = "$second_mixed" ]
}

# claude_statusline_router_owned reports whether a settings entry points at the
# router's statusline. Existing scripts prove ownership with the marker; when a
# script is missing, the adjacent ownership marker proves that the router wrote
# it and should recreate it.
claude_statusline_router_owned() {
  local settings_path="$1" expected_command="$2" script_path="$3" ownership_marker_path="$4" configured_command
  [ -f "$settings_path" ] || return 1
  configured_command="$(jq -r '.statusLine.command // empty' "$settings_path" 2>/dev/null || true)"
  statusline_commands_match "$configured_command" "$expected_command" || return 1
  if [ -f "$script_path" ]; then
    if grep -Fq "$CLAUDE_STATUSLINE_MARKER" "$script_path" 2>/dev/null; then
      return 0
    fi
    [ -r "$script_path" ] && return 1
  fi
  [ -f "$ownership_marker_path" ] \
    && grep -Fq "$CLAUDE_STATUSLINE_MARKER" "$ownership_marker_path"
}

# Markers that delimit the block this installer manages inside Codex's
# config.toml. Kept on disk verbatim so a re-install (or uninstall.sh
# --codex) can find and replace the block instead of duplicating it.
WEAVE_CODEX_BEGIN_MARKER="# >>> weave-router managed (do not edit between markers) >>>"
WEAVE_CODEX_END_MARKER="# <<< weave-router managed <<<"

# ---------- identity helpers ----------
#
# The router parses X-Weave-User-Email and X-Weave-User-Name on every protocol
# (Anthropic, OpenAI, Gemini) and persists them onto router.model_router_users
# so customers can attribute traffic to a person even when many people share
# one API key. Claude Code's metadata.user_id carries only account_uuid (no
# email), so without these headers the router only ever sees anonymous UUIDs.

# normalize_email mirrors the router's proxy.NormalizeEmail: trim, lowercase,
# enforce a single '@' with non-empty local + domain parts, and cap at 254
# chars (RFC 5321). Returns the cleaned address on stdout, or empty string if
# the input is missing or malformed. We validate locally so the installer
# never plants a header value the router would silently drop, and so a
# typo'd git config doesn't end up as a per-request identity claim.
normalize_email() {
  local raw="${1:-}"
  # Trim whitespace then lowercase. tr is POSIX; the [:upper:]/[:lower:] form
  # works on both macOS (BSD) and Linux (GNU) without needing LANG tweaks.
  local trimmed="${raw#"${raw%%[![:space:]]*}"}"
  trimmed="${trimmed%"${trimmed##*[![:space:]]}"}"
  local lowered
  lowered="$(printf '%s' "$trimmed" | tr '[:upper:]' '[:lower:]')"
  if [ -z "$lowered" ] || [ "${#lowered}" -gt 254 ]; then
    printf ''
    return
  fi
  # Reject any interior whitespace or control character so the value can't
  # smuggle a second header into the newline-delimited ANTHROPIC_CUSTOM_HEADERS
  # var. A valid email has none, so this is shape-only — not a deliverability
  # check.
  if printf '%s' "$lowered" | LC_ALL=C grep -q '[[:space:][:cntrl:]]'; then
    printf ''
    return
  fi
  case "$lowered" in
    *@*@*) printf ''; return ;;
    @*|*@) printf ''; return ;;
    *@*)   printf '%s' "$lowered" ;;
    *)     printf '' ;;
  esac
}

# normalize_name trims whitespace, rejects empty/oversized, and strips control
# chars + the colon/CR/LF chars HTTP forbids in header values. Display names
# are free-form so we don't case-fold; we just keep the header well-formed.
normalize_name() {
  local raw="${1:-}"
  local trimmed="${raw#"${raw%%[![:space:]]*}"}"
  trimmed="${trimmed%"${trimmed##*[![:space:]]}"}"
  # Drop CR/LF/colon (header smuggling) and other control chars. tr's -d
  # with a character class is portable across BSD/GNU.
  local cleaned
  cleaned="$(printf '%s' "$trimmed" | tr -d '\r\n:' | tr -d '[:cntrl:]')"
  if [ -z "$cleaned" ] || [ "${#cleaned}" -gt 128 ]; then
    printf ''
    return
  fi
  printf '%s' "$cleaned"
}

# resolve_user_email picks the email to plant in router request headers so the
# router can attribute traffic to a person even on shared API keys. Priority:
# explicit --email → WEAVE_USER_EMAIL env override → the email already installed
# for this target. An installed email is only a suggestion at an interactive
# prompt; Enter keeps it. A git config user.email is only offered when nothing is
# installed, and only an explicit yes sends it. Without an openable terminal, or
# in --non-interactive/--quiet mode, git-derived email is never sent. Echoes the
# validated email on stdout.
resolve_user_email() {
  local candidate=""
  if [ "$email_explicit" = "true" ]; then
    candidate="$(normalize_email "$email")"
    if [ -z "$candidate" ]; then
      warn "--email=\"$email\" is not a valid email; ignoring."
    fi
    printf '%s' "$candidate"
    return
  fi
  if [ "${WEAVE_SETUP_IDENTITY_RESOLVED:-}" = "1" ]; then
    normalize_email "${WEAVE_SETUP_SHARED_EMAIL:-}"
    return
  fi
  if [ -n "${WEAVE_USER_EMAIL:-}" ]; then
    candidate="$(normalize_email "$WEAVE_USER_EMAIL")"
    if [ -z "$candidate" ]; then
      warn "WEAVE_USER_EMAIL=\"$WEAVE_USER_EMAIL\" is not a valid email; ignoring."
    fi
  fi
  if [ -z "$candidate" ]; then
    candidate="$(normalize_email "$(read_installed_header X-Weave-User-Email)")"
  fi
  if [ "$non_interactive" = "true" ] || [ "$quiet" = "true" ] || ! tty_openable; then
    printf '%s' "$candidate"
    return
  fi
  local response=""
  if [ -n "$candidate" ]; then
    printf "%sIdentify router traffic as %s[%s]%s (Enter to accept, '-' to skip): " \
      "$C_DIM" "$C_BOLD" "$candidate" "$C_RESET" >/dev/tty
    read -r response </dev/tty || response=""
    case "$response" in
      "")  printf '%s' "$candidate"; return ;;
      "-") printf ''; return ;;
    esac
  else
    local git_email
    git_email="$(normalize_email "$(git config --global user.email 2>/dev/null || true)")"
    if [ -n "$git_email" ]; then
      printf "%sIdentify router traffic as your git email %s%s%s? [y/N]: %s" \
        "$C_DIM" "$C_BOLD" "$git_email" "$C_RESET$C_DIM" "$C_RESET" >/dev/tty
      read -r response </dev/tty || response=""
      case "$response" in
        y|Y|yes|YES|Yes) printf '%s' "$git_email" ;;
        *)               printf '' ;;
      esac
      return
    fi
    printf "%sEmail to identify your router traffic (blank to skip): %s" \
      "$C_DIM" "$C_RESET" >/dev/tty
    read -r response </dev/tty || response=""
    [ -n "$response" ] || { printf ''; return; }
  fi
  local cleaned
  cleaned="$(normalize_email "$response")"
  if [ -z "$cleaned" ]; then
    warn "\"$response\" is not a valid email; skipping identity header."
  fi
  printf '%s' "$cleaned"
}

# strip_weave_codex_hooks rewrites config.toml without any hook registration
# this installer owns, matched by the helper filename rather than by position.
#
# Two reasons it cannot key on the managed markers. Codex rewrites config.toml
# through a TOML serializer when it persists its own state, so our registrations
# routinely end up outside them — a later install then appends a fresh copy and
# the helper runs twice per event. And the retired directive hook has to be
# removed from configs that already carry it, wherever it now sits.
#
# Removal is per sub-entry, not per group: a [[hooks.Stop]] group can hold our
# hook and a third party's, and dropping the group would take theirs with it.
# The group header goes only once nothing is left inside it.
# Ownership contract for the Codex hook helpers. Every rule here was a bug
# first; keep them together so the next change has the whole set.
#
#   1. Ours is decided per path by that helper's EXACT marker. A prefix match
#      lets the status marker vouch for the directive path, and the two
#      deletion sites check exact markers -- so the strip would unwire a file
#      it then declines to delete.
#   2. A missing file is ours. Its registration points at nothing, which is
#      residue we left behind.
#   3. What a symlink means depends on the helper's lifecycle, so the caller
#      says which it is.
#        rewrite (status): the file is rewritten in place and never deleted, so
#          the link is followed to read the marker. Disowning it instead leaves
#          the old registrations while the managed block adds a fresh pair,
#          stacking the duplicates this strip exists to remove.
#        delete (directive): the file is removed, and removal refuses to act
#          through a link. Claiming one would strip the registration and then
#          decline the delete, leaving a helper Codex no longer runs -- rule 4
#          violated in the one case it exists for.
#      Either way the check precedes -e, which is false for a dangling link: it
#      then fails the marker test and stays the user's, rather than being
#      claimed by rule 2.
#   4. Registration and file must be decided together. Removing one while
#      keeping the other leaves a script Codex never runs, with nothing on
#      screen to explain it.
#   5. Compare decoded paths. The command value is a TOML basic string and the
#      writer escapes it, so a raw comparison misses any path with a quote or
#      backslash.
# warn_if_symlink reports a symlinked path and returns non-zero so the caller
# can skip just that file. refuse_if_symlink exits the process, which is right
# for a path we are about to write but wrong for these helpers: one symlinked
# helper would abort the whole run, stranding the config rewrite that is the
# actual work. Neither is deleted through a link either way.
warn_if_symlink() {
  local target="$1"
  [ -L "$target" ] || return 0
  warn "$target is a symlink (-> $(readlink "$target")); leaving it untouched."
  return 1
}

weave_owns_codex_helper() {
  local path="$1" marker="$2" lifecycle="$3"
  [ -n "$path" ] && [ -n "$marker" ] && [ -n "$lifecycle" ] || return 1
  if [ -L "$path" ]; then
    [ "$lifecycle" = "rewrite" ] || return 1
    grep -Fq "$marker" "$path" 2>/dev/null
    return $?
  fi
  [ -e "$path" ] || return 0
  grep -Fq "$marker" "$path" 2>/dev/null
}

# weave_owned_codex_helpers prints, one per line, whichever of the two helper
# paths this installation may unwire.
weave_owned_codex_helpers() {
  weave_owns_codex_helper "${codex_status_file:-}" '<!-- weave-router managed codex status -->' rewrite \
    && printf '%s\n' "$codex_status_file"
  # delete, not rewrite: unlike the status helper, a symlink at the directive
  # path is never ours even when its target carries the marker. Classifying it
  # rewrite-owned made a reinstall follow the link and overwrite whatever it
  # pointed at. install_codex_directive_script skips symlinks for the same
  # reason, so the two stay consistent.
  weave_owns_codex_helper "${codex_directive_file:-}" '<!-- weave-router managed codex directive -->' delete \
    && printf '%s\n' "$codex_directive_file"
  return 0
}

strip_weave_codex_hooks() {
  local config_file="$1"; shift
  [ -f "$config_file" ] || return 0
  # Exact paths, never a filename pattern: a third party's hook is free to be
  # called weave-status.sh, and matching on the basename would delete it.
  local owned="" candidate
  for candidate in "$@"; do
    [ -n "$candidate" ] || continue
    # A unit separator, not a newline: BSD awk rejects an embedded newline in a
    # -v value outright ("newline in string"), which silently disabled the whole
    # pass on macOS.
    owned="${owned}${candidate}$(printf '\037')"
  done
  [ -n "$owned" ] || return 0
  local tmp; tmp="$(mktemp -t weave-codex-hooks.XXXXXX)"
  awk -v owned="$owned" '
    BEGIN {
      n = split(owned, list, "\037")
      for (i = 1; i <= n; i++) if (list[i] != "") own[list[i]] = 1
    }
    function flush_sub(   i) {
      if (sub_n == 0) return
      if (!sub_is_weave) {
        if (group_pending != "") {
          print group_pending
          group_pending = ""
          if (group_blank) { print ""; group_blank = 0 }
        }
        for (i = 1; i <= sub_n; i++) print sub_line[i]
      }
      sub_n = 0
      sub_is_weave = 0
    }
    function close_group() { flush_sub(); group_pending = ""; group_blank = 0 }
    /^[[:space:]]*\[\[hooks\.[A-Za-z]+\.hooks\]\][[:space:]]*$/ {
      flush_sub(); sub_n = 1; sub_line[1] = $0; next
    }
    /^[[:space:]]*\[\[hooks\.[A-Za-z]+\]\][[:space:]]*$/ {
      close_group(); group_pending = $0; next
    }
    /^[[:space:]]*\[/ { close_group(); print; next }
    {
      if (sub_n > 0) {
        sub_line[++sub_n] = $0
        if (match($0, /^[[:space:]]*command[[:space:]]*=[[:space:]]*"([^"\\]|\\.)*"/)) {
          v = substr($0, RSTART, RLENGTH)
          sub(/^[^"]*"/, "", v); sub(/"$/, "", v)
          # write_codex_config escapes the path before writing it, so undo that
          # before comparing; quotes first, then backslashes.
          gsub(/\\"/, "\"", v)
          gsub(/\\\\/, "\\", v)
          if (v in own) sub_is_weave = 1
        }
        next
      }
      if (group_pending != "" && $0 ~ /^[[:space:]]*$/) { group_blank = 1; next }
      if (group_pending != "") {
        print group_pending; group_pending = ""
        if (group_blank) { print ""; group_blank = 0 }
      }
      print
    }
    END { close_group() }
  ' "$config_file" >"$tmp" && mv "$tmp" "$config_file"
  rm -f "$tmp" 2>/dev/null || true
}

# codex_has_features_table reports whether config.toml declares a [features]
# table. TOML allows whitespace inside the brackets and a trailing comment,
# and an editor on Windows saves CRLF; an exact `[features]` match misses all
# three, and the installer then adds `features.hooks` as a dotted key beside
# the user's table, which TOML rejects as a second definition of `features`.
codex_has_features_table() {
  awk '
    /^[[:space:]]*\[[[:space:]]*features[[:space:]]*\][[:space:]]*(#.*)?\r?$/ { found=1; exit }
    END { exit(found ? 0 : 1) }
  ' "$1"
}

# codex_existing_option finds a Codex setting before the managed block is
# replaced. Codex can save a selection inside our old block or immediately
# after it, where TOML incorrectly scopes it to the preceding table.
codex_existing_option() {
  local config_file="$1" option="$2"
  [ -f "$config_file" ] || return 0
  awk -v begin="$WEAVE_CODEX_BEGIN_MARKER" -v end="$WEAVE_CODEX_END_MARKER" -v key="$option" '
    BEGIN { option_pattern = "^[[:space:]]*" key "[[:space:]]*=" }
    $0 == begin { in_managed = 1; managed_top = 1; after_managed = 0; next }
    $0 == end { in_managed = 0; after_managed = 1; next }
    /^[[:space:]]*\[/ {
      in_section = 1
      if (in_managed) managed_top = 0
      else after_managed = 0
      in_weave_provider = ($0 ~ /^[[:space:]]*\[[[:space:]]*model_providers[[:space:]]*\.[[:space:]]*weave[[:space:]]*\][[:space:]]*(#.*)?$/)
      next
    }
    $0 ~ option_pattern {
      if (!in_managed && !in_section) outside = $0
      else if (!in_managed && (after_managed || in_weave_provider)) misplaced = $0
      else if (in_managed && managed_top) managed = $0
    }
    END {
      if (outside != "") print "T" outside
      else if (misplaced != "") print "S" misplaced
      else if (managed != "") print "B" managed
    }
  ' "$config_file"
}

# codex_passthrough_installed reports whether config.toml already carries
# X-Weave-Model-Passthrough under [model_providers.weave], i.e. this install
# has already been through the Weave Auto rollout. Uses Python's stdlib tomllib
# when available so all valid TOML table/key quoting forms work, falling back
# to AWK on hosts without Python 3.11+.
codex_passthrough_installed() {
  local config_file="$1"
  [ -f "$config_file" ] || return 1
  local py_bin
  py_bin="$(command -v python3 2>/dev/null || true)"
  if [ -n "$py_bin" ] && { [ "$(uname -s)" != "Darwin" ] || [ "$py_bin" != "/usr/bin/python3" ] || xcode-select -p >/dev/null 2>&1; }; then
    local py_status=0
    "$py_bin" -I - "$config_file" <<'PY' 2>/dev/null || py_status=$?
import sys
try:
    import tomllib
except ImportError:
    sys.exit(2)
try:
    with open(sys.argv[1], "rb") as f:
        config = tomllib.load(f)
except Exception:
    sys.exit(2)
headers = ((config.get("model_providers") or {}).get("weave") or {}).get("http_headers") or {}
sys.exit(0 if headers.get("X-Weave-Model-Passthrough") == "1" else 1)
PY
    if [ "$py_status" -eq 0 ] || [ "$py_status" -eq 1 ]; then
      return "$py_status"
    fi
  fi
  awk '
    /^[[:space:]]*\[/ {
      in_weave = ($0 ~ /^[[:space:]]*\[[[:space:]]*["'\'']?model_providers["'\'']?[[:space:]]*\.[[:space:]]*["'\'']?weave["'\'']?([[:space:]]*\.[[:space:]]*["'\'']?http_headers["'\'']?)?[[:space:]]*\][[:space:]]*(#.*)?\r?$/)
      next
    }
    in_weave && /["'\'']?X-Weave-Model-Passthrough["'\'']?[[:space:]]*=[[:space:]]*["'\'']1["'\'']/ { found = 1; exit }
    END { exit(found ? 0 : 1) }
  ' "$config_file"
}

# write_codex_config writes a managed [model_providers.weave] block to the
# Codex CLI's config.toml. Sets `model_provider = "weave"` at the top level so
# Codex picks the routed provider by default. The provider requires OpenAI
# authentication, preserving the user's ChatGPT plan credential while the
# router key is sent independently. The router applies OAuth only to its
# native gpt-5.6 Sol/Terra/Luna family; all other routed models use WorkWeave
# deployment or BYOK credentials. The model choice stays outside the managed
# markers so Codex can update it without a reinstall resetting it. We strip any
# top-level `model_provider = ...` declaration OUTSIDE the markers before
# appending so the file doesn't end up with a duplicate key (TOML rejects
# that). Inline `model_provider` keys inside `[profiles.*]` sections stay
# untouched.
#
# Usage: write_codex_config <config_file_path> <base_url> <api_key> [user_email] [user_name] [hide_weave_auto]
write_codex_config() {
  local config_file="$1"
  local block_url="$2"
  local block_key="$3"
  local block_email="${4:-}"
  local block_name="${5:-}"
  local hide_weave_auto="${6:-false}"

  if [ "${WEAVE_CAPTURE_LLM_CLASSIFIER:-}" = "1" ]; then
    local capture_url="${WEAVE_CAPTURE_PROXY_URL:-http://127.0.0.1:41984}"
    if ! [[ "$capture_url" =~ ^http://(127\.0\.0\.1|localhost):[0-9]+$ ]]; then
      err "Classifier opt-in requires a loopback WEAVE_CAPTURE_PROXY_URL"
      return 1
    fi
    block_url="$capture_url"
    if ! command -v jq >/dev/null 2>&1; then
      err "Classifier opt-in requires jq to verify the capture proxy"
      return 1
    fi
    if ! curl -fsS --max-time 2 "$capture_url/healthz" | jq -e --arg upstream "$2" \
      '.classifier_enabled == true and .upstream == $upstream' >/dev/null; then
      err "Classifier capture proxy is unavailable or targets a different router"
      return 1
    fi
  fi

  # Escape `\` and `"` for TOML basic strings. Order matters: replace
  # backslashes first so the quotes we add next aren't double-escaped. A
  # display name like `John "J" Doe` would otherwise produce invalid TOML and
  # Codex would silently fail to parse config.toml — the installer's success
  # message wouldn't help diagnose. Router keys are alnum+`_` from the API so
  # safe as-is, but we escape uniformly for defense-in-depth.
  toml_escape() {
    local s="${1//\\/\\\\}"
    printf '%s' "${s//\"/\\\"}"
  }

  local esc_key esc_email esc_name esc_url esc_status
  esc_key="$(toml_escape "$block_key")"
  esc_email="$(toml_escape "$block_email")"
  esc_name="$(toml_escape "$block_name")"
  esc_url="$(toml_escape "$block_url")"
  esc_status="$(toml_escape "$codex_status_file")"
  esc_directive="$(toml_escape "$codex_directive_file")"

  # Plant whichever identity values we have alongside the router key so the
  # router can attribute Codex traffic to a person on shared keys. Build the
  # entries piecewise so an empty email/name is omitted entirely — the router
  # never sees a header with no value (and TOML rejects empty unquoted vals).
  local headers_parts="\"X-Weave-Router-Key\" = \"${esc_key}\""
  if [ -n "$block_email" ]; then
    headers_parts="${headers_parts}, \"X-Weave-User-Email\" = \"${esc_email}\""
  fi
  if [ -n "$block_name" ]; then
    headers_parts="${headers_parts}, \"X-Weave-User-Name\" = \"${esc_name}\""
  fi
  # Tag the client so telemetry can attribute traffic to Codex vs other CLIs
  # that share the same router key. The router otherwise has to guess from
  # User-Agent.
  headers_parts="${headers_parts}, \"X-App\" = \"codex\", \"X-Weave-Model-Passthrough\" = \"1\", \"X-Weave-Codex-Native-Model-Pin\" = \"1\", \"X-Weave-Codex-Model-Catalog\" = \"1\""
  # No strategy header: pinning one here freezes installed clients on whatever
  # policy was current at install time, so a deployment-default change never
  # reaches them. Every endpoint, hosted or self-hosted, uses its own default.
  local headers_line="http_headers = { ${headers_parts} }"
  local codex_model_line='model = "weave-auto"' codex_effort_line="" saved_option
  local strip_top_model=1 existing_model_line="" prev_model_file prev_tmp
  saved_option="$(codex_existing_option "$config_file" model)"
  existing_model_line="${saved_option:1}"
  if [ "$hide_weave_auto" = "true" ]; then
    if [ -n "$existing_model_line" ] && ! printf '%s\n' "$existing_model_line" | grep -Eq '^[[:space:]]*model[[:space:]]*=[[:space:]]*["'"'"']weave-auto["'"'"'][[:space:]]*(#.*)?$'; then
      case "${saved_option:0:1}" in
        T) codex_model_line=""; strip_top_model=0 ;;
        S|B) codex_model_line="$existing_model_line" ;;
      esac
    else
      codex_model_line=""
      local hidden_marker_file hidden_marker_tmp
      hidden_marker_file="$(dirname "$config_file")/.weave-auto-hidden"
      mkdir -p "$(dirname "$config_file")"
      refuse_if_symlink "$hidden_marker_file"
      if [ ! -f "$hidden_marker_file" ]; then
        hidden_marker_tmp="$(mktemp "$hidden_marker_file.XXXXXX")"
        chmod 600 "$hidden_marker_tmp"
        mv "$hidden_marker_tmp" "$hidden_marker_file"
      fi
    fi
  elif [ -n "$existing_model_line" ] && ! printf '%s\n' "$existing_model_line" | grep -Eq '^[[:space:]]*model[[:space:]]*=[[:space:]]*["'"'"']weave-auto["'"'"'][[:space:]]*(#.*)?$'; then
    if codex_passthrough_installed "$config_file"; then
      case "${saved_option:0:1}" in
        T) codex_model_line=""; strip_top_model=0 ;;
        S|B) codex_model_line="$existing_model_line" ;;
      esac
    else
      prev_model_file="$(dirname "$config_file")/.weave-previous-model"
      refuse_if_symlink "$prev_model_file"
      if [ ! -f "$prev_model_file" ]; then
        prev_tmp="$(mktemp "$prev_model_file.XXXXXX")"
        printf '%s\n' "$existing_model_line" >"$prev_tmp"
        chmod 600 "$prev_tmp"
        mv "$prev_tmp" "$prev_model_file"
      fi
    fi
  fi
  saved_option="$(codex_existing_option "$config_file" model_reasoning_effort)"
  case "${saved_option:0:1}" in
    S|B) codex_effort_line="${saved_option:1}" ;;
  esac

  local hook_feature_line="features.hooks = true"
  local hook_block=""
  local codex_hooks_enabled="true"
  if [ -f "$config_file" ]; then
    if awk '
      !in_section && /^[[:space:]]*hooks[[:space:]]*=/ { conflict=1 }
      /^[[:space:]]*\[[[:space:]]*hooks[[:space:]]*\][[:space:]]*(#.*)?\r?$/ { conflict=1 }
      /^[[:space:]]*\[/ { in_section=1 }
      END { exit(conflict ? 0 : 1) }
    ' "$config_file"; then
      codex_hooks_enabled="false"
      hook_feature_line=""
    fi
  fi
  if [ -f "$config_file" ] && codex_has_features_table "$config_file"; then
    hook_feature_line=""
  fi
  if [ "${WEAVE_CAPTURE_LLM_CLASSIFIER:-}" = "1" ] && [ "$codex_hooks_enabled" != "true" ]; then
    err "Classifier opt-in requires managed Codex lifecycle hooks; existing hook configuration is incompatible"
    return 1
  fi
  if [ "$codex_hooks_enabled" = "true" ]; then
    # UserPromptSubmit is registered only when OUR hook is actually on disk.
    # Existence alone is the wrong test: install_codex_directive_script leaves
    # a user-owned file at that path untouched, and registering it would hand
    # someone else's script every prompt. Registering a command that is not
    # there is the other failure -- Codex then fails every prompt rather than
    # every toggle -- so the file must exist and carry our marker. -L is
    # checked first because -f follows the link: a symlink to a marked file is
    # still not a file we may point Codex at.
    local directive_hook_block=""
    if [ ! -L "$codex_directive_file" ] && [ -f "$codex_directive_file" ] && grep -Fq '<!-- weave-router managed codex directive -->' "$codex_directive_file"; then
      directive_hook_block="$(cat <<TOML

[[hooks.UserPromptSubmit]]
[[hooks.UserPromptSubmit.hooks]]
type = "command"
command = "${esc_directive}"
TOML
)"
    fi
    hook_block="$(cat <<TOML

[[hooks.SessionStart]]
[[hooks.SessionStart.hooks]]
type = "command"
command = "${esc_status}"

[[hooks.UserPromptSubmit]]
[[hooks.UserPromptSubmit.hooks]]
type = "command"
command = "${esc_status}"

[[hooks.Stop]]
[[hooks.Stop.hooks]]
type = "command"
command = "${esc_status}"

[[hooks.PreCompact]]
[[hooks.PreCompact.hooks]]
type = "command"
command = "${esc_status}"
TOML
)${directive_hook_block}"
    if [ "${WEAVE_CAPTURE_LLM_CLASSIFIER:-}" = "1" ]; then
      hook_block="${hook_block}$(cat <<TOML

[[hooks.PreToolUse]]
matcher = "spawn_agent"
[[hooks.PreToolUse.hooks]]
type = "command"
command = "${esc_status}"

TOML
)"
    fi
  fi
  # The beta channel rides alongside as its own provider and profile, chosen
  # per run with `codex --profile weave-beta`. Same key and headers; only the
  # host differs. Project installs skip it: the profile is a personal choice.
  local beta_block="" beta_url=""
  if [ "$scope" = "user" ] && [ "$block_url" = "$2" ]; then
    beta_url="$(base_url="$block_url" beta_base_url)"
  fi
  if [ -n "$beta_url" ]; then
    local esc_beta_url
    esc_beta_url="$(toml_escape "$beta_url")"
    beta_block="$(cat <<TOML

[model_providers.weave-beta]
name = "Weave Router (beta)"
base_url = "${esc_beta_url}/v1"
wire_api = "responses"
requires_openai_auth = true
model_catalog_url = "${esc_beta_url}/v1/codex/models"
${headers_line}

[profiles.weave-beta]
model_provider = "weave-beta"
TOML
)"
  fi
  local block
  block="$(cat <<TOML
${WEAVE_CODEX_BEGIN_MARKER}
# Managed by the Weave Router installer. Re-running the installer rewrites
# this block; \`./uninstall.sh --codex\` removes it. To opt out without
# uninstalling, change the model_provider value below.
${hook_feature_line}
model_provider = "weave"

[model_providers.weave]
name = "Weave Router"
base_url = "${esc_url}/v1"
wire_api = "responses"
requires_openai_auth = true
model_catalog_url = "${esc_url}/v1/codex/models"
${headers_line}
${beta_block}
${hook_block}
${WEAVE_CODEX_END_MARKER}
TOML
  )"
  local codex_insertion="$block"
  [ -z "$codex_effort_line" ] || codex_insertion="${codex_effort_line}"$'\n'"${codex_insertion}"
  [ -z "$codex_model_line" ] || codex_insertion="${codex_model_line}"$'\n'"${codex_insertion}"

  if [ -f "$config_file" ]; then
    local tmp; tmp="$(mktemp -t weave-codex.XXXXXX)"
    # Strip the managed block (between markers), any top-level
    # `model_provider =` outside it, and any `[model_providers.weave]` table
    # (with its subtables) outside it. "Top-level" means everything before the
    # first `[section]` header. The awk handles every pass in one sweep so we
    # never emit a duplicate.
    #
    # Dropping the out-of-marker provider table is what keeps a re-install
    # idempotent once Codex has rewritten config.toml itself. Codex round-trips
    # the whole file through a TOML serializer when it persists its own state
    # (hook trust hashes, project trust levels), and comments do not survive
    # that: the markers vanish while `[model_providers.weave]` remains. Keying
    # the strip on the markers alone then left the stale table in place and
    # appended a second one -- TOML rejects a table declared twice, so Codex
    # refused to start with "duplicate key" while the installer reported
    # success.
    awk -v begin="$WEAVE_CODEX_BEGIN_MARKER" -v end="$WEAVE_CODEX_END_MARKER" -v strip_top_model="$strip_top_model" '
      $0 == begin { skip = 1; after_managed = 0; next }
      $0 == end   { skip = 0; after_managed = 1; next }
      skip        { next }
      /^[[:space:]]*\[/ {
        after_managed = 0
        in_section = 1
        if ($0 ~ /^[[:space:]]*\[[[:space:]]*model_providers[[:space:]]*\.[[:space:]]*weave[[:space:]]*(\.[^]]*)?\][[:space:]]*(#.*)?$/ \
            || $0 ~ /^[[:space:]]*\[[[:space:]]*(model_providers|profiles)[[:space:]]*\.[[:space:]]*"?weave-beta"?[[:space:]]*(\.[^]]*)?\][[:space:]]*(#.*)?$/) {
          in_weave_provider = 1
          next
        }
        in_weave_provider = 0
      }
      in_weave_provider { next }
      after_managed && /^[[:space:]]*(model|model_reasoning_effort)[[:space:]]*=/ { next }
      !in_section && /^[[:space:]]*#[[:space:]]*model_provider[[:space:]]*=[[:space:]]*"weave".*weave-router: off/ { next }
      !in_section && /^[[:space:]]*#[[:space:]]*model[[:space:]]*=[[:space:]]*"weave-auto".*weave-router: off/ { next }
      !in_section && /^[[:space:]]*model_provider[[:space:]]*=/ { next }
      strip_top_model == 1 && !in_section && /^[[:space:]]*model[[:space:]]*=/ { next }
      { print }
    ' "$config_file" >"$tmp"

    # Insert the managed block at TOML top-level scope, NOT end-of-file. In
    # TOML, every bare key after a `[section]` header belongs to that
    # section, so appending `model_provider = "weave"` after a user's
    # existing `[profiles.foo]` would silently scope it as
    # `profiles.foo.model_provider` — Codex would never see the top-level
    # default and routing would silently fail to activate. We splice the
    # block in just before the first user section header so:
    #   <user's top-level keys>           ← still top-level
    #   <our managed block>               ← model_provider stays top-level
    #     [model_providers.weave]         ← scoped section, OK anywhere
    #   <user's sections>                 ← re-scope, unaffected
    # Drop every registration we own first; the managed block below re-adds
    # exactly the ones this version still ships. The section scan has to run
    # after it, since removing a group can move the first header.
    local owned_helpers=()
    while IFS= read -r owned_helper; do
      [ -n "$owned_helper" ] && owned_helpers+=("$owned_helper")
    done <<EOF
$(weave_owned_codex_helpers)
EOF
    strip_weave_codex_hooks "$tmp" ${owned_helpers[@]+"${owned_helpers[@]}"}
    local first_section
    # The Weave Codex telemetry plugin opens its marked region with a begin
    # marker above its first table and deletes everything between its markers
    # when it reinstalls. When that table is the first header, splice above
    # the marker so the managed block stays outside the region. Keys
    # between the marker and its table move out with it: left below the
    # block they would become members of its last table. Comments stay.
    local first_section telemetry_begin_line
    read -r first_section telemetry_begin_line <<EOF
$(awk '
      /^[[:space:]]*\[/ { print NR, telemetry_begin_line + 0; exit }
      index($0, "# --- BEGIN WEAVE TELEMETRY") == 1 { telemetry_begin_line = NR }
    ' "$tmp")
EOF
    if [ "${telemetry_begin_line:-0}" -gt 0 ]; then
      {
        if [ "$telemetry_begin_line" -gt 1 ]; then
          head -n "$((telemetry_begin_line - 1))" "$tmp"
        fi
        awk -v begin="$telemetry_begin_line" -v table_line="$first_section" \
          'NR > begin && NR < table_line && !/^[[:space:]]*(#.*)?$/' "$tmp"
        printf "%s\n" "$codex_insertion"
        awk -v begin="$telemetry_begin_line" -v table_line="$first_section" \
          'NR == begin || NR >= table_line || (NR > begin && /^[[:space:]]*(#.*)?$/)' "$tmp"
      } >"$config_file"
    elif [ -n "$first_section" ]; then
      # BSD `head -n 0` (macOS default) errors with "illegal line count"
      # and trips `set -euo pipefail`, leaving an empty config. Skip the
      # head call entirely when the file starts with a section header.
      {
        if [ "$first_section" -gt 1 ]; then
          head -n "$((first_section - 1))" "$tmp"
        fi
        printf "%s\n" "$codex_insertion"
        tail -n "+${first_section}" "$tmp"
      } >"$config_file"
    else
      # No section headers in the existing file — every prior user key was
      # already at top-level. Our block ends with its own [section], so
      # appending is safe (no bare keys follow).
      cp "$tmp" "$config_file"
      printf "\n%s\n" "$codex_insertion" >>"$config_file"
    fi
    rm -f "$tmp"
  else
    printf "%s\n" "$codex_insertion" >"$config_file"
  fi

  # If the user already has a [features] table, place our managed hook
  # setting in that table instead of using a duplicate dotted key. Preserve an
  # explicit user setting and mark only the line this installer owns.
  if codex_has_features_table "$config_file"; then
    if ! awk '
      /^[[:space:]]*\[[[:space:]]*features[[:space:]]*\][[:space:]]*(#.*)?\r?$/ { in_features=1; next }
      /^[[:space:]]*\[/ { in_features=0 }
      in_features && /^[[:space:]]*hooks[[:space:]]*=/ { found=1 }
      END { exit(found ? 0 : 1) }
    ' "$config_file"; then
      tmp="$(mktemp -t weave-codex-features.XXXXXX)"
      awk '/^[[:space:]]*\[[[:space:]]*features[[:space:]]*\][[:space:]]*(#.*)?\r?$/ && !inserted { print; print "hooks = true # weave-router managed codex hooks"; inserted=1; next } { print }' "$config_file" >"$tmp"
      mv "$tmp" "$config_file"
    fi
  fi
  if [ "$codex_hooks_enabled" != "true" ]; then
    warn "Existing Codex hooks configuration is not an inline array; preserving it and skipping the Weave status hooks. Routing is still enabled."
  fi
  # 0600: the file holds a router key. Even at user scope, mode 644 would
  # leak the key to any local user on a shared box.
  chmod 600 "$config_file"
}

# write_opencode_config merges the managed Weave provider into opencode's
# opencode.json. Subscription enrollment is handled by the router's login
# command, so opencode only needs this provider and its router key:
#   - provider.weave        : OpenAI/Responses-shaped (@ai-sdk/openai → /v1/responses).
#                             The single request provider. The router routes every
#                             turn across the models the router can serve. The default.
# Re-running rewrites the block in-place via jq, strips legacy provider blocks
# and removes the obsolete v1 plugin registration and files.
#
# Usage: write_opencode_config <config_file_path> <base_url> <api_key> [user_email] [user_name]
write_opencode_config() {
  local config_file="$1"
  local block_url="$2"
  local block_key="$3"
  local block_email="${4:-}"
  local block_name="${5:-}"

  # Build the headers object piecewise so empty email/name vanish from the
  # final JSON. The X-App tag lets router telemetry attribute traffic to
  # opencode specifically.
  local headers_json
  headers_json="$(jq -n \
    --arg key   "$block_key" \
    --arg email "$block_email" \
    --arg name  "$block_name" '
    {"X-Weave-Router-Key": $key, "X-App": "opencode"}
    | (if $email != "" then . + {"X-Weave-User-Email": $email} else . end)
    | (if $name  != "" then . + {"X-Weave-User-Name":  $name } else . end)
  ')"

  # Surface one Auto choice in opencode's picker. The router chooses the
  # upstream model for every request, so presenting pinned model names would
  # imply a choice that the router intentionally does not honor. Whichever
  # model serves a turn uses its matching subscription when one is connected.
  # OpenCode interprets omitted custom-model limits as zero, which disables its
  # overflow compaction. 500K matches the smallest Auto-roster window
  # (grok-4.6); the old 128K cap left ~96K for input and compacted too early.
  # The router still filters per-turn overflow candidates.
  #
  # npm is @ai-sdk/openai and baseURL KEEPS its /v1 here: opencode's
  # @ai-sdk/openai provider appends /responses, yielding the router's
  # /v1/responses surface (the canonical inbound — the router translates to
  # Anthropic/OSS as it routes, and ships verbatim to the Codex backend for GPT
  # turns). apiKey is the router key as a parse-time placeholder; the router
  # authenticates off X-Weave-Router-Key (planted in headers).
  local block
  block="$(jq -n \
    --arg url "$block_url/v1" \
    --arg key "$block_key" \
    --argjson headers "$headers_json" '
    {
      npm: "@ai-sdk/openai",
      name: "Weave Router",
      options: { apiKey: $key, baseURL: $url, headers: $headers },
      models: {
        auto: {
          name: "Auto",
          reasoning: true,
          attachment: true,
          modalities: { input: ["text", "image", "pdf"], output: ["text"] },
          limit: { context: 500000, output: 32000 }
        }
      }
    }
  ')"

  # Installing must actually activate the router. Preserve a prior direct model
  # beside the config so off/uninstall can restore the user's exact choice.
  local parked_file previous_model
  parked_file="$(dirname "$config_file")/.weave-parked.json"
  if [ -f "$config_file" ]; then
    previous_model="$(json_get "$config_file" '.model')"
    case "$previous_model" in
      ""|weave/*|weave-codex/*|weave-claude/*) ;;
      *)
        if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
          refuse_if_symlink "$parked_file"
        fi
        jq -n --arg direct "$previous_model" --arg router "weave/auto" \
          '{direct_model: $direct, router_model: $router}' >"$parked_file"
        chmod 600 "$parked_file"
        ;;
    esac
  fi

  # Validate cleanup paths before the key-bearing config is written.
  local legacy_plugin_dir legacy_plugin_file legacy_plugin_files="opencode-weave.ts directives.ts classifier-thread.ts"
  legacy_plugin_dir="$(dirname "$config_file")/.weave"
  refuse_if_symlink "$legacy_plugin_dir"
  for legacy_plugin_file in $legacy_plugin_files; do
    refuse_if_symlink "$legacy_plugin_dir/$legacy_plugin_file"
  done

  # Merge into any existing opencode.json. We always overwrite provider.weave
  # so re-install reflects the latest key/identity, but we leave the rest of the
  # file (other providers, mcp, agent settings) untouched. The managed model is
  # always weave/auto; a prior direct choice was parked above for exact restore.
  #
  # Legacy subscription providers and the v1 plugin are removed during the
  # migration; unrelated providers and plugins remain untouched.
  local merged
  if [ -f "$config_file" ]; then
    merged="$(jq \
      --argjson block "$block" \
      '
      .provider = ((.provider // {}) | .weave = $block)
      | (.provider |= del(."weave-codex"))
      | (.provider |= del(."weave-claude"))
      | (if (.providers | type) == "object"
           then .providers |= del(.weave, ."weave-codex", ."weave-claude")
           else .
         end)
      | (if (.providers | type) == "object" and (.providers | length) == 0
           then del(.providers)
           else .
         end)
      | (if (.plugin | type) == "array"
           then .plugin |= map(select((tostring | test("(^|/)opencode-weave\\.ts$")) | not))
           else .
         end)
      | (if (.plugin | type) == "array" and (.plugin | length) == 0 then del(.plugin) else . end)
      | .model = "weave/auto"
      | (.["$schema"] //= "https://opencode.ai/config.json")
    ' "$config_file")"
  else
    merged="$(jq -n \
      --argjson block "$block" \
      '
      {
        "$schema": "https://opencode.ai/config.json",
        model: "weave/auto",
        provider: { weave: $block }
      }
    ')"
  fi

  # 0600 before the key lands: even at user scope, mode 644 would leak the key
  # to any local user on a shared box.
  [ ! -f "$config_file" ] || chmod 600 "$config_file"
  (umask 077 && printf '%s\n' "$merged" >"$config_file")

  for legacy_plugin_file in $legacy_plugin_files; do
    [ ! -f "$legacy_plugin_dir/$legacy_plugin_file" ] || rm -f "$legacy_plugin_dir/$legacy_plugin_file"
  done
  rmdir "$legacy_plugin_dir" 2>/dev/null || true
}

# write_pi_models_config merges a managed `weave` provider into pi's
# models.json (anthropic-compatible — the router speaks Anthropic Messages
# natively). The header set carries identity plus the main-loop routing knobs
# (quality bias); the @weave-os/router extension re-registers the provider
# per process to flip those knobs for subagents/compaction. apiKey is the
# router key as well as a header — pi treats apiKey as required to consider auth
# configured, but the router authenticates off X-Weave-Router-Key
# (authHeader:false keeps Authorization free for BYOK). Re-running rewrites
# `.providers.weave` in place; uninstall strips it. chmod 600 — holds the key.
#
# Usage: write_pi_models_config <models_file> <base_url> <api_key> [user_email] [user_name]
write_pi_models_config() {
  local config_file="$1"
  local block_url="$2"
  local block_key="$3"
  local block_email="${4:-}"
  local block_name="${5:-}"

  # Identity + the main-loop (quality) routing knobs. Built piecewise so an
  # empty email/name vanishes from the JSON entirely.
  local headers_json
  headers_json="$(jq -n \
    --arg key   "$block_key" \
    --arg email "$block_email" \
    --arg name  "$block_name" '
    {
      "X-Weave-Router-Key": $key,
      "X-App": "pi",
      "x-weave-routing-marker": "off",
      "x-weave-routing-alpha": "0.8",
      "x-weave-routing-speed-weight": "0.05",
      "x-weave-routing-output-cost-ratio": "0.5",
      "x-weave-routing-expected-output-tokens": "3000"
    }
    | (if $email != "" then . + {"X-Weave-User-Email": $email} else . end)
    | (if $name  != "" then . + {"X-Weave-User-Name":  $name } else . end)
  ')"

  # One "Weave Router" entry: the router picks the served model per request
  # from the organization's enabled models, so listing concrete models only
  # advertised choices pi never honored. Keep in sync with WEAVE_MODELS in
  # pi-router/src/config.ts, which replaces this list whenever the extension loads.
  #
  # baseUrl is the router ROOT (no /v1): pi's anthropic-messages provider uses
  # @anthropic-ai/sdk, which appends /v1/messages itself. Unlike the codex block
  # above (OpenAI-style, base ends in /v1), a /v1 suffix here would produce
  # /v1/v1/messages and 404.
  local block
  block="$(jq -n \
    --arg url "$block_url" \
    --arg key "$block_key" \
    --argjson headers "$headers_json" '
    {
      baseUrl: $url,
      api: "anthropic-messages",
      apiKey: $key,
      authHeader: false,
      headers: $headers,
      models: [
        { id: "auto", name: "Weave Router", reasoning: true, input: ["text","image"], contextWindow: 1000000, maxTokens: 64000 }
      ]
    }
  ')"

  # Overwrite provider.weave only; leave any other providers/models the user
  # added untouched.
  local merged
  if [ -f "$config_file" ]; then
    merged="$(jq --argjson block "$block" '.providers = ((.providers // {}) | .weave = $block)' "$config_file")"
  else
    merged="$(jq -n --argjson block "$block" '{ providers: { weave: $block } }')"
  fi
  printf '%s\n' "$merged" >"$config_file"
  # 0600: the headers + apiKey hold the router key.
  chmod 600 "$config_file"
}

# write_pi_settings_config makes `weave/auto` pi's default and loads the npm
# package named by $npm_package_name. defaultProvider is always set to "weave" —
# the installer's job is to route via Weave; uninstall reverts it. defaultModel
# is always "auto": it is the provider's only model, so any other value would
# make pi fall back to a different provider. The
# npm package source is appended to `packages` idempotently — pi auto-installs
# missing packages on startup — and every known prior Weave package id
# (`@workweave/pi-router`, `@workweave/router`, `@weave-os/router`) except the
# one being installed is dropped so a re-install or alias switch cannot leave
# two Weave extensions loaded. No secret lives here, so no chmod 600.
#
# Usage: write_pi_settings_config <settings_file>
write_pi_settings_config() {
  local settings_file="$1"
  local pkg="npm:$npm_package_name"
  local merged
  if [ -f "$settings_file" ]; then
    merged="$(jq --arg pkg "$pkg" '
      (.packages //= [])
      | (.packages -= (
          ["npm:@workweave/pi-router", "npm:@workweave/router", "npm:@weave-os/router"]
          - [$pkg]
        ))
      | (if (.packages | index($pkg)) then . else .packages += [$pkg] end)
      | .defaultProvider = "weave"
      | .defaultModel = "auto"
    ' "$settings_file")"
  else
    merged="$(jq -n --arg pkg "$pkg" '{
      defaultProvider: "weave",
      defaultModel: "auto",
      packages: [$pkg]
    }')"
  fi
  printf '%s\n' "$merged" >"$settings_file"
}

# Language-server installs for the pi extension's `lsp` tool (--lsp go,ts,...).
# The alias -> server -> toolchain matrix mirrors LSP_SERVERS in
# install/pi-router/src/lsp-servers.ts — keep the two in lockstep. Every
# failure is a warn-and-continue: a missing toolchain must not fail the router
# install, and the extension re-offers conversationally at session start.
install_lsp_servers() {
  local langs="$1" lang
  local seen=" "
  for lang in $(printf '%s' "$langs" | tr ',' ' '); do
    local id="" bin="" alt_bin="" toolchain="" fallback_dir="" gopath=""
    local cmd=""
    case "$(printf '%s' "$lang" | tr '[:upper:]' '[:lower:]')" in
      go|golang)
        id="go"; bin="gopls"; toolchain="go"
        # go install honors $GOBIN, else <first GOPATH element>/bin (default ~/go/bin).
        gopath="${GOPATH:-$HOME/go}"
        fallback_dir="${GOBIN:-${gopath%%:*}/bin}"
        cmd="go install golang.org/x/tools/gopls@latest"
        ;;
      ts|typescript|js|javascript)
        id="typescript"; bin="typescript-language-server"; toolchain="npm"
        cmd="npm i -g typescript-language-server typescript"
        ;;
      py|python)
        id="python"; bin="pyright-langserver"; alt_bin="basedpyright-langserver"; toolchain="npm"
        cmd="npm i -g pyright"
        ;;
      rs|rust)
        id="rust"; bin="rust-analyzer"; toolchain="rustup"
        # rustup honors $CARGO_HOME (default ~/.cargo).
        fallback_dir="${CARGO_HOME:-$HOME/.cargo}/bin"
        cmd="rustup component add rust-analyzer"
        ;;
      *)
        warn "--lsp: unknown language '$lang' (valid: go, typescript, python, rust). Skipping."
        continue
        ;;
    esac
    case "$seen" in *" $id "*) continue ;; esac
    seen="$seen$id "

    if command -v "$bin" >/dev/null 2>&1 \
      || { [ -n "$alt_bin" ] && command -v "$alt_bin" >/dev/null 2>&1; } \
      || { [ -n "$fallback_dir" ] && [ -x "$fallback_dir/$bin" ]; }; then
      ok "$id language server already installed ($bin)"
      continue
    fi
    if ! command -v "$toolchain" >/dev/null 2>&1; then
      warn "--lsp $id: needs '$toolchain' on PATH (install command: $cmd). Skipping — re-run after installing the $toolchain toolchain."
      continue
    fi
    # shellcheck disable=SC2086 # $cmd is a fixed argv from the case above, never user input.
    if spin "Installing $id language server" $cmd; then
      ok "$id language server installed ($cmd)"
      if [ -n "$fallback_dir" ] && ! command -v "$bin" >/dev/null 2>&1; then
        info "$bin landed in $fallback_dir (not on PATH). The pi lsp tool finds it there; other tools may need a PATH entry."
      fi
    else
      warn "--lsp $id: '$cmd' failed. Run it manually, or ask pi to enable $id LSP support later."
    fi
  done
}

# resolve_user_name mirrors resolve_user_email but for display name. Priority:
# WEAVE_USER_NAME env override → installed name → empty. git config user.name
# is never used without consent. We don't prompt for name independently: if email prompting yielded
# nothing, name almost certainly will too, and a second prompt is noise. Echoes
# the validated name on stdout.
resolve_user_name() {
  local candidate=""
  if [ -n "${WEAVE_USER_NAME:-}" ]; then
    candidate="$(normalize_name "$WEAVE_USER_NAME")"
    if [ -z "$candidate" ]; then
      warn "WEAVE_USER_NAME=\"$WEAVE_USER_NAME\" is not a usable name; ignoring."
    fi
  fi
  if [ -z "$candidate" ]; then
    candidate="$(normalize_name "$(read_installed_header X-Weave-User-Name)")"
  fi
  printf '%s' "$candidate"
}

# write_copilot_providers merges a managed `weave` provider and its `weave/auto`
# model into GitHub Copilot CLI's providers.json. Copilot lists providers.json
# models in /model next to the GitHub-hosted ones, so nothing replaces
# Copilot's own endpoint (unlike COPILOT_PROVIDER_BASE_URL, which switches the
# whole CLI into single-provider BYOK mode). Other providers and models are kept.
# The router authenticates off X-Weave-Router-Key, so no apiKey is set: Copilot
# would forward it as x-api-key / Authorization, which the router reads as BYOK.
# chmod 600 — the headers hold the key.
#
# Usage: write_copilot_providers <providers_file> <base_url> <api_key> [user_email] [user_name]
write_copilot_providers() {
  local config_file="$1" block_url="$2" block_key="$3" block_email="${4:-}" block_name="${5:-}"
  local provider model merged
  provider="$(jq -n \
    --arg url "$block_url" \
    --arg wire "$copilot_wire" \
    --arg key "$block_key" \
    --arg email "$block_email" \
    --arg name "$block_name" '
    {
      name: "weave",
      headers: (
        {"X-Weave-Router-Key": $key, "X-App": "copilot"}
        | (if $email != "" then . + {"X-Weave-User-Email": $email} else . end)
        | (if $name  != "" then . + {"X-Weave-User-Name":  $name } else . end)
      )
    }
    + (if $wire == "openai"
       then {type: "openai", baseUrl: ($url + "/v1"), wireApi: "responses"}
       else {type: "anthropic", baseUrl: $url} end)
  ')"
  # modelId names a well-known Copilot model so the CLI applies its tool-use
  # and prompting defaults; the router still picks the real model every turn.
  model="$(jq -n --arg wire "$copilot_wire" '
    {
      id: "auto",
      provider: "weave",
      name: "Weave Router",
      modelId: (if $wire == "openai" then "gpt-5.4" else "claude-sonnet-4" end),
      maxPromptTokens: 400000,
      maxOutputTokens: 32000
    }
  ')"
  if [ -f "$config_file" ]; then
    merged="$(jq --argjson provider "$provider" --argjson model "$model" '
      .providers = ([(.providers // [])[] | select(.name != "weave")] + [$provider])
      | .models = ([(.models // [])[] | select(.provider != "weave")] + [$model])
    ' "$config_file")"
  else
    merged="$(jq -n --argjson provider "$provider" --argjson model "$model" \
      '{providers: [$provider], models: [$model]}')"
  fi
  (umask 077 && printf '%s\n' "$merged" >"$config_file")
  chmod 600 "$config_file"
}

# set_copilot_default_model makes weave/auto Copilot's default model and parks
# whatever default was there before, so off/uninstall can put it back.
set_copilot_default_model() {
  local current="" direct="" merged
  if [ -f "$copilot_settings_file" ]; then
    current="$(jq -r '.model // empty' "$copilot_settings_file" 2>/dev/null || true)"
  fi
  if [ -f "$copilot_parked_file" ]; then
    direct="$(jq -r '.direct_model // empty' "$copilot_parked_file" 2>/dev/null || true)"
  fi
  case "$current" in ""|weave/*) ;; *) direct="$current" ;; esac
  jq -n --arg direct "$direct" '{direct_model: $direct, router_model: "weave/auto"}' >"$copilot_parked_file"
  chmod 600 "$copilot_parked_file"
  if [ -f "$copilot_settings_file" ]; then
    merged="$(jq '.model = "weave/auto"' "$copilot_settings_file")"
  else
    merged="$(jq -n '{model: "weave/auto"}')"
  fi
  printf '%s\n' "$merged" >"$copilot_settings_file"
}

# copilot_skill_names lists the router directives installed as Copilot skills.
# Copilot exposes ~/.copilot/skills/<name> as /<name>, so Codex's skill bodies
# are reused with the sigil and client names rewritten. Codex-only toggles and
# skills that depend on Codex session state are excluded.
copilot_skill_names() {
  weave_registry_skill_assets codex | grep -vxE 'disable-routing|router-session|router-help|list-models' || true
}

# install_copilot_skills installs each router directive as a Copilot skill.
install_copilot_skills() {
  local canonical candidate skill_src dst_dir dst_file emit_src scope_args body installed=""
  scope_args=""
  [ -n "$install_dir" ] && scope_args=" --dir $(printf '%q' "$install_dir")"
  while IFS= read -r canonical; do
    [ -n "$canonical" ] || continue
    skill_src=""
    for candidate in \
      "$script_dir/codex-skills/$canonical/SKILL.md" \
      "$script_dir/../codex-skills/$canonical/SKILL.md"
    do
      [ -f "$candidate" ] || continue
      skill_src="$candidate"
      break
    done
    [ -n "$skill_src" ] || continue
    grep -Fq "<!-- weave-router managed $canonical skill -->" "$skill_src" || continue
    dst_dir="$copilot_dir/skills/$canonical"
    dst_file="$dst_dir/SKILL.md"
    if [ -L "$copilot_dir/skills" ] || [ -L "$dst_dir" ] || [ -L "$dst_file" ] || [ -L "$dst_dir/scripts" ] || [ -L "$dst_dir/scripts/emit.sh" ]; then
      warn "Copilot skill path contains a symlink; leaving /$canonical untouched."
      continue
    fi
    if [ -e "$dst_file" ] && { [ ! -f "$dst_file" ] || ! grep -Fq "<!-- weave-router managed $canonical skill -->" "$dst_file"; }; then
      warn "A user-owned Copilot $canonical skill already exists at $dst_file; leaving it untouched."
      continue
    fi
    mkdir -p "$dst_dir"
    body="$(<"$skill_src")"
    body="${body//\{\{SCOPE\}\}/$scope_args}"
    # shellcheck disable=SC2016 # literal backticks and $ in the sed patterns
    printf '%s\n' "$body" | sed \
      -e 's/`\$\([a-z][a-z-]*\)/`\/\1/g' \
      -e 's/(or \$\([a-z][a-z-]*\))/(or \/\1)/g' \
      -e 's/--codex/--copilot/g' \
      -e 's/`codex` launch/`copilot` launch/g' \
      -e 's/Codex/Copilot CLI/g' >"$dst_file"
    emit_src="${skill_src%/SKILL.md}/scripts/emit.sh"
    if [ -f "$emit_src" ]; then
      mkdir -p "$dst_dir/scripts"
      cp "$emit_src" "$dst_dir/scripts/emit.sh"
      chmod +x "$dst_dir/scripts/emit.sh"
    fi
    installed="${installed:+$installed }/$canonical"
  done <<EOF
$(copilot_skill_names)
EOF
  if [ -n "$installed" ]; then
    ok "Copilot skills installed: $installed"
  else
    skip "Copilot skills not installed (no skill files next to this installer; use the npx installer for /force-model and friends)."
  fi
}

# ---------- uninstall delegation ----------
#
# `--uninstall` flips this script into a thin shim for uninstall.sh: the
# canonical uninstall logic lives in a sibling file, and we want both
# direct invocations (`./install.sh --uninstall`) and curl-piped ones
# (`curl ... | sh -s -- --uninstall`) to behave the same as
# `npx @weave-os/router --uninstall` (which bin.js routes to uninstall.sh on
# its own).
#
# Scan every arg, not just $1, so flag order doesn't matter; build a clean
# list with --uninstall stripped and exec uninstall.sh with the remainder.
#
# Resolution order for the uninstall script:
#   1. Sibling file next to install.sh on disk (npm tarball / git checkout).
#   2. WEAVE_UNINSTALL_URL override (self-hosters who fork).
#   3. Default (curl|sh path): uninstall.sh from the newest signed release
#      tag, found the same way as the statusline self-refresh (the
#      WEAVE_RELEASE_TAG line of cc-statusline.sh on main), never from main.
# A fetched body runs only after the MANIFEST beside it verifies under the
# embedded key and its SHA-256 matches the install/uninstall.sh row. Any
# failure exits without running anything and points at the bundled
# uninstaller (`npx @weave-os/router --uninstall`). WEAVE_STATUSLINE_TRUST_UNSIGNED=1
# skips verification only for a WEAVE_UNINSTALL_URL on another host.
#
# Fetched-code surfaces. Every path under install/ that downloads bytes and
# runs them, or writes them where a later run executes them, is listed here and
# carries a matching "Fetched-code surface N" comment at its fetch site:
#   1. cc-statusline.sh weave_self_refresh: replaces the statusline script
#      (also reached off-schedule through weave_refresh_on_price_miss).
#   2. cc-statusline.sh weave_sync_commands: rewrites .claude/commands/*.md.
#   3. codex-status.sh weave_self_refresh: replaces the Codex lifecycle hook.
#   4. The fetched uninstaller below: `exec bash -c` on the downloaded body.
# Each verifies its download against the signed MANIFEST before using it.
# This file embeds 1-3 verbatim in its heredocs. uninstall.sh downloads no
# code; its BASH_EXECUTION_STRING re-run reuses the body fetched by 4. npm's
# bin.js runs only the scripts bundled beside it. Every other download is data
# parsed by jq, or the jq binary pinned by SHA-256 in ensure_jq. A new path
# that runs downloaded bytes belongs on this list and must verify them first.
for arg in "$@"; do
  if [ "$arg" = "--uninstall" ]; then
    cleaned_args=()
    for a in "$@"; do
      [ "$a" = "--uninstall" ] || cleaned_args+=("$a")
    done

    script_path="${BASH_SOURCE[0]:-$0}"
    if [ -f "$script_path" ]; then
      sibling_dir="$(cd "$(dirname "$script_path")" 2>/dev/null && pwd)"
      if [ -n "$sibling_dir" ] && [ -f "$sibling_dir/uninstall.sh" ]; then
        exec bash "$sibling_dir/uninstall.sh" "${cleaned_args[@]+"${cleaned_args[@]}"}"
      fi
    fi

    # Fetched-code surface 4: the downloaded body runs only after the MANIFEST
    # beside it verifies under the embedded key and the body's SHA-256 matches
    # its install/uninstall.sh row; the `#!` prefix check stays as a belt.
    require_cmd curl "https://curl.se"
    uninstall_fallback="Run \`npx @weave-os/router --uninstall\` instead; it uses the uninstaller bundled with the package."
    uninstall_repo_url="https://raw.githubusercontent.com/weave-os/router"
    if ! uninstall_tmp="$(mktemp -d "${TMPDIR:-/tmp}/weave-uninstall.XXXXXX")"; then
      err "Could not create a temporary directory for the uninstaller."
      exit 1
    fi
    uninstall_unsigned=0
    if [ -n "${WEAVE_UNINSTALL_URL:-}" ]; then
      url="$WEAVE_UNINSTALL_URL"
      weave_trust_unsigned "$url" && uninstall_unsigned=1
    else
      release_tag=""
      if curl -fsSL --max-time 30 "$uninstall_repo_url/main/install/cc-statusline.sh" \
           -o "$uninstall_tmp/channel" 2>/dev/null; then
        release_tag="$(sed -n 's/^WEAVE_RELEASE_TAG="\(router-v[0-9.]*\)"$/\1/p' "$uninstall_tmp/channel" | head -n 1)"
      fi
      if ! [[ "$release_tag" =~ ^router-v[0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9}$ ]]; then
        rm -rf "$uninstall_tmp"
        err "Could not determine the current signed release from $uninstall_repo_url."
        err "$uninstall_fallback"
        exit 1
      fi
      url="$uninstall_repo_url/$release_tag/install/uninstall.sh"
    fi
    # The body is read back into memory and the temp dir removed before
    # `exec bash -c`: `exec` replaces this process, so anything left on disk
    # would outlive the EXIT trap and leak indefinitely.
    if ! curl -fsSL --max-time 30 "$url" -o "$uninstall_tmp/uninstall.sh" 2>/dev/null; then
      rm -rf "$uninstall_tmp"
      err "Failed to fetch uninstall.sh from $url."
      exit 1
    fi
    if [ "$uninstall_unsigned" = "1" ]; then
      printf '%s\n' "$WEAVE_TRUST_UNSIGNED_WARNING" >&2
    elif ! curl -fsSL --max-time 30 "${url%/*}/MANIFEST" -o "$uninstall_tmp/MANIFEST" 2>/dev/null \
         || ! curl -fsSL --max-time 30 "${url%/*}/MANIFEST.sig.b64" -o "$uninstall_tmp/MANIFEST.sig.b64" 2>/dev/null \
         || ! weave_verify_manifest "$uninstall_tmp/MANIFEST" "$uninstall_tmp/MANIFEST.sig.b64" "$WEAVE_RELEASE_PUBKEY_PEM" \
         || ! weave_verify_file "$uninstall_tmp/MANIFEST" "install/uninstall.sh" "$uninstall_tmp/uninstall.sh"; then
      rm -rf "$uninstall_tmp"
      err "Refusing to run uninstall.sh from $url: it does not match a release manifest signed with the embedded key."
      err "$uninstall_fallback"
      exit 1
    fi
    uninstall_body="$(cat "$uninstall_tmp/uninstall.sh")" || uninstall_body=""
    rm -rf "$uninstall_tmp"
    if [ -z "$uninstall_body" ] || [ "${uninstall_body:0:2}" != "#!" ]; then
      err "Fetched content from $url doesn't look like a bash script."
      exit 1
    fi
    exec bash -c "$uninstall_body" weave-uninstall "${cleaned_args[@]+"${cleaned_args[@]}"}"
  fi
done

# ---------- arg parsing ----------

while [ $# -gt 0 ]; do
  case "$1" in
    --scope)
      scope="${2:-}"; shift 2
      [ "$scope" = "user" ] || [ "$scope" = "project" ] || { err "--scope must be 'user' or 'project'."; exit 2; }
      scope_explicit="true"
      ;;
    --context-window)
      context_window="${2:-}"
      [ "$context_window" = "1m" ] || { err "--context-window requires '1m'."; exit 2; }
      shift 2
      ;;
    --base-url)
      base_url="${2:-}"; shift 2
      [ -n "$base_url" ] || { err "--base-url requires a value."; exit 2; }
      base_url_explicit="true"
      ;;
    --email)
      email="${2:-}"; shift 2
      [ -n "$email" ] || { err "--email requires a value."; exit 2; }
      email_explicit="true"
      ;;
    --return-url)
      return_url="${2:-}"; shift 2
      [ -n "$return_url" ] || { err "--return-url requires a value."; exit 2; }
      case "$return_url" in
        http://*|https://*) ;;
        *) err "--return-url must be an http:// or https:// URL."; exit 2 ;;
      esac
      ;;
    --local)
      # Shorthand for local dev: localhost:8080 (matches `wv mr` / `make dev` default PORT).
      base_url="http://localhost:8080"
      base_url_explicit="true"
      shift
      ;;
    --non-interactive)
      non_interactive="true"; shift
      ;;
    --quiet)
      quiet="true"; shift
      ;;
    --no-attribution)
      attribution="false"; shift
      ;;
    --rotate-key)
      rotate_key="true"; shift
      ;;
    --dir)
      install_dir="${2:-}"; shift 2
      [ -n "$install_dir" ] || { err "--dir requires a path."; exit 2; }
      ;;
    --codex)
      target="codex"; target_explicit="true"; shift
      setup_codex="true"
      ;;
    --opencode)
      target="opencode"; target_explicit="true"; shift
      ;;
    --pi)
      target="pi"; target_explicit="true"; shift
      ;;
    --copilot)
      target="copilot"; target_explicit="true"; shift
      ;;
    --antigravity)
      target="antigravity"; target_explicit="true"; shift
      ;;
    --wire)
      copilot_wire="${2:-}"; shift 2
      [ "$copilot_wire" = "anthropic" ] || [ "$copilot_wire" = "openai" ] || { err "--wire must be 'anthropic' or 'openai'."; exit 2; }
      copilot_wire_explicit="true"
      ;;
    --lsp)
      lsp_langs="${2:-}"; shift 2
      [ -n "$lsp_langs" ] || { err "--lsp requires a comma-separated language list (go,typescript,python,rust)."; exit 2; }
      ;;
    --claude-desktop)
      target="claude-desktop"; target_explicit="true"; shift
      ;;
    --claude)
      # No-op selector for symmetry with --codex / --opencode. Useful in
      # pipelines that want to skip the interactive picker without depending
      # on the default.
      target="claude"; target_explicit="true"; shift
      setup_claude="true"
      ;;
    beta|--beta)
      # `beta on|off|status`: the action word is collected by the catch-all
      # arm below, like a `models` sub-verb.
      mode="beta"; shift
      ;;
    off|--off|on|--on|status|--status)
      # Toggle/report verbs. Bare (off) or dashed (--off) both accepted; the
      # npm wrapper forwards argv verbatim so either form reaches us. After
      # `beta`, either form is that command's action instead.
      if [ "$mode" = "beta" ]; then
        models_args="${models_args}${models_args:+$'\n'}${1#--}"; shift
      else
        mode="${1#--}"; shift
      fi
      ;;
    update|--update)
      # Non-interactive refresh of an existing install. Takes the same target
      # and scope flags as install; resolves the key from env or disk only.
      mode="update"; shift
      ;;
    setup|--setup)
      mode="setup"; shift
      ;;
    disable-routing|--disable-routing)
      # Convenience alias for the Codex-specific off toggle. Unlike generic
      # `off`, it deliberately resolves the target after all flags are parsed,
      # so `disable-routing --claude` cannot silently change Claude settings.
      mode="off"; disable_routing_alias="true"; shift
      ;;
    models|--models)
      # Model selection. Sub-verb and operand collection happens in the
      # catch-all arm below (guarded on mode="models"), not here — that lets
      # `--claude`/`--json`/etc. appear before, after, or between operands
      # instead of only after every operand has been consumed.
      mode="models"; shift
      ;;
    accounts|--accounts)
      mode="accounts"; shift
      ;;
    login|--login)
      mode="login"; shift
      ;;
    --json)
      models_json="true"; shift
      ;;
    -h|--help)
      usage 0
      ;;
    *)
      # In `models` mode, a bare (non-dashed) word is a sub-verb or operand —
      # collect it and keep parsing, so a flag can appear before, after, or
      # between them (`models --claude enable x` and `models enable x --claude`
      # both work). A dashed token nothing above matched is still an error,
      # models mode or not.
      if { [ "$mode" = "models" ] || [ "$mode" = "accounts" ] || [ "$mode" = "login" ] || [ "$mode" = "beta" ]; } && [ "${1#-}" = "$1" ]; then
        models_args="${models_args}${models_args:+$'\n'}$1"; shift
      else
        err "Unknown flag: $1."; usage 2
      fi
      ;;
  esac
done

if [ -n "$context_window" ]; then
  if [ "$target" != "claude" ] || { [ "$mode" != "install" ] && [ "$mode" != "update" ]; }; then
    err "--context-window is supported only for Claude Code install/update."
    exit 2
  fi
  target_explicit="true"
fi

if [ "$mode" = "setup" ]; then
  if [ "$setup_claude" != "true" ] && [ "$setup_codex" != "true" ]; then
    setup_claude="true"
    setup_codex="true"
  fi
  # Keep the array non-empty for Bash 3.2 under set -u. Passing the default
  # scope explicitly is behaviorally equivalent and lets first-time setup
  # remain interactive unless the caller requested otherwise.
  setup_args=(--scope "$scope")
  [ "$non_interactive" = "true" ] && setup_args+=(--non-interactive)
  [ "$base_url_explicit" = "true" ] && setup_args+=(--base-url "$base_url")
  [ "$email_explicit" = "true" ] && setup_args+=(--email "$email")
  if [ -n "$return_url" ] && [ "$setup_claude" = "true" ] && [ "$setup_codex" = "true" ]; then
    err "--return-url with setup requires a single target: use setup --claude or setup --codex."
    exit 2
  fi
  [ -n "$return_url" ] && setup_args+=(--return-url "$return_url")
  [ -n "$install_dir" ] && setup_args+=(--dir "$install_dir")
  [ "$quiet" = "true" ] && setup_args+=(--quiet)
  [ "$attribution" = "false" ] && setup_args+=(--no-attribution)
  [ "$rotate_key" = "true" ] && setup_args+=(--rotate-key)
  # With both clients, the Claude run leaves its key and identity in a private
  # handoff file so the Codex run doesn't ask again. The key travels by file
  # and environment, never argv.
  setup_handoff=""
  setup_status=0
  shared_key=""
  shared_email=""
  identity_resolved=""
  if [ "$setup_claude" = "true" ] && [ "$setup_codex" = "true" ]; then
    setup_handoff="$(mktemp -t weave-setup.XXXXXX)"
    chmod 600 "$setup_handoff"
  fi
  if [ "$setup_claude" = "true" ]; then
    WEAVE_SETUP_HANDOFF_FILE="$setup_handoff" bash "$0" "${setup_args[@]}" --claude \
      || setup_status=$?
    if [ "$setup_status" -ne 0 ] && [ "$setup_status" -ne "$EXIT_KEY_REJECTED" ]; then
      [ -z "$setup_handoff" ] || rm -f "$setup_handoff"
      exit "$setup_status"
    fi
  fi
  if [ -n "$setup_handoff" ]; then
    if [ -s "$setup_handoff" ]; then
      identity_resolved="1"
      { IFS= read -r shared_key || true; IFS= read -r shared_email || true; } <"$setup_handoff"
    fi
    rm -f "$setup_handoff"
  fi
  if [ "$setup_codex" = "true" ]; then
    WEAVE_SETUP_SHARED_KEY="$shared_key" WEAVE_SETUP_SHARED_EMAIL="$shared_email" \
      WEAVE_SETUP_IDENTITY_RESOLVED="$identity_resolved" \
      bash "$0" "${setup_args[@]}" --codex || exit $?
  fi
  exit "$setup_status"
fi

if [ -n "$return_url" ] && [ "$mode" != "install" ]; then
  err "--return-url is supported only for install (or setup with one explicit target)."
  exit 2
fi
# The Windows PowerShell command passes the URL by env: npx.cmd re-parses
# arguments through cmd.exe, which splits a URL at '&'.
if [ -z "$return_url" ] && [ "$mode" = "install" ] && [ -n "${WEAVE_ROUTER_RETURN_URL:-}" ]; then
  return_url="$WEAVE_ROUTER_RETURN_URL"
  case "$return_url" in
    http://*|https://*) ;;
    *) err "WEAVE_ROUTER_RETURN_URL must be an http:// or https:// URL."; exit 2 ;;
  esac
fi

# --lsp is a pi-extension feature, so it implies the pi target; combining it
# with another explicit target is a contradiction, not a preference.
if [ -n "$lsp_langs" ]; then
  if [ "$target_explicit" = "true" ] && [ "$target" != "pi" ]; then
    err "--lsp only applies to the pi target (the lsp tool ships in the pi extension). Drop --lsp or use --pi."
    exit 2
  fi
  target="pi"; target_explicit="true"
fi

if [ "$disable_routing_alias" = "true" ]; then
  if [ "$target_explicit" = "true" ] && [ "$target" != "codex" ]; then
    err "disable-routing only applies to Codex; omit the client flag or use --codex."
    exit 2
  fi
  target="codex"
  target_explicit="true"
fi

# Account management is router-scoped. A provider operand chooses the most
# natural installed config to read; otherwise prefer Claude and fall back to
# Codex below. No explicit client selector is required for this UX.
if [ "$mode" = "login" ]; then
  login_provider="$(printf '%s' "$models_args" | head -n 1)"
  case "$login_provider" in
    claude|codex) target="$login_provider"; target_explicit="true" ;;
  esac
elif [ "$mode" = "accounts" ] || [ "$mode" = "status" ]; then
  target_explicit="true"
elif [ "$mode" = "beta" ]; then
  # The persistent switch rewrites Claude Code's base URL. Codex selects beta
  # per run with its own profile, so there is nothing to switch there.
  if [ "$target_explicit" = "true" ] && [ "$target" != "claude" ]; then
    err "'beta on|off' switches Claude Code only. For Codex, run: codex --profile weave-beta"
    exit 2
  fi
  target="claude"
  target_explicit="true"
  case "$models_args" in
    on|off|status) beta_action="$models_args" ;;
    *) err "Usage: npx $npm_package_name beta on|off|status"; exit 2 ;;
  esac
  if [ "$scope" = "project" ]; then
    err "'beta on|off' changes your own Claude Code settings; drop --scope project."
    exit 2
  fi
elif [ "$mode" = "models" ] && [ "$target_explicit" != "true" ]; then
  # Model selection belongs to the installation, not the client, so any
  # installed client's endpoint and key will do: Claude Code, then Codex.
  models_auto_target="true"
  target_explicit="true"
fi

# Toggle verbs only flip config install.sh already wrote: no key, no identity,
# no prompts. Require an explicit client so we never guess which config to
# touch, and suppress every interactive prompt downstream. `models` edits no
# local config, but it still reads the endpoint and key out of one install, so
# it needs the same explicit choice.
if [ "$mode" != "install" ] && [ "$mode" != "update" ]; then
  [ "$mode" = "login" ] || non_interactive="true"
  if [ "$target_explicit" != "true" ]; then
    if [ "$mode" = "models" ]; then
      err "'models' requires an explicit client: --claude or --codex."
    else
      err "'$mode' requires an explicit client: --claude, --codex, --opencode, or --copilot."
    fi
    exit 2
  fi
fi

# `models` needs to resolve one install's endpoint + key. Claude Code and Codex
# both expose readers for that (resolve_installed_endpoint / read_installed_key);
# opencode and pi do not have the endpoint-trust story worked out yet, so they
# still fail fast here rather than falling through to the toggle dispatch, which
# would flip config nobody asked to change.
if [ "$mode" = "models" ] && [ "$target" != "claude" ] && [ "$target" != "codex" ]; then
  err "'models' supports --claude and --codex only (it resolves the router endpoint from that client's config)."
  exit 2
fi

# --json prints the API payload verbatim, so nothing else may reach stdout.
if [ "$models_json" = "true" ]; then
  if [ "$mode" != "models" ]; then
    err "--json only applies to 'models'."
    exit 2
  fi
  quiet="true"
fi

# `update` is an install that never prompts: it refreshes the managed config
# and assets using the key already on disk (or in the environment). Suppressing
# prompts here also settles the target/scope pickers below on their defaults,
# which is what a cron/script caller wants.
if [ "$mode" = "update" ]; then
  non_interactive="true"
  if [ "$rotate_key" = "true" ]; then
    err "--rotate-key needs a prompt, which 'update' never issues. Re-run the installer without 'update'."
    exit 2
  fi
fi

# Toggle verbs (off/on/status) aren't implemented for pi — its config is a
# structural models.json/settings.json merge, reversed by the uninstaller
# rather than a single env/key line we can park and restore. `update` is not a
# toggle: it rewrites that same structural config in place, exactly as install
# does, so it belongs with install here.
if [ "$mode" != "install" ] && [ "$mode" != "update" ] && [ "$target" = "pi" ]; then
  err "Toggle verbs (off/on/status) aren't supported for --pi. Use 'npx $npm_package_name --uninstall --pi' to remove, or re-run the installer to refresh."
  exit 2
fi
# Antigravity is routed by a launcher that only exists on PATH, so there is no
# config to park, and the launcher is per-user.
if [ "$target" = "antigravity" ] && [ "$mode" != "install" ] && [ "$mode" != "update" ]; then
  err "Toggle verbs (off/on/status) aren't supported for --antigravity. Run the Antigravity CLI's own 'agy' binary to go direct, or 'npx $npm_package_name --uninstall --antigravity' to remove."
  exit 2
fi
if [ "$target" = "antigravity" ] && [ "$scope" = "project" ]; then
  err "--antigravity installs in user scope only. Drop --scope project, or use --dir for a throwaway install."
  exit 2
fi

if [ "$copilot_wire_explicit" = "true" ] && [ "$target" != "copilot" ]; then
  err "--wire only applies to --copilot."
  exit 2
fi
# Copilot CLI reads providers.json from the user's COPILOT_HOME only, and the
# file holds the router key in plain text, so there is no project scope.
if [ "$target" = "copilot" ] && [ "$scope" = "project" ]; then
  err "--copilot installs in user scope only (Copilot CLI has no project-level providers.json). Drop --scope project, or use --dir for a throwaway COPILOT_HOME."
  exit 2
fi
# Claude Desktop is configured through a local proxy service, not a settings
# file, so there is nothing to toggle or scope per repo.
if [ "$target" = "claude-desktop" ] && [ "$mode" != "install" ] && [ "$mode" != "update" ]; then
  err "Toggle verbs (off/on/status) aren't supported for --claude-desktop. Run 'npx $npm_package_name --uninstall --claude-desktop' to go direct."
  exit 2
fi
if [ "$target" = "claude-desktop" ] && [ "$scope" = "project" ]; then
  err "--claude-desktop installs in user scope only. Drop --scope project."
  exit 2
fi

if [ -z "$base_url" ]; then
  base_url="$DEFAULT_BASE_URL"
fi
# trim trailing slash for cleanliness
base_url="${base_url%/}"

# ---------- interactive target prompt ----------

# If neither --claude nor --codex was passed and we have a controlling
# terminal, ask which tool to install for. Non-interactive runs (CI,
# `curl | sh --non-interactive`) silently use the "claude" default — same
# behavior the script had before --codex existed, so existing pipelines
# don't change semantics. We prompt BEFORE print_banner so the banner's
# target label (Claude Code installer / Codex installer) reflects the choice.
if [ "$target_explicit" = "false" ] && [ "$non_interactive" = "false" ] && [ -r /dev/tty ]; then
  printf "%sInstall target:%s\n" "$C_BOLD" "$C_RESET"
  printf "  %s1)%s Claude Code  %s— patches ~/.claude/settings.json (or <repo>/.claude/)%s\n" "$C_BRAND" "$C_RESET" "$C_DIM" "$C_RESET"
  printf "  %s2)%s Codex        %s— patches ~/.codex/config.toml (or <repo>/.codex/)%s\n" "$C_BRAND" "$C_RESET" "$C_DIM" "$C_RESET"
  printf "  %s3)%s opencode     %s— patches ~/.config/opencode/opencode.json (or <repo>/opencode.json)%s\n" "$C_BRAND" "$C_RESET" "$C_DIM" "$C_RESET"
  printf "  %s4)%s pi           %s— patches ~/.pi/agent/models.json + settings.json (or <repo>/.pi/)%s\n" "$C_BRAND" "$C_RESET" "$C_DIM" "$C_RESET"
  printf "  %s5)%s Copilot CLI  %s— adds weave/auto to ~/.copilot/providers.json (/model picker)%s\n" "$C_BRAND" "$C_RESET" "$C_DIM" "$C_RESET"
  printf "Choose %s[1/2/3/4/5]%s (default %s1%s): " "$C_BOLD" "$C_RESET" "$C_BOLD" "$C_RESET"
  read -r target_choice </dev/tty || target_choice=""
  case "${target_choice:-1}" in
    1|""|claude|c|C)  target="claude" ;;
    2|codex|x|X)      target="codex" ;;
    3|opencode|o|O)   target="opencode" ;;
    4|pi|p|P)         target="pi" ;;
    5|copilot|g|G)    target="copilot" ;;
    *) err "Invalid choice: $target_choice."; exit 2 ;;
  esac
fi

# Banner runs before the interactive scope prompt so the very first thing
# users see when `make full-setup` hands off to install.sh is the wordmark,
# not a bare "Install scope:" line. Target prompt above already finalized
# $target, so the banner's per-target label reflects the user's choice.
# Toggle verbs stay terse — skip the banner so `status` prints one clean line.
if [ "$target" = "copilot" ] && [ "$scope" = "project" ]; then
  err "--copilot installs in user scope only (Copilot CLI has no project-level providers.json). Drop --scope project, or use --dir for a throwaway COPILOT_HOME."
  exit 2
fi

[ "$mode" = "install" ] && print_banner

# ---------- interactive scope prompt ----------

# If the user is installing and didn't pass --scope, ask which scope to write
# into. Account, status, and model commands only read an existing install, so
# they keep the user-scope default unless the caller explicitly selects a
# project scope. Non-interactive installs (CI, `curl | sh --non-interactive`)
# silently use the "user" default.
if [ "$mode" = "install" ] && [ -z "$install_dir" ] && [ "$scope_explicit" = "false" ] && [ "$non_interactive" = "false" ] && [ "$target" != "copilot" ] && [ "$target" != "claude-desktop" ] && [ "$target" != "antigravity" ] && [ -r /dev/tty ]; then
  # Per-target paths so the prompt text matches what actually gets written.
  case "$target" in
    codex)
      # This path is display text, not an expansion target.
      # shellcheck disable=SC2088
      scope_user_path="~/.codex/"
      scope_project_path="<repo>/.codex/"
      scope_cli_label="codex"
      ;;
    opencode)
      # Match the actual install path, which honors XDG_CONFIG_HOME. Showing a
      # hardcoded "~/.config/opencode/" here lied to users with a custom
      # $XDG_CONFIG_HOME — they'd see one path in the prompt and the installer
      # would write to another.
      if [ -n "${XDG_CONFIG_HOME:-}" ]; then
        scope_user_path="$XDG_CONFIG_HOME/opencode/"
      else
        # This path is display text, not an expansion target.
        # shellcheck disable=SC2088
        scope_user_path="~/.config/opencode/"
      fi
      scope_project_path="<repo>/opencode.json"
      scope_cli_label="opencode"
      ;;
    pi)
      # This path is display text, not an expansion target.
      # shellcheck disable=SC2088
      scope_user_path="~/.pi/agent/"
      scope_project_path="<repo>/.pi/"
      scope_cli_label="pi"
      ;;
    *)
      # This path is display text, not an expansion target.
      # shellcheck disable=SC2088
      scope_user_path="~/.claude/"
      scope_project_path="<repo>/.claude/"
      scope_cli_label="claude"
      ;;
  esac
  printf "%sInstall scope:%s\n" "$C_BOLD" "$C_RESET"
  printf "  %s1)%s user     %s— write to %s (applies everywhere you run %s)%s\n" "$C_BRAND" "$C_RESET" "$C_DIM" "$scope_user_path" "$scope_cli_label" "$C_RESET"
  printf "  %s2)%s project  %s— write to %s (applies only inside this repo)%s\n" "$C_BRAND" "$C_RESET" "$C_DIM" "$scope_project_path" "$C_RESET"
  printf "Choose %s[1/2]%s (default %s1%s): " "$C_BOLD" "$C_RESET" "$C_BOLD" "$C_RESET"
  read -r scope_choice </dev/tty || scope_choice=""
  case "${scope_choice:-1}" in
    1|""|user|u|U)    scope="user" ;;
    2|project|p|P)    scope="project" ;;
    *) err "Invalid choice: $scope_choice."; exit 2 ;;
  esac

  # For project scope, ask which directory rather than silently assuming CWD.
  # A user running this from a shell that happens to be in $HOME or some
  # unrelated repo would otherwise scribble .claude/ into the wrong place.
  if [ "$scope" = "project" ]; then
    default_project_dir="$(pwd)"
    printf "Project directory [default: %s]: " "$default_project_dir"
    read -r project_dir_choice </dev/tty || project_dir_choice=""
    project_dir="${project_dir_choice:-$default_project_dir}"
    # Expand a leading ~ since `read` doesn't.
    # The pattern intentionally matches a literal tilde.
    # shellcheck disable=SC2088
    case "$project_dir" in
      "~")    project_dir="$HOME" ;;
      "~/"*)  project_dir="$HOME/${project_dir#~/}" ;;
    esac
    if [ ! -d "$project_dir" ]; then
      err "Directory does not exist: $project_dir."
      exit 1
    fi
    project_dir="$(cd "$project_dir" && pwd)"
  fi
fi

# ---------- pre-flight ----------

# `models` skips this line: it prints its own header carrying the endpoint it
# resolved, which is the part a reader actually needs.
if [ "$mode" != "install" ] && [ "$mode" != "update" ] && [ "$mode" != "models" ]; then
  [ "$quiet" = "true" ] || info "mode=${C_BOLD}${mode}${C_RESET}  scope=${C_BOLD}${scope}${C_RESET}  target=${C_BOLD}${target}${C_RESET}"
fi

# Codex install only writes a TOML file (managed via awk) so jq isn't needed.
# Claude Code's settings.json and opencode's opencode.json patching both use
# jq to deep-merge / structurally rewrite JSON. Toggling those clients reads
# and rewrites the same JSON, so jq is required there too.
#
# `models` is the exception for Codex: it renders and edits the router's JSON
# payloads with jq regardless of which client's config supplied the endpoint,
# so require it there too rather than dying mid-render on `jq: command not
# found`. Installing Codex itself still needs no jq.
if [ "$target" = "claude" ] || [ "$target" = "opencode" ] || [ "$target" = "pi" ] || [ "$target" = "copilot" ] || [ "$target" = "claude-desktop" ] \
   || { [ "$mode" = "models" ] && [ "$target" = "codex" ]; }; then
  ensure_jq
fi
# curl is used by the install/update paths' health/validate probes and by every
# `models` call. The on/off toggles only ping the router best-effort after a
# real state change (see report_client_event) and skip it when curl is absent.
if [ "$mode" = "install" ] || [ "$mode" = "update" ] || [ "$mode" = "models" ]; then
  require_cmd curl  "macOS/Linux: usually preinstalled — check your package manager"
fi

# Every warning below says the client's config will be written anyway, which is
# true for install/update/toggles and false for the modes that only read that
# config: `models`, `accounts`, and `login` read it to find the router,
# `status` reads it to report on the install, and `beta status` only reports
# which channel is active (`beta on|off` rewrite the base URL, so they keep
# the warning). Whether the client itself is installed has no bearing on the
# read-only modes, so skip the check there entirely.
config_read_only="false"
case "$mode" in
  models|status|accounts|login) config_read_only="true" ;;
  beta) [ "$beta_action" = "status" ] && config_read_only="true" ;;
esac
if [ "$config_read_only" != "true" ]; then
case "$target" in
  claude)
    if ! command -v claude >/dev/null 2>&1; then
      warn "'claude' not found on PATH. Install Claude Code from https://claude.com/code, then re-run this script."
      warn "Continuing — settings.json will be written and will take effect once Claude Code is installed."
    fi
    ;;
  codex)
    if ! command -v codex >/dev/null 2>&1; then
      warn "'codex' not found on PATH. Install via 'npm install -g @openai/codex' (or brew install codex), then re-run this script."
      warn "Continuing — config.toml will be written and will take effect once Codex is installed."
    fi
    ;;
  opencode)
    if ! command -v opencode >/dev/null 2>&1; then
      warn "'opencode' not found on PATH. Install from https://opencode.ai (or 'npm install -g opencode-ai'), then re-run this script."
      warn "Continuing — opencode.json will be written and will take effect once opencode is installed."
    fi
    ;;
  pi)
    if ! command -v pi >/dev/null 2>&1; then
      warn "'pi' not found on PATH. Install with 'npm install -g @mariozechner/pi-coding-agent', then re-run this script."
      warn "Continuing — models.json/settings.json will be written and take effect once pi is installed."
    fi
    ;;
  claude-desktop)
    require_cmd node    "the proxy runs on Node.js 18+: https://nodejs.org"
    require_cmd openssl "macOS: preinstalled; Linux: install openssl from your package manager"
    ;;
  antigravity)
    if ! command -v agy >/dev/null 2>&1; then
      warn "'agy' not found on PATH. Install the Antigravity CLI from https://antigravity.google/download, then re-run this script."
      warn "Continuing — the launcher will be written and take effect once agy is installed."
    fi
    ;;
  copilot)
    if ! command -v copilot >/dev/null 2>&1; then
      warn "'copilot' not found on PATH. Install with 'npm install -g @github/copilot', then re-run this script."
      warn "Continuing — providers.json will be written and take effect once Copilot CLI is installed."
    fi
    ;;
esac
fi

if ! script_dir="$(cd "$(dirname "$0")" 2>/dev/null && pwd)"; then
  script_dir=""
fi

# ---------- directive registry (embedded) ----------
#
# install.sh is served standalone (WorkWeave serves it for `curl | sh`), so it
# cannot source install/registry.sh or read install/directives.tsv. Both are
# embedded here verbatim; install/tests/registry_test.sh asserts they never
# drift from the canonical files.
WEAVE_REGISTRY_DATA=$(cat <<'WEAVE_REGISTRY_EOF'
# Weave Router directive registry
# canonical|aliases|capability|claude|codex|opencode|pi|cursor|adapter
# aliases are comma-separated; client columns are yes/no. adapter is the native asset kind.
force-model|fm|prompt|yes|yes|yes|yes|manual|command,skill
force-parent||prompt|yes|yes|yes|yes|manual|command,skill
unforce-model|ufm|prompt|yes|yes|yes|yes|manual|command,skill
router-feedback|rf|prompt|yes|yes|yes|no|manual|command,skill
router-off||local-toggle|yes|yes|no|no|manual|command,skill
router-on||local-toggle|yes|yes|no|no|manual|command,skill
router-status||local-toggle|yes|yes|no|no|manual|command,skill
router-session||prompt|yes|yes|no|no|manual|command,skill
router-help||prompt|yes|yes|no|no|manual|command,skill
list-models||prompt|yes|yes|no|no|manual|command,skill
disable-routing||local-toggle|no|yes|no|no|manual|skill
WEAVE_REGISTRY_EOF
)

# >>> weave-router registry lib >>>
weave_registry_rows() {
  if [ -n "${WEAVE_REGISTRY_DATA:-}" ]; then
    printf '%s\n' "$WEAVE_REGISTRY_DATA" | awk -F '|' '!/^([[:space:]]*#|[[:space:]]*$)/ { print }'
    return 0
  fi
  local registry="${WEAVE_REGISTRY_FILE:-}"
  if [ -z "$registry" ]; then
    local dir
    dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" 2>/dev/null && pwd -P)" || return 1
    registry="$dir/directives.tsv"
  fi
  [ -f "$registry" ] || return 1
  awk -F '|' '!/^([[:space:]]*#|[[:space:]]*$)/ { print }' "$registry"
}

# weave_registry_names lists every canonical name and alias a client installs.
weave_registry_names() {
  local target="$1" canonical aliases capability claude codex opencode pi cursor adapter
  while IFS='|' read -r canonical aliases capability claude codex opencode pi cursor adapter; do
    case "$target" in
      claude) [ "$claude" = yes ] || continue ;; codex) [ "$codex" = yes ] || continue ;;
      opencode) [ "$opencode" = yes ] || continue ;; pi) [ "$pi" = yes ] || continue ;;
      cursor) [ "$cursor" = yes ] || continue ;;
    esac
    printf '%s\n' "$canonical"
    [ -n "$aliases" ] && printf '%s\n' "$aliases" | tr ',' '\n'
  done <<EOF
$(weave_registry_rows)
EOF
}

# weave_registry_skill_names lists the prompt directives a client exposes as a
# native skill. Local-config toggles are excluded: they mutate config this
# installer owns and are handled per target, not as a generic prompt.
weave_registry_skill_names() {
  local target="$1" canonical aliases capability claude codex opencode pi cursor adapter
  while IFS='|' read -r canonical aliases capability claude codex opencode pi cursor adapter; do
    [ "$capability" = prompt ] || continue
    case "$target" in
      claude) [ "$claude" = yes ] || continue ;; codex) [ "$codex" = yes ] || continue ;;
      opencode) [ "$opencode" = yes ] || continue ;; pi) [ "$pi" = yes ] || continue ;;
      cursor) [ "$cursor" = yes ] || continue ;;
    esac
    printf '%s\n' "$canonical"
    [ -n "$aliases" ] && printf '%s\n' "$aliases" | tr ',' '\n'
  done <<EOF
$(weave_registry_rows)
EOF
}

# weave_registry_skill_assets lists every directive a client ships as a skill
# file, including local-config toggles such as Codex's disable-routing. Install
# and uninstall use this for file management; weave_registry_skill_names is the
# narrower prompt-only set used when generating prompt adapters.
weave_registry_skill_assets() {
  local target="$1" canonical aliases capability claude codex opencode pi cursor adapter
  while IFS='|' read -r canonical aliases capability claude codex opencode pi cursor adapter; do
    case ",$adapter," in *,skill,*) ;; *) continue ;; esac
    case "$target" in
      claude) [ "$claude" = yes ] || continue ;; codex) [ "$codex" = yes ] || continue ;;
      opencode) [ "$opencode" = yes ] || continue ;; pi) [ "$pi" = yes ] || continue ;;
      cursor) [ "$cursor" = yes ] || continue ;;
    esac
    printf '%s\n' "$canonical"
    [ -n "$aliases" ] && printf '%s\n' "$aliases" | tr ',' '\n'
  done <<EOF
$(weave_registry_rows)
EOF
}

# weave_registry_canonical_for resolves a name or alias to its canonical
# directive, and fails when the name is not in the registry at all.
weave_registry_canonical_for() {
  local wanted="$1" canonical aliases capability claude codex opencode pi cursor adapter alias
  while IFS='|' read -r canonical aliases capability claude codex opencode pi cursor adapter; do
    [ "$wanted" = "$canonical" ] && { printf '%s' "$canonical"; return 0; }
    IFS=',' read -ra _aliases <<< "$aliases"
    for alias in ${_aliases[@]+"${_aliases[@]}"}; do
      [ "$wanted" = "$alias" ] && { printf '%s' "$canonical"; return 0; }
    done
  done <<EOF
$(weave_registry_rows)
EOF
  return 1
}
# <<< weave-router registry lib <<<

# Resolve the base directory. User scope always uses $HOME. Project scope uses
# --dir if given, otherwise the CWD's git root. --dir alone (no --scope) is a
# throwaway user-style install.
if [ -n "$install_dir" ]; then
  install_dir="$(cd "$install_dir" 2>/dev/null && pwd || echo "$install_dir")"
  settings_base="$install_dir"
else
  case "$scope" in
    user)
      settings_base="$HOME"
      ;;
    project)
      # If the interactive prompt collected a project directory, use it.
      # Otherwise fall back to the git root of CWD (the original behavior,
      # preserved for --scope project passed on the command line).
      if [ -n "${project_dir:-}" ]; then
        settings_base="$project_dir"
        if ! git_root="$(cd "$project_dir" && git rev-parse --show-toplevel 2>/dev/null)"; then
          git_root=""
        fi
      else
        if ! git_root="$(git rev-parse --show-toplevel 2>/dev/null)"; then
          err "--scope project must be run inside a git repo, or pass --dir <path>. cd into your project first, or use --dir."
          exit 1
        fi
        settings_base="$git_root"
      fi
      ;;
  esac
fi

if [ "$target" = "claude" ]; then
  statusline_install="true"
  statusline_source_file=""
  statusline_expected_command=""
  statusline_candidate_file=""
  case "$scope" in
    user)
      settings_dir="$settings_base/.claude"
      settings_file="$settings_dir/settings.json"
      local_settings_file=""
      statusline_dir="${settings_base}/.weave"
      statusline_file="$statusline_dir/cc-statusline.sh"
      statusline_path_for_settings="$statusline_file"
      ;;
    project)
      settings_dir="$settings_base/.claude"
      settings_file="$settings_dir/settings.json"
      local_settings_file="$settings_dir/settings.local.json"
      statusline_dir="$settings_base/.claude"
      statusline_file="$statusline_dir/cc-statusline.sh"
      # Portable relative path for real repos (teammates can clone anywhere).
      # Absolute path when --dir overrides (no meaningful $CLAUDE_PROJECT_DIR).
      if [ -z "$install_dir" ]; then
        statusline_path_for_settings="\${CLAUDE_PROJECT_DIR}/.claude/cc-statusline.sh"
      else
        statusline_path_for_settings="$statusline_file"
      fi
      ;;
  esac
  statusline_ownership_file="$statusline_file.weave-router"

  # Check the effective settings layer. A user-owned statusline blocks the
  # install; a router-owned one is refreshed so reinstall repairs its script.
  if [ "$scope" = "project" ] \
     && claude_statusline_configured "$local_settings_file"; then
    statusline_source_file="$local_settings_file"
    statusline_expected_command="$statusline_path_for_settings"
    statusline_candidate_file="$statusline_file"
  elif claude_statusline_configured "$settings_file"; then
    statusline_source_file="$settings_file"
    statusline_expected_command="$statusline_path_for_settings"
    statusline_candidate_file="$statusline_file"
  elif [ "$scope" = "project" ] \
       && claude_statusline_configured "$HOME/.claude/settings.json"; then
    statusline_source_file="$HOME/.claude/settings.json"
    statusline_expected_command="$HOME/.weave/cc-statusline.sh"
    statusline_candidate_file="$HOME/.weave/cc-statusline.sh"
  fi
  if [ -n "$statusline_source_file" ] \
     && ! claude_statusline_router_owned \
          "$statusline_source_file" "$statusline_expected_command" \
          "$statusline_candidate_file" "$statusline_candidate_file.weave-router"; then
    statusline_install="false"
    skip "Existing Claude Code statusline detected; leaving it unchanged."
  fi
  if [ "$statusline_install" = "true" ] \
     && [ -f "$statusline_candidate_file" ] \
     && [ ! -w "$statusline_candidate_file" ]; then
    chmod u+rw "$statusline_candidate_file"
  fi

  # Symlink containment: refuse if any target path is a symlink. User-scope
  # paths under $HOME are trusted; project-scope and --dir paths come from a
  # git repo or user-supplied directory that may be hostile, so we check those.
  if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
    refuse_if_symlink "$settings_dir"
    refuse_if_symlink "$settings_file"
    refuse_if_symlink "$local_settings_file"
    if [ "$statusline_install" = "true" ]; then
      refuse_if_symlink "$statusline_file"
      refuse_if_symlink "$statusline_ownership_file"
    fi
  fi

  mkdir -p "$settings_dir"
  if [ "$statusline_install" = "true" ]; then
    mkdir -p "$statusline_dir"
  fi
elif [ "$target" = "claude-desktop" ]; then
  desktop_shim_dir="$settings_base/.weave-router/desktop-shim"
  desktop_shim_config="$desktop_shim_dir/config.json"
  mkdir -p "$desktop_shim_dir"
  chmod 700 "$desktop_shim_dir"
elif [ "$target" = "codex" ]; then
  # Codex CLI reads config from ~/.codex/config.toml by default. For project
  # scope we write to <repo>/.codex/config.toml; the user invokes Codex with
  # `CODEX_HOME=<repo>/.codex codex` (or runs from the repo if Codex auto-
  # discovers). The router key is embedded in the file so it stays per-
  # teammate — .codex/config.toml goes in .gitignore in project scope.
  codex_dir="$settings_base/.codex"
  codex_config_file="$codex_dir/config.toml"
  if [ "$scope" = "user" ] && [ -z "$install_dir" ]; then
    codex_status_file="$settings_base/.weave/codex-status.sh"
    codex_directive_file="$settings_base/.weave/codex-directive.sh"
  else
    codex_status_file="$codex_dir/weave-status.sh"
    codex_directive_file="$codex_dir/weave-directive.sh"
  fi
  codex_status_disabled_marker="$(dirname "$codex_status_file")/.weave-router-disabled"

  if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
    refuse_if_symlink "$codex_dir"
    refuse_if_symlink "$codex_config_file"
    refuse_if_symlink "$codex_status_file"
    refuse_if_symlink "$codex_status_disabled_marker"
  fi

  mkdir -p "$codex_dir"
elif [ "$target" = "pi" ]; then
  # pi reads ~/.pi/agent/ by default, so a plain `pi` picks up a user-scope
  # install with no env var. models.json is global-only in pi (there is no
  # project-level models file), so for project/--dir scope we point
  # PI_CODING_AGENT_DIR at a repo-local .pi that holds the whole config
  # (models.json + settings.json + key) — the same shape as Codex's CODEX_HOME.
  # The router key is embedded, so .pi goes in .gitignore for project scope.
  case "$scope" in
    user)    pi_dir="$settings_base/.pi/agent" ;;
    project) pi_dir="$settings_base/.pi" ;;
  esac
  # --dir is a self-contained sandbox: flat .pi, launched via PI_CODING_AGENT_DIR.
  [ -n "$install_dir" ] && pi_dir="$install_dir/.pi"
  pi_models_file="$pi_dir/models.json"
  pi_settings_file="$pi_dir/settings.json"
  pi_key_file="$pi_dir/.weave_router_key"

  if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
    refuse_if_symlink "$pi_dir"
    refuse_if_symlink "$pi_models_file"
    refuse_if_symlink "$pi_settings_file"
    refuse_if_symlink "$pi_key_file"
  fi

  mkdir -p "$pi_dir"
elif [ "$target" = "antigravity" ]; then
  # agy reads its Gemini API key and base URL only from the environment, so a
  # launcher named agy sets them per session and passes modelProvider through
  # --settings, leaving ~/.gemini/antigravity-cli/settings.json untouched.
  antigravity_dir="$settings_base/.weave/antigravity"
  antigravity_key_file="$antigravity_dir/router_key"
  antigravity_settings_file="$antigravity_dir/settings.json"
  antigravity_launcher="$settings_base/.weave/bin/agy"
  antigravity_cmd_launcher="$settings_base/.weave/bin/agy.cmd"
  antigravity_app_launcher="$settings_base/.weave/bin/antigravity-app"
  refuse_if_symlink "$antigravity_app_launcher"
  refuse_if_symlink "$settings_base/.weave"
  refuse_if_symlink "$antigravity_dir"
  refuse_if_symlink "$antigravity_key_file"
  refuse_if_symlink "$antigravity_settings_file"
  refuse_if_symlink "$(dirname "$antigravity_launcher")"
  refuse_if_symlink "$antigravity_launcher"
  refuse_if_symlink "$antigravity_cmd_launcher"
  mkdir -p "$antigravity_dir" "$(dirname "$antigravity_launcher")"
elif [ "$target" = "copilot" ]; then
  # Copilot CLI reads $COPILOT_HOME (default ~/.copilot). --dir is a throwaway
  # COPILOT_HOME, launched with COPILOT_HOME=<dir>/.copilot.
  if [ -n "$install_dir" ]; then
    copilot_dir="$install_dir/.copilot"
  else
    copilot_dir="${COPILOT_HOME:-$settings_base/.copilot}"
  fi
  copilot_providers_file="$copilot_dir/providers.json"
  copilot_settings_file="$copilot_dir/settings.json"
  copilot_parked_file="$copilot_dir/.weave-parked.json"
  # providers.json holds the router key, so never write it through a link.
  refuse_if_symlink "$copilot_dir"
  refuse_if_symlink "$copilot_providers_file"
  refuse_if_symlink "$copilot_settings_file"
  refuse_if_symlink "$copilot_parked_file"
  mkdir -p "$copilot_dir"
else
  # opencode discovers config in this order: $XDG_CONFIG_HOME/opencode/opencode.json
  # (or ~/.config/opencode/opencode.json) for user scope, and opencode.json /
  # opencode.jsonc walked up from CWD for project scope. We standardize on
  # opencode.json at the repo root for project scope (the option teammates can
  # commit) and the XDG path for user scope. The router key is embedded so
  # opencode.json goes in .gitignore for project scope, same as Codex.
  case "$scope" in
    user)
      opencode_dir="${XDG_CONFIG_HOME:-$settings_base/.config}/opencode"
      ;;
    project)
      opencode_dir="$settings_base"
      ;;
  esac
  # --dir overrides both scopes: drop opencode.json straight into <dir>/ so
  # the sandbox is self-contained (mirrors how --dir behaves for Codex).
  if [ -n "$install_dir" ]; then
    opencode_dir="$install_dir"
  fi
  opencode_config_file="$opencode_dir/opencode.json"

  if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
    refuse_if_symlink "$opencode_dir"
    refuse_if_symlink "$opencode_config_file"
  fi

  mkdir -p "$opencode_dir"
fi

# ---------- beta channel (direct clients) ----------
#
# A direct client picks the beta channel per session by its base URL: Claude
# Code reads ANTHROPIC_BASE_URL once at launch, so one session never mixes
# channels. The installer offers three ways in, all pointing at the same beta
# host with the same router key:
#   claude-beta                  launcher: claude --settings <weave-beta.json>
#   beta on|off                  persistent switch of settings.json's base URL
#   codex --profile weave-beta   Codex profile written beside the stable one
# The router still admits a beta request only for an installation that has
# beta access, so writing these files grants nothing by itself.

WEAVE_BETA_SETTINGS_NAME="weave-beta.json"
WEAVE_BETA_LAUNCHER_NAME="claude-beta"
WEAVE_BETA_LAUNCHER_MARKER="# Weave Router beta launcher."
WEAVE_BETA_SWITCH_NAME=".weave-beta-switch.json"

# beta_base_url prints the beta host for the router this install targets, or
# nothing when there is none. A hosted install gets the hosted beta host;
# WEAVE_ROUTER_BETA_URL names one explicitly (a self-hosted router that runs a
# beta channel, or a moved hosted host).
beta_base_url() {
  local configured="${WEAVE_ROUTER_BETA_URL:-}"
  if [ -n "$configured" ]; then
    # Only https, or http on loopback: beta sessions send the router key there.
    router_url_safe "$configured" || return 0
    strip_trailing_slashes "$configured"
    return 0
  fi
  case "$(strip_trailing_slashes "$base_url")" in
    "$HOSTED_BASE_URL"|"$LEGACY_HOSTED_BASE_URL"|"$BETA_HOSTED_BASE_URL")
      printf '%s' "$BETA_HOSTED_BASE_URL" ;;
  esac
}

# beta_settings_owned is true when weave-beta.json holds only what
# write_claude_beta_settings writes; any other file at that path is the user's.
beta_settings_owned() {
  jq -e '(keys == ["env"]) and (.env | keys - ["ANTHROPIC_BASE_URL", "ANTHROPIC_CUSTOM_HEADERS",
          "ENABLE_TOOL_SEARCH", "CLAUDE_CODE_AUTO_MODE_SERVER", "WEAVE_ROUTER_BETA_URL"] | length == 0)' "$1" >/dev/null 2>&1
}

# saved_beta_override prints the beta endpoint an earlier install recorded in
# weave-beta.json, so `beta on|off` and `update` keep a self-hosted beta host
# without WEAVE_ROUTER_BETA_URL in the caller's shell. A --dir tree may be
# hostile, so only the copy under $HOME is trusted, and only when the installer
# wrote it for this installation's key: a file left from another router must
# not move this key to that router's beta host.
saved_beta_override() {
  local beta_file="$settings_dir/$WEAVE_BETA_SETTINGS_NAME"
  [ -z "$install_dir" ] && [ -f "$beta_file" ] && beta_settings_owned "$beta_file" || return 0
  [ "$(json_get "$beta_file" '.env.ANTHROPIC_CUSTOM_HEADERS')" = "$(json_get "$settings_file" '.env.ANTHROPIC_CUSTOM_HEADERS')" ] || return 0
  json_get "$beta_file" '.env.WEAVE_ROUTER_BETA_URL'
}

# printable_url drops control characters from a URL read out of a settings
# file before it reaches the terminal.
printable_url() { printf '%s' "$1" | tr -d '[:cntrl:]'; }

# router_url_safe is true for an https URL, or an http URL on loopback, made of
# a host, an optional port and an optional path. Credentials, a query, a
# fragment, whitespace and control characters all fail it.
WEAVE_SAFE_HTTPS_URL='^https://(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?)(:[0-9]{1,5})?(/[A-Za-z0-9._~%+!$&()*,;=:@/-]*)?$'
WEAVE_SAFE_LOOPBACK_URL='^http://(127\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}|localhost|\[::1\])(:[0-9]{1,5})?(/[A-Za-z0-9._~%+!$&()*,;=:@/-]*)?$'
router_url_safe() {
  [[ "$1" =~ $WEAVE_SAFE_HTTPS_URL ]] || [[ "$1" =~ $WEAVE_SAFE_LOOPBACK_URL ]]
}

# beta_stable_url_trusted is true when `beta off` may write the stable URL a
# switch sidecar recorded ($1) for the beta host settings.json is on ($2). The
# sidecar sits beside settings.json, so a tampered one must not move the router
# key to another host. A hosted beta host pairs only with the hosted stable
# origins. A self-hosted stable URL is taken only from the sidecar under $HOME,
# never from a --dir tree, and never names the hosted router.
beta_stable_url_trusted() {
  local stable="$1" current="$2" recorded_beta="$3"
  router_url_safe "$stable" || return 1
  [ "$stable" != "$current" ] || return 1
  case "$stable" in
    "$HOSTED_BASE_URL"|"$LEGACY_HOSTED_BASE_URL") return 0 ;;
    "$BETA_HOSTED_BASE_URL") return 1 ;;
  esac
  # A self-hosted stable URL is restored only for a self-hosted beta endpoint
  # that `beta on` recorded and settings.json still holds. A hosted install
  # never takes one, so a tampered sidecar cannot move its key off the hosted
  # router. A --dir tree is never trusted.
  [ -z "$install_dir" ] || return 1
  # Only a hosted install's beta host is a hosted origin, and a hosted install
  # never restores a self-hosted stable URL, so a sidecar cannot move its key.
  case "$recorded_beta" in
    "$HOSTED_BASE_URL"|"$LEGACY_HOSTED_BASE_URL"|"$BETA_HOSTED_BASE_URL") return 1 ;;
  esac
  case "$current" in
    "$HOSTED_BASE_URL"|"$LEGACY_HOSTED_BASE_URL"|"$BETA_HOSTED_BASE_URL") return 1 ;;
  esac
  [ -n "$recorded_beta" ] && [ "$recorded_beta" = "$current" ]
}

# restore_beta_statusline_override undoes the WEAVE_ROUTER_BETA_URL that
# `beta on` set in settings.json for a self-hosted beta host, putting back the
# value recorded in the switch sidecar ($1). A value changed since is left alone.
restore_beta_statusline_override() {
  local switch_file="$1" beta before merged
  [ "$(json_get "$switch_file" '.statusline_beta_url_set')" = "true" ] || return 0
  beta="$(json_get "$switch_file" '.beta_base_url')"
  [ -n "$beta" ] && [ "$(json_get "$settings_file" '.env.WEAVE_ROUTER_BETA_URL')" = "$beta" ] || return 0
  before="$(json_get "$switch_file" '.statusline_beta_url_before')"
  router_url_safe "$before" || before=""
  merged="$(jq --arg before "$before" '
    if $before == "" then .env |= del(.WEAVE_ROUTER_BETA_URL) else .env.WEAVE_ROUTER_BETA_URL = $before end' "$settings_file")"
  printf '%s\n' "$merged" >"$settings_file"
}

# write_claude_beta_settings writes weave-beta.json: the router-owned env from
# the stable settings with the base URL moved to the beta host. Claude Code
# layers a --settings file over the user's own settings, so everything else
# (status line, hooks, model) still comes from settings.json. Copying the full
# router env, key included, keeps claude-beta routed even while `off` has
# parked the stable config. Only user-scope installs (including a throwaway
# --dir) get it: a project install shares settings.json with the team.
write_claude_beta_settings() {
  local custom_headers="$1" saved_endpoint="${2:-}" beta_url beta_file launcher override="" tmp
  [ "$scope" = "user" ] || return 0
  # $2 is the endpoint saved_beta_override read before settings.json was
  # rewritten: a replacement key changes the headers it compares against.
  local WEAVE_ROUTER_BETA_URL="${WEAVE_ROUTER_BETA_URL:-$saved_endpoint}"
  beta_url="$(beta_base_url)"
  beta_file="$settings_dir/$WEAVE_BETA_SETTINGS_NAME"
  launcher="$settings_base/.weave/bin/$WEAVE_BETA_LAUNCHER_NAME"
  if [ -z "$beta_url" ]; then
    # This endpoint has no beta channel. Beta files left by an earlier install
    # would keep sending the key and every claude-beta prompt to the old host.
    if [ -f "$beta_file" ] && [ ! -L "$beta_file" ] && beta_settings_owned "$beta_file"; then
      rm -f "$beta_file"
      ok "Removed $beta_file (this router has no beta channel)"
    fi
    if [ -f "$launcher" ] && [ ! -L "$launcher" ] && grep -Fq "$WEAVE_BETA_LAUNCHER_MARKER" "$launcher" 2>/dev/null; then
      rm -f "$launcher"
    fi
    return 0
  fi
  refuse_if_symlink "$beta_file"
  if [ -f "$beta_file" ] && ! beta_settings_owned "$beta_file"; then
    warn "Leaving user-owned $beta_file untouched."
    return 0
  fi
  [ "$beta_url" = "$BETA_HOSTED_BASE_URL" ] || override="$beta_url"
  # mktemp creates the file 0600 under a name nothing could have planted.
  tmp="$(mktemp "$settings_dir/.weave-beta.XXXXXX")"
  jq -n --arg url "$beta_url" --arg header "$custom_headers" --arg override "$override" '{
    env: ({ ANTHROPIC_BASE_URL: $url, ANTHROPIC_CUSTOM_HEADERS: $header,
            ENABLE_TOOL_SEARCH: "true" }
          + (if $override == "" then {} else { WEAVE_ROUTER_BETA_URL: $override } end))
  }' >"$tmp"
  mv -f "$tmp" "$beta_file"
  ok "Beta settings written to $beta_file"
  install_claude_beta_launcher "$beta_file" "$launcher"
}

# install_claude_beta_launcher writes the claude-beta command. A file at that
# path without our marker is the user's and stays untouched.
WEAVE_ANTIGRAVITY_LAUNCHER_MARKER="# Weave Router Antigravity launcher."
WEAVE_ANTIGRAVITY_APP_MARKER="Weave Router Antigravity App launcher."
antigravity_app_launchd_label="ai.workweave.router-antigravity-app"

write_antigravity_key() {
  (umask 077 && printf '%s\n' "$1" >"$antigravity_key_file")
  chmod 600 "$antigravity_key_file"
}

# write_antigravity_launcher writes an agy wrapper that execs the next agy on
# PATH with the router endpoint and key. The key is read at launch, so a
# rotation only rewrites the key file.
write_antigravity_launcher() {
  local launcher="$1" key_file="$2" endpoint="$3" tmp
  case "$endpoint" in
    *"'"*) err "Router URL must not contain a single quote: $endpoint"; exit 2 ;;
  esac
  if [ -e "$launcher" ] && ! grep -Fq "$WEAVE_ANTIGRAVITY_LAUNCHER_MARKER" "$launcher" 2>/dev/null; then
    err "Refusing to overwrite user-owned $launcher."
    exit 1
  fi
  tmp="$(mktemp "$(dirname "$launcher")/.agy.XXXXXX")"
  {
    printf '#!/usr/bin/env bash\n'
    printf '%s\n' "$WEAVE_ANTIGRAVITY_LAUNCHER_MARKER"
    printf '%s\n' '# Runs the Antigravity CLI through the Weave Router.' \
      '# npx @weave-os/router --uninstall --antigravity removes it.'
    printf 'key_file=%q\n' "$key_file"
    printf "endpoint='%s'\n" "$endpoint"
    cat <<'LAUNCHER_EOF'
real_agy=""
IFS=: read -r -a path_dirs <<<"$PATH"
for dir in "${path_dirs[@]}"; do
  [ -x "$dir/agy" ] && [ ! "$dir/agy" -ef "$0" ] || continue
  grep -Fq "# Weave Router Antigravity launcher." "$dir/agy" 2>/dev/null && continue
  real_agy="$dir/agy"
  break
done
[ -n "$real_agy" ] || { echo "agy: the Antigravity CLI is not on PATH" >&2; exit 127; }
GEMINI_API_KEY="$(head -n 1 "$key_file")" GOOGLE_GEMINI_BASE_URL="$endpoint" \
  exec "$real_agy" --settings '{"modelProvider":"gemini"}' "$@"
LAUNCHER_EOF
  } >"$tmp"
  chmod 755 "$tmp"
  mv -f "$tmp" "$launcher"
  ok "Antigravity launcher installed at $launcher"
}

is_windows_bash() {
  case "$(uname -s)" in
    MINGW*|MSYS*|CYGWIN*) return 0 ;;
    *) return 1 ;;
  esac
}

is_managed_antigravity_settings() {
  local content
  [ -f "$1" ] || return 1
  content="$(tr -d ' \t\r\n' <"$1" 2>/dev/null)" || return 1
  [ "$content" = '{"modelProvider":"gemini"}' ]
}

# write_antigravity_cmd_launcher writes agy.cmd and a session settings file so
# PowerShell and CMD users can run agy through the router on Windows.
write_antigravity_cmd_launcher() {
  local launcher="$1" settings_file="$2" endpoint="$3" tmp settings_tmp
  if [ -e "$launcher" ] && ! grep -Fq "$WEAVE_ANTIGRAVITY_LAUNCHER_MARKER" "$launcher" 2>/dev/null; then
    err "Refusing to overwrite user-owned $launcher."
    exit 1
  fi
  if [ -e "$settings_file" ] && ! is_managed_antigravity_settings "$settings_file"; then
    err "Refusing to overwrite user-owned $settings_file."
    exit 1
  fi
  settings_tmp="$(mktemp "$(dirname "$settings_file")/.settings.json.XXXXXX")"
  printf '{"modelProvider":"gemini"}\n' >"$settings_tmp"
  chmod 600 "$settings_tmp"
  mv -f "$settings_tmp" "$settings_file"
  tmp="$(mktemp "$(dirname "$launcher")/.agy.cmd.XXXXXX")"
  # shellcheck disable=SC2016 # Batch backticks are literal in the generated .cmd file.
  printf '%s\r\n' \
    '@echo off' \
    "rem $WEAVE_ANTIGRAVITY_LAUNCHER_MARKER" \
    'rem Runs the Antigravity CLI through the Weave Router.' \
    'rem npx @weave-os/router --uninstall --antigravity removes it.' \
    'setlocal EnableExtensions DisableDelayedExpansion' \
    '' \
    'set "SELF_PATH=%~f0"' \
    'set "SELF_DIR=%~dp0"' \
    'for %%I in ("%~dp0..\antigravity") do set "ANTIGRAVITY_DIR=%%~fI"' \
    'set "KEY_FILE=%ANTIGRAVITY_DIR%\router_key"' \
    'set "SETTINGS_FILE=%ANTIGRAVITY_DIR%\settings.json"' \
    "set \"ENDPOINT=$endpoint\"" \
    'set "REAL_AGY="' \
    'set "REAL_EXT="' \
    '' \
    'set "WHERE_EXE=%SystemRoot%\System32\where.exe"' \
    'if not exist "%WHERE_EXE%" set "WHERE_EXE=where"' \
    'set "FINDSTR_EXE=%SystemRoot%\System32\findstr.exe"' \
    'if not exist "%FINDSTR_EXE%" set "FINDSTR_EXE=findstr"' \
    'for /f "usebackq delims=" %%I in (`"%WHERE_EXE%" $PATH:agy 2^>nul`) do call :check_candidate "%%~fI" "%%~dpI" "%%~xI"' \
    'if not defined REAL_AGY (' \
    '  echo agy: the Antigravity CLI is not on PATH 1>&2' \
    '  endlocal & exit /b 127' \
    ')' \
    '' \
    'set "GEMINI_API_KEY="' \
    'if exist "%KEY_FILE%" set /p "GEMINI_API_KEY="<"%KEY_FILE%"' \
    'set "GOOGLE_GEMINI_BASE_URL=%ENDPOINT%"' \
    'if /i "%REAL_EXT%"==".cmd" goto :run_batch' \
    'if /i "%REAL_EXT%"==".bat" goto :run_batch' \
    '"%REAL_AGY%" --settings "%SETTINGS_FILE%" %*' \
    'set "EXIT_CODE=%ERRORLEVEL%"' \
    'endlocal & exit /b %EXIT_CODE%' \
    '' \
    ':run_batch' \
    'call "%REAL_AGY%" --settings "%SETTINGS_FILE%" %*' \
    'set "EXIT_CODE=%ERRORLEVEL%"' \
    'endlocal & exit /b %EXIT_CODE%' \
    '' \
    ':check_candidate' \
    'if defined REAL_AGY goto :eof' \
    'if /i "%~1"=="%SELF_PATH%" goto :eof' \
    'if /i "%~2"=="%SELF_DIR%" goto :eof' \
    'if /i not "%~3"==".exe" (' \
    "  \"%FINDSTR_EXE%\" /c:\"$WEAVE_ANTIGRAVITY_LAUNCHER_MARKER\" \"%~1\" >nul 2>&1" \
    '  if not errorlevel 1 goto :eof' \
    ')' \
    'set "REAL_AGY=%~1"' \
    'set "REAL_EXT=%~3"' \
    'goto :eof' >"$tmp"
  chmod 755 "$tmp"
  mv -f "$tmp" "$launcher"
  ok "Windows Antigravity launcher installed at $launcher"
}

refuse_unowned_antigravity_app_file() {
  if [ -e "$1" ] && ! grep -Fq "$WEAVE_ANTIGRAVITY_APP_MARKER" "$1" 2>/dev/null; then
    err "Refusing to overwrite user-owned $1."
    exit 1
  fi
}

# write_antigravity_app_launcher writes antigravity-app, which points the
# Antigravity App at the router through CLOUD_CODE_URL, the App's only endpoint
# override. The App reads it from its environment, so on macOS a LaunchAgent
# runs the launcher with --env-only at login, and on Linux a desktop entry
# starts the App through it.
write_antigravity_app_launcher() {
  local launcher="$1" key_file="$2" endpoint="$3" tmp
  refuse_unowned_antigravity_app_file "$launcher"
  tmp="$(mktemp "$(dirname "$launcher")/.antigravity-app.XXXXXX")"
  {
    printf '#!/usr/bin/env bash\n'
    printf '# %s\n' "$WEAVE_ANTIGRAVITY_APP_MARKER"
    printf '%s\n' '# npx @weave-os/router --uninstall --antigravity removes it.'
    printf 'key_file=%q\n' "$key_file"
    printf "endpoint='%s'\n" "$endpoint"
    cat <<'LAUNCHER_EOF'
cloud_code_url="$endpoint/k/$(head -n 1 "$key_file")"
if [ "$(uname -s)" = "Darwin" ]; then
  launchctl setenv CLOUD_CODE_URL "$cloud_code_url"
  [ "${1:-}" = "--env-only" ] && exit 0
  exec open -a Antigravity "$@"
fi
for app in antigravity /usr/share/antigravity/antigravity /opt/Antigravity/antigravity; do
  app_path="$(command -v "$app" 2>/dev/null)" || continue
  CLOUD_CODE_URL="$cloud_code_url" exec "$app_path" "$@"
done
echo "antigravity-app: the Antigravity App is not installed" >&2
exit 127
LAUNCHER_EOF
  } >"$tmp"
  chmod 755 "$tmp"
  mv -f "$tmp" "$launcher"
}

# The launcher only routes agy once ~/.weave/bin precedes the Antigravity CLI's
# own bin directory, which its installer prepends in the shell rc, so the PATH
# line goes last in the rc files a new terminal of the user's shell reads.
antigravity_path_marker='# Weave Router: run agy through the router (npx @weave-os/router --uninstall --antigravity removes it)'
# shellcheck disable=SC2016
antigravity_path_export='export PATH="$HOME/.weave/bin:$PATH"'

antigravity_shell_rc_files() {
  local profile
  case "$(basename "${SHELL:-}")" in
    zsh) printf '%s\n' "${ZDOTDIR:-$HOME}/.zshrc" ;;
    bash)
      printf '%s\n' "$HOME/.bashrc"
      # Login shells read only the first of these that exists, and a stock
      # ~/.profile prepends ~/.local/bin again after sourcing ~/.bashrc.
      for profile in "$HOME/.bash_profile" "$HOME/.bash_login" "$HOME/.profile"; do
        [ -f "$profile" ] || continue
        printf '%s\n' "$profile"
        return 0
      done
      ;;
  esac
}

put_antigravity_launcher_first_on_path() {
  local rc rcs="" kept
  while IFS= read -r rc; do
    kept=""
    if [ -f "$rc" ] && ! kept="$(awk -v marker="$antigravity_path_marker" -v line="$antigravity_path_export" '
      $0 == marker { skip = 1; next }
      skip && $0 == line { skip = 0; next }
      { skip = 0; print }' "$rc")"; then
      warn "Could not read $rc; add $antigravity_path_export to the end of it so agy runs through the router."
      continue
    fi
    # Rewritten in place so a symlinked dotfile stays a symlink.
    if ! { [ -z "$kept" ] || printf '%s\n' "$kept"; printf '%s\n%s\n' "$antigravity_path_marker" "$antigravity_path_export"; } 2>/dev/null >"$rc"; then
      warn "Could not write $rc; add $antigravity_path_export to the end of it so agy runs through the router."
      continue
    fi
    rcs="${rcs:+$rcs, }$rc"
  done < <(antigravity_shell_rc_files)
  if [ -z "$rcs" ]; then
    info "Put $HOME/.weave/bin first on your PATH, ahead of the Antigravity CLI, so agy runs through the router."
    return 0
  fi
  ok "Put $HOME/.weave/bin first on PATH in $rcs; open a new terminal so agy runs through the router."
}

antigravity_app_entry_path() {
  case "$(uname -s)" in
    Darwin) printf '%s\n' "$HOME/Library/LaunchAgents/$antigravity_app_launchd_label.plist" ;;
    MINGW*|MSYS*|CYGWIN*) ;;
    *) printf '%s\n' "${XDG_DATA_HOME:-$HOME/.local/share}/applications/weave-antigravity.desktop" ;;
  esac
}

install_antigravity_app_entry() {
  local launcher="$1" entry uid attempt=1
  entry="$(antigravity_app_entry_path)"
  [ -n "$entry" ] || return 0
  case "$(uname -s)" in
    Darwin)
      refuse_if_symlink "$entry"
      refuse_unowned_antigravity_app_file "$entry"
      mkdir -p "$(dirname "$entry")"
      cat >"$entry" <<PLIST_EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- $WEAVE_ANTIGRAVITY_APP_MARKER -->
<plist version="1.0">
<dict>
  <key>Label</key><string>$antigravity_app_launchd_label</string>
  <key>ProgramArguments</key><array><string>$(xml_escape "$launcher")</string><string>--env-only</string></array>
  <key>RunAtLoad</key><true/>
</dict>
</plist>
PLIST_EOF
      uid="$(id -u)"
      launchctl bootout "gui/$uid/$antigravity_app_launchd_label" >/dev/null 2>&1 || true
      until launchctl bootstrap "gui/$uid" "$entry" 2>/dev/null; do
        if [ "$attempt" -ge 5 ]; then
          warn "launchctl could not load $entry; the Antigravity App routes through the router after your next login."
          return 0
        fi
        attempt=$((attempt + 1))
        sleep 1
      done
      ok "Antigravity App routed through the router; restart the App if it is open."
      ;;
    *)
      refuse_if_symlink "$entry"
      refuse_unowned_antigravity_app_file "$entry"
      mkdir -p "$(dirname "$entry")"
      printf '%s\n' '[Desktop Entry]' "# $WEAVE_ANTIGRAVITY_APP_MARKER" 'Type=Application' \
        'Name=Antigravity (Weave Router)' "Exec=\"$launcher\" %U" 'Icon=antigravity' 'Categories=Development;' >"$entry"
      ok "Start 'Antigravity (Weave Router)' or run $launcher to route the Antigravity App."
      ;;
  esac
}

install_claude_beta_launcher() {
  local beta_file="$1" launcher="$2" launcher_dir tmp
  launcher_dir="$(dirname "$launcher")"
  if [ -n "$install_dir" ]; then
    refuse_if_symlink "$settings_base/.weave"
    refuse_if_symlink "$launcher_dir"
  fi
  mkdir -p "$launcher_dir"
  refuse_if_symlink "$launcher"
  if [ -e "$launcher" ] && ! grep -Fq "$WEAVE_BETA_LAUNCHER_MARKER" "$launcher" 2>/dev/null; then
    warn "Leaving user-owned $launcher untouched; start beta sessions with: claude --settings $beta_file"
    return 0
  fi
  tmp="$(mktemp "$launcher_dir/.claude-beta.XXXXXX")"
  {
    printf '#!/usr/bin/env bash\n'
    printf '%s\n' "$WEAVE_BETA_LAUNCHER_MARKER"
    printf '%s\n' '# Starts Claude Code on the Weave Router beta channel. Stable claude' \
      '# sessions are unaffected. npx @weave-os/router --uninstall removes it.'
    printf 'exec claude --settings %q "$@"\n' "$beta_file"
  } >"$tmp"
  chmod 755 "$tmp"
  mv -f "$tmp" "$launcher"
  ok "Beta launcher installed at $launcher"
  case ":$caller_path:" in
    *":$launcher_dir:"*) ;;
    *) [ "$quiet" = "true" ] || info "Add $launcher_dir to your PATH to run claude-beta, or run: claude --settings $beta_file" ;;
  esac
}

# toggle_claude_beta is `beta on|off|status`: it moves the stable settings.json
# base URL to the beta host and back, keeping the stable URL in a sidecar so
# `beta off` restores exactly what was there. The sidecar is removed only once
# that URL is back in settings.json.
toggle_claude_beta() {
  local switch_file="$settings_dir/$WEAVE_BETA_SWITCH_NAME" parked="$settings_dir/.weave-parked.json"
  local current beta_url stable="" switched_beta="" recorded_beta="" merged tmp override_before override_set="false"
  local stable_to_record override_set_before=""
  local WEAVE_ROUTER_BETA_URL="${WEAVE_ROUTER_BETA_URL:-$(saved_beta_override)}"
  current="$(strip_trailing_slashes "$(json_get "$settings_file" '.env.ANTHROPIC_BASE_URL')")"
  [ -n "$install_dir" ] && refuse_if_symlink "$switch_file"
  if [ -f "$switch_file" ] && [ ! -L "$switch_file" ]; then
    stable="$(json_get "$switch_file" '.stable_base_url')"
    recorded_beta="$(strip_trailing_slashes "$(json_get "$switch_file" '.beta_base_url')")"
    # Like saved_beta_override, a beta host read back from a file is trusted
    # only under $HOME, never from a --dir tree.
    if [ -z "$install_dir" ]; then
      switched_beta="$(strip_trailing_slashes "$(json_get "$switch_file" '.beta_base_url')")"
      router_url_safe "$switched_beta" || switched_beta=""
    fi
  fi
  # The beta host follows the endpoint settings.json holds now, never the saved
  # stable URL: a sidecar left from before a retarget must not move this
  # installation's key to another router's beta host. The host `beta on`
  # recorded counts only while settings.json is still on it, so `beta off`
  # still recognizes a host named only for that one `beta on`.
  base_url="$current"
  beta_url="$(beta_base_url)"
  if [ "$beta_action" != "on" ] && [ -n "$switched_beta" ] && [ "$current" = "$switched_beta" ]; then
    beta_url="$switched_beta"
  fi
  case "$beta_action" in
    status)
      if [ -n "$beta_url" ] && [ "$current" = "$beta_url" ]; then
        ok "Claude Code: ${C_BOLD}beta${C_RESET} — sessions use $(printable_url "$beta_url")."
      elif router_shaped_url "$current"; then
        ok "Claude Code: ${C_BOLD}stable${C_RESET} — sessions use $(printable_url "$current")."
      else
        info "Claude Code isn't routed through the Weave Router in this scope."
      fi
      ;;
    on)
      if [ -f "$parked" ] || ! router_shaped_url "$current" || ! claude_key_present "$settings_file"; then
        warn "Claude Code isn't routed through the Weave Router. Run 'npx $npm_package_name on --claude' (or the installer) first."
        return 0
      fi
      if [ -z "$beta_url" ]; then
        warn "This router ($(printable_url "$current")) has no beta channel. Set WEAVE_ROUTER_BETA_URL if it runs one."
        return 0
      fi
      if [ "$current" = "$beta_url" ]; then
        ok "Claude Code is already on beta — nothing to do."
        return 0
      fi
      # A --dir tree never reads a recorded beta host back, so `beta off` there
      # recognizes only the hosted beta host. Refuse any other one.
      if [ -n "$install_dir" ] && [ "$beta_url" != "$BETA_HOSTED_BASE_URL" ]; then
        warn "In a --dir tree, 'beta on' supports only the hosted beta host. Start beta sessions with: claude --settings $settings_dir/$WEAVE_BETA_SETTINGS_NAME"
        return 0
      fi
      # Moving from one beta host to another keeps the stable endpoint and the
      # status line value the first `beta on` recorded; the current base URL is
      # a beta host, not the stable one.
      stable_to_record="$current"
      override_before="$(json_get "$settings_file" '.env.WEAVE_ROUTER_BETA_URL')"
      if [ -n "$stable" ] && [ -n "$recorded_beta" ] && [ "$current" = "$recorded_beta" ]; then
        stable_to_record="$(strip_trailing_slashes "$stable")"
        override_set_before="$(json_get "$switch_file" '.statusline_beta_url_set')"
        if [ "$override_set_before" = "true" ]; then
          override_before="$(json_get "$switch_file" '.statusline_beta_url_before')"
        fi
      fi
      # Never switch to a beta host that `beta off` would refuse to undo: run the
      # check `beta off` will run, with the beta host it would find recorded.
      if ! beta_stable_url_trusted "$stable_to_record" "$beta_url" "$beta_url"; then
        warn "Can't switch to beta ($(printable_url "$beta_url")): 'beta off' could not restore $(printable_url "$stable_to_record") from it. Use claude-beta for beta sessions instead."
        return 0
      fi
      # The status line shows BETA when the base URL matches WEAVE_ROUTER_BETA_URL
      # (default: the hosted beta host), so a self-hosted beta host is named in
      # settings.json too, and the value it replaces is kept for `beta off`.
      [ "$beta_url" = "$BETA_HOSTED_BASE_URL" ] || override_set="true"
      tmp="$(mktemp "$settings_dir/.weave-beta-switch.XXXXXX")"
      jq -n --arg url "$stable_to_record" --arg beta "$beta_url" --arg before "$override_before" --arg set "$override_set" '
        {stable_base_url: $url, beta_base_url: $beta}
        + (if $set == "true" then {statusline_beta_url_set: true, statusline_beta_url_before: $before} else {} end)' >"$tmp"
      mv -f "$tmp" "$switch_file"
      merged="$(jq --arg url "$beta_url" --arg set "$override_set" '.env.ANTHROPIC_BASE_URL = $url
        | (if $set == "true" then .env.WEAVE_ROUTER_BETA_URL = $url else . end)' "$settings_file")"
      printf '%s\n' "$merged" >"$settings_file"
      ok "Claude Code is on ${C_BOLD}beta${C_RESET} ($(printable_url "$beta_url")). Restart Claude Code for it to take effect."
      ;;
    off)
      # `off` parked the router env, beta URL included; `on` restores it. Keep
      # the sidecar so `beta off` still knows the stable URL after that.
      if [ -f "$parked" ]; then
        warn "Claude Code is off. Run 'npx $npm_package_name on --claude' first, then 'beta off'."
        return 0
      fi
      if [ -z "$beta_url" ] || [ "$current" != "$beta_url" ]; then
        ok "Claude Code is already on stable — nothing to do."
        return 0
      fi
      if [ -z "$stable" ]; then
        # Without the saved URL only the hosted pairing is known. Never point a
        # self-hosted installation's key at the hosted router.
        if [ "$beta_url" != "$BETA_HOSTED_BASE_URL" ]; then
          warn "The saved stable endpoint is missing. Re-run the installer with --base-url <your router> to go back to stable."
          return 0
        fi
        stable="$HOSTED_BASE_URL"
      fi
      stable="$(strip_trailing_slashes "$stable")"
      if ! beta_stable_url_trusted "$stable" "$current" "$switched_beta"; then
        warn "The saved stable endpoint in $switch_file is not one the installer writes. Leaving Claude Code on beta; re-run the installer with --base-url <your router> to go back to stable."
        return 0
      fi
      restore_beta_statusline_override "$switch_file"
      merged="$(jq --arg url "$stable" '.env.ANTHROPIC_BASE_URL = $url' "$settings_file")"
      printf '%s\n' "$merged" >"$settings_file"
      rm -f "$switch_file"
      ok "Claude Code is back on ${C_BOLD}stable${C_RESET} ($(printable_url "$stable")). Restart Claude Code for it to take effect."
      ;;
  esac
}

# ---------- off / on / status (toggle an existing install) ----------
#
# Flip a client between the Weave Router and talking to its provider directly,
# WITHOUT discarding the router config — so switching back is one command. We
# only run this for the `off`/`on`/`status` verbs; `install` falls straight
# through to the write path below. An explicit client was already required
# during arg parsing, so exactly one of the toggle_* helpers fires.
#
# Per-client "off" mechanics (each leaves the router config in place so "on"
# restores it byte-for-byte):
#   Claude Code — moves ANTHROPIC_BASE_URL + the key header out of settings
#                 into a parked sidecar; CC falls back to its own login.
#   Codex       — comments the `model_provider = "weave"` line inside the
#                 managed block; the [model_providers.weave] section stays.
#   opencode    — parks the top-level `model` and removes it; opencode reverts
#                 to its own default. The provider.weave block stays.
# Claude Code reads env at launch, so its toggle lands on the next `claude`
# start; Codex/opencode re-read config every run.

# router_shaped_url returns 0 when a base URL points at the router — i.e. it's
# neither empty nor Anthropic's own endpoint (what "off" falls back to).
router_shaped_url() {
  case "$1" in
    ""|https://api.anthropic.com*|http://api.anthropic.com*) return 1 ;;
    *) return 0 ;;
  esac
}

# json_get prints a jq scalar from a file, or empty when the file/key is
# absent. Never trips set -e.
json_get() {
  [ -f "$1" ] || return 0
  jq -r "${2} // empty" "$1" 2>/dev/null || true
}

# strip_trailing_slashes removes every trailing slash from a URL while keeping
# comparisons between config files stable when a value was written with more
# than one separator.
strip_trailing_slashes() {
  local value="$1"
  while [ "${value%/}" != "$value" ]; do
    value="${value%/}"
  done
  printf '%s' "$value"
}

# read_claude_key prints the router key already installed in the given settings
# file, or nothing when the file is absent / carries no key header. Claude Code
# packs several headers into one newline-delimited ANTHROPIC_CUSTOM_HEADERS
# value, so we pick the router-key line out of it and trim the header name.
# Read-only and tolerant of every missing-file case — never trips set -e.
read_claude_key() {
  [ -n "${1:-}" ] || return 0
  json_get "$1" '.env.ANTHROPIC_CUSTOM_HEADERS' \
    | sed -n "s/^[[:space:]]*${router_key_header}:[[:space:]]*//p" \
    | head -n 1 \
    | tr -d '[:space:]'
}

# claude_key_present returns 0 when the given settings file's
# env.ANTHROPIC_CUSTOM_HEADERS carries the router key header. "On" is only valid
# when this is true: in project scope the committed settings.json holds the
# router URL but the key header lives only in the per-teammate settings.local.json
# (or the parked sidecar), so a router URL alone doesn't mean requests can
# authenticate.
claude_key_present() {
  [ -n "$(read_claude_key "$1")" ]
}

# key_source_is_own returns 0 when a config file is safe to read a router key
# back out of. Codex, opencode, and pi all embed the key in a file that lives
# INSIDE the project in project scope, and the installer gitignores each one —
# so a file git tracks is by definition not this user's own install. A hostile
# checkout could commit one carrying an attacker's rk_ key, and adopting it
# would bill the developer's traffic to whoever wrote the repo. Same tracked-file
# test models_endpoint_is_trusted applies to a planted endpoint.
#
# Claude Code deliberately does NOT go through this: read_installed_key is
# documented to pick up a committed header from an older install, which is a
# supported case there.
key_source_is_own() {
  local f="$1"
  [ -f "$f" ] || return 1
  [ -L "$f" ] && return 1
  # Only project-scoped installs put the file somewhere a repo can reach.
  [ "$scope" = "project" ] && [ -z "$install_dir" ] || return 0
  command -v git >/dev/null 2>&1 || return 1
  git -C "$(dirname "$f")" ls-files --error-unmatch -- "$f" >/dev/null 2>&1 && return 1
  return 0
}

# read_codex_key prints the router key out of Codex's config.toml, or nothing.
# Scoped to the managed block so a key-shaped string the user wrote elsewhere in
# the file is never adopted. awk rather than jq on purpose: the Codex path is the
# one target that doesn't require jq (see the require_cmd block above).
read_codex_key() {
  local f="$1"
  key_source_is_own "$f" || return 0
  # Scan the [model_providers.weave] table and its subtables rather than the
  # managed markers, and accept the header name quoted or bare. Our own writer
  # emits one inline `http_headers = { "X-Weave-Router-Key" = "..." }`; Codex's
  # serializer re-emits the same value as a bare key in a
  # [model_providers.weave.http_headers] subtable. Matching only the quoted
  # in-marker spelling missed the key on any config Codex had rewritten, and a
  # re-install then minted a second router key instead of reusing this one.
  awk '
    /^[[:space:]]*\[/ {
      in_provider = ($0 ~ /^[[:space:]]*\[[[:space:]]*model_providers[[:space:]]*\.[[:space:]]*weave[[:space:]]*(\.[^]]*)?\][[:space:]]*(#.*)?$/)
      next
    }
    in_provider && match($0, /"?X-Weave-Router-Key"?[[:space:]]*=[[:space:]]*"[^"]*"/) {
      hdr = substr($0, RSTART, RLENGTH)
      sub(/^.*=[[:space:]]*"/, "", hdr)
      sub(/"$/, "", hdr)
      print hdr
      exit
    }
  ' "$f" 2>/dev/null || true
}

# read_opencode_key prints the router key out of opencode.json's managed
# provider, or nothing. The header is the authoritative copy — options.apiKey is
# only a parse-time placeholder for the @ai-sdk/openai provider.
read_opencode_key() {
  local f="$1"
  key_source_is_own "$f" || return 0
  json_get "$f" '.provider.weave.options.headers["X-Weave-Router-Key"]'
}

# read_pi_key prints the router key this pi install already has. The dedicated
# key file comes first — it is what the @weave-os/router extension itself reads
# at runtime — and models.json is the fallback for an install whose key file was
# removed by hand.
read_pi_key() {
  local key=""
  if key_source_is_own "$pi_key_file"; then
    key="$(tr -d '[:space:]' <"$pi_key_file" 2>/dev/null || true)"
  fi
  if [ -z "$key" ] && key_source_is_own "$pi_models_file"; then
    key="$(json_get "$pi_models_file" '.providers.weave.headers["X-Weave-Router-Key"]')"
  fi
  printf '%s' "$key"
}

# read_copilot_key prints the router key from the managed `weave` provider in
# Copilot CLI's providers.json, or nothing.
read_copilot_key() {
  key_source_is_own "$copilot_providers_file" || return 0
  jq -r '[(.providers // [])[] | select(.name == "weave") | .headers["X-Weave-Router-Key"] // empty][0] // empty' \
    "$copilot_providers_file" 2>/dev/null || true
}

# read_installed_key prints the router key this install already has on disk, or
# nothing, for whichever client is being installed. Reading it back is what makes
# a re-run painless — see the token-handling section below. Defined up here
# rather than with the rest of token handling because `models` dispatches (and
# needs a key) before that section runs.
#
# models_key_file_order echoes the precedence the Claude reader uses, so a caller
# that needs to know *which* file the key came from can walk the same list (a
# command substitution around this function would discard any global it set).
# models_config_file_for_target names the single managed config that holds both
# the endpoint and the key for a non-Claude client. Endpoint and credential from
# the same file are self-consistent, which is exactly the case
# models_endpoint_is_trusted already treats as always-safe.
models_config_file_for_target() {
  case "$target" in
    codex)    printf '%s' "$codex_config_file" ;;
    opencode) printf '%s' "$opencode_config_file" ;;
    pi)       printf '%s' "$pi_models_file" ;;
    copilot)  printf '%s' "$copilot_providers_file" ;;
  esac
}

models_key_file_order() {
  if [ "$scope" = "project" ] && [ -z "$install_dir" ]; then
    printf '%s\n%s\n%s\n' "$local_settings_file" "$settings_file" "$settings_dir/.weave-parked.json"
  else
    printf '%s\n%s\n%s\n' "$settings_file" "$local_settings_file" "$settings_dir/.weave-parked.json"
  fi
}

read_claude_installed_key() {
  local key="" candidate
  # Mirror where the install path writes the key: project scope (no --dir) puts
  # it in the gitignored settings.local.json, everything else inlines it into
  # settings.json. Check the other file too — a scope was possibly changed, or a
  # project checkout may carry a committed header from an older install.
  # The parked sidecar is last: `off` moves the key header out of the settings
  # files and into it, so a run while toggled off finds nothing above even
  # though the key is still on disk. Same {"env":{…}} shape, so read_claude_key
  # reads it directly.
  while IFS= read -r candidate; do
    [ -n "$candidate" ] || continue
    key="$(read_claude_key "$candidate")"
    [ -n "$key" ] && break
  done <<<"$(models_key_file_order)"
  printf '%s' "$key"
}

read_installed_key() {
  case "$target" in
    claude)   read_claude_installed_key ;;
    codex)    read_codex_key "$codex_config_file" ;;
    opencode) read_opencode_key "$opencode_config_file" ;;
    pi)       read_pi_key ;;
    copilot)  read_copilot_key ;;
    antigravity) if [ -f "$antigravity_key_file" ]; then head -n 1 "$antigravity_key_file"; fi ;;
    claude-desktop) json_get "$desktop_shim_config" '.router_key' ;;
  esac
}

# read_installed_header prints the value of identity header $1 (for example
# X-Weave-User-Email) from this target's managed config, or nothing. Reading it
# back keeps a re-run or `update` from dropping the identity an earlier install
# planted when nothing else on the machine (git config, env) supplies one.
read_installed_header() {
  local header="$1" candidate value=""
  case "$target" in
    claude)
      while IFS= read -r candidate; do
        [ -n "$candidate" ] || continue
        if [ "$scope" = "project" ] && [ -z "$install_dir" ]; then
          key_source_is_own "$candidate" || continue
        fi
        value="$(json_get "$candidate" '.env.ANTHROPIC_CUSTOM_HEADERS' \
          | sed -n "s/^[[:space:]]*${header}:[[:space:]]*//p" | head -n 1)"
        [ -n "$value" ] && break
      done <<<"$(models_key_file_order)"
      ;;
    codex)
      key_source_is_own "$codex_config_file" || return 0
      value="$(awk -v header="$header" '
        /^[[:space:]]*\[/ {
          in_provider = ($0 ~ /^[[:space:]]*\[[[:space:]]*model_providers[[:space:]]*\.[[:space:]]*weave[[:space:]]*(\.[^]]*)?\][[:space:]]*(#.*)?$/)
          next
        }
        in_provider && match($0, "\"?" header "\"?[[:space:]]*=[[:space:]]*\"([^\"\\\\]|\\\\.)*\"") {
          hdr = substr($0, RSTART, RLENGTH)
          sub(/^[^=]*=[[:space:]]*"/, "", hdr)
          sub(/"$/, "", hdr)
          # Undo toml_escape so the writer does not escape the value twice.
          value = ""
          for (i = 1; i <= length(hdr); i++) {
            c = substr(hdr, i, 1)
            if (c == "\\") { i++; c = substr(hdr, i, 1) }
            value = value c
          }
          print value
          exit
        }
      ' "$codex_config_file" 2>/dev/null || true)"
      ;;
    opencode)
      key_source_is_own "$opencode_config_file" || return 0
      value="$(json_get "$opencode_config_file" ".provider.weave.options.headers[\"$header\"]")"
      ;;
    pi)
      key_source_is_own "$pi_models_file" || return 0
      value="$(json_get "$pi_models_file" ".providers.weave.headers[\"$header\"]")"
      ;;
    copilot)
      key_source_is_own "$copilot_providers_file" || return 0
      value="$(jq -r --arg h "$header" '[(.providers // [])[] | select(.name == "weave") | .headers[$h] // empty][0] // empty' \
        "$copilot_providers_file" 2>/dev/null || true)"
      ;;
    claude-desktop)
      case "$header" in
        X-Weave-User-Email) value="$(json_get "$desktop_shim_config" '.user_email')" ;;
        X-Weave-User-Name)  value="$(json_get "$desktop_shim_config" '.user_name')" ;;
      esac
      ;;
  esac
  printf '%s' "$value"
}

# resolve_installed_base_url prints the router endpoint this Claude Code install
# already points at, or nothing when none of its files carry a router-shaped
# one. The parked sidecar comes first: `off` moves the router URL there and
# leaves api.anthropic.com in the live file, so reading the live file while
# toggled off would report Anthropic as the router.
#
# models_base_file_order echoes that same precedence for callers that need to
# know which file supplied the endpoint (see models_key_file_order).
models_base_file_order() {
  printf '%s\n%s\n%s\n' "$settings_dir/.weave-parked.json" "$settings_file" "$local_settings_file"
}

resolve_installed_base_url() {
  local candidate found
  while IFS= read -r candidate; do
    [ -n "$candidate" ] || continue
    found="$(json_get "$candidate" '.env.ANTHROPIC_BASE_URL')"
    if router_shaped_url "$found"; then
      printf '%s' "${found%/}"
      return 0
    fi
  done <<<"$(models_base_file_order)"
  printf ''
}

# resolve_installed_base_source prints the file that supplied the expected
# Claude Code endpoint, or nothing when no file matches. Keeping the source
# alongside the endpoint lets update apply the same provenance check as models
# before it sends the installed key to that endpoint.
resolve_installed_base_source() {
  local expected="$1" normalized_expected candidate found normalized_found
  normalized_expected="$(strip_trailing_slashes "$expected")"
  while IFS= read -r candidate; do
    [ -n "$candidate" ] || continue
    found="$(json_get "$candidate" '.env.ANTHROPIC_BASE_URL')"
    normalized_found="$(strip_trailing_slashes "$found")"
    if [ "$normalized_found" = "$normalized_expected" ]; then
      printf '%s' "$candidate"
      return 0
    fi
  done <<<"$(models_base_file_order)"
  printf ''
}

# resolve_installed_key_source prints the file that supplied the installed
# Claude Code key, or nothing when the key came from the environment or is
# absent. The update trust gate uses this to distinguish the normal project
# split from a repo-planted endpoint.
resolve_installed_key_source() {
  local candidate
  while IFS= read -r candidate; do
    [ -n "$candidate" ] || continue
    if [ -n "$(read_claude_key "$candidate")" ]; then
      printf '%s' "$candidate"
      return 0
    fi
  done <<<"$(models_key_file_order)"
  printf ''
}

# resolve_installed_endpoint prints the router endpoint this install already
# points at, for whichever client is being installed, or nothing. `update` uses
# it so a refresh never silently retargets a self-hosted install at the hosted
# default.
#
# The stored shapes differ by client and are normalized back to the root the
# installer takes on the command line: Codex and opencode hold an OpenAI-style
# base ending in /v1, while pi holds the bare root (its Anthropic SDK appends
# /v1/messages itself). Same tracked-file gate as the key readers — a config the
# repo supplied is not this user's install, whichever field is being read.
resolve_installed_endpoint() {
  local found=""
  case "$target" in
    claude)
      resolve_installed_base_url
      return 0
      ;;
    claude-desktop)
      json_get "$desktop_shim_config" '.router_base_url'
      return 0
      ;;
    codex)
      # Read base_url from the [model_providers.weave] table wherever it sits,
      # not only from between the managed markers. Codex drops our comment
      # markers when it rewrites config.toml (see write_codex_config) while
      # keeping the table, and a marker-scoped read then reported a live
      # install as absent -- `login codex` and `status` claimed Codex was not
      # configured until the user re-installed to restore the markers.
      if key_source_is_own "$codex_config_file"; then
        found="$(awk '
          /^[[:space:]]*\[/ {
            in_provider = ($0 ~ /^[[:space:]]*\[[[:space:]]*model_providers[[:space:]]*\.[[:space:]]*weave[[:space:]]*\][[:space:]]*(#.*)?$/)
            next
          }
          in_provider && match($0, /^[[:space:]]*base_url[[:space:]]*=[[:space:]]*"[^"]*"/) {
            line = substr($0, RSTART, RLENGTH)
            sub(/^.*=[[:space:]]*"/, "", line)
            sub(/"$/, "", line)
            print line
            exit
          }
        ' "$codex_config_file" 2>/dev/null || true)"
      fi
      found="${found%/v1}"
      ;;
    opencode)
      if key_source_is_own "$opencode_config_file"; then
        found="$(json_get "$opencode_config_file" '.provider.weave.options.baseURL')"
      fi
      found="${found%/v1}"
      ;;
    pi)
      if key_source_is_own "$pi_models_file"; then
        found="$(json_get "$pi_models_file" '.providers.weave.baseUrl')"
      fi
      ;;
    copilot)
      if key_source_is_own "$copilot_providers_file"; then
        found="$(jq -r '[(.providers // [])[] | select(.name == "weave") | .baseUrl // empty][0] // empty' "$copilot_providers_file" 2>/dev/null || true)"
      fi
      found="${found%/}"
      found="${found%/v1}"
      ;;
    antigravity)
      if grep -Fq "$WEAVE_ANTIGRAVITY_LAUNCHER_MARKER" "$antigravity_launcher" 2>/dev/null; then
        found="$(sed -n "s/^endpoint='\(.*\)'\$/\1/p" "$antigravity_launcher" | head -n 1)"
      fi
      found="${found%/antigravity}"
      ;;
  esac
  printf '%s' "${found%/}"
}

# models_endpoint_is_trusted returns 0 when it is safe to send the router key
# resolved from $2 to the endpoint resolved from $1.
#
# Project scope deliberately splits the two: the endpoint lives in the
# committed settings.json (teammates share it) while each teammate's key lives
# in the gitignored settings.local.json. That split is fine on its own, but it
# means a *hostile* repo can commit a settings.json naming an endpoint it
# controls and have this command mail the developer's key to it. Endpoint and
# credential from the same file are self-consistent and always fine. When they
# differ, the endpoint must be one the user vouched for out-of-band — the
# hosted default, or an explicit --base-url — rather than whatever the checkout
# happened to contain.
models_endpoint_is_trusted() {
  local url="$1" base_src="$2" key_src="$3" normalized_url normalized_marked_url
  normalized_url="$(strip_trailing_slashes "$url")"
  [ "$base_url_explicit" = "true" ] && return 0
  [ "$normalized_url" = "$(strip_trailing_slashes "$HOSTED_BASE_URL")" ] && return 0
  [ "$normalized_url" = "$(strip_trailing_slashes "$LEGACY_HOSTED_BASE_URL")" ] && return 0
  [ "$normalized_url" = "$(strip_trailing_slashes "$BETA_HOSTED_BASE_URL")" ] && return 0
  [ -n "$base_src" ] && [ "$base_src" = "$key_src" ] && return 0
  # Project-scoped self-hosted installs intentionally split the endpoint and
  # key. The installer writes a gitignored marker beside the key; require that
  # marker to match before trusting the split. A tracked/symlinked local file is
  # not a teammate's private configuration and cannot vouch for an endpoint.
  # The marker vouches for the endpoint independently of whether this run uses
  # the key from disk or a replacement supplied through WEAVE_ROUTER_KEY.
  if [ "$target" = "claude" ] && [ -n "$local_settings_file" ] \
     && [ ! -L "$local_settings_file" ]; then
    local marked_url
    marked_url="$(json_get "$local_settings_file" '.env.WEAVE_ROUTER_BASE_URL')"
    normalized_marked_url="$(strip_trailing_slashes "$marked_url")"
    if [ "$normalized_marked_url" = "$normalized_url" ]; then
      command -v git >/dev/null 2>&1 || return 1
      git -C "$(dirname "$local_settings_file")" ls-files --error-unmatch -- "$local_settings_file" >/dev/null 2>&1 && return 1
      return 0
    fi
  fi
  # A repo can only pre-plant a file git tracks; an untracked local file is the
  # user's own. If the endpoint's file isn't tracked, it wasn't planted. Checked
  # inline rather than via weave_command_tracked_by_git, which is defined further
  # down (inside the statusline heredoc's neighborhood) and isn't in scope here.
  command -v git >/dev/null 2>&1 || return 1
  git -C "$(dirname "$base_src")" ls-files --error-unmatch -- "$base_src" >/dev/null 2>&1 || return 0
  return 1
}

# report_client_event ACTION tells this install's router that a state-changing
# off/on just succeeded, so the router can log and export a lifecycle event.
# Strictly best-effort: the toggle has already been applied, users legitimately
# turn routing off *because* the router is unreachable, and nothing here may
# change the exit status. Everything -- resolution included -- runs in a
# subshell with errexit off, so no failure escapes into the caller; the POST
# itself is detached with a short timeout and its output discarded.
#
# Endpoint and key come from the installed config (never the hosted defaults),
# via the same readers `models` uses, so a self-hosted install reports to its
# own router. For Claude Code that means the parked sidecar while off, since
# the live settings point at Anthropic then. An explicit --base-url wins over
# the on-disk endpoint, as it does for `models`; otherwise the same trust gate
# applies and a checkout-supplied endpoint never receives the key. The key
# rides in a mode-600 header file, not argv.
report_client_event() {
  local action="$1"
  (
    set +e
    endpoint="" key="" base_src="" key_src="" headers="" body="" harness=""
    command -v curl >/dev/null 2>&1 || exit 0
    if [ "$base_url_explicit" = "true" ]; then
      endpoint="${base_url%/}"
    else
      endpoint="$(resolve_installed_endpoint)"
    fi
    [ -n "$endpoint" ] || exit 0
    key="$(read_installed_key)"
    [ -n "$key" ] || exit 0
    if [ "$target" = "claude" ]; then
      base_src="$(resolve_installed_base_source "$endpoint")"
      key_src="$(resolve_installed_key_source)"
    else
      base_src="$(models_config_file_for_target)"
      key_src="$base_src"
    fi
    models_endpoint_is_trusted "$endpoint" "$base_src" "$key_src" || exit 0
    headers="$(mktemp)" || exit 0
    chmod 600 "$headers" || { rm -f "$headers"; exit 0; }
    printf '%s: %s\n' "$router_key_header" "$key" >"$headers" || { rm -f "$headers"; exit 0; }
    # The router keys harnesses the way minted keys do: Claude Code is claude_code.
    harness="$target"
    [ "$target" = "claude" ] && harness="claude_code"
    body="$(printf '{"action":"%s","harness":"%s"}' "$action" "$harness")"
    (
      trap 'rm -f "$headers"' EXIT
      curl -sS --max-time 2 -X POST -H 'Content-Type: application/json' \
        --header "@$headers" --data-binary "$body" -o /dev/null \
        "$endpoint/v1/client-events"
    ) >/dev/null 2>&1 </dev/null &
  ) >/dev/null 2>&1 || true
  return 0
}

# A .gitignore whose last line has no newline would fuse it with the
# appended entry, breaking both rules.
append_gitignore_entry() {
  if [ -s "$1" ] && [ -n "$(tail -c 1 "$1")" ]; then
    printf '\n%s\n' "$2" >>"$1"
  else
    printf '%s\n' "$2" >>"$1"
  fi
}

# gitignore_add appends an entry to the repo .gitignore in project scope so a
# parked sidecar (which may carry the router key header) never gets committed.
# No-op for user scope and --dir, matching how install handles its own ignores.
gitignore_add() {
  [ "$scope" = "project" ] && [ -z "$install_dir" ] && [ -n "${git_root:-}" ] || return 0
  local gi="$git_root/.gitignore" entry="$1"
  refuse_if_symlink "$gi"
  if [ ! -f "$gi" ] || ! grep -qxF "$entry" "$gi"; then
    append_gitignore_entry "$gi" "$entry"
  fi
}

# Claude Code sends a picker model ID verbatim (minus [1m], which it turns into
# the 1M-context beta); the router routes only weave-auto and serves every other
# model as-is (X-Weave-Model-Passthrough).
CLAUDE_WEAVE_AUTO_OPTION='{"model":"weave-auto[1m]","label":"Weave Auto","description":"Weave picks the best model for each turn","behavesAs":"claude-opus-5-5"}'
# shellcheck disable=SC2016 # jq variables, expanded by jq.
CLAUDE_WEAVE_AUTO_ADD_JQ='.modelPicker = ((.modelPicker // {}) | .options = ([$option] + ((.options // []) | map(select(.model != "weave-auto" and .model != "weave-auto[1m]")))))
  | (if $set_model == "force" then .model = $option.model | (if (.env | type) == "object" then .env |= del(.ANTHROPIC_MODEL) else . end)
     elif ($set_model == "true" and (has("model") | not)) or .model == "weave-auto" then .model = $option.model else . end)'
CLAUDE_WEAVE_AUTO_STRIP_JQ='(if (.model == "weave-auto" or .model == "weave-auto[1m]") then del(.model) else . end)
  | (if (.modelPicker | type) == "object" then
      .modelPicker.options = ((.modelPicker.options // []) | map(select(.model != "weave-auto" and .model != "weave-auto[1m]")))
      | (if (.modelPicker.options | length) == 0 then del(.modelPicker.options) else . end)
      | (if (.modelPicker | length) == 0 then del(.modelPicker) else . end)
    else . end)'

# claude_model_unset reports whether no Claude Code settings layer or
# ANTHROPIC_MODEL selects a model, so defaulting to Weave Auto overrides nothing.
claude_model_unset() {
  local source
  [ -z "${ANTHROPIC_MODEL:-}" ] || return 1
  for source in "$@"; do
    [ -f "$source" ] || continue
    if jq -e 'has("model") or (.env.ANTHROPIC_MODEL // "" | length > 0)' "$source" >/dev/null 2>&1; then
      return 1
    fi
  done
  return 0
}

# claude_passthrough_installed reports whether a settings file already carries
# the passthrough header, i.e. this install has been through the Weave Auto rollout.
claude_passthrough_installed() {
  local source
  for source in "$@"; do
    [ -f "$source" ] || continue
    if jq -e '(.env.ANTHROPIC_CUSTOM_HEADERS // "") | test("(^|\\n)X-Weave-Model-Passthrough:")' "$source" >/dev/null 2>&1; then
      return 0
    fi
  done
  return 1
}

# claude_model_overrides prints, one per line, each source that would keep
# Claude Code off the model selected in settings file $1: ANTHROPIC_MODEL in the
# shell or any settings env outranks every model setting, and a model in a
# higher settings layer (project, local, managed) outranks $1's.
claude_model_overrides() {
  local target="$1" repo layer rc outranks_target="false" env_model="" layer_report line pin=""
  case "${ANTHROPIC_MODEL:-}" in
    "") ;;
    weave-auto | "weave-auto[1m]") env_model="auto" ;;
    *)
      env_model="other"
      printf 'ANTHROPIC_MODEL=%s in your shell\n' "$(printf '%s' "$ANTHROPIC_MODEL" | LC_ALL=C tr -d '\000-\037\177')"
      ;;
  esac
  for rc in "$HOME/.zshenv" "$HOME/.zprofile" "$HOME/.zshrc" "$HOME/.bash_profile" "$HOME/.bashrc" "$HOME/.profile" "$HOME/.config/fish/config.fish"; do
    [ -f "$rc" ] || continue
    local model_exports
    model_exports="$(grep -E '^[[:space:]]*(export[[:space:]]+ANTHROPIC_MODEL=|set[[:space:]]+(-[[:alpha:]]+[[:space:]]+)*(-[[:alpha:]]*x[[:alpha:]]*|--export)[[:space:]]+(-[[:alpha:]]+[[:space:]]+)*ANTHROPIC_MODEL[[:space:]])' "$rc" || true)"
    [ -n "$model_exports" ] || continue
    if grep -Evq 'ANTHROPIC_MODEL(=|[[:space:]]+)["'"'"']?weave-auto(\[1m\])?["'"'"']?[[:space:]]*(#.*)?$' <<<"$model_exports"; then
      env_model="other"
      printf 'ANTHROPIC_MODEL exported in %s\n' "$rc"
    fi
  done
  local -a layers=("$HOME/.claude/settings.json")
  repo="$settings_base"
  if [ "$scope" = "user" ] && [ -z "$install_dir" ]; then
    repo="$(git rev-parse --show-toplevel 2>/dev/null || true)"
  fi
  if [ -n "$repo" ] && [ "$repo" != "$HOME" ]; then
    layers+=("$repo/.claude/settings.json" "$repo/.claude/settings.local.json")
  fi
  layers+=("/etc/claude-code/managed-settings.json" "/Library/Application Support/ClaudeCode/managed-settings.json")
  # Layers run lowest precedence first, so the last model above $1 is the one Claude Code uses.
  for layer in "${layers[@]}"; do
    if [ "$layer" = "$target" ]; then
      outranks_target="true"
      continue
    fi
    [ -f "$layer" ] || continue
    layer_report="$(jq -r --arg outranks_target "$outranks_target" --arg layer "$layer" '
      def weave_auto: . == "weave-auto" or . == "weave-auto[1m]";
      def printable: tostring | gsub("[[:cntrl:]]"; "");
      (if (.env.ANTHROPIC_MODEL // "") != "" and (.env.ANTHROPIC_MODEL | weave_auto) then "env:auto" else empty end),
      (if (.env.ANTHROPIC_MODEL // "") != "" and (.env.ANTHROPIC_MODEL | weave_auto | not)
        then "env:other", "env ANTHROPIC_MODEL=\(.env.ANTHROPIC_MODEL | printable) in \($layer)" else empty end),
      (if $outranks_target == "true" and (.model // "") != ""
        then (if (.model | weave_auto) then "pin:" else "pin:model \(.model | printable) in \($layer)" end) else empty end)' "$layer" 2>/dev/null || true)"
    while IFS= read -r line; do
      case "$line" in
        "") ;;
        env:auto) [ -n "$env_model" ] || env_model="auto" ;;
        env:other) env_model="other" ;;
        pin:*) pin="${line#pin:}" ;;
        *) printf '%s\n' "$line" ;;
      esac
    done <<<"$layer_report"
  done
  # A Weave Auto ANTHROPIC_MODEL outranks every model setting, so the pin loses to it.
  [ "$env_model" = "auto" ] || [ -z "$pin" ] || printf '%s\n' "$pin"
}

# warn_claude_model_overrides names every source that would keep Claude Code off
# the Weave Auto default just written to $1, since the install cannot edit them.
warn_claude_model_overrides() {
  local overrides line
  # Settings files can be shared, so drop control characters before echoing their values.
  overrides="$(claude_model_overrides "$1" | LC_ALL=C tr -d '\000-\011\013-\037\177')"
  [ -n "$overrides" ] || return 0
  warn "Claude Code won't start on Weave Auto: another setting picks its model, which Weave serves unrouted. Remove it to use Weave Auto:"
  while IFS= read -r line; do
    printf '  - %s\n' "$line" >&2
  done <<<"$overrides"
}

# apply_claude_weave_auto creates $1 when missing and keeps a non-shared
# settings file private (mode 600). $2 is "force" (select Weave Auto over any
# saved model), "true" (select it only when no model is set) or "false".
# Blind experiment subjects pick models freely and their arm decides what
# serves, so the Weave Auto row would only hint at the treatment. The install
# leaves it out for them, with a marker the statusline uses to bring the row
# (and a Weave Auto pick) back once the experiment ends.
hide_claude_weave_auto_for_experiment() {
  local target="$1" api_key="$2" marker current tmp user_model models_user_email="$user_email"
  jq -e 'any(.modelPicker.options[]?; .model == "weave-auto" or .model == "weave-auto[1m]")' "$target" >/dev/null 2>&1 || return 0
  models_api GET "/v1/display-settings" || return 0
  [ "$(printf '%s' "$models_http_body" | jq -r '.hide_weave_auto // false' 2>/dev/null)" = "true" ] || return 0
  marker="$(dirname "$target")/.weave-auto-hidden-$(basename "$target")"
  user_model=""
  [ "$target" = "$HOME/.claude/settings.json" ] || user_model="$(jq -c '.model // null' "$HOME/.claude/settings.json" 2>/dev/null || printf 'null')"
  current="$(jq -c --arg user_model "$user_model" '{option: first(.modelPicker.options[] | select(.model == "weave-auto" or .model == "weave-auto[1m]")), model: (if (.model == "weave-auto" or .model == "weave-auto[1m]") then .model else null end)}
    + (if $user_model == "" then {} else {user_model: ($user_model | fromjson)} end)' "$target")"
  if [ -f "$marker" ]; then
    current="$(jq -c --argjson new "$current" '{option: (.option // $new.option), model: (.model // $new.model)}
      + (if has("user_model") then {user_model} elif ($new | has("user_model")) then {user_model: $new.user_model} else {} end)' "$marker" 2>/dev/null || printf '%s' "$current")"
  fi
  tmp="$(mktemp "$marker.XXXXXX")" || return 0
  if ! { printf '%s\n' "$current" >"$tmp" && mv "$tmp" "$marker"; }; then
    rm -f "$tmp"
    return 0
  fi
  current="$(jq "$CLAUDE_WEAVE_AUTO_STRIP_JQ" "$target")" || return 0
  printf '%s\n' "$current" >"$target"
}

apply_claude_weave_auto() {
  local target="$1" set_model="$2" merged
  [ -f "$target" ] || printf '{}\n' >"$target"
  merged="$(jq --argjson option "$CLAUDE_WEAVE_AUTO_OPTION" --arg set_model "$set_model" "$CLAUDE_WEAVE_AUTO_ADD_JQ" "$target")"
  printf '%s\n' "$merged" >"$target"
  [ "$target" = "$settings_file" ] || chmod 600 "$target"
}

prepare_claude_context_window() {
  context_settings_file="$settings_file"
  if [ "$scope" = "project" ] && [ -z "$install_dir" ]; then
    context_settings_file="$local_settings_file"
  fi
  refuse_if_symlink "$settings_dir/.weave-context-window.json"
  [ -n "$context_window" ] || return 0

  local source model="" disabled="${CLAUDE_CODE_DISABLE_1M_CONTEXT:-}" env_model="${ANTHROPIC_MODEL:-}"
  # Highest-priority settings first; project opt-in is written only locally.
  for source in "$context_settings_file" "$settings_file" "$HOME/.claude/settings.json"; do
    [ -f "$source" ] || continue
    [ -n "$model" ] || model="$(json_get "$source" '.model')"
    [ -n "$disabled" ] || disabled="$(json_get "$source" '.env.CLAUDE_CODE_DISABLE_1M_CONTEXT')"
    [ -n "$env_model" ] || env_model="$(json_get "$source" '.env.ANTHROPIC_MODEL')"
  done
  if [ -n "$disabled" ] && [ "$disabled" != "0" ] && [ "$disabled" != "false" ]; then
    err "1M context is disabled in your Claude Code settings; remove that opt-out before using --context-window."
    return 1
  fi
  if [ -n "$env_model" ]; then
    err "ANTHROPIC_MODEL overrides the model setting. Select its [1m] variant there instead; leaving it unchanged."
    return 1
  fi
  model="${model:-sonnet}"
  case "$model" in
    *'[1m]') context_window=""; return 0 ;;
    sonnet|opus|fable|claude-sonnet-4-6|claude-sonnet-5|claude-sonnet-5-5|claude-haiku-5-5|claude-opus-4-6|claude-opus-4-7|claude-opus-4-8|claude-opus-5|claude-opus-5-5|claude-fable-5|claude-fable-5-1|claude-fable-5-2) ;;
    *) err "Cannot assert 1M support for '$model'. Select a supported Sonnet/Opus/Fable model first; leaving it unchanged."; return 1 ;;
  esac
  context_managed_model="${model}[1m]"
}

apply_claude_context_window() {
  local action="$1" active="$2" state="$settings_dir/.weave-context-window.json" merged tmp
  refuse_if_symlink "$state"
  [ -f "$active" ] || return 0
  if [ -n "$context_window" ]; then
    tmp="$(mktemp "$settings_dir/.weave-context.XXXXXX")"
    jq --arg managed "$context_managed_model" '{had_model: has("model"), original: .model, managed: $managed}' "$active" >"$tmp"
    chmod 600 "$tmp"
    mv "$tmp" "$state"
    merged="$(jq --arg model "$context_managed_model" '.model = $model' "$active")"
  else
    [ -f "$state" ] || return 0
    merged="$(jq --slurpfile state "$state" --arg action "$action" --arg context_window "$context_window" '
      $state[0] as $s |
      if $action == "off" then
        if .model == $s.managed then
          if $s.had_model then .model = $s.original else del(.model) end
        else . end
      elif ($action == "install" or $action == "on") and has("model") == $s.had_model and .model == $s.original then .model = $s.managed
      else . end
    ' "$active")"
  fi
  tmp="$(mktemp "$settings_dir/.weave-context.XXXXXX")"
  printf '%s\n' "$merged" >"$tmp"
  chmod 600 "$tmp"
  mv "$tmp" "$active"
  if [ -n "$context_window" ]; then
    ok "Claude Code model set to $context_managed_model; automatic compaction stays enabled. Restart Claude Code."
    if [ "$scope" = "project" ] && [ -z "$install_dir" ]; then
      gitignore_add ".claude/.weave-context-window.json"
    fi
  fi
}

toggle_claude() {
  local parked="$settings_dir/.weave-parked.json"
  local proj="false" active committed_base local_base parked_env merged
  if [ "$scope" = "project" ] && [ -z "$install_dir" ]; then
    proj="true"
    active="$local_settings_file"
  else
    active="$settings_file"
  fi
  # Symlink containment for the parked sidecar: project/--dir paths come from a
  # possibly-hostile repo, and `off` writes $parked via shell redirection (which
  # follows symlinks). A repo could pre-place it as a symlink to clobber an
  # arbitrary file or siphon the router-key-bearing parked data. The config
  # files themselves are already guarded during path resolution; this covers the
  # sidecar. User scope ($HOME) is trusted, matching the installer.
  if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
    refuse_if_symlink "$parked"
  fi
  local parked_present="false"
  if [ -f "$parked" ]; then parked_present="true"; fi
  committed_base="$(json_get "$settings_file" '.env.ANTHROPIC_BASE_URL')"

  case "$mode" in
    status)
      local on_hint="on --claude"
      local effective_base="$committed_base" key_settings_file="$settings_file" status_label="Claude Code"
      [ "$scope" = "project" ] && on_hint="on --claude --scope project"
      if [ "$scope" = "project" ]; then
        status_label="Claude Code (project)"
        if [ -f "$local_settings_file" ] && jq -e '.env | has("ANTHROPIC_BASE_URL")' "$local_settings_file" >/dev/null 2>&1; then
          effective_base="$(json_get "$local_settings_file" '.env.ANTHROPIC_BASE_URL')"
        fi
        if [ -f "$local_settings_file" ] && jq -e '.env | has("ANTHROPIC_CUSTOM_HEADERS")' "$local_settings_file" >/dev/null 2>&1; then
          key_settings_file="$local_settings_file"
        fi
      fi
      if router_shaped_url "$effective_base"; then
        if claude_key_present "$key_settings_file"; then
          ok "$status_label: ${C_BOLD}on${C_RESET} in saved settings — endpoint $effective_base."
        else
          warn "$status_label: router key header is missing from active settings — Weave-key authentication is not configured; other authentication methods are not checked."
        fi
      elif [ "$parked_present" = "true" ]; then
        ok "Claude Code: ${C_BOLD}off${C_RESET} in saved settings — direct to Anthropic. Run '$on_hint' to re-enable."
      elif [ -n "$effective_base" ]; then
        ok "$status_label: ${C_BOLD}off${C_RESET} in saved settings — direct to Anthropic. Run '$on_hint' to re-enable."
      else
        info "$status_label: not configured for the router in this scope."
      fi
      ;;
    off)
      if [ "$parked_present" = "true" ]; then
        ok "Claude Code is already off — nothing to do."
        return 0
      fi
      if ! router_shaped_url "$committed_base"; then
        info "Claude Code isn't configured for the router. Run the installer first."
        return 0
      fi
      apply_claude_context_window off "$active"
      if [ "$proj" = "true" ]; then
        # Park the whole local env (carries the key header), then override the
        # base URL to Anthropic in the local file only — committed settings.json
        # is never touched, so this stays out of `git diff`.
        if [ -f "$local_settings_file" ]; then
          jq '{env: (.env // {}), weave_auto_selected: (.model == "weave-auto" or .model == "weave-auto[1m]")}' "$local_settings_file" >"$parked"
          merged="$(jq '.env = ((.env // {} | del(.ANTHROPIC_CUSTOM_HEADERS, .CLAUDE_CODE_AUTO_MODE_SERVER)) + {ANTHROPIC_BASE_URL: "https://api.anthropic.com"}) | '"$CLAUDE_WEAVE_AUTO_STRIP_JQ" "$local_settings_file")"
        else
          printf '{"env":{}}\n' >"$parked"
          merged='{"env":{"ANTHROPIC_BASE_URL":"https://api.anthropic.com"}}'
        fi
        printf '%s\n' "$merged" >"$local_settings_file"
        # A Weave Auto default inherited from user scope would reach Anthropic
        # directly, so pin a real model locally while off.
        local inherited_model
        inherited_model="$(json_get "$settings_file" '.model')"
        [ -n "$inherited_model" ] || inherited_model="$(json_get "$HOME/.claude/settings.json" '.model')"
        if [ -z "$(json_get "$local_settings_file" '.model')" ] && { [ "$inherited_model" = "weave-auto" ] || [ "$inherited_model" = "weave-auto[1m]" ]; }; then
          merged="$(jq '.model = "opus"' "$local_settings_file")"
          printf '%s\n' "$merged" >"$local_settings_file"
          merged="$(jq '.off_pin = "opus"' "$parked")"
          printf '%s\n' "$merged" >"$parked"
        fi
        chmod 600 "$local_settings_file" "$parked"
        gitignore_add ".claude/.weave-parked.json"
      else
        # Park just the router-owned env keys, then strip them so Claude Code
        # falls back to its own Anthropic login.
        jq '{env: ((.env // {}) | {ANTHROPIC_BASE_URL, ANTHROPIC_CUSTOM_HEADERS, ENABLE_TOOL_SEARCH, CLAUDE_CODE_AUTO_MODE_SERVER} | with_entries(select(.value != null))), weave_auto_selected: (.model == "weave-auto" or .model == "weave-auto[1m]")}' "$settings_file" >"$parked"
        chmod 600 "$parked"
        merged="$(jq '(.env // {}) |= del(.ANTHROPIC_BASE_URL, .ANTHROPIC_CUSTOM_HEADERS, .ENABLE_TOOL_SEARCH, .CLAUDE_CODE_AUTO_MODE_SERVER)
                      | (if (.env // {} | length) == 0 then del(.env) else . end) | '"$CLAUDE_WEAVE_AUTO_STRIP_JQ" "$settings_file")"
        printf '%s\n' "$merged" >"$settings_file"
      fi
      ok "Claude Code is ${C_BOLD}off${C_RESET} (direct to Anthropic). Restart Claude Code for it to take effect."
      report_client_event off
      ;;
    on)
      if [ "$parked_present" != "true" ]; then
        # Project scope can still carry a direct-override in settings.local.json
        # even with no sidecar (e.g. the parked file was deleted by hand). That
        # override wins over the committed router URL, so traffic is really
        # going direct — drop it so "on" matches what "status" reports, instead
        # of falsely claiming we're already on.
        if [ "$proj" = "true" ]; then
          local_base="$(json_get "$local_settings_file" '.env.ANTHROPIC_BASE_URL')"
          if [ -n "$local_base" ] && ! router_shaped_url "$local_base"; then
            # We're off, but the parked sidecar is gone. The router key header
            # lives only in the local file / sidecar in project scope — never in
            # committed settings.json — so we can only re-enable cleanly if the
            # header survived in the local file. If it didn't, clearing the
            # override would point Claude Code at the router with no auth
            # (401s); leave the working direct setup in place and tell the user
            # to reinstall instead of faking success.
            if claude_key_present "$local_settings_file"; then
              merged="$(jq '(.env // {}) |= del(.ANTHROPIC_BASE_URL)
                            | (if (.env // {} | length) == 0 then del(.env) else . end)' "$local_settings_file")"
              printf '%s\n' "$merged" >"$local_settings_file"
              chmod 600 "$local_settings_file"
              ok "Claude Code is ${C_BOLD}on${C_RESET} (routing through the Weave Router). Restart Claude Code for it to take effect."
              report_client_event on
            else
              warn "Claude Code is off and the parked router key is missing (its sidecar was deleted). Re-run the installer to restore the router key — leaving the current direct-to-Anthropic setup in place so requests don't fail auth."
            fi
            return 0
          fi
        fi
        # No direct override (or user scope). "On" requires both the router URL
        # and the key header — a committed router URL with no local key (e.g. a
        # fresh clone) can't authenticate, so don't claim it's already on.
        if ! router_shaped_url "$committed_base"; then
          warn "No parked router config found. Run the installer to set up Claude Code."
        elif claude_key_present "$active"; then
          ok "Claude Code is already on — nothing to do."
        else
          # $active is settings.local.json in project scope, settings.json for
          # user/--dir — name the right file so the hint isn't misleading.
          warn "Router URL is set but the router key is missing — run the installer to add your key (written to $(basename "$active"))."
        fi
        return 0
      fi
      # Sidecar present: restore it — but only if the result actually carries
      # the router key. An off that ran with an empty/absent settings.local.json
      # parks {"env":{}}; blindly restoring that would drop the direct override
      # and leave the committed router URL unauthenticated while printing
      # success. Refuse that and tell the user to reinstall.
      parked_env="$(jq -c '.env // {}' "$parked")"
      parked_has_key="false"
      if printf '%s' "$parked_env" | jq -e '(.ANTHROPIC_CUSTOM_HEADERS // "") | test("X-Weave-Router-Key")' >/dev/null 2>&1; then
        parked_has_key="true"
      fi
      if [ "$parked_has_key" != "true" ] && ! claude_key_present "$active"; then
        warn "Can't re-enable: the parked config has no router key (it was created without one). Re-run the installer to set up your router key — leaving the current direct-to-Anthropic setup in place."
        return 0
      fi
      merged="$(jq --argjson p "$parked_env" '.env = (((.env // {}) | del(.ANTHROPIC_BASE_URL)) + $p) | .env |= (if .CLAUDE_CODE_AUTO_MODE_SERVER == "0" then del(.CLAUDE_CODE_AUTO_MODE_SERVER) else . end)' "$active")"
      printf '%s\n' "$merged" >"$active"
      [ "$proj" = "true" ] && chmod 600 "$active"
      local off_pin
      off_pin="$(jq -r '.off_pin // empty' "$parked")"
      if [ -n "$off_pin" ] && [ "$(json_get "$active" '.model')" = "$off_pin" ]; then
        merged="$(jq 'del(.model)' "$active")"
        printf '%s\n' "$merged" >"$active"
      fi
      if [ "$(jq -r '.weave_auto_selected // false' "$parked")" = "true" ]; then
        apply_claude_weave_auto "$active" true
      else
        apply_claude_weave_auto "$active" false
      fi
      apply_claude_context_window on "$active"
      rm -f "$parked"
      ok "Claude Code is ${C_BOLD}on${C_RESET} (routing through the Weave Router). Restart Claude Code for it to take effect."
      report_client_event on
      ;;
  esac
}

codex_routing_state() {
  local f="$codex_config_file"
  if [ ! -f "$f" ]; then
    printf 'absent\n'
    return 0
  fi
  awk '
    /^[[:space:]]*\[[[:space:]]*model_providers[[:space:]]*\.[[:space:]]*weave[[:space:]]*\]/ { has_weave = 1 }
    /^[[:space:]]*\[/ { in_section = 1 }
    !in_section && /^[[:space:]]*model_provider[[:space:]]*=[[:space:]]*"weave"[[:space:]]*$/ { active_weave = 1 }
    !in_section && /^[[:space:]]*model_provider[[:space:]]*=/ { has_active_provider = 1 }
    END {
      if (!has_weave) print "absent"
      else if (active_weave) print "on"
      else print (has_active_provider ? "absent" : "off")
    }
  ' "$f"
}

toggle_codex() {
  local f="$codex_config_file" state tmp
  state="$(codex_routing_state)"

  case "$mode" in
    status)
      case "$state" in
        on)  ok "Codex: ${C_BOLD}on${C_RESET} — routing through the Weave Router." ;;
        off) ok "Codex: ${C_BOLD}off${C_RESET} — using Codex's default provider. Run 'on --codex' to re-enable." ;;
        *)   info "Codex: not configured for the router. Run the installer first." ;;
      esac
      ;;
    off)
      if [ "$state" = "absent" ]; then info "Codex isn't configured for the router. Run the installer first."; return 0; fi
      if [ "$state" = "off" ]; then ok "Codex is already off — nothing to do."; return 0; fi
      tmp="$(mktemp -t weave-codex-toggle.XXXXXX)"
      awk '
        /^[[:space:]]*\[/ { in_section = 1 }
        !in_section && /^[[:space:]]*model_provider[[:space:]]*=[[:space:]]*"weave"[[:space:]]*$/ {
          print "# " $0 "  # weave-router: off (run on to re-enable)"; next
        }
        !in_section && /^[[:space:]]*model[[:space:]]*=[[:space:]]*"weave-auto"[[:space:]]*$/ {
          print "# " $0 "  # weave-router: off (run on to re-enable)"; next
        }
        {print}
      ' "$f" >"$tmp" && mv "$tmp" "$f"
      chmod 600 "$f"
      if [ -f "$codex_status_file" ] && grep -Fq '<!-- weave-router managed codex status -->' "$codex_status_file"; then
        "$codex_status_file" --off >/dev/null 2>&1 || true
      fi
      ok "Codex is ${C_BOLD}off${C_RESET} (default provider). Takes effect on your next 'codex' run."
      report_client_event off
      ;;
    on)
      if [ "$state" = "absent" ]; then warn "No managed Weave block in $f. Run the installer to set up Codex."; return 0; fi
      if [ "$state" = "on" ]; then ok "Codex is already on — nothing to do."; return 0; fi
      tmp="$(mktemp -t weave-codex-toggle.XXXXXX)"
      local has_top_model="false"
      if awk '
        /^[[:space:]]*\[/ { in_section = 1 }
        !in_section && /^[[:space:]]*model[[:space:]]*=/ { found = 1 }
        END { exit(found ? 0 : 1) }
      ' "$f"; then
        has_top_model="true"
      fi
      awk -v has_top_model="$has_top_model" '
        function add_missing_settings() {
          if (!restored_provider) print "model_provider = \"weave\""
          if (has_top_model != "true" && !restored_model) print "model = \"weave-auto\""
        }
        /^[[:space:]]*\[/ {
          if (!in_section) add_missing_settings()
          in_section = 1
        }
        !in_section && /^[[:space:]]*#[[:space:]]*model_provider[[:space:]]*=[[:space:]]*"weave".*weave-router: off/ {
          if (!restored_provider) {
            print "model_provider = \"weave\""
            restored_provider = 1
          }
          next
        }
        !in_section && /^[[:space:]]*#[[:space:]]*model[[:space:]]*=[[:space:]]*"weave-auto".*weave-router: off/ {
          if (has_top_model != "true" && !restored_model) {
            print "model = \"weave-auto\""
            restored_model = 1
          }
          next
        }
        {print}
        END { if (!in_section) add_missing_settings() }
      ' "$f" >"$tmp" && mv "$tmp" "$f"
      chmod 600 "$f"
      if [ -f "$codex_status_file" ] && grep -Fq '<!-- weave-router managed codex status -->' "$codex_status_file"; then
        "$codex_status_file" --on >/dev/null 2>&1 || true
      fi
      ok "Codex is ${C_BOLD}on${C_RESET} (routing through the Weave Router). Takes effect on your next 'codex' run."
      report_client_event on
      ;;
  esac
}

toggle_opencode() {
  local f="$opencode_config_file" parked="$opencode_dir/.weave-parked.json"
  local model="" direct_model="" router_model="weave/auto" has_weave="false" parked_present="false" on="false" merged model_id
  # Symlink containment for the parked sidecar — `off` writes it via shell
  # redirection; a hostile project repo could pre-place it as a symlink. The
  # opencode.json itself is already guarded during path resolution.
  if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
    refuse_if_symlink "$parked"
  fi
  if [ -f "$parked" ]; then
    parked_present="true"
    direct_model="$(json_get "$parked" '.direct_model')"
    router_model="$(jq -r '.router_model // .model // "weave/auto"' "$parked" 2>/dev/null || echo "weave/auto")"
  fi
  if [ -f "$f" ]; then
    model="$(json_get "$f" '.model')"
    if [ "$(jq -r '((.provider // {}) | has("weave"))' "$f" 2>/dev/null || true)" = "true" ]; then has_weave="true"; fi
  fi
  case "$model" in weave/* | weave-codex/*) on="true" ;; esac

  case "$mode" in
    status)
      if [ "$on" = "true" ]; then
        ok "opencode: ${C_BOLD}on${C_RESET} — default model is $model (via the Weave Router)."
      elif [ "$has_weave" = "true" ] || [ "$parked_present" = "true" ]; then
        ok "opencode: ${C_BOLD}off${C_RESET} — not using the Weave Router model. Run 'on --opencode' to re-enable."
      else
        info "opencode: not configured for the router. Run the installer first."
      fi
      ;;
    off)
      if [ "$on" != "true" ]; then
        if [ "$has_weave" = "true" ]; then ok "opencode is already off — nothing to do."; else info "opencode isn't configured for the router. Run the installer first."; fi
        return 0
      fi
      router_model="$model"
      jq -n --arg direct "$direct_model" --arg router "$router_model" \
        '{direct_model: $direct, router_model: $router}' >"$parked"
      chmod 600 "$parked"
      if [ -n "$direct_model" ]; then
        merged="$(jq --arg model "$direct_model" '.model = $model' "$f")"
      else
        merged="$(jq 'del(.model)' "$f")"
      fi
      printf '%s\n' "$merged" >"$f"
      chmod 600 "$f"
      gitignore_add ".weave-parked.json"
      if [ -n "$direct_model" ]; then
        ok "opencode is ${C_BOLD}off${C_RESET} — restored $direct_model. Takes effect on your next opencode run."
      else
        ok "opencode is ${C_BOLD}off${C_RESET} — choose a direct model with /models. Takes effect on your next opencode run."
      fi
      report_client_event off
      ;;
    on)
      if [ "$on" = "true" ]; then ok "opencode is already on — nothing to do."; return 0; fi
      if [ "$has_weave" != "true" ]; then
        warn "opencode isn't configured for the router. Run the installer first."
        return 0
      fi
      case "$model" in ""|weave/*|weave-codex/*) ;; *) direct_model="$model" ;; esac
      case "$router_model" in
        weave/*)
          model_id="${router_model#weave/}"
          if ! jq -e --arg id "$model_id" '(.provider.weave.models // {}) | has($id)' "$f" >/dev/null 2>&1; then
            router_model="weave/auto"
          fi
          ;;
        *) router_model="weave/auto" ;;
      esac
      merged="$(jq --arg model "$router_model" '.model = $model' "$f")"
      printf '%s\n' "$merged" >"$f"
      chmod 600 "$f"
      jq -n --arg direct "$direct_model" --arg router "$router_model" \
        '{direct_model: $direct, router_model: $router}' >"$parked"
      chmod 600 "$parked"
      gitignore_add ".weave-parked.json"
      ok "opencode is ${C_BOLD}on${C_RESET} (default model $router_model via the Weave Router). Takes effect on your next opencode run."
      report_client_event on
      ;;
  esac
}

# toggle_copilot flips Copilot CLI's default model between weave/auto and the
# model it had before. The weave provider stays in providers.json either way,
# so weave/auto remains selectable from /model while off.
toggle_copilot() {
  local current="" direct="" has_weave="false" on="false" merged
  if [ -f "$copilot_settings_file" ]; then
    current="$(json_get "$copilot_settings_file" '.model')"
  fi
  if [ -f "$copilot_parked_file" ]; then
    direct="$(json_get "$copilot_parked_file" '.direct_model')"
  fi
  if [ -f "$copilot_providers_file" ] \
     && [ "$(jq -r '[(.providers // [])[] | select(.name == "weave")] | length > 0' "$copilot_providers_file" 2>/dev/null || true)" = "true" ]; then
    has_weave="true"
  fi
  case "$current" in weave/*) on="true" ;; esac

  case "$mode" in
    status)
      if [ "$on" = "true" ]; then
        ok "Copilot CLI: ${C_BOLD}on${C_RESET} — default model is $current (via the Weave Router)."
      elif [ "$has_weave" = "true" ]; then
        ok "Copilot CLI: ${C_BOLD}off${C_RESET} — weave/auto is still in /model. Run 'on --copilot' to make it the default."
      else
        info "Copilot CLI: not configured for the router. Run the installer first."
      fi
      ;;
    off)
      if [ "$on" != "true" ]; then
        if [ "$has_weave" = "true" ]; then ok "Copilot CLI is already off — nothing to do."; else info "Copilot CLI isn't configured for the router. Run the installer first."; fi
        return 0
      fi
      if [ -n "$direct" ]; then
        merged="$(jq --arg model "$direct" '.model = $model' "$copilot_settings_file")"
      else
        merged="$(jq 'del(.model)' "$copilot_settings_file")"
      fi
      printf '%s\n' "$merged" >"$copilot_settings_file"
      if [ -n "$direct" ]; then
        ok "Copilot CLI is ${C_BOLD}off${C_RESET} — default model restored to $direct. weave/auto stays in /model."
      else
        ok "Copilot CLI is ${C_BOLD}off${C_RESET} — back to Copilot's default model. weave/auto stays in /model."
      fi
      report_client_event off
      ;;
    on)
      if [ "$on" = "true" ]; then ok "Copilot CLI is already on — nothing to do."; return 0; fi
      if [ "$has_weave" != "true" ]; then
        warn "Copilot CLI isn't configured for the router. Run the installer first."
        return 0
      fi
      set_copilot_default_model
      ok "Copilot CLI is ${C_BOLD}on${C_RESET} (default model weave/auto via the Weave Router). Takes effect on your next copilot run."
      report_client_event on
      ;;
  esac
}

# ---------- model selection ----------
#
# `models` reads and edits the installation's model/provider selection through
# the router's /admin/v1 API — the same lists the router dashboard's settings
# page renders, backed by the same columns. Nothing local is written: the
# endpoint and router key are read out of the install already on disk so a
# self-hosted install talks to its own router with its own key.
#
# The Weave-hosted router runs in `managed` mode and mounts no /admin/v1 at
# all — there model selection belongs to the organization and is edited in the
# Weave dashboard. That surfaces as a 404, which reads (for a list) as "fall
# back to the public catalog and say where to edit" and (for an edit) as a
# refusal naming the dashboard.

# Public, unauthed catalog of everything the router can route to. Mounted in
# both deployment modes, so it is the one listing that always works. The scope
# is explicit because the unscoped listing is a serving roster, which a managed
# router cannot resolve without an admitted request.
MODELS_CATALOG_PATH="/v1/router/models?scope=catalog"
MODELS_DASHBOARD_URL="https://app.weaveos.com/organization/settings/weave-router/models"
SUBSCRIPTIONS_DASHBOARD_URL="https://app.weaveos.com/home/router/settings/subscriptions"

# Set by models_api on every call.
models_http_status=""
models_http_body=""

# models_api METHOD PATH [JSON_BODY] — call the router and capture status+body.
# The key rides in on stdin (curl --header @-) rather than a -H argument so it
# never appears in the process arg list, which any other local user can read.
models_api() {
  local method="$1" path="$2" body="${3:-}"
  local out request_body request_headers status=""
  out="$(mktemp)" || { err "Could not create a temp file."; exit 1; }
  request_headers="$(mktemp)" || { rm -f "$out"; err "Could not create a temp file."; exit 1; }
  chmod 600 "$request_headers"
  printf '%s: %s\n' "$router_key_header" "$api_key" >"$request_headers"
  [ -z "${models_user_email:-}" ] || printf 'X-Weave-User-Email: %s\n' "$models_user_email" >>"$request_headers"
  if [ -n "$body" ]; then
    request_body="$(mktemp)" || { rm -f "$out" "$request_headers"; err "Could not create a temp file."; exit 1; }
    chmod 600 "$request_body"
    printf '%s' "$body" >"$request_body"
    status="$(curl -sS --max-time 20 -X "$method" \
             -H 'Content-Type: application/json' --data-binary "@$request_body" \
             --header "@$request_headers" -o "$out" -w '%{http_code}' "$base_url$path" 2>/dev/null)" || status=""
    rm -f "$request_body"
  else
    status="$(curl -sS --max-time 20 -X "$method" \
             --header "@$request_headers" -o "$out" -w '%{http_code}' "$base_url$path" 2>/dev/null)" || status=""
  fi
  rm -f "$request_headers"
  models_http_status="$status"
  models_http_body="$(cat "$out" 2>/dev/null || true)"
  rm -f "$out"
  case "$models_http_status" in
    2*) return 0 ;;
    *)  return 1 ;;
  esac
}

# models_api_error prints the router's own `error` field, when it sent one.
models_api_error() {
  printf '%s' "$models_http_body" | jq -r '.error // empty' 2>/dev/null || true
}

# shared_key_login_hint explains why a shared team key cannot enroll a seat: it
# names no person, so the seat has no owner. The signed-in web flow does.
shared_key_login_hint() {
  err "This Router key is a shared team key, so it can't tell whose subscription to connect."
  if hosted_router; then
    printf '  Manage your Claude or ChatGPT seats while signed in to Weave: %s\n' "$SUBSCRIPTIONS_DASHBOARD_URL" >&2
  else
    printf '  This router connects subscription seats only through a personal key tied to one person.\n' >&2
  fi
}

# hosted_router reports whether $base_url is Weave's hosted router, where seats
# are connected by the person signed in to Weave rather than by a router key.
hosted_router() {
  case "$base_url" in
    "$HOSTED_BASE_URL"|"$LEGACY_HOSTED_BASE_URL"|"$BETA_HOSTED_BASE_URL") return 0 ;;
    *) return 1 ;;
  esac
}

# run_login_in_browser hands seat enrollment to the Weave subscriptions page,
# which connects the seat to whoever is signed in. Router keys are org keys,
# so the terminal never decides whose seat it is.
run_login_in_browser() {
  local provider="$1" method="${2:-}" url
  url="$SUBSCRIPTIONS_DASHBOARD_URL?reconnect=$provider${method:+&method=$method}"
  info "Connect your subscription in the browser while signed in to Weave."
  printf '  If the browser does not open, visit:\n  %s\n' "$url"
  open_url_in_browser "$url" || true
}

# models_fail turns the status left by models_api into a message that says what
# to do next, then exits. $1 names the attempted operation.
models_fail() {
  local what="$1" detail repair_command
  detail="$(models_api_error)"
  case "$detail" in
    subscription_owner_unavailable|subscription_accounts_unavailable|subscription_account_update_failed|subscription_account_delete_failed)
      err "The router couldn't finish ${what} just now. Nothing changed; try again in a minute."
      exit 1 ;;
    subscription_account_not_found)
      err "No enrolled account has that id. Run 'npx $npm_package_name accounts list' to see the ids."
      exit 1 ;;
    subscription_account_rejected)
      err "The router didn't accept that sign-in. Run 'npx $npm_package_name login claude' or 'login codex' again."
      exit 1 ;;
    personal_identity_required)
      shared_key_login_hint
      exit 1 ;;
  esac
  case "$models_http_status" in
    ""|000)
      err "Could not reach the router at $base_url. Is it running?"
      ;;
    401|403)
      # Preserve policy errors; invalid_key needs local setup instructions.
      if [ -n "$detail" ] && [ "$detail" != "invalid_key" ]; then
        err "$detail"
      else
        err "Weave Router is not set up with a valid API key for $target in the $scope scope."
        printf '  The router at %s rejected the Router API key for this install (HTTP %s).\n' "$base_url" "$models_http_status" >&2
        repair_command="npx $npm_package_name --$target --scope $scope --rotate-key --base-url $(printf '%q' "$base_url")"
        [ -n "$install_dir" ] && repair_command="$repair_command --dir $(printf '%q' "$install_dir")"
        printf "  Run '%s' and paste the complete rk_... key from %s, then retry this command.\n" "$repair_command" "$base_url" >&2
        if [ -n "${WEAVE_ROUTER_KEY:-}" ]; then
          printf '  WEAVE_ROUTER_KEY is set and overrides saved keys; replace or unset it before retrying.\n' >&2
        fi
      fi
      ;;
    404)
      err "This router does not expose the model-selection API, so $what is not available here."
      printf "  %sWeave-hosted routers keep model selection with the organization — edit it at %s%s\n" \
        "$C_DIM" "$MODELS_DASHBOARD_URL" "$C_RESET" >&2
      printf "  %sSelf-hosted? Update the router to a build that serves /admin/v1/models.%s\n" \
        "$C_DIM" "$C_RESET" >&2
      ;;
    *)
      case "$detail" in
        "")
          case "$models_http_status" in
            5*) err "The router had a problem with ${what} (HTTP $models_http_status). Try again in a minute; 'npx $npm_package_name status' shows whether it's reachable." ;;
            *)  err "$what failed (HTTP $models_http_status)." ;;
          esac
          ;;
        *) err "$what failed (HTTP $models_http_status): $detail" ;;
      esac
      ;;
  esac
  exit 1
}

# models_render_list prints the [{model,provider,enabled}] payload as a
# provider-grouped checklist. The API sorts by provider then model, which is
# what group_by needs, and what keeps two runs comparable.
models_render_list() {
  local payload="$1" total enabled
  total="$(printf '%s' "$payload" | jq 'length')"
  enabled="$(printf '%s' "$payload" | jq '[.[] | select(.enabled)] | length')"
  printf "%s%sWeave Router models%s %s· %s%s\n" "$C_BOLD" "$C_BRAND" "$C_RESET" "$C_DIM" "$base_url" "$C_RESET"
  printf "%s%s of %s enabled%s\n\n" "$C_DIM" "$enabled" "$total" "$C_RESET"
  printf '%s' "$payload" | jq -r --arg on "$C_GREEN" --arg off "$C_DIM" --arg reset "$C_RESET" --arg bold "$C_BOLD" '
    group_by(.provider)[]
    | ($bold + .[0].provider + $reset),
      (.[] | if .enabled
             then "  " + $on + "[x]" + $reset + " " + .model
             else "  " + $off + "[ ] " + .model + $reset
             end)
  '
}

# models_render_providers prints the [{provider,enabled}] payload.
models_render_providers() {
  local payload="$1"
  printf "%s%sWeave Router providers%s %s· %s%s\n\n" "$C_BOLD" "$C_BRAND" "$C_RESET" "$C_DIM" "$base_url" "$C_RESET"
  printf '%s' "$payload" | jq -r --arg on "$C_GREEN" --arg off "$C_DIM" --arg reset "$C_RESET" '
    .[] | if .enabled
          then "  " + $on + "[x]" + $reset + " " + .provider
          else "  " + $off + "[ ] " + .provider + $reset
          end
  '
}

# models_print_preferred appends the priority ranking when one is set. Absent
# is the norm (the router picks per turn), so silence is the right output.
models_print_preferred() {
  models_api GET "/admin/v1/preferred-models" || return 0
  local list
  list="$(printf '%s' "$models_http_body" | jq -r '(.preferred // []) | join(" > ")' 2>/dev/null || true)"
  [ -n "$list" ] || return 0
  printf "\n%sPreferred order:%s %s\n" "$C_DIM" "$C_RESET" "$list"
}

# models_list_catalog is the read-only fallback for a router with no
# model-selection API: list what it can route to and say where to change it.
# Deliberately not rendered as a checklist — this endpoint reports the deployed
# catalog, not the installation's selection, so marking every row [x] would
# claim models are enabled that the dashboard may well have excluded.
#
# $1 selects what to print from the same catalog payload: "models" (the
# default) or "providers" — `models providers` hits this same 404 and must
# degrade the same way `models list` does rather than hard-failing, since both
# are read-only listing commands.
models_list_catalog() {
  local what="${1:-models}"
  models_api GET "$MODELS_CATALOG_PATH" || models_fail "listing $what"
  if [ "$models_json" = "true" ]; then
    if [ "$what" = "providers" ]; then
      printf '%s' "$models_http_body" | jq -c '[.models[].provider] | unique'
    else
      printf '%s\n' "$models_http_body"
    fi
    return 0
  fi
  printf "%s%sWeave Router %s%s %s· %s%s\n" "$C_BOLD" "$C_BRAND" "$what" "$C_RESET" "$C_DIM" "$base_url" "$C_RESET"
  printf "Your organization picks which of these are on in the Weave dashboard: %s%s%s\n" "$C_BOLD" "$MODELS_DASHBOARD_URL" "$C_RESET"
  printf "%severything this router can route to%s\n\n" "$C_DIM" "$C_RESET"
  if [ "$what" = "providers" ]; then
    printf '%s' "$models_http_body" | jq -r '[.models[].provider] | unique[] | "  " + .'
  else
    printf '%s' "$models_http_body" | jq -r --arg reset "$C_RESET" --arg bold "$C_BOLD" '
      .models | group_by(.provider)[]
      | ($bold + .[0].provider + $reset),
        (.[] | "  " + .model)
    '
  fi
  printf "\n%sThis list is everything the router supports, not what your organization has turned on.%s\n" "$C_DIM" "$C_RESET"
}

models_list() {
  if ! models_api GET "/admin/v1/models"; then
    # Only a missing API is worth degrading for; anything else is a real error.
    [ "$models_http_status" = "404" ] || models_fail "listing models"
    models_list_catalog models
    return 0
  fi
  if [ "$models_json" = "true" ]; then
    printf '%s\n' "$models_http_body"
    return 0
  fi
  models_render_list "$models_http_body"
  models_print_preferred
  printf "\n%sEnable a model:%s  npx $npm_package_name models enable <id> --%s\n" "$C_DIM" "$C_RESET" "$target"
  printf "%sDisable a model:%s npx $npm_package_name models disable <id> --%s\n" "$C_DIM" "$C_RESET" "$target"
}

models_providers_list() {
  if ! models_api GET "/admin/v1/providers"; then
    # Same 404 degrade as models_list: a router with no model-selection API
    # still answers the unauthed catalog, and this is a read-only listing
    # command same as `models list` — no reason to hard-fail one and not
    # the other.
    [ "$models_http_status" = "404" ] || models_fail "listing providers"
    models_list_catalog providers
    return 0
  fi
  if [ "$models_json" = "true" ]; then
    printf '%s\n' "$models_http_body"
    return 0
  fi
  models_render_providers "$models_http_body"
}

# models_toggle KIND ACTION IDS — flip one or more models/providers on or off.
# Each id is its own request so a typo in the third id can't roll back the two
# that already applied, and so the report names exactly what changed.
models_toggle() {
  local kind="$1" action="$2" ids="$3"
  local path body id label doing
  case "$kind" in
    model)    path="/admin/v1/excluded-models"    ; label="model"    ;;
    provider) path="/admin/v1/excluded-providers" ; label="provider" ;;
  esac
  # Enabling means dropping the id from the exclusion list, disabling means
  # adding it — the API's remove/add endpoints, inverted here so the CLI reads
  # the way the dashboard's checkboxes do.
  doing="disabling"
  if [ "$action" = "enable" ]; then
    doing="enabling"
    path="$path/remove"
  fi

  # Fed by a here-string, not a pipe: a pipe would run the loop in a subshell
  # where models_fail's exit only kills that subshell.
  while IFS= read -r id; do
    [ -n "$id" ] || continue
    body="$(jq -nc --arg v "$id" --arg k "$label" '{($k): $v}')"
    if ! models_api POST "$path" "$body"; then
      models_fail "$doing $label '$id'"
    fi
    # Under --json the router's own response body is the output: a scripted
    # caller parses stdout, and printing prose there makes it report a parse
    # failure for a mutation that already succeeded.
    if [ "$models_json" = "true" ]; then
      printf '%s\n' "$models_http_body"
    elif [ "$action" = "enable" ]; then
      printf "%s✓%s %s %s%s%s is enabled\n" "$C_GREEN" "$C_RESET" "$label" "$C_BOLD" "$id" "$C_RESET"
    else
      printf "%s✓%s %s %s%s%s is disabled — the router will not pick it\n" "$C_GREEN" "$C_RESET" "$label" "$C_BOLD" "$id" "$C_RESET"
    fi
  done <<<"$ids"
}

# models_prefer replaces the priority ranking outright (the API's PUT), because
# a ranking is an ordering: appending one id at a time can't express "this one
# first". `clear` drops it and returns the installation to plain routing.
models_prefer() {
  local ids="$1" body stored
  if [ "$ids" = "clear" ] || [ "$ids" = "none" ]; then
    body='{"preferred":[]}'
  else
    body="$(printf '%s' "$ids" | jq -c -R -s '{preferred: (split("\n") | map(select(length > 0)))}')"
  fi
  models_api PUT "/admin/v1/preferred-models" "$body" || models_fail "setting the preferred-model ranking"
  if [ "$models_json" = "true" ]; then
    printf '%s\n' "$models_http_body"
    return 0
  fi
  stored="$(printf '%s' "$models_http_body" | jq -r '(.preferred // []) | join(" > ")')"
  if [ -n "$stored" ]; then
    printf "%s✓%s Preferred order: %s\n" "$C_GREEN" "$C_RESET" "$stored"
  else
    printf "%s✓%s Preferred-model ranking cleared.\n" "$C_GREEN" "$C_RESET"
  fi
}

models_usage() {
  # Echo back the client the caller actually named, so a Codex user is never
  # told to run a command that would target (or create) a Claude Code install.
  local c="--${target}"
  err "$1"
  printf '%s\n' \
    "  npx $npm_package_name models $c                          # list models" \
    "  npx $npm_package_name models enable  <id> [<id>…] $c" \
    "  npx $npm_package_name models disable <id> [<id>…] $c" \
    "  npx $npm_package_name models providers $c                # list providers" \
    "  npx $npm_package_name models providers disable <name> $c" \
    "  npx $npm_package_name models prefer <id> [<id>…] $c      # ranking ('clear' to drop)" >&2
  exit 2
}

run_models() {
  local verb operands
  verb="$(printf '%s' "$models_args" | head -n 1)"
  operands="$(printf '%s' "$models_args" | tail -n +2)"

  # `models providers …` shifts one more word: the sub-verb is the second word.
  case "$verb" in
    ""|list)
      [ -z "$operands" ] || models_usage "'models $verb' takes no arguments."
      models_list
      ;;
    enable|disable)
      [ -n "$operands" ] || models_usage "'models $verb' needs at least one model id."
      models_toggle model "$verb" "$operands"
      ;;
    prefer)
      [ -n "$operands" ] || models_usage "'models prefer' needs model ids, or 'clear'."
      models_prefer "$operands"
      ;;
    providers)
      local sub rest
      sub="$(printf '%s' "$operands" | head -n 1)"
      rest="$(printf '%s' "$operands" | tail -n +2)"
      case "$sub" in
        ""|list)
          models_providers_list
          ;;
        enable|disable)
          [ -n "$rest" ] || models_usage "'models providers $sub' needs at least one provider name."
          models_toggle provider "$sub" "$rest"
          ;;
        *)
          models_usage "Unknown providers sub-command: '$sub'."
          ;;
      esac
      ;;
    *)
      models_usage "Unknown models sub-command: '$verb'."
      ;;
  esac
}

run_accounts() {
  local verb operands id
  verb="$(printf '%s' "$models_args" | head -n 1)"
  operands="$(printf '%s' "$models_args" | tail -n +2)"
  case "$verb" in
    ""|list)
      [ -z "$operands" ] || { err "'accounts list' takes no arguments."; exit 2; }
      models_api GET "/v1/subscriptions/accounts" || models_fail "listing subscription accounts"
      if [ "$models_json" = "true" ]; then
        printf '%s\n' "$models_http_body"
      else
        printf '%s\n' "$models_http_body" | jq -r '.[] | "\(.id)\t\(.provider)\t\(.external_account_id)" + (if (.display_name // "") != "" then "\t" + .display_name else "" end) + "\t" + (if .enabled then "enabled" else "disabled" end) + "\t" + (if .cooldown_until then "cooldown until " + .cooldown_until else "ready" end)'
      fi
      ;;
    disable|remove)
      [ -n "$operands" ] || { err "'accounts $verb' needs at least one account id."; exit 2; }
      while IFS= read -r id; do
        [ -n "$id" ] || continue
        if [ "$verb" = "disable" ]; then
          models_api PATCH "/v1/subscriptions/accounts/$id" '{"enabled":false}' || models_fail "disabling account '$id'"
        else
          models_api DELETE "/v1/subscriptions/accounts/$id" || models_fail "removing account '$id'"
        fi
        printf '%s\n' "Account $id $verb'd."
      done <<<"$operands"
      ;;
    *)
      err "Unknown accounts sub-command: '$verb'."
      exit 2
      ;;
  esac
}

oauth_base64url() {
  openssl base64 -A | tr '+/' '-_' | tr -d '='
}

# open_url_in_browser asks the operating system to open a URL with the user's
# default browser. Keep this best-effort: a successful install must not be
# rolled back just because a headless shell has no browser opener available.
open_url_in_browser() {
  local url="$1" os
  os="$(uname -s 2>/dev/null || printf '')"
  case "$os" in
    Darwin*)
      command -v open >/dev/null 2>&1 || return 1
      open "$url" >/dev/null 2>&1
      ;;
    MINGW*|MSYS*|CYGWIN*)
      # explorer.exe can open a File Explorer window instead of the browser,
      # and cmd.exe /c start would parse URL query separators such as '&'.
      command -v rundll32.exe >/dev/null 2>&1 || return 1
      rundll32.exe url.dll,FileProtocolHandler "$url" >/dev/null 2>&1
      ;;
    *)
      # Honour $BROWSER first (as xdg-open itself does), so headless shells and
      # tests can point the installer at a harmless opener.
      if [ -n "${BROWSER:-}" ] && command -v "$BROWSER" >/dev/null 2>&1; then
        "$BROWSER" "$url" >/dev/null 2>&1
        return
      fi
      command -v xdg-open >/dev/null 2>&1 || return 1
      xdg-open "$url" >/dev/null 2>&1
      ;;
  esac
}

open_return_url_if_verified() {
  [ "$mode" = "install" ] || return 0
  [ -n "$return_url" ] || return 0
  if [ "${install_verification_succeeded:-false}" != "true" ]; then
    warn "Skipping return URL because router verification did not complete successfully."
    return 0
  fi
  if open_url_in_browser "$return_url"; then
    info "Opened return URL in your browser: $return_url"
  else
    warn "Install succeeded, but no default-browser opener was available. Open this URL to continue: $return_url"
  fi
}

open_oauth_url() {
  local url="$1"
  printf '%s\n' "Open this URL to continue:" "$url"
  # Launch in the background, like sign_in_with_weave: browser launchers can stay
  # in the foreground until the browser exits, which would block the installer.
  open_url_in_browser "$url" </dev/null >/dev/null 2>&1 &
}

jwt_account_id() {
  local token="$1" payload padding decoded
  payload="$(printf '%s' "$token" | cut -d. -f2 | tr '_-' '/+')"
  padding=$(( (4 - ${#payload} % 4) % 4 ))
  while [ "$padding" -gt 0 ]; do payload="${payload}="; padding=$((padding - 1)); done
  decoded="$(printf '%s' "$payload" | base64 --decode 2>/dev/null || printf '%s' "$payload" | base64 -D 2>/dev/null || true)"
  printf '%s' "$decoded" | jq -r '.chatgpt_account_id // .["https://api.openai.com/auth"].chatgpt_account_id // .organizations[0].id // empty' 2>/dev/null || true
}

jwt_account_label() {
  local token="$1" payload padding decoded
  payload="$(printf '%s' "$token" | cut -d. -f2 | tr '_-' '/+')"
  padding=$(( (4 - ${#payload} % 4) % 4 ))
  while [ "$padding" -gt 0 ]; do payload="${payload}="; padding=$((padding - 1)); done
  decoded="$(printf '%s' "$payload" | base64 --decode 2>/dev/null || printf '%s' "$payload" | base64 -D 2>/dev/null || true)"
  printf '%s' "$decoded" | jq -r '
    def clean: if type == "string" then gsub("[[:cntrl:]]"; " ") | gsub("[[:space:]]+"; " ") | sub("^ +"; "") | sub(" +$"; "") else "" end;
    (.organizations[0].name // .organizations[0].display_name // .organization.name // "" | clean) as $organization |
    (.email // .email_address // .["https://api.openai.com/profile"].email // .["https://api.openai.com/auth"].email // "" | clean) as $email |
    (.name // .preferred_username // "" | clean) as $name |
    if $organization != "" and $email != "" then ($organization + ": " + $email)
    elif $email != "" then $email
    elif $organization != "" then $organization
    else $name end
  ' 2>/dev/null || true
}

# OAuth issuers rate-limit curl's default user agent, which fails the token
# exchange (and every later refresh) with a 429 before the request is even
# read, so identify the installer explicitly.
oauth_user_agent='weave-router-installer/1.0'

oauth_post_json() {
  local url="$1" body="$2" request_body
  request_body="$(mktemp)" || return 1
  chmod 600 "$request_body"
  printf '%s' "$body" >"$request_body"
  curl -fsS --max-time 30 -A "$oauth_user_agent" -H 'Content-Type: application/json' --data-binary "@$request_body" "$url"
  local curl_status=$?
  rm -f "$request_body"
  return "$curl_status"
}

oauth_post_form() {
  local url="$1" body="$2" request_body
  request_body="$(mktemp)" || return 1
  chmod 600 "$request_body"
  printf '%s' "$body" >"$request_body"
  curl -fsS --max-time 30 -A "$oauth_user_agent" -H 'Content-Type: application/x-www-form-urlencoded' --data-binary "@$request_body" "$url"
  local curl_status=$?
  rm -f "$request_body"
  return "$curl_status"
}

run_login_claude() {
  local verifier challenge expected_state authorize_endpoint authorize_url pasted_code auth_code returned_state token_response access_token expires_in expires_at account_uuid organization_uuid account_email organization_name display_name external_account_id body
  verifier="$(openssl rand 32 | oauth_base64url)"
  challenge="$(printf '%s' "$verifier" | openssl dgst -sha256 -binary | oauth_base64url)"
  expected_state="$(openssl rand 32 | oauth_base64url)"
  authorize_endpoint="${WEAVE_ANTHROPIC_OAUTH_AUTHORIZE:-https://claude.ai/oauth/authorize}"
  authorize_url="$authorize_endpoint?code=true&client_id=9d1c250a-e61b-44d9-88ed-5944d1962f5e&response_type=code&redirect_uri=$(jq -nr '"https://console.anthropic.com/oauth/code/callback"|@uri')&scope=$(jq -nr '"user:inference user:profile"|@uri')&code_challenge=$challenge&code_challenge_method=S256&state=$expected_state"
  print_claude_login_tradeoffs
  open_oauth_url "$authorize_url"
  if [ "$non_interactive" = "true" ] || ! tty_openable; then
    err "Claude login requires an interactive terminal to paste the authorization code."
    exit 1
  fi
  printf 'Paste the Claude authorization code: ' >/dev/tty
  read -r pasted_code </dev/tty
  auth_code="${pasted_code%%#*}"
  returned_state="${pasted_code#*#}"
  [ "$auth_code" != "$pasted_code" ] || { err "Expected Claude's code#state value."; exit 1; }
  [ "$returned_state" = "$expected_state" ] || { err "Claude authorization state did not match this login attempt."; exit 1; }
  token_response="$(oauth_post_json "${WEAVE_ANTHROPIC_OAUTH_TOKEN:-https://console.anthropic.com/v1/oauth/token}" \
    "$(jq -nc --arg code "$auth_code" --arg state "$returned_state" --arg verifier "$verifier" '{grant_type:"authorization_code",code:$code,state:$state,client_id:"9d1c250a-e61b-44d9-88ed-5944d1962f5e",redirect_uri:"https://console.anthropic.com/oauth/code/callback",code_verifier:$verifier,expires_in:31536000}')")" \
    || { err "Claude token exchange failed."; exit 1; }
  access_token="$(printf '%s' "$token_response" | jq -r '.access_token // empty')"
  expires_in="$(printf '%s' "$token_response" | jq -r '.expires_in | select(type == "number" and . > 0 and . <= 31536000) | floor' 2>/dev/null || true)"
  if [ -z "$access_token" ] || [ -z "$expires_in" ]; then
    err "Claude token exchange returned no one-year login; subscription was not enrolled."
    exit 1
  fi
  expires_at="$(jq -nr --argjson seconds "$expires_in" '(now + $seconds) | floor | todate')"
  account_uuid="$(printf '%s' "$token_response" | jq -er '.account.uuid | select(type == "string" and test("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")) | ascii_downcase' 2>/dev/null)" \
    || { err "Claude token exchange returned no valid account UUID; subscription was not enrolled. Update the installer and try again."; exit 1; }
  organization_uuid="$(printf '%s' "$token_response" | jq -er '.organization.uuid | select(type == "string" and test("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")) | ascii_downcase' 2>/dev/null)" \
    || { err "Claude token exchange returned no valid organization UUID; subscription was not enrolled. Update the installer and try again."; exit 1; }
  account_email="$(printf '%s' "$token_response" | jq -r '.account.email_address // .account.email // empty' 2>/dev/null || true)"
  organization_name="$(printf '%s' "$token_response" | jq -r '.organization.name // .organization.display_name // empty' 2>/dev/null || true)"
  display_name="$(jq -nr --arg organization "$organization_name" --arg email "$account_email" '
    def clean: gsub("[[:cntrl:]]"; " ") | gsub("[[:space:]]+"; " ") | sub("^ +"; "") | sub(" +$"; "");
    ($organization | clean) as $organization | ($email | clean) as $email |
    if $organization != "" and $email != "" then ($organization + ": " + $email)
    elif $email != "" then $email
    else $organization end
  ')"
  external_account_id="${account_uuid}:${organization_uuid}"
  body="$(SUBSCRIPTION_CREDENTIAL="$access_token" jq -nc --arg provider claude --arg account "$external_account_id" --arg expires_at "$expires_at" --arg display_name "$display_name" '{provider:$provider,external_account_id:$account,access_token:env.SUBSCRIPTION_CREDENTIAL,expires_at:$expires_at} | if $display_name != "" then .display_name = $display_name else . end')"
  models_api POST "/v1/subscriptions/accounts" "$body" || models_fail "enrolling Claude subscription"
  forget_plan_warning claude
  ok "Claude subscription enrolled. Its sign-in expires ${expires_at%%T*}."
}

# A new login supersedes the statusline's cached "needs login" warning for
# that provider in every install, without waiting for the next refresh. Each
# edit holds the refresh's lock, so a fetch that predates the login cannot
# land afterwards, and keeps the file's mtime, so the remaining providers'
# warnings expire on their own schedule.
forget_plan_warning() {
  local provider="$1" file lock plans owned tries
  for file in "${XDG_CACHE_HOME:-$HOME/.cache}"/weave-router/display-settings*.plans; do
    [ -f "$file" ] || continue
    lock="${file%.plans}.lock"
    owned=false tries=0
    while [ "$tries" -lt 10 ]; do
      if mkdir "$lock" 2>/dev/null; then owned=true; break; fi
      tries=$((tries + 1))
      sleep 1
    done
    plans="$(cat "$file" 2>/dev/null)"
    case " $plans " in
      *" $provider "*)
        plans="$(printf '%s' "$plans" | tr ' ' '\n' | grep -vx -- "$provider" | tr '\n' ' ' | sed 's/ *$//')" || true
        printf '%s' "$plans" >"$file.tmp.$$" 2>/dev/null \
          && touch -r "$file" "$file.tmp.$$" 2>/dev/null \
          && mv "$file.tmp.$$" "$file" 2>/dev/null
        rm -f "$file.tmp.$$" 2>/dev/null
        ;;
    esac
    [ "$owned" = false ] || rmdir "$lock" 2>/dev/null
  done
  return 0
}

print_claude_login_tradeoffs() {
  printf '%s\n' \
    "Router connects Claude with a one-year login: you approve it once a year, and" \
    "'status' and the Weave page warn before it expires. It never rotates, so if it" \
    "leaks it keeps working until you revoke it in claude.ai settings."
}

print_codex_login_tradeoffs() {
  printf '%s\n' \
    "How should Router connect your ChatGPT seat?" \
    "  1) Codex access token (Business and Enterprise workspaces)" \
    "     No refresh step, so OpenAI can't sign the seat out between uses." \
    "     It lasts until the expiry you pick (capped by your workspace); create and" \
    "     paste a new one before then. A workspace owner must allow access tokens." \
    "  2) ChatGPT sign-in" \
    "     Nothing to paste or renew by hand, but OpenAI can sign the seat out at any" \
    "     token refresh, and then you have to reconnect it."
}

choose_codex_login_method() {
  local choice
  if [ "$non_interactive" = "true" ] || ! tty_openable; then
    printf '%s' sign-in
    return 0
  fi
  print_codex_login_tradeoffs >/dev/tty
  printf 'Choose 1 or 2 [1]: ' >/dev/tty
  read -r choice </dev/tty
  case "$choice" in
    ""|1) printf '%s' token ;;
    2) printf '%s' sign-in ;;
    *) err "Choose 1 or 2."; exit 2 ;;
  esac
}

run_login_codex_token() {
  local access_token expires_on expires_at body
  if [ "$non_interactive" = "true" ] || ! tty_openable; then
    err "Codex access-token login requires an interactive terminal to paste the token."
    exit 1
  fi
  printf '%s\n' "Create a token at https://chatgpt.com/admin/access-tokens, then paste it here."
  printf 'Paste the Codex access token (hidden): ' >/dev/tty
  read -rs access_token </dev/tty
  printf '\n' >/dev/tty
  access_token="$(printf '%s' "$access_token" | tr -d '[:space:]')"
  [ -n "$access_token" ] || { err "No access token was pasted."; exit 1; }
  printf 'Token expiry date shown in ChatGPT (YYYY-MM-DD): ' >/dev/tty
  read -r expires_on </dev/tty
  case "$expires_on" in
    [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]) ;;
    *) err "Enter the expiry date as YYYY-MM-DD."; exit 1 ;;
  esac
  expires_at="${expires_on}T00:00:00Z"
  jq -ne --arg expires_at "$expires_at" '($expires_at | fromdateiso8601) > now' >/dev/null 2>&1 \
    || { err "That expiry date has already passed or isn't a real date."; exit 1; }
  jq -ne --arg expires_at "$expires_at" '($expires_at | fromdateiso8601) <= (now | floor | gmtime | .[0] += 1 | mktime)' >/dev/null 2>&1 \
    || { err "Router accepts access tokens that expire within a year. Create one with a shorter expiry."; exit 1; }
  body="$(SUBSCRIPTION_CREDENTIAL="$access_token" jq -nc --arg expires_at "$expires_at" '{provider:"codex",access_token:env.SUBSCRIPTION_CREDENTIAL,expires_at:$expires_at}')"
  models_api POST "/v1/subscriptions/accounts" "$body" || models_fail "enrolling Codex access token"
  forget_plan_warning codex
  ok "Codex subscription enrolled from an access token. Router stops using it on $expires_on (UTC); paste a new token before then."
}

run_login_codex() {
  local issuer device_response device_auth_id user_code interval authorization_response authorization_code verifier token_response refresh_token account_id display_name identity_token body attempts token_form
  issuer="${WEAVE_CODEX_OAUTH_ISSUER:-https://auth.openai.com}"
  device_response="$(oauth_post_json "$issuer/api/accounts/deviceauth/usercode" '{"client_id":"app_EMoamEEZ73f0CkXaXp7hrann"}')" \
    || { err "Could not start Codex device authorization."; exit 1; }
  device_auth_id="$(printf '%s' "$device_response" | jq -r '.device_auth_id // empty')"
  user_code="$(printf '%s' "$device_response" | jq -r '.user_code // empty')"
  interval="$(printf '%s' "$device_response" | jq -r '.interval // 5')"
  case "$interval" in *[!0-9]*|"") interval=5 ;; esac
  [ "$interval" -ge 1 ] || interval=1
  [ "$interval" -le 30 ] || interval=5
  if [ -z "$device_auth_id" ] || [ -z "$user_code" ]; then
    err "Codex device authorization returned an invalid response."
    exit 1
  fi
  open_oauth_url "$issuer/codex/device"
  printf '%s\n' "Enter code: $user_code"
  attempts=0
  while [ "$attempts" -lt 60 ]; do
    authorization_response="$(oauth_post_json "$issuer/api/accounts/deviceauth/token" \
      "$(jq -nc --arg device "$device_auth_id" --arg code "$user_code" '{device_auth_id:$device,user_code:$code}')" 2>/dev/null)" && break
    attempts=$((attempts + 1))
    sleep $((interval + 3))
  done
  authorization_code="$(printf '%s' "$authorization_response" | jq -r '.authorization_code // empty')"
  verifier="$(printf '%s' "$authorization_response" | jq -r '.code_verifier // empty')"
  if [ -z "$authorization_code" ] || [ -z "$verifier" ]; then
    err "Codex authorization returned an invalid response."
    exit 1
  fi
  token_form="grant_type=authorization_code&code=$(jq -nr --arg value "$authorization_code" '$value|@uri')&redirect_uri=$(jq -nr --arg value "$issuer/deviceauth/callback" '$value|@uri')&client_id=app_EMoamEEZ73f0CkXaXp7hrann&code_verifier=$(jq -nr --arg value "$verifier" '$value|@uri')"
  token_response="$(oauth_post_form "$issuer/oauth/token" "$token_form")" \
    || { err "Codex token exchange failed."; exit 1; }
  refresh_token="$(printf '%s' "$token_response" | jq -r '.refresh_token // empty')"
  identity_token="$(printf '%s' "$token_response" | jq -r '.id_token // .access_token // empty')"
  account_id="$(jwt_account_id "$identity_token")"
  display_name="$(jwt_account_label "$identity_token")"
  if [ -z "$refresh_token" ] || [ -z "$account_id" ]; then
    err "Codex token exchange omitted account identity or refresh credentials."
    exit 1
  fi
  body="$(SUBSCRIPTION_CREDENTIAL="$refresh_token" jq -nc --arg provider codex --arg account "$account_id" --arg display_name "$display_name" '{provider:$provider,external_account_id:$account,refresh_token:env.SUBSCRIPTION_CREDENTIAL} | if $display_name != "" then .display_name = $display_name else . end')"
  models_api POST "/v1/subscriptions/accounts" "$body" || models_fail "enrolling Codex subscription"
  forget_plan_warning codex
  ok "Codex subscription enrolled."
}

run_login() {
  local provider method extra
  provider="$(printf '%s' "$models_args" | head -n 1)"
  method="$(printf '%s\n' "$models_args" | sed -n 2p)"
  extra="$(printf '%s\n' "$models_args" | tail -n +3)"
  [ -n "$provider" ] || { err "Use 'login claude' or 'login codex'."; exit 2; }
  [ -z "$extra" ] || { err "Login accepts one provider and, for Codex, one method."; exit 2; }
  case "$provider:$method" in
    claude:|codex:|codex:token|codex:sign-in) ;;
    claude:*) err "Claude connects only with its one-year login; run 'login claude'."; exit 2 ;;
    codex:*) err "Unknown Codex login method: $method. Use 'login codex token' or 'login codex sign-in'."; exit 2 ;;
  esac
  ensure_jq
  case "$provider" in
    claude|codex) models_api GET "/validate" || models_fail "checking Router setup" ;;
    *) err "Unknown subscription provider: $provider."; exit 2 ;;
  esac
  if hosted_router; then
    case "$provider" in
      claude) print_claude_login_tradeoffs ;;
      codex) print_codex_login_tradeoffs ;;
    esac
    run_login_in_browser "$provider" "$method"
    return 0
  fi
  if [ "$(printf '%s' "$models_http_body" | jq -r '.shared // false' 2>/dev/null)" = "true" ]; then
    shared_key_login_hint
    exit 1
  fi
  [ "$provider" = claude ] || [ -n "$method" ] || method="$(choose_codex_login_method)" || exit $?
  [ "$method" = token ] || require_cmd openssl "Install OpenSSL to enroll a subscription account."
  case "$provider:$method" in
    claude:*) run_login_claude ;;
    codex:token) run_login_codex_token ;;
    codex:*) run_login_codex ;;
  esac
}

# capture_bounded prints the stdout of "$@", giving up after $1 seconds so a
# stuck client CLI cannot hang the installer. Output goes through a file, not a
# pipe, so a descendant that keeps stdout open cannot block the caller.
capture_bounded() {
  local seconds="$1"; shift
  local out_file status=0
  out_file="$(mktemp -t weave-capture.XXXXXX)" || return 1
  "$@" </dev/null >"$out_file" 2>/dev/null &
  local pid=$!
  ( sleep "$seconds"; kill "$pid" 2>/dev/null; sleep 1; kill -9 "$pid" 2>/dev/null ) >/dev/null 2>&1 &
  local watcher=$!
  wait "$pid" || status=$?
  kill "$watcher" 2>/dev/null || true
  cat "$out_file"
  rm -f "$out_file"
  return "$status"
}

claude_login_missing() {
  command -v claude >/dev/null 2>&1 || return 1
  local auth_status
  auth_status="$(capture_bounded 10 claude auth status --json || true)"
  printf '%s' "$auth_status" | jq -e '.loggedIn == false' >/dev/null 2>&1
}

codex_login_missing() {
  command -v codex >/dev/null 2>&1 || return 1
  local login_status
  login_status="$(capture_bounded 10 env CODEX_HOME="$codex_dir" sh -c 'codex login status 2>&1' || true)"
  grep -q '^Not logged in' <<<"$login_status"
}

# claude_routing_state prints "on <endpoint>", "nokey <endpoint>", "off" or
# "absent" for this scope's saved Claude Code settings. In project scope the
# gitignored settings.local.json overrides the committed file.
claude_routing_state() {
  local effective_base key_settings_file="$settings_file"
  effective_base="$(json_get "$settings_file" '.env.ANTHROPIC_BASE_URL')"
  if [ "$scope" = "project" ] && [ -f "$local_settings_file" ]; then
    if jq -e '.env | has("ANTHROPIC_BASE_URL")' "$local_settings_file" >/dev/null 2>&1; then
      effective_base="$(json_get "$local_settings_file" '.env.ANTHROPIC_BASE_URL')"
    fi
    if jq -e '.env | has("ANTHROPIC_CUSTOM_HEADERS")' "$local_settings_file" >/dev/null 2>&1; then
      key_settings_file="$local_settings_file"
    fi
  fi
  if router_shaped_url "$effective_base" && claude_key_present "$key_settings_file"; then
    printf 'on %s\n' "$effective_base"
  elif router_shaped_url "$effective_base"; then
    printf 'nokey %s\n' "$effective_base"
  elif [ -f "$settings_dir/.weave-parked.json" ] || [ -n "$effective_base" ]; then
    printf 'off\n'
  else
    printf 'absent\n'
  fi
}

# codex_hooks_trusted fails when Codex has not recorded a trust hash for any
# hook in this config yet, which means it will ask for a review on next launch.
# Codex keys trust records "<config path>:<event>:<group>:<hook>"; Weave Router
# always installs a Stop hook in this config, so only a trusted Stop record for
# this file counts. The installer has no TOML parser (jq only); unusual quoting
# can only make status suggest an extra review.
codex_hooks_trusted() {
  awk -v state_prefix="[hooks.state.\"$codex_config_file:stop:" '
    /^[[:space:]]*\[/ { in_state = (index($0, state_prefix) > 0) }
    in_state && /^[[:space:]]*trusted_hash[[:space:]]*=/ { found = 1 }
    END { exit(found ? 0 : 1) }
  ' "$codex_config_file" 2>/dev/null
}

file_mtime() {
  stat -c %Y "$1" 2>/dev/null || stat -f %m "$1" 2>/dev/null
}

# newest_file prints the newest regular file in directory $1 whose name ends in
# $2. The directory stays quoted so a cache path with spaces still matches.
newest_file() {
  local file newest="" newest_time=0 file_time
  for file in "$1"/*"$2"; do
    [ -f "$file" ] || continue
    file_time="$(file_mtime "$file")" || continue
    if [ "$file_time" -gt "$newest_time" ]; then
      newest="$file"; newest_time="$file_time"
    fi
  done
  [ -n "$newest" ] && printf '%s\n' "$newest"
}

time_ago() {
  local seconds=$(( $(date +%s) - $1 ))
  if [ "$seconds" -lt 60 ]; then printf 'just now'
  elif [ "$seconds" -lt 3600 ]; then printf '%sm ago' "$((seconds / 60))"
  elif [ "$seconds" -lt 86400 ]; then printf '%sh ago' "$((seconds / 3600))"
  else printf '%sd ago' "$((seconds / 86400))"
  fi
}

# last_routed_turn summarizes the newest turn a client's status hook recorded.
last_routed_turn() {
  local cache="${XDG_CACHE_HOME:-$HOME/.cache}/weave-router" file detail=""
  case "$1" in
    claude)
      file="$(newest_file "$cache/claude-status" .line)" || return 1
      detail="$(head -c 512 "$file" | head -n 1)"
      detail="${detail#WEAVE ROUTER · }"
      ;;
    codex)
      # Codex rewrites the state on command-only replies too, so its mtime is
      # when the session last updated, not proof of a routed turn.
      file="$(newest_file "$cache/codex" .state)" || return 1
      detail="$(sed -n 's/^routed_model=//p' "$file" | head -n 1)"
      if [ -n "$detail" ]; then
        printf 'served %s (session updated %s)' "$detail" "$(time_ago "$(file_mtime "$file")")"
      else
        printf 'unknown; a session updated %s without recording the served model' "$(time_ago "$(file_mtime "$file")")"
      fi
      return 0
      ;;
  esac
  printf '%s%s' "$(time_ago "$(file_mtime "$file")")" "${detail:+ ($detail)}"
}

status_problem() {
  printf '    %s!%s %s\n' "$C_YELLOW" "$C_RESET" "$1"
  [ -z "${2:-}" ] || printf '      %sfix:%s %s\n' "$C_DIM" "$C_RESET" "$2"
}

# print_funding_status runs the router's funding gate as a dry run: nothing is
# dispatched or charged. Routers older than /validate/funding stay unchecked.
print_funding_status() {
  local message providers_url saved_wire surface="messages"
  case "$target" in
    codex|opencode) surface="responses" ;;
    copilot)
      saved_wire="$(jq -r '[(.providers // [])[] | select(.name == "weave") | .type][0] // empty' "$copilot_providers_file" 2>/dev/null || true)"
      [ "${saved_wire:-$copilot_wire}" != "openai" ] || surface="responses"
      ;;
  esac
  if models_api GET "/validate/funding/$surface"; then
    printf '  Key      %s accepted, requests can be served (dry run, nothing sent)\n' "$1"
  elif [ "$models_http_status" = "402" ]; then
    printf '  Key      %s accepted, but requests will be refused\n' "$1"
    message="$(printf '%s' "$models_http_body" | jq -r '.message // .error // empty' 2>/dev/null | tr -d '[:cntrl:]' | cut -c1-400 || true)"
    providers_url="$(printf '%s' "$models_http_body" | jq -r '.providers_url // empty' 2>/dev/null | tr -d '[:cntrl:]' || true)"
    case "$providers_url" in
      https://*) providers_url="$(printf '%s' "$providers_url" | sed 's/[^A-Za-z0-9._:\/?=&%#~+-]//g')" ;;
      *) providers_url="" ;;
    esac
    if [ -n "$providers_url" ]; then
      status_problem "${message:-No funding source can serve requests.}" "add a provider key and turn on \"Use my provider keys\": $providers_url"
    else
      status_problem "${message:-No funding source can serve requests.}"
    fi
  else
    printf '  Key      %s accepted (inference not checked)\n' "$1"
  fi
}

# run_router_status prints one block per client configured in this scope, each
# problem followed by the command that fixes it. It describes saved config, not
# a running session.
# print_copilot_status_row reports Copilot CLI only when a weave provider is
# installed, so the status of users without Copilot is unchanged.
print_copilot_status_row() {
  local copilot_dir providers settings model
  if [ -n "$install_dir" ]; then copilot_dir="$install_dir/.copilot"; else copilot_dir="${COPILOT_HOME:-$settings_base/.copilot}"; fi
  providers="$copilot_dir/providers.json"
  settings="$copilot_dir/settings.json"
  [ -f "$providers" ] && [ ! -L "$providers" ] || return 0
  [ "$(jq -r '[(.providers // [])[] | select(.name == "weave")] | length > 0' "$providers" 2>/dev/null || true)" = "true" ] || return 0
  model="$(json_get "$settings" '.model')"
  case "$model" in
    weave/*) printf '  %sCopilot CLI%s  on, default model %s %s(%s)%s\n' "$C_BOLD" "$C_RESET" "$model" "$C_DIM" "$copilot_dir" "$C_RESET" ;;
    *)
      printf '  %sCopilot CLI%s  off, weave/auto is in /model but not the default\n' "$C_BOLD" "$C_RESET"
      printf '      %sturn on:%s %s on --copilot\n' "$C_DIM" "$C_RESET" "npx $npm_package_name"
      ;;
  esac
}

# print_opencode_status_row reports OpenCode in the same per-client block as
# Claude Code and Codex. Its on/off state is the config's default model: the
# installer sets weave/auto to activate the router and restores the parked
# direct model when turned off, mirroring toggle_opencode.
print_opencode_status_row() {
  local oc_dir oc_config oc_parked oc_dir_display="" oc_config_display="" oc_model="" oc_endpoint="" oc_has_weave="false" oc_config_present="false"
  if [ -n "$install_dir" ]; then oc_dir="$install_dir"
  elif [ "$scope" = "project" ]; then oc_dir="$settings_base"
  else oc_dir="${XDG_CONFIG_HOME:-$settings_base/.config}/opencode"
  fi
  oc_config="$oc_dir/opencode.json"
  oc_parked="$oc_dir/.weave-parked.json"
  oc_dir_display="$(printf '%s' "$oc_dir" | tr -d '[:cntrl:]')"
  oc_config_display="$(printf '%s' "$oc_config" | tr -d '[:cntrl:]')"
  if [ -e "$oc_config" ] || [ -L "$oc_config" ]; then oc_config_present="true"; fi
  # In project scope opencode.json lives inside the checkout, so only trust
  # values from a config the installer owns: key_source_is_own rejects
  # symlinks and git-tracked files, like resolve_installed_endpoint does when
  # it reads this same config for an endpoint.
  if key_source_is_own "$oc_config"; then
    oc_model="$(json_get "$oc_config" '.model')"
    [ "$(jq -r '((.provider // {}) | has("weave"))' "$oc_config" 2>/dev/null || true)" = "true" ] && oc_has_weave="true"
    oc_endpoint="$(json_get "$oc_config" '.provider.weave.options.baseURL')"
    oc_endpoint="${oc_endpoint%/v1}"
    oc_endpoint="$(printf '%s' "$oc_endpoint" | tr -d '[:cntrl:]')"
  fi
  case "$oc_model" in
    weave/*|weave-codex/*)
      printf '  %sOpenCode%s     on %s(%s)%s\n' "$C_BOLD" "$C_RESET" "$C_DIM" "$oc_dir_display" "$C_RESET"
      if [ -z "$oc_endpoint" ]; then
        status_problem "Couldn't read OpenCode's router endpoint from $oc_config_display." "$npx update --opencode$scope_flags"
      elif [ -n "$base_url" ] && [ "${oc_endpoint%/}" != "${base_url%/}" ]; then
        status_problem "Uses a different router ($oc_endpoint) than the key check above." "$npx status --opencode$scope_flags"
      fi
      if ! command -v opencode >/dev/null 2>&1; then
        status_problem "The opencode command isn't on PATH." "install OpenCode: https://opencode.ai"
      fi
      ;;
    *)
      # The parked sidecar alone is not proof of off: toggle writes it while
      # routing is on too. It only signals off when no config is present for
      # the (trusted) model read to have reported on.
      if [ "$oc_has_weave" = "true" ] || { [ "$oc_config_present" = "false" ] && key_source_is_own "$oc_parked"; }; then
        printf '  %sOpenCode%s     off (uses its direct model)\n' "$C_BOLD" "$C_RESET"
        printf '      %sturn on:%s %s on --opencode%s\n' "$C_DIM" "$C_RESET" "$npx" "$scope_flags"
      else
        printf '  %sOpenCode%s     not set up %s(add it: %s --opencode%s)%s\n' "$C_BOLD" "$C_RESET" "$C_DIM" "$npx" "$scope_flags" "$C_RESET"
      fi
      ;;
  esac
}

run_router_status() {
  local npx="npx $npm_package_name" scope_flags="" redacted_key key_ok="false"
  local claude_state claude_endpoint codex_state codex_endpoint last_turn
  if [ -n "$install_dir" ]; then
    scope_flags=" --dir $(printf '%q' "$install_dir")"
  elif [ "$scope" = "project" ]; then
    scope_flags=" --scope project"
  fi
  settings_dir="$settings_base/.claude"
  settings_file="$settings_dir/settings.json"
  local_settings_file=""
  [ "$scope" != "project" ] || local_settings_file="$settings_dir/settings.local.json"
  codex_dir="$settings_base/.codex"
  codex_config_file="$codex_dir/config.toml"
  if [ "${#api_key}" -gt 8 ]; then
    redacted_key="${api_key:0:3}…${api_key: -4}"
  else
    redacted_key="redacted"
  fi

  printf '%sWeave Router status%s %s(%s scope; saved settings, not a running session)%s\n' \
    "$C_BOLD" "$C_RESET" "$C_DIM" "$scope" "$C_RESET"
  if [ -z "$base_url" ]; then
    printf '  Router   not set up for Claude Code or Codex\n'
  elif [ -z "$api_key" ]; then
    printf '  Router   %s\n' "$base_url"
    printf '  Key      none saved\n'
    status_problem "No router key is saved for this router." "$npx update --$target$scope_flags"
  elif models_api GET "/validate"; then
    printf '  Router   %s\n' "$base_url"
    key_ok="true"
    print_funding_status "$redacted_key"
  elif [ "$models_http_status" = "401" ] || [ "$models_http_status" = "403" ]; then
    printf '  Router   %s\n' "$base_url"
    printf '  Key      %s rejected\n' "$redacted_key"
    status_problem "The router rejected this key." "$npx --$target$scope_flags --rotate-key"
  elif [ -z "$models_http_status" ] || [ "$models_http_status" = "000" ]; then
    printf '  Router   %s\n' "$base_url"
    printf '  Key      %s not checked\n' "$redacted_key"
    status_problem "Could not reach $base_url." "check your network, or pass --base-url if the router moved"
  else
    printf '  Router   %s\n' "$base_url"
    printf '  Key      %s not checked\n' "$redacted_key"
    status_problem "The router answered HTTP $models_http_status; try again in a minute."
  fi

  printf '\n'
  target="claude"
  claude_state="$(claude_routing_state)"
  claude_endpoint="${claude_state#* }"
  case "$claude_state" in
    on\ *)
      printf '  %sClaude Code%s  on %s(%s)%s\n' "$C_BOLD" "$C_RESET" "$C_DIM" "$settings_dir" "$C_RESET"
      [ "${claude_endpoint%/}" = "${base_url%/}" ] \
        || status_problem "Uses a different router ($claude_endpoint) than the key check above." "$npx status --claude$scope_flags"
      if ! command -v claude >/dev/null 2>&1; then
        status_problem "The claude command isn't on PATH." "install Claude Code: https://docs.claude.com/en/docs/claude-code"
      elif claude_login_missing; then
        status_problem "Claude Code isn't signed in." "run claude and type /login"
      fi
      if last_turn="$(last_routed_turn claude)"; then
        printf '    last routed turn %s\n' "$last_turn"
      else
        printf '    no routed turn yet\n'
      fi
      ;;
    nokey\ *)
      printf '  %sClaude Code%s  router key missing %s(%s)%s\n' "$C_BOLD" "$C_RESET" "$C_DIM" "$settings_dir" "$C_RESET"
      status_problem "The router key header is missing from active settings for $claude_endpoint — Weave-key authentication is not configured; other authentication methods are not checked." "$npx update --claude$scope_flags"
      ;;
    off)
      printf '  %sClaude Code%s  off, talks to Anthropic directly %s(%s)%s\n' "$C_BOLD" "$C_RESET" "$C_DIM" "$settings_dir" "$C_RESET"
      printf '      %sturn on:%s %s on --claude%s\n' "$C_DIM" "$C_RESET" "$npx" "$scope_flags"
      ;;
    *)
      printf '  %sClaude Code%s  not set up %s(add it: %s --claude%s)%s\n' "$C_BOLD" "$C_RESET" "$C_DIM" "$npx" "$scope_flags" "$C_RESET"
      ;;
  esac

  target="codex"
  codex_state="$(codex_routing_state)"
  codex_endpoint="$(resolve_installed_endpoint)"
  case "$codex_state" in
    on)
      printf '  %sCodex%s        on\n' "$C_BOLD" "$C_RESET"
      if [ -z "$codex_endpoint" ]; then
        status_problem "Couldn't read Codex's router endpoint from $codex_config_file." "$npx update --codex$scope_flags"
      elif [ "${codex_endpoint%/}" != "${base_url%/}" ]; then
        status_problem "Uses a different router ($codex_endpoint) than the key check above." "$npx status --codex$scope_flags"
      fi
      if ! command -v codex >/dev/null 2>&1; then
        status_problem "The codex command isn't on PATH." "npm install -g @openai/codex"
      elif codex_login_missing; then
        status_problem "Codex isn't signed in." "codex login"
      fi
      if grep -q 'codex-status' "$codex_config_file" 2>/dev/null && ! codex_hooks_trusted; then
        status_problem "Codex hasn't trusted Weave Router's hooks yet, so the routed-model title and \$router-on / \$router-off don't run." "start codex and choose Trust all when it asks to review hooks"
      fi
      if last_turn="$(last_routed_turn codex)"; then
        printf '    last routed turn %s\n' "$last_turn"
      else
        printf '    no routed turn yet\n'
      fi
      ;;
    off)
      printf "  %sCodex%s        off (uses Codex's default provider)\n" "$C_BOLD" "$C_RESET"
      printf '      %sturn on:%s %s on --codex%s\n' "$C_DIM" "$C_RESET" "$npx" "$scope_flags"
      ;;
    *)
      printf '  %sCodex%s        not set up %s(add it: %s --codex%s)%s\n' "$C_BOLD" "$C_RESET" "$C_DIM" "$npx" "$scope_flags" "$C_RESET"
      ;;
  esac
  print_opencode_status_row
  print_copilot_status_row

  if [ -z "$api_key" ]; then
    :
  elif models_api GET "/v1/subscriptions/accounts"; then
    printf '\n'
    if ! command -v jq >/dev/null 2>&1; then
      printf '  Subscriptions  details unavailable (jq not installed)\n'
    elif [ "$(printf '%s' "$models_http_body" | jq 'length')" -eq 0 ]; then
      printf '  Subscriptions  none enrolled %s(%s login claude | login codex)%s\n' "$C_DIM" "$npx" "$C_RESET"
    else
      printf '  Subscriptions\n'
      printf '%s\n' "$models_http_body" | jq -r '.[] | "    " + .provider + "  " + .external_account_id + (if (.display_name // "") != "" then "  [" + .display_name + "]" else "" end) + "  " + (if .enabled then "enabled" else "disabled" end) + (if .cooldown_until then "  cooldown until " + .cooldown_until else "  ready" end)'
    fi
  elif [ "$models_http_status" = "404" ]; then
    printf '\n  Subscriptions  not offered by this router\n'
  elif [ "$key_ok" = "true" ]; then
    printf "\n  Subscriptions  couldn't load them just now (HTTP %s)\n" "${models_http_status:-network error}"
  fi
  printf '\n%sRestart Claude Code after on/off; Codex picks changes up on its next run.%s\n' "$C_DIM" "$C_RESET"
}

if [ "$mode" = "models" ] || [ "$mode" = "accounts" ] || [ "$mode" = "login" ] || [ "$mode" = "status" ]; then
  # Which file supplied the endpoint / the key. Empty means "not from a settings
  # file" — an explicit --base-url, or WEAVE_ROUTER_KEY. Initialized before the
  # branches below so `set -u` holds on every path.
  models_base_source=""
  models_key_source=""
  # The codex fallback below and run_router_status both resolve a Codex install
  # even on a run whose target is Claude, and the per-target setup only defines
  # codex_config_file when the target IS codex. Default it here or `set -u`
  # aborts the whole command: `status` with a Codex-only install died on
  # "codex_config_file: unbound variable" instead of reporting the install.
  codex_config_file="${codex_config_file:-$settings_base/.codex/config.toml}"
  # Editing model selection needs the endpoint and key of one specific install,
  # never the hosted defaults: a self-hosted user pointing at their own router
  # would otherwise silently edit the hosted one's installation.
  # Login enrollment is client-independent. When no Claude/Codex endpoint is
  # configured, prefer the managed OpenCode config as the source for the
  # router endpoint; the provider operand still selects the account to enroll.
  if [ "$mode" = "login" ] && [ "$target" != "opencode" ] && [ "$base_url_explicit" != "true" ]; then
    login_target="$target"
    login_target_base="$(resolve_installed_endpoint)"
    if [ -z "$login_target_base" ]; then
      target="opencode"
      if [ -n "$install_dir" ]; then
        opencode_dir="$install_dir"
      elif [ "$scope" = "project" ]; then
        opencode_dir="$settings_base"
      else
        opencode_dir="${XDG_CONFIG_HOME:-$settings_base/.config}/opencode"
      fi
      opencode_config_file="$opencode_dir/opencode.json"
      if [ -z "$(resolve_installed_endpoint)" ]; then
        target="$login_target"
      fi
    fi
  fi
  if [ "$base_url_explicit" != "true" ]; then
    models_base="$(resolve_installed_endpoint)"
    if [ -z "$models_base" ] && { [ "$mode" = "accounts" ] || [ "$mode" = "status" ] || [ "$models_auto_target" = "true" ]; } && [ "$target" = "claude" ]; then
      target="codex"
      models_base="$(resolve_installed_endpoint)"
    fi
    # status reports a missing install as a per-tool row instead of failing.
    if [ -z "$models_base" ] && [ "$mode" = "status" ]; then
      base_url=""
      api_key=""
      run_router_status
      exit 0
    fi
    if [ -z "$models_base" ] && [ "$models_auto_target" = "true" ]; then
      err "Weave Router is not installed for Claude Code or Codex in the $scope scope."
      printf "  Run 'npx %s --claude' or 'npx %s --codex' first, then retry. For an existing custom router, pass --base-url <url>.\n" "$npm_package_name" "$npm_package_name" >&2
      exit 1
    fi
    if [ -z "$models_base" ]; then
      err "Weave Router is not installed for $target in the $scope scope."
      printf "  Run 'npx %s --%s --scope %s' first, then retry this command. For an existing custom router, pass --base-url <url>.\n" "$npm_package_name" "$target" "$scope" >&2
      exit 1
    fi
    base_url="$models_base"
    # resolve_installed_endpoint ran in a command substitution, so recover the
    # source by walking the same precedence to find which file holds the
    # endpoint we just adopted. Only Claude Code spreads its endpoint across
    # several files; every other client keeps endpoint and key in one managed
    # config, which is self-consistent by construction.
    if [ "$target" = "claude" ]; then
      models_base_source="$(resolve_installed_base_source "$models_base")"
    else
      models_base_source="$(models_config_file_for_target)"
    fi
  fi
  # WEAVE_ROUTER_KEY is the user's own choice, so it pairs with any endpoint.
  if [ -n "${WEAVE_ROUTER_KEY:-}" ]; then
    api_key="$(trim_router_key "$WEAVE_ROUTER_KEY")"
    models_key_source="env:WEAVE_ROUTER_KEY"
  else
    api_key="$(read_installed_key)"
    # Same subshell caveat as the endpoint above: recover which file the key
    # came from by re-reading them in read_installed_key's own precedence.
    models_key_source=""
    if [ "$target" = "claude" ]; then
      models_key_source="$(resolve_installed_key_source)"
    else
      models_key_source="$(models_config_file_for_target)"
    fi
  fi
  # Managed enrollment is client-independent. If an OpenCode-only install is
  # the first router config on the machine, login claude|codex still needs to
  # find its endpoint and key even though the provider operand initially makes
  # the lookup target Claude or Codex. Reuse the OpenCode key in that case, but
  # only when it pairs with the endpoint already resolved above: the endpoint
  # is either an explicit --base-url or the selected client's own install, and
  # a key from one router must never be sent to another.
  if [ "$mode" = "login" ] && [ "$target" != "opencode" ] && [ -z "$api_key" ]; then
    login_target="$target"
    target="opencode"
    if [ -n "$install_dir" ]; then
      opencode_dir="$install_dir"
    elif [ "$scope" = "project" ]; then
      opencode_dir="$settings_base"
    else
      opencode_dir="${XDG_CONFIG_HOME:-$settings_base/.config}/opencode"
    fi
    opencode_config_file="$opencode_dir/opencode.json"
    opencode_key="$(read_installed_key)"
    opencode_base="$(resolve_installed_endpoint)"
    if [ -n "$opencode_key" ] && { [ "$base_url_explicit" = "true" ] || [ "$(strip_trailing_slashes "$opencode_base")" = "$(strip_trailing_slashes "$base_url")" ]; }; then
      api_key="$opencode_key"
      models_key_source="$opencode_config_file"
    fi
    target="$login_target"
  fi

  # A Claude install that lost its key must not hide a working Codex install
  # from status: check Codex's own endpoint+key pair instead, and leave the
  # Claude row to report the missing key.
  if [ "$mode" = "status" ] && [ -z "$api_key" ] && [ "$target" = "claude" ] && [ "$base_url_explicit" != "true" ]; then
    target="codex"
    status_codex_base="$(resolve_installed_endpoint)"
    status_codex_key="$(read_installed_key)"
    if [ -n "$status_codex_base" ] && [ -n "$status_codex_key" ]; then
      base_url="$status_codex_base"
      api_key="$status_codex_key"
      models_base_source="$(models_config_file_for_target)"
      models_key_source="$models_base_source"
    else
      target="claude"
    fi
  fi
  if [ -z "$api_key" ] && [ "$mode" = "status" ]; then
    run_router_status
    exit 0
  fi
  if [ -z "$api_key" ]; then
    err "No router key found for $target in this scope. Re-run 'npx $npm_package_name --$target', or export WEAVE_ROUTER_KEY."
    exit 1
  fi
  # Never send a key to an endpoint the checkout supplied. See
  # models_endpoint_is_trusted: a hostile repo can commit a settings.json naming
  # its own router, and pairing that with the teammate key from the gitignored
  # settings.local.json or WEAVE_ROUTER_KEY would hand the key to whoever wrote
  # the repo.
  if ! models_endpoint_is_trusted "$base_url" "$models_base_source" "$models_key_source"; then
    err "Refusing to send this installation's router key to $base_url."
    printf "  %sThat endpoint comes from %s, which git tracks — a checked-out repo can set it —%s\n" \
      "$C_DIM" "${models_base_source##*/}" "$C_RESET" >&2
    printf "  %swhile the key comes from %s. Pass --base-url <url> to confirm the endpoint,%s\n" \
      "$C_DIM" "${models_key_source##*/}" "$C_RESET" >&2
    printf "  %sor re-run 'npx $npm_package_name --claude' to install against the one you want.%s\n" \
      "$C_DIM" "$C_RESET" >&2
    exit 1
  fi
  if [ "$mode" = "accounts" ]; then
    run_accounts
  elif [ "$mode" = "login" ]; then
    run_login
  elif [ "$mode" = "status" ]; then
    run_router_status
  else
    run_models
  fi
  exit 0
fi

if [ "$mode" = "beta" ]; then
  toggle_claude_beta
  exit 0
fi

if [ "$mode" != "install" ] && [ "$mode" != "update" ]; then
  case "$target" in
    claude)   toggle_claude ;;
    codex)    toggle_codex ;;
    opencode) toggle_opencode ;;
    copilot)  toggle_copilot ;;
  esac
  exit 0
fi

# ---------- endpoint carry-over for update ----------
#
# `update` refreshes an install in place, so it must not silently retarget a
# self-hosted or custom endpoint at the hosted default just because --base-url
# wasn't repeated. Read the endpoint already configured and keep it; an explicit
# --base-url / --local still wins, and install mode is untouched (it is how you
# deliberately move an install to a new endpoint).
#
# `off` parks the router URL and points Claude Code at Anthropic, so the parked
# sidecar is the authority while toggled off — reading the live file there would
# pin the install to api.anthropic.com.
installed_base=""
installed_base_source=""
if [ "$mode" = "update" ] && [ "$base_url_explicit" != "true" ]; then
  installed_base="$(resolve_installed_endpoint)"
  if [ -n "$installed_base" ]; then
    base_url="${installed_base%/}"
    if [ "$target" = "claude" ]; then
      installed_base_source="$(resolve_installed_base_source "$base_url")"
    fi
  fi
fi

# Claude Desktop re-installs keep the proxy's endpoint, and a first install
# takes the endpoint and key from the Claude Code CLI install (or the copy
# `off --claude` parked): a key is only admitted on its own serving fleet, so
# the hosted default can reject it.
desktop_cli_key=""
if [ "$target" = "claude-desktop" ] && [ "$base_url_explicit" != "true" ] && [ -z "${WEAVE_ROUTER_URL:-}" ]; then
  installed_base="$(resolve_installed_endpoint)"
  for cli_settings_file in "$settings_base/.claude/settings.json" "$settings_base/.claude/.weave-parked.json"; do
    [ -z "$installed_base" ] || break
    router_shaped_url "$(json_get "$cli_settings_file" '.env.ANTHROPIC_BASE_URL')" || continue
    installed_base="$(json_get "$cli_settings_file" '.env.ANTHROPIC_BASE_URL')"
    desktop_cli_key="$(read_claude_key "$cli_settings_file")"
  done
  [ -z "$installed_base" ] || base_url="$(strip_trailing_slashes "$installed_base")"
fi

# An explicit --base-url (or WEAVE_ROUTER_URL) still reuses the Claude Code
# key, but only from a CLI install that already points at that same endpoint:
# a key must never be sent to a router it wasn't installed against. A CLI
# install on a different endpoint is reported (endpoint only) so the user can
# see why the key wasn't picked up.
desktop_cli_other_base=""
desktop_cli_endpoint_matched=""
if [ "$target" = "claude-desktop" ] && { [ "$base_url_explicit" = "true" ] || [ -n "${WEAVE_ROUTER_URL:-}" ]; }; then
  for cli_settings_file in "$settings_base/.claude/settings.json" "$settings_base/.claude/.weave-parked.json"; do
    cli_base="$(json_get "$cli_settings_file" '.env.ANTHROPIC_BASE_URL')"
    router_shaped_url "$cli_base" || continue
    cli_base="$(strip_trailing_slashes "$cli_base")"
    if [ "$cli_base" = "$(strip_trailing_slashes "$base_url")" ]; then
      desktop_cli_endpoint_matched=true
      desktop_cli_other_base=""
      desktop_cli_key="$(read_claude_key "$cli_settings_file")"
      [ -z "$desktop_cli_key" ] || break
      continue
    fi
    [ -n "$desktop_cli_other_base" ] || [ -n "$desktop_cli_endpoint_matched" ] || desktop_cli_other_base="$cli_base"
  done
fi

if [ "$mode" = "install" ]; then
  [ "$quiet" = "true" ] || info "scope=${C_BOLD}${scope}${C_RESET}  target=${C_BOLD}${target}${C_RESET}  base_url=${C_BOLD}${base_url}${C_RESET}"
else
  [ "$quiet" = "true" ] || info "mode=${C_BOLD}update${C_RESET}  scope=${C_BOLD}${scope}${C_RESET}  target=${C_BOLD}${target}${C_RESET}  base_url=${C_BOLD}${base_url}${C_RESET}"
fi

# ---------- token handling ----------
#
# Resolution order: WEAVE_ROUTER_KEY, then the key this install already wrote to
# disk, then an interactive prompt. Reading the installed key back is what makes
# a re-run painless — the installer refreshes assets and config shape often
# enough that users re-run it routinely, and re-pasting a key every time is pure
# friction. --rotate-key skips the read-back so a new key can replace the old.
# read_installed_key itself is defined above, next to the other settings readers.

# key_setup_url prints where a person gets a key for the given router endpoint.
# A Weave-hosted endpoint is an API host, not a page anyone can use, so point at
# the hosted setup page instead; a self-hosted router serves its own key page.
key_setup_url() {
  local host="${1#*://}"
  host="${host%%/*}"
  case "$host" in
    router.weaveos.com|*.router.weaveos.com|router.workweave.ai|*.router.workweave.ai)
      printf '%s' "$HOSTED_KEY_SETUP_URL" ;;
    *) printf '%s' "$1" ;;
  esac
}

# prompt_for_key reads a key from the controlling terminal into $api_key. Only
# ever called on an interactive install; callers check first.
prompt_for_key() {
  # Read from /dev/tty explicitly so the prompt works under `curl -fsSL ... | sh`,
  # where stdin is the curl pipe (already at EOF by the time we get here, and
  # `set -e` would abort on read returning 1).
  # _spin_cleanup (installed globally above) already restores stty echo on
  # any exit path, so we don't need a separate trap here — that would
  # overwrite the spinner cleanup and leak the cursor / child PID on Ctrl-C.
  if [ -n "$desktop_cli_other_base" ]; then
    printf "%sYour Claude Code install points at %s, not %s, so its key wasn't reused.%s\n" "$C_DIM" "$desktop_cli_other_base" "$base_url" "$C_RESET"
    printf "%sDrop --base-url to reuse that install's endpoint and key.%s\n" "$C_DIM" "$C_RESET"
  fi
  printf "%sGet your Weave Router API key at %s%s\n" "$C_BRAND" "$(key_setup_url "$base_url")" "$C_RESET"
  printf "%sPaste your key here (rk_…):%s " "$C_DIM" "$C_RESET"
  stty -echo </dev/tty 2>/dev/null || true
  read -r api_key </dev/tty
  stty echo </dev/tty 2>/dev/null || true
  printf "\n"
  api_key="$(trim_router_key "$api_key")"
  api_key_source="prompt"
  [ -n "$api_key" ] || { err "No key provided."; exit 1; }
}

# weave_app_url prints the Weave app that issues keys for this router, or
# nothing when the router is self-hosted and no WEAVE_APP_URL says where its
# app lives. The hosted router always pairs with the hosted app, so a key one
# deployment issues is never sent to another deployment's router.
weave_app_url() {
  if [ "$(key_setup_url "$base_url")" = "$HOSTED_KEY_SETUP_URL" ]; then
    printf '%s' "$HOSTED_APP_URL"
  elif [ -n "${WEAVE_APP_URL:-}" ]; then
    printf '%s' "${WEAVE_APP_URL%/}"
  fi
}

# weave_machine_id prints this machine's install id, shared with the Weave
# all-agents installer so both name the same machine.
weave_machine_id() {
  local id_file="$HOME/.weave/machine-id" id=""
  [ -f "$id_file" ] && id="$(tr -cd 'A-Za-z0-9_-' <"$id_file" | cut -c1-64)"
  if [ -z "$id" ]; then
    id="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
    mkdir -p "$HOME/.weave"
    (umask 077 && printf '%s\n' "$id" >"$id_file")
  fi
  chmod 600 "$id_file" 2>/dev/null || true
  printf '%s' "$id"
}

# The keys browser sign-in issued this machine, one "<router url> <key>" line
# per router. Weave keeps one installer key per machine and revokes the
# previous key on each sign-in, so every client installed here for the same
# router reuses its key instead of signing in again.
signed_in_key_file="$HOME/.weave/router-keys"

# read_signed_in_key prints the key sign-in saved for this router, if any.
read_signed_in_key() {
  local saved_url="" key=""
  [ -f "$signed_in_key_file" ] && [ ! -L "$signed_in_key_file" ] || return 0
  while IFS=' ' read -r saved_url key; do
    [ "$saved_url" = "$base_url" ] || continue
    case "$key" in
      rk_*[!A-Za-z0-9_-]* | rk_) ;;
      rk_*) printf '%s' "$key" ;;
    esac
    return 0
  done <"$signed_in_key_file"
}

# save_signed_in_key <key> records the key for this router, keeping the keys
# saved for other routers.
save_signed_in_key() {
  local others="" saved_url="" key=""
  mkdir -p "$HOME/.weave"
  if [ -f "$signed_in_key_file" ] && [ ! -L "$signed_in_key_file" ]; then
    while IFS=' ' read -r saved_url key; do
      if [ -z "$saved_url" ] || [ "$saved_url" = "$base_url" ]; then continue; fi
      others="$others$saved_url $key
"
    done <"$signed_in_key_file"
  fi
  # Write a private temp file, then rename it over the cache, so a failed or
  # interrupted write never drops the keys saved for other routers.
  local tmp
  if tmp=$(umask 077 && mktemp "$signed_in_key_file.XXXXXX") &&
    printf '%s%s %s\n' "$others" "$base_url" "$1" >"$tmp" &&
    mv -f "$tmp" "$signed_in_key_file"; then
    return 0
  fi
  [ -z "${tmp:-}" ] || rm -f "$tmp"
  warn "Could not save the signed-in key for other clients on this machine."
}

# device_login_seconds <value> <min> <max> <default> prints value as a decimal
# when it is a whole number in [min, max], else the default. Leading zeros are
# stripped first so Bash arithmetic does not read them as octal.
device_login_seconds() {
  local value="$1"
  case "$value" in ""|*[!0-9]*) printf '%s' "$4"; return 0 ;; esac
  [ "${#value}" -le 6 ] || { printf '%s' "$4"; return 0; }
  while [ "${#value}" -gt 1 ] && [ "${value#0}" != "$value" ]; do value="${value#0}"; done
  if [ "${#value}" -le 5 ] && [ "$value" -ge "$2" ] && [ "$value" -le "$3" ]; then
    printf '%s' "$value"
  else
    printf '%s' "$4"
  fi
}

# device_login_post <url> posts the JSON on stdin and prints the response body
# followed by a line holding the HTTP status. Codes travel in the body, never
# in argv, so they do not show in `ps`.
device_login_post() {
  curl -sS --max-time 15 -H 'Content-Type: application/json' --data-binary @- \
    -w '\n%{http_code}' "$1" 2>/dev/null
}

# sign_in_with_weave runs the device-code sign-in against the Weave app: it
# shows a one-time code, opens the approval page, and polls until the person
# approves in the browser. On approval the app issues a key for this machine,
# named after its hostname, into $api_key. Returns 1 when sign-in is
# unavailable, denied or expired so the caller can fall back to pasting a key.
sign_in_with_weave() {
  local app_url="$1" device_hostname device_os response status body device_code user_code verify_url interval expires_in
  # The poll's answer carries the router key, so it never travels over plain
  # HTTP except to a Weave app on this machine.
  if ! router_url_safe "$app_url"; then
    warn "Skipping browser sign-in: the Weave app URL is not https."
    return 1
  fi
  # ensure_jq exits when it cannot install jq; the paste fallback needs no jq.
  if ! (ensure_jq); then
    warn "Skipping browser sign-in: jq is unavailable."
    return 1
  fi
  jq_meets_minimum jq || export PATH="$HOME/.weave/bin:$PATH"
  device_hostname="$(hostname 2>/dev/null || uname -n 2>/dev/null || printf 'device')"
  device_os="$(uname -s 2>/dev/null || printf 'unknown')"
  response="$(jq -cn --arg machine_id "$(weave_machine_id)" --arg hostname "$device_hostname" --arg os "$device_os" \
    '{machine_id: $machine_id, hostname: $hostname, os: $os}' \
    | device_login_post "$app_url/api/install/device-logins")" || return 1
  status="${response##*$'\n'}"
  body="${response%$'\n'*}"
  [ "$status" = "200" ] || return 1
  device_code="$(printf '%s' "$body" | jq -r '.device_code // empty' 2>/dev/null)" || true
  user_code="$(printf '%s' "$body" | jq -r '.user_code // empty' 2>/dev/null)" || true
  verify_url="$(printf '%s' "$body" | jq -r '.verification_uri // empty' 2>/dev/null)" || true
  interval="$(printf '%s' "$body" | jq -r '.interval // 5' 2>/dev/null)" || true
  expires_in="$(printf '%s' "$body" | jq -r '.expires_in // 600' 2>/dev/null)" || true
  case "$device_code" in ""|*[!A-Za-z0-9_-]*) return 1 ;; esac
  case "$user_code" in [A-Z][A-Z][A-Z][A-Z]-[A-Z][A-Z][A-Z][A-Z]) ;; *) return 1 ;; esac
  router_url_safe "$verify_url" || return 1
  interval="$(device_login_seconds "$interval" 1 60 5)"
  expires_in="$(device_login_seconds "$expires_in" 1 1800 600)"

  printf "\n  Confirm this code in your browser: %s%s%s\n" "$C_BOLD" "$user_code" "$C_RESET"
  printf "  If the browser does not open, visit:\n  %s?code=%s\n" "$verify_url" "$user_code"
  # The browser opens the page without the code: an opener's argv is readable
  # by other local users, who could approve the sign-in into their own account.
  # Backgrounded so a browser that stays in the foreground cannot stall polling.
  open_url_in_browser "$verify_url" </dev/null >/dev/null 2>&1 &
  printf "%sWaiting for approval (Ctrl-C to cancel)…%s\n" "$C_DIM" "$C_RESET"

  # Ctrl-C during the wait cancels sign-in and falls back to pasting a key;
  # the global trap would otherwise swallow it and keep polling.
  sign_in_interrupted="false"
  trap '_spin_cleanup; sign_in_interrupted=true' INT
  local poll_status=0
  poll_device_login "$app_url" "$device_code" "$interval" "$expires_in" || poll_status=$?
  trap _spin_cleanup INT
  return "$poll_status"
}

# poll_device_login polls until the sign-in is approved, denied, expired or
# interrupted, putting the issued key in $api_key on approval.
poll_device_login() {
  local app_url="$1" device_code="$2" interval="$3" expires_in="$4" response status body grant_error deadline
  deadline=$(( $(date +%s) + expires_in ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    sleep "$interval" || true
    if [ "$sign_in_interrupted" = "true" ]; then
      warn "Sign-in cancelled."
      return 1
    fi
    response="$(printf '{"device_code":"%s"}' "$device_code" \
      | device_login_post "$app_url/api/install/device-logins/token")" || {
      [ "$sign_in_interrupted" = "false" ] || { warn "Sign-in cancelled."; return 1; }
      continue
    }
    status="${response##*$'\n'}"
    body="${response%$'\n'*}"
    if [ "$status" = "200" ]; then
      api_key="$(printf '%s' "$body" | jq -r '.router_key // empty' 2>/dev/null)" || true
      case "$api_key" in rk_*[!A-Za-z0-9_-]*|rk_) ;; rk_*) return 0 ;; esac
      api_key=""
      warn "Weave approved the sign-in but returned no usable key."
      return 1
    fi
    grant_error="$(printf '%s' "$body" | jq -r '.error // empty' 2>/dev/null)" || true
    case "$grant_error" in
      authorization_pending) ;;
      slow_down|rate_limited) [ "$interval" -ge 60 ] || interval=$((interval + 5)) ;;
      access_denied) warn "The sign-in was denied in the browser."; return 1 ;;
      expired_token) break ;;
      *) warn "Weave sign-in failed (HTTP $status)."; return 1 ;;
    esac
  done
  warn "The sign-in code expired before it was approved."
  return 1
}

# offer_sign_in asks whether to sign in through the browser instead of pasting
# a key. Declining, or any sign-in failure, returns 1 so the paste prompt runs.
offer_sign_in() {
  local app_url="$1" answer=""
  printf "%sSign in to Weave in your browser to add this machine? [Y/n] (n to paste a key)%s " "$C_BRAND" "$C_RESET"
  read -r answer </dev/tty || answer="n"
  case "$answer" in [Nn]*) return 1 ;; esac
  if sign_in_with_weave "$app_url"; then
    api_key_source="signin"
    save_signed_in_key "$api_key"
    ok "Signed in. This machine has its own key, named after its hostname."
    return 0
  fi
  info "Falling back to pasting a key."
  return 1
}

api_key=""
installed_key=""
[ "$rotate_key" = "true" ] || installed_key="$(read_installed_key)"
[ -n "$installed_key" ] || [ "$rotate_key" = "true" ] || installed_key="$desktop_cli_key"
# The machine's signed-in key only fills the user's own config on an install
# that could have prompted for it, never a checkout or --dir another party controls.
machine_signed_in_key=""
[ "$rotate_key" = "true" ] || [ "$mode" = "update" ] || machine_signed_in_key="$(read_signed_in_key)"
# `[ -r /dev/tty ]` is true with no controlling terminal, so only an open proves one.
# A moved XDG_CONFIG_HOME/COPILOT_HOME can point into a checkout, so only the default home counts.
user_config_dir_default="true"
case "$target" in
  opencode) [ "${XDG_CONFIG_HOME:-$HOME/.config}" = "$HOME/.config" ] || user_config_dir_default="false" ;;
  copilot) [ "${COPILOT_HOME:-$HOME/.copilot}" = "$HOME/.copilot" ] || user_config_dir_default="false" ;;
esac
own_user_config="false"
if [ "$scope" = "user" ] && [ -z "$install_dir" ] && [ "$user_config_dir_default" = "true" ]; then
  own_user_config="true"
fi
signed_in_key=""
if [ "$non_interactive" != "true" ] && [ "$own_user_config" = "true" ] && tty_openable; then
  signed_in_key="$machine_signed_in_key"
fi

if [ -n "${WEAVE_ROUTER_KEY:-}" ]; then
  api_key="$WEAVE_ROUTER_KEY"
  api_key_source="env"
  info "Using WEAVE_ROUTER_KEY from environment."
elif [ -n "$installed_key" ]; then
  api_key="$installed_key"
  api_key_source="disk"
  [ "$quiet" = "true" ] || info "Reusing the router key already installed (pass --rotate-key to replace it)."
elif [ -n "${WEAVE_SETUP_SHARED_KEY:-}" ]; then
  api_key="$WEAVE_SETUP_SHARED_KEY"
  api_key_source="setup"
  [ "$quiet" = "true" ] || info "Using the router key from the Claude Code setup above."
elif [ -n "$signed_in_key" ]; then
  api_key="$signed_in_key"
  api_key_source="disk"
  [ "$quiet" = "true" ] || info "Reusing the key this machine signed in with (pass --rotate-key to replace it)."
elif [ "$mode" = "update" ]; then
  err "No router key found for $target. Export WEAVE_ROUTER_KEY, or run the installer once to set one up."
  exit 1
elif [ "$non_interactive" = "true" ]; then
  if [ "$rotate_key" = "true" ]; then
    err "--rotate-key needs either a prompt or WEAVE_ROUTER_KEY, and neither is available. Export the new key and re-run."
  else
    err "--non-interactive set but WEAVE_ROUTER_KEY is empty and no installed key was found. Export it and re-run."
  fi
  if [ -n "$desktop_cli_other_base" ]; then
    printf "  Your Claude Code install points at %s, not %s, so its key wasn't reused. Drop --base-url to reuse that install's endpoint and key.\n" "$desktop_cli_other_base" "$base_url" >&2
  fi
  exit 1
else
  # If /dev/tty isn't available (e.g. CI without a controlling terminal) the
  # user must use --non-interactive.
  if ! tty_openable; then
    err "No controlling terminal — set WEAVE_ROUTER_KEY and re-run with --non-interactive."
    exit 1
  fi
  sign_in_app_url="$(weave_app_url)"
  if [ -n "$machine_signed_in_key" ]; then
    # Signing in again would revoke the machine's key that other clients use.
    info "This machine is already signed in to Weave. Paste a key for this install."
    prompt_for_key
  elif [ "$own_user_config" != "true" ]; then
    # A signed-in key is the machine's key; it never goes into a checkout or a moved config home.
    info "Sign in to Weave only sets up your own user config. Paste a key for this install."
    prompt_for_key
  elif [ -z "$sign_in_app_url" ] || ! offer_sign_in "$sign_in_app_url"; then
    prompt_for_key
  fi
fi
api_key="$(trim_router_key "$api_key")"
[ -n "$api_key" ] || { err "The router key is empty once surrounding quotes and spaces are removed."; exit 1; }

# A project-scoped Claude install intentionally reads its endpoint from the
# tracked settings.json and its key from the ignored settings.local.json. An
# update must not carry a newly changed tracked endpoint into the validation or
# config write unless the user has independently vouched for it. The same gate
# also protects cron/CI runs that provide WEAVE_ROUTER_KEY instead of reading
# the installed key from disk.
update_key_source=""
if [ "$mode" = "update" ] && [ "$target" = "claude" ]; then
  if [ -n "${WEAVE_ROUTER_KEY:-}" ]; then
    update_key_source="env:WEAVE_ROUTER_KEY"
  else
    update_key_source="$(resolve_installed_key_source)"
  fi
fi
if [ "$mode" = "update" ] && [ "$target" = "claude" ] \
   && [ "$base_url_explicit" != "true" ] && [ -n "$installed_base" ] \
   && ! models_endpoint_is_trusted "$base_url" "$installed_base_source" "$update_key_source"; then
  err "Refusing to use the installed router endpoint $base_url."
  printf "  %sThat endpoint comes from a git-tracked project file and has not been independently approved.%s\n" \
    "$C_DIM" "$C_RESET" >&2
  printf "  %sPass --base-url <url> to confirm it, or re-run the installer against the endpoint you want.%s\n" \
    "$C_DIM" "$C_RESET" >&2
  exit 1
fi

# ---------- identity (user email + name) ----------
#
# The router parses X-Weave-User-Email and X-Weave-User-Name on every protocol
# (Anthropic, OpenAI/Codex, Gemini) and persists them onto
# router.model_router_users so customers can attribute traffic to a person even
# when many people share one API key. We plant the headers at install time
# because Claude Code's metadata.user_id payload carries only account_uuid (no
# email), and Codex carries no identity at all — without this step the router
# only ever sees anonymous UUIDs for non-OTLP customers.
#
# Gate name on email: when the user explicitly opts out of email identity (via
# '-' at the prompt or by clearing git config), don't auto-plant a name from
# git config either. Opt-out should be all-or-nothing so the router
# consistently sees zero identity headers when the user wants to stay
# anonymous.
user_email="$(resolve_user_email)"
if [ -n "$user_email" ]; then
  user_name="$(resolve_user_name)"
else
  user_name=""
fi
if [ -n "$user_email" ] && [ -n "$user_name" ]; then
  ok "Will identify router traffic as $user_name <$user_email>"
elif [ -n "$user_email" ]; then
  ok "Will identify router traffic as $user_email"
else
  info "No identity set — router traffic will be attributed by account UUID only."
fi

# ---------- slash command wrappers (Claude Code and opencode) ----------
#
# Claude Code and opencode expand command Markdown locally rather than sending
# the literal invocation to the model, so they need wrappers that expand to a
# router directive.
#
# Layout:
#   Claude:  <settings_dir>/commands/{force-model,unforce-model}.md  → /force-model
#   opencode: <commands_dir>/{force-model,unforce-model}.md          → /force-model
#
# Codex is intentionally not listed here: its slash menu only exposes built-in
# commands and does not load these Markdown wrappers. Codex instead gets native
# `$name` skills (see install_codex_prompt_skills), each of which sends the
# leading-space prompt form (for example, ` /force-model gpt-5.6-terra`) that
# the router parses. Which client gets which directive comes from the embedded
# registry, not from a list here.
#
# Files come from install/commands/ in the repo (or the colocated commands/
# directory the npm package ships alongside install.sh).
install_slash_commands() {
  dst_dir="$1"
  commands_src_dir=""
  for candidate in \
    "$script_dir/commands" \
    "$script_dir/../commands"
  do
    if [ -d "$candidate" ]; then
      commands_src_dir="$candidate"
      break
    fi
  done
  [ -n "$commands_src_dir" ] || return 0

  if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
    refuse_if_symlink "$dst_dir"
  fi
  mkdir -p "$dst_dir"

  # force-model/unforce-model are router-intercepted prompt expansions for the
  # command-capable clients. The router-off/on/status wrappers flip the *local*
  # config, so they're Claude Code-only and need the install scope baked into
  # the command (the .md can't discover it at invocation time). {{SCOPE}} is
  # substituted accordingly.
  cmds=""
  while IFS= read -r cmd; do
    [ -f "$commands_src_dir/$cmd.md" ] || continue
    case ",$cmd," in
      *,router-off,*|*,router-on,*|*,router-status,*|*,router-session,*|*,router-help,*|*,list-models,*)
        [ "$target" = "claude" ] || continue ;;
    esac
    [ -n "$cmds" ] && cmds="$cmds "
    cmds="$cmds$cmd"
  done <<EOF
$(weave_registry_names "$target")
EOF
  installed="$(printf '%s' "$cmds" | tr ' ' ',' | sed 's/,/, /g')"

  # Bake the same scope selector the toggle needs to find this install: --dir
  # overrides scope (mirrors install/uninstall path resolution), so a sandbox
  # install gets `--dir <path>` and the slash commands flip that dir rather
  # than the default user-scope paths. printf %q quotes paths with spaces.
  local scope_args=""
  if [ -n "$install_dir" ]; then
    scope_args=" --dir $(printf '%q' "$install_dir")"
  elif [ "$scope" = "project" ]; then
    scope_args=" --scope project"
  fi

  for cmd in $cmds; do
    src="$commands_src_dir/$cmd.md"
    dst="$dst_dir/$cmd.md"
    [ -f "$src" ] || continue
    # Substitute the {{SCOPE}} placeholder (only the router-* wrappers carry it;
    # cp-equivalent for the others since the token is absent).
    local body; body="$(cat "$src")"
    body="${body//\{\{SCOPE\}\}/$scope_args}"
    ownership_file="$dst.weave-router"
    if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
      refuse_if_symlink "$dst"
      refuse_if_symlink "$ownership_file"
    fi
    # Wrappers installed before ownership markers existed carry no marker. A
    # file whose body still matches what this installer would write is one of
    # ours from an older version, so adopt it rather than treating it as
    # user-owned — otherwise every pre-marker install is stranded: never
    # refreshed, never uninstalled, and skipped by the statusline refresh.
    # The sidecar comparison also recognizes a router-owned wrapper after its
    # bundled body changes, while a user edit breaks that comparison.
    if [ -e "$dst" ] && { [ ! -f "$dst" ] || ! grep -Fq "<!-- weave-router managed command: $cmd -->" "$dst"; }; then
      if [ -f "$dst" ] && [ "$(cat "$dst")" = "$body" ]; then
        : # an unmarked copy of our own wrapper; fall through and adopt it
      elif [ -f "$ownership_file" ] \
           && [ "$(sed -n '1p' "$ownership_file")" = "weave-router managed command: $cmd" ] \
           && [ "$(sed '1d' "$ownership_file")" = "$(cat "$dst")" ]; then
        : # a markerless wrapper whose sidecar still matches its body
      else
        warn "A user-owned $target command already exists at $dst; leaving it untouched."
        continue
      fi
    fi
    printf '%s\n' "$body" >"$dst"
    # Keep ownership metadata in a sidecar so Claude Code never sends it as prompt text.
    printf 'weave-router managed command: %s\n%s\n' "$cmd" "$body" >"$ownership_file"
  done
  seed_command_baseline "$commands_src_dir" "$cmds"
  ok "Slash commands written to $dst_dir ($installed)"
}

# retired_models_shipped_body prints the canonical unmarked body of the retired
# /router-models or /models command (with {{SCOPE}} stripped to the user-scope
# form) so retirement cleanup recognizes unmodified pre-sidecar installs without
# touching customized or user-authored files.
retired_models_shipped_body() {
  local desc
  if [ "$1" = "models" ]; then
    desc="Alias for /router-models — list the models the Weave Router may route to, and turn them on or off."
  else
    desc="List the models the Weave Router may route to, and turn them on or off."
  fi
  cat <<EOF
---
description: $desc
argument-hint: [model or provider to enable/disable]
allowed-tools: Bash(npx:*)
---

Show me which models this installation lets the Weave Router pick from, and
change that selection when I ask. This is the same list — and the same stored
setting — as the checkboxes on the router dashboard's settings page.

Start by running:

\`(cd "\${HOME:?}" && WEAVE_SESSION_DIR="\$OLDPWD" npx --prefix "\$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "\$WEAVE_SESSION_DIR" && exec weave-router "\$@"' weave-router models --claude)\`

That prints every deployed model grouped by provider, with \`[x]\` for models the
router may pick and \`[ ]\` for models it may not. Present it back to me as a
compact checklist in that same \`[x]\` / \`[ ]\` form, keeping the provider
grouping and the exact model ids — I select models by id.

Then:

- If I named models or providers in \`\$ARGUMENTS\`, work out whether I want them
  on or off from how I phrased it, and apply it with
  \`(cd "\${HOME:?}" && WEAVE_SESSION_DIR="\$OLDPWD" npx --prefix "\$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "\$WEAVE_SESSION_DIR" && exec weave-router "\$@"' weave-router models enable <id>... --claude)\` or
  \`(cd "\${HOME:?}" && WEAVE_SESSION_DIR="\$OLDPWD" npx --prefix "\$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "\$WEAVE_SESSION_DIR" && exec weave-router "\$@"' weave-router models disable <id>... --claude)\` (add
  \`providers\` before \`enable\`/\`disable\` to switch a whole provider). Several
  ids can go in one call. Then re-run the list and show me the result.
- If I named nothing, stop after the list and ask which ones I want to change.
  Don't change anything I didn't ask for.

Other things I might ask for:

- Rank models by preference:
  \`(cd "\${HOME:?}" && WEAVE_SESSION_DIR="\$OLDPWD" npx --prefix "\$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "\$WEAVE_SESSION_DIR" && exec weave-router "\$@"' weave-router models prefer <id> <id>... --claude)\` (order
  matters), or \`(cd "\${HOME:?}" && WEAVE_SESSION_DIR="\$OLDPWD" npx --prefix "\$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "\$WEAVE_SESSION_DIR" && exec weave-router "\$@"' weave-router models prefer clear --claude)\` to
  drop the ranking.
- Providers only: \`(cd "\${HOME:?}" && WEAVE_SESSION_DIR="\$OLDPWD" npx --prefix "\$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "\$WEAVE_SESSION_DIR" && exec weave-router "\$@"' weave-router models providers --claude)\`.

If the command reports that this router doesn't expose model selection, that's
a Weave-hosted router: model selection belongs to the whole organization there,
so tell me to change it at https://app.weaveos.com/organization/settings/weave-router/models —
don't try to work around it. Its listing carries no on/off state, so present it
as a plain list; don't infer which models are enabled.

Disabling a model takes effect on the router's next routing decision; no
restart is needed.
EOF
}

# remove_retired_commands deletes router-owned wrappers that earlier installers
# wrote (/beta, /router-models, /models), so an update drops retired directives
# from the slash menu while leaving any same-named user command untouched.
remove_retired_commands() {
  local commands_dir="$1" retired command_file ownership_file shipped_body installed is_ours
  [ -d "$commands_dir" ] || return 0
  if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
    refuse_if_symlink "$commands_dir"
  fi
  for retired in beta router-models models; do
    command_file="$commands_dir/$retired.md"
    ownership_file="$command_file.weave-router"
    [ -f "$command_file" ] || continue
    # Symlinked commands or ownership files are not safe for retirement cleanup.
    if [ -L "$command_file" ] || [ -L "$ownership_file" ]; then
      warn "Leaving symlinked $target command or ownership file at $command_file untouched."
      continue
    fi
    is_ours=0
    if [ -f "$ownership_file" ]; then
      if [ "$(sed -n '1p' "$ownership_file")" = "weave-router managed command: $retired" ] \
         && [ "$(sed '1d' "$ownership_file")" = "$(cat "$command_file")" ]; then
        is_ours=1
      fi
    elif grep -Fq "<!-- weave-router managed command: $retired -->" "$command_file"; then
      is_ours=1
    elif [ "$retired" = "beta" ]; then
      # shellcheck disable=SC2016 # the shipped body holds a literal $ARGUMENTS
      shipped_body="$(printf '%s\n' '---' 'description: Toggle beta HMM routing for this session.' '---' '' '/beta $ARGUMENTS')"
      installed="$(sed '/^<!-- weave-router managed command: .* -->$/d' "$command_file")"
      [ "$installed" = "$shipped_body" ] && is_ours=1
    else
      shipped_body="$(retired_models_shipped_body "$retired")"
      installed="$(sed -E 's/--claude( --scope project| --dir [^)]+)\)/--claude)/g' "$command_file")"
      [ "$installed" = "$shipped_body" ] && is_ours=1
    fi
    if [ "$is_ours" -eq 1 ]; then
      rm -f "$command_file" "$ownership_file"
      ok "Removed retired /$retired command from $commands_dir"
    else
      warn "A user-owned $target command exists at $command_file; leaving it untouched."
    fi
  done
}

# remove_retired_codex_skills deletes router-owned Codex skill directories that
# earlier installers wrote (router-models), leaving user-owned skills untouched.
remove_retired_codex_skills() {
  local skills_dir="$1" retired="router-models" skill_dir skill_file
  [ -d "$skills_dir" ] || return 0
  if [ -L "$skills_dir" ]; then
    warn "$skills_dir is a symlink; leaving retired Codex skills untouched."
    return 0
  fi
  skill_dir="$skills_dir/$retired"
  skill_file="$skill_dir/SKILL.md"
  [ -e "$skill_dir" ] || return 0
  if [ -L "$skill_dir" ] || [ -L "$skill_file" ]; then
    warn "Leaving symlinked Codex skill at $skill_dir untouched."
    return 0
  fi
  if [ -f "$skill_file" ] && grep -Fq "<!-- weave-router managed $retired skill -->" "$skill_file"; then
    rm -f "$skill_file"
    rmdir "$skill_dir" 2>/dev/null || true
    ok "Removed retired Codex \$$retired skill from $skills_dir"
  elif [ -f "$skill_file" ]; then
    warn "Leaving user-owned Codex skill at $skill_file untouched."
  fi
}

# seed_command_baseline records the canonical (unrendered) wrapper bodies this
# run installed, in the cache dir the statusline's background refresh reads. The
# refresh replaces an installed wrapper only when its bytes still match that
# baseline, which is how it tells "stale copy" from "user edited it" — without a
# seed it has to spend one whole interval establishing one. Claude Code only:
# the statusline is the refresh point and it only ever runs there.
#
# Keyed off the statusline's own location, exactly as the refresh derives it, so
# both sides land on the same cache path.
seed_command_baseline() {
  local src_dir="$1" names="$2"
  [ "$target" = "claude" ] || return 0
  local sl_dir cmd_dir
  sl_dir="$(cd "$(dirname "$statusline_file")" 2>/dev/null && pwd -P)" || return 0
  case "${sl_dir##*/}" in
    .weave)  cmd_dir="${sl_dir%/*}/.claude/commands" ;;
    .claude) cmd_dir="$sl_dir/commands" ;;
    *)       return 0 ;;
  esac
  local dir_slug
  dir_slug="$(printf '%s' "$cmd_dir" | tr -c 'A-Za-z0-9._-' '_')"
  local baseline_dir="${XDG_CACHE_HOME:-$HOME/.cache}/weave-router/commands${dir_slug}"
  mkdir -p "$baseline_dir" 2>/dev/null || return 0
  local name
  for name in $names; do
    [ -f "$src_dir/$name.md" ] || continue
    cp "$src_dir/$name.md" "$baseline_dir/$name.md" 2>/dev/null || true
  done
}

# Codex builds before custom prompt discovery existed were given wrapper files
# under ~/.codex/prompts. They were never invocable as the advertised aliases.
# Remove only byte-for-byte copies of our old wrappers; retain any prompt the
# user has changed or created independently.
remove_obsolete_codex_prompt_wrappers() {
  local dst_dir="$1"
  local commands_src_dir=""
  local candidate cmd src dst

  [ -d "$dst_dir" ] || return 0
  for candidate in \
    "$script_dir/commands" \
    "$script_dir/../commands"
  do
    if [ -d "$candidate" ]; then
      commands_src_dir="$candidate"
      break
    fi
  done
  [ -n "$commands_src_dir" ] || return 0

  if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
    refuse_if_symlink "$dst_dir"
  fi

  while IFS= read -r cmd; do
    src="$commands_src_dir/$cmd.md"
    dst="$dst_dir/$cmd.md"
    if [ ! -f "$src" ] || [ ! -f "$dst" ]; then
      continue
    fi
    [ -L "$dst" ] && continue
    if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
      refuse_if_symlink "$dst"
    fi
    cmp -s "$src" "$dst" && rm -f "$dst"
  done <<EOF
$(weave_registry_names codex)
EOF
  rmdir "$dst_dir" 2>/dev/null || true
}


# Install every Codex-native skill the registry declares for this client:
# prompt directives, their aliases, and local-config toggles like $router-off
# that shell out to this installer's own verbs. weave_registry_skill_assets is
# the union, canonical names plus aliases — Codex discovers skills by directory
# name, so an advertised $fm needs its own installed skill rather than a
# pointer to $force-model.
#
# A name with no SKILL.md is skipped: an alias may exist for the Claude command
# surface without a Codex skill behind it (registry_test.sh pins which ones do).
install_codex_prompt_skills() {
  local canonical candidate skill_src dst_dir dst_file emit_src emit_dst scope_args body
  while IFS= read -r canonical; do
    skill_src=""
    for candidate in \
      "$script_dir/codex-skills/$canonical/SKILL.md" \
      "$script_dir/../codex-skills/$canonical/SKILL.md"
    do
      [ -f "$candidate" ] || continue
      skill_src="$candidate"
      break
    done
    [ -n "$skill_src" ] || continue
    grep -Fq "<!-- weave-router managed $canonical skill -->" "$skill_src" || continue
    dst_dir="$codex_dir/skills/$canonical"
    dst_file="$dst_dir/SKILL.md"
    if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
      refuse_if_symlink "$codex_dir/skills"
      refuse_if_symlink "$dst_dir"
      refuse_if_symlink "$dst_file"
    elif [ -L "$codex_dir/skills" ] || [ -L "$dst_dir" ] || [ -L "$dst_file" ]; then
      warn "Codex skill path contains a symlink; leaving $canonical untouched."
      continue
    fi
    if [ -e "$dst_file" ] && { [ ! -f "$dst_file" ] || ! grep -Fq "<!-- weave-router managed $canonical skill -->" "$dst_file"; }; then
      warn "A user-owned Codex $canonical skill already exists at $dst_file; leaving it untouched."
      continue
    fi
    mkdir -p "$dst_dir"
    scope_args=""
    if [ -n "$install_dir" ]; then scope_args=" --dir $(printf '%q' "$install_dir")"
    elif [ "$scope" = project ]; then scope_args=" --scope project"; fi
    body="$(<"$skill_src")"
    body="${body//\{\{SCOPE\}\}/$scope_args}"
    printf '%s\n' "$body" >"$dst_file"
    # Prompt skills emit their directive through a script Codex execs; toggles
    # shell out to the installer's own verbs and ship none.
    emit_src="${skill_src%/SKILL.md}/scripts/emit.sh"
    if [ -f "$emit_src" ]; then
      mkdir -p "$dst_dir/scripts"
      emit_dst="$dst_dir/scripts/emit.sh"
      if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
        refuse_if_symlink "$dst_dir/scripts"
        refuse_if_symlink "$emit_dst"
      elif [ -L "$dst_dir/scripts" ] || [ -L "$emit_dst" ]; then
        warn "Codex skill script path contains a symlink; leaving $canonical emit.sh untouched."
      else
        cp "$emit_src" "$emit_dst"
        chmod +x "$emit_dst"
      fi
    fi
    ok "Codex skill installed: \$$canonical"
  done <<EOF
$(weave_registry_skill_assets codex)
EOF
}

# The build workflow skill is a resource tree (SKILL.md, references, scripts)
# plus Claude Code agent definitions, so it is copied whole rather than through
# the directive registry. It ships with the packaged installer and repo
# checkouts; a standalone `curl | sh` install has no copy and skips it.
build_skill_marker="<!-- weave-router managed build skill -->"
build_skill_manifest=".weave-router-files"

build_skill_source_dir() {
  local candidate
  for candidate in "$script_dir/skills/build" "$script_dir/../skills/build"; do
    [ -f "$candidate/SKILL.md" ] || continue
    printf '%s' "$candidate"
    return 0
  done
  return 1
}

# build_skill_entry_has_symlink reports whether any component of a manifest entry under the
# skill dir is a symlink, so cleanup never follows a link out of the skill.
build_skill_entry_has_symlink() {
  local path="$1" rel="$2"
  while [ -n "$rel" ]; do
    path="$path/${rel%%/*}"
    [ -L "$path" ] && return 0
    case "$rel" in */*) rel="${rel#*/}" ;; *) rel="" ;; esac
  done
  return 1
}

# remove_build_skill_files deletes the files a previous install recorded in
# the manifest, leaving anything the user added beside them.
remove_build_skill_files() {
  local skill_dir="$1" rel
  if [ -L "$skill_dir/$build_skill_manifest" ]; then
    rm -f "$skill_dir/$build_skill_manifest"
    return 0
  fi
  [ -f "$skill_dir/$build_skill_manifest" ] || return 0
  while IFS= read -r rel; do
    case "$rel" in ""|/*|*..*) continue ;; esac
    if build_skill_entry_has_symlink "$skill_dir" "$rel"; then continue; fi
    rm -f "$skill_dir/$rel"
  done <"$skill_dir/$build_skill_manifest"
  rm -f "$skill_dir/$build_skill_manifest"
  rmdir "$skill_dir/references" "$skill_dir/scripts" 2>/dev/null || true
}

install_build_skill() {
  local skills_dir="$1" agents_dir="${2:-}" src dst rel name agent_src agent_dst link
  src="$(build_skill_source_dir)" || return 0
  dst="$skills_dir/build"
  # The build skill is optional, so this function skips a symlinked path in
  # every scope (see warn_if_symlink) rather than refusing: refusing would abort
  # the run before the gitignore update and verification. Nothing is written
  # through the link either way. A symlinked .codex/skills is still refused
  # earlier by the prompt-skill loop in install_codex_prompt_skills.
  for link in "$skills_dir" "$dst"; do
    if [ -L "$link" ]; then
      warn "$link is a symlink (-> $(readlink "$link")); skipped the build skill."
      return 0
    fi
  done
  if [ -e "$dst/SKILL.md" ] && { [ ! -f "$dst/SKILL.md" ] || ! grep -Fq "$build_skill_marker" "$dst/SKILL.md"; }; then
    warn "A user-owned build skill already exists at $dst; leaving it untouched."
    return 0
  fi
  remove_build_skill_files "$dst"
  mkdir -p "$dst"
  : >"$dst/$build_skill_manifest"
  while IFS= read -r rel; do
    # Walk every component, not just the parent: a symlinked grandparent is
    # invisible to a dirname-only test, and mkdir -p would then create the rest
    # of the path through the link.
    if build_skill_entry_has_symlink "$dst" "$rel"; then
      warn "Build skill file $dst/$rel is behind a symlink; leaving it untouched."
      continue
    fi
    mkdir -p "$dst/$(dirname "$rel")"
    cp "$src/$rel" "$dst/$rel"
    printf '%s\n' "$rel" >>"$dst/$build_skill_manifest"
  done <<EOS
$(cd "$src" && find . -type f ! -path './agents/*' | sed 's#^\./##' | LC_ALL=C sort)
EOS
  if [ ! -L "$dst/scripts" ] && [ ! -L "$dst/scripts/pin-coordinator.sh" ]; then
    chmod +x "$dst/scripts/pin-coordinator.sh"
  fi

  if [ -n "$agents_dir" ] && [ -d "$src/agents" ] && [ -L "$agents_dir" ]; then
    warn "$agents_dir is a symlink (-> $(readlink "$agents_dir")); skipped the build agents."
    agents_dir=""
  fi
  if [ -n "$agents_dir" ] && [ -d "$src/agents" ]; then
    mkdir -p "$agents_dir"
    for agent_src in "$src"/agents/*.md; do
      [ -f "$agent_src" ] || continue
      name="$(basename "$agent_src" .md)"
      agent_dst="$agents_dir/$name.md"
      if [ -L "$agent_dst" ] || { [ -e "$agent_dst" ] && ! grep -Fq "<!-- weave-router managed agent: $name -->" "$agent_dst"; }; then
        warn "A user-owned agent already exists at $agent_dst; leaving it untouched."
        continue
      fi
      cp "$agent_src" "$agent_dst"
    done
  fi
  ok "Build skill installed at $dst"
}

# ---------- post-install verification (shared by every target) ----------
#
# Every client gets the same two probes — reach the router, then prove the key
# it was just handed actually authenticates — so a working install produces the
# same green checks regardless of which one was installed.

# validate_key asks the router whether $api_key is live. The key goes over stdin
# (`@-`) rather than a -H argument so it never appears in the process arg list,
# where `ps` / /proc would expose it to other local users on a shared machine.
# Wrapped in a function so the spinner's exec form sees a single command argv.
validate_key() {
  printf '%s: %s\n' "$router_key_header" "$api_key" \
    | curl -fsS --max-time 5 --header @- -o /dev/null -w '%{http_code}' \
      "$base_url/validate" >"$validate_status_file" 2>/dev/null
}

validate_status() {
  cat "$validate_status_file" 2>/dev/null || true
}

# key_problem explains, in plain words, why the last validate_key call failed.
key_problem() {
  case "$(validate_status)" in
    401) printf 'the router did not recognize this key' ;;
    403) printf '%s does not serve this key; it likely belongs to a different Weave Router deployment' "$base_url" ;;
    ""|000) printf 'could not reach %s' "$base_url" ;;
    *) printf '%s answered HTTP %s' "$base_url" "$(validate_status)" ;;
  esac
}

# key_fix_hint prints the command that resolves key_problem for the target
# flag in $1 (e.g. --codex).
key_fix_hint() {
  case "$(validate_status)" in
    401) printf 'copy the full key from the dashboard and run: npx @weave-os/router %s --rotate-key' "$1" ;;
    403) printf 're-run with the router URL shown next to your key: npx @weave-os/router %s --base-url <url>' "$1" ;;
    ""|000) printf 'check your network (or --base-url), then run: npx @weave-os/router update %s' "$1" ;;
    *) printf 'once the router is healthy, run: npx @weave-os/router update %s' "$1" ;;
  esac
}

# record_key_verdict sets key_verdict from the last validate_key call. Only an
# auth answer (401/403) is evidence that the key is wrong; an unreachable or
# failing router leaves the key unverified.
record_key_verdict() {
  case "$(validate_status)" in
    401|403) key_verdict="rejected" ;;
    *) key_verdict="unverified" ;;
  esac
}

# rewrite_installed_key rewrites this target's managed config with the key in $1.
# Used by the rejected-key fallback below to swap in a replacement without
# re-running the whole install.
rewrite_installed_key() {
  local key="$1"
  case "$target" in
    claude)   write_claude_settings "$key" ;;
    codex)    write_codex_config "$codex_config_file" "$base_url" "$key" "$user_email" "$user_name" "${codex_hide_weave_auto:-false}" ;;
    opencode) write_opencode_config "$opencode_config_file" "$base_url" "$key" "$user_email" "$user_name" ;;
    pi)
      write_pi_models_config "$pi_models_file" "$base_url" "$key" "$user_email" "$user_name"
      printf '%s\n' "$key" >"$pi_key_file"
      chmod 600 "$pi_key_file"
      ;;
    copilot) write_copilot_providers "$copilot_providers_file" "$base_url" "$key" "$user_email" "$user_name" ;;
    antigravity) write_antigravity_key "$key" ;;
    claude-desktop)
      write_desktop_shim_config "$key" "$user_email" "$user_name"
      start_desktop_shim_service
      ;;
  esac
}

verify_install() {
  local health_verified="false"
  install_verification_succeeded="false"

  # --quiet normally skips the health probe, but a return URL is only safe to
  # open after both probes have actually run and passed.
  if [ "$quiet" != "true" ] || [ -n "$return_url" ]; then
    if spin "Pinging $base_url/health" curl -fsS --max-time 5 "$base_url/health"; then
      health_verified="true"
    else
      warn "Could not reach $base_url/health within 5s. Settings are written; verify the router is running."
    fi
  fi

  [ -n "$api_key" ] || return 0

  [ -n "$validate_status_file" ] || validate_status_file="$(mktemp -t weave-validate.XXXXXX)"
  if spin "Validating API key" validate_key; then
    key_verdict="valid"
    [ "$health_verified" = "true" ] && install_verification_succeeded="true"
    return 0
  fi
  record_key_verdict

  # A key we read back off disk can have been revoked or rotated since it was
  # installed, and reusing it silently would leave a broken install behind
  # exactly where the old behavior (always prompt) would have fixed it. Ask
  # once, then rewrite the config with whatever the user pastes. Anywhere a
  # prompt isn't available — non-interactive, update, --quiet, no tty, or a
  # key that didn't come from disk — continue, and announce_done reports the
  # failure instead of claiming success.
  if [ "$key_verdict" = "rejected" ] && [ "$api_key_source" = "disk" ] \
     && [ "$non_interactive" != "true" ] && [ "$quiet" != "true" ] && [ -r /dev/tty ]; then
    warn "The router key already installed was rejected: $(key_problem)."
    prompt_for_key
    rewrite_installed_key "$api_key"
    if spin "Validating API key" validate_key; then
      key_verdict="valid"
      [ "$health_verified" = "true" ] && install_verification_succeeded="true"
    else
      record_key_verdict
    fi
    return 0
  fi

  if [ "$mode" = "update" ]; then
    # update is meant for cron/scripting: a rejected key is a real failure,
    # not a note in the log. --quiet callers opted out of the noise, not out
    # of the nonzero exit — a scheduled run that reports success here would
    # hide a revoked key indefinitely.
    if [ "$quiet" = "true" ]; then
      warn "Router could not verify the installed API key: $(key_problem). Re-run the installer to set a new one."
    else
      err "Router could not verify the installed API key: $(key_problem). Re-run the installer to set a new one."
    fi
    exit 1
  fi

}

# announce_done prints the closing line for the client named in $1. `update`
# refreshed an existing install rather than creating one, so it says so and
# skips the uninstall hint — that run was never the user's first contact with
# the installer.
announce_done() {
  write_setup_handoff
  printf "\n"
  if [ "$mode" = "update" ]; then
    printf "%s✓%s %s%sWeave Router config refreshed for %s.%s\n" \
      "$C_GREEN" "$C_RESET" "$C_BOLD" "$C_BRAND" "$1" "$C_RESET"
    return 0
  fi
  case "$key_verdict" in
    rejected|unverified)
      printf "%s✗%s %sWeave Router is configured for %s, but not working yet:%s %s.\n" \
        "$C_RED" "$C_RESET" "$C_BOLD" "$1" "$C_RESET" "$(key_problem)"
      printf "  Fix: %s\n" "$(key_fix_hint "--$target")"
      # A script that asked for no prompts reads the exit status, not the
      # output, so a key the router refused is a failed install. An unreachable
      # router proves nothing about the key and stays a success.
      if [ "$key_verdict" = "rejected" ] && [ "$non_interactive" = "true" ]; then
        print_uninstall_hint
        exit "$EXIT_KEY_REJECTED"
      fi
      ;;
    *)
      printf "%s✓%s %s%sWeave Router installed for %s.%s\n" \
        "$C_GREEN" "$C_RESET" "$C_BOLD" "$C_BRAND" "$1" "$C_RESET"
      if [ "$api_key_source" = "signin" ]; then
        printf "  Linked to your Weave account. Usage from all your machines shows at %s/home/router\n" "$sign_in_app_url"
      fi
      ;;
  esac
  open_return_url_if_verified
}

# write_setup_handoff passes this run's key and identity choice to the next
# client a multi-client `setup` installs, so each is asked for only once. A key
# the router did not accept is not passed on.
write_setup_handoff() {
  [ -n "${WEAVE_SETUP_HANDOFF_FILE:-}" ] && [ -f "$WEAVE_SETUP_HANDOFF_FILE" ] || return 0
  local shared_key=""
  [ "$key_verdict" = "valid" ] && shared_key="$api_key"
  printf '%s\n%s\n' "$shared_key" "$user_email" >"$WEAVE_SETUP_HANDOFF_FILE"
}




# print_next_steps tells a first-time user what stands between this install and
# their first routed prompt: the client's own login and, for Codex, the hook
# review it shows on first launch.
print_next_steps() {
  printf "\n"
  case "$target" in
    claude)
      if claude_login_missing; then
        printf "%sNext:%s Claude Code isn't signed in yet. Run %sclaude%s and type %s/login%s (or set ANTHROPIC_API_KEY); Weave Router routes your requests once you're signed in.\n" \
          "$C_BOLD" "$C_RESET" "$C_BOLD" "$C_RESET" "$C_BOLD" "$C_RESET"
      else
        printf "%sNext:%s run %sclaude%s; your next prompt goes through Weave Router.\n" \
          "$C_BOLD" "$C_RESET" "$C_BOLD" "$C_RESET"
      fi
      ;;
    codex)
      local codex_cmd="codex"
      [ "$scope" = "project" ] && codex_cmd="CODEX_HOME=$codex_dir codex"
      if codex_login_missing; then
        printf "%sNext:%s Codex isn't signed in yet. Run %s%s login%s first; Weave Router routes your requests once you're signed in.\n" \
          "$C_BOLD" "$C_RESET" "$C_BOLD" "$codex_cmd" "$C_RESET"
      else
        printf "%sNext:%s run %s%s%s; your next prompt goes through Weave Router.\n" \
          "$C_BOLD" "$C_RESET" "$C_BOLD" "$codex_cmd" "$C_RESET"
      fi
      printf "  On first launch Codex asks you to review Weave Router's hooks. Choose %sTrust all%s, or the routed-model title and \$router-on / \$router-off won't work.\n" \
        "$C_BOLD" "$C_RESET"
      ;;
  esac
}

# print_installed_skills_onboarding summarizes the slash commands (Claude Code)
# or skills (Codex) installed during onboarding so first-time users know what
# they can run inside their client and how to view the full list.
print_installed_skills_onboarding() {
  local prefix="/" label="commands" client="Claude Code"
  if [ "$target" = "codex" ]; then
    prefix='$'
    label="skills"
    client="Codex"
  fi
  printf "\n"
  printf "%sInstalled %s%s (run inside %s):\n" "$C_BOLD" "$label" "$C_RESET" "$client"
  printf "  %-28s %s\n" "${prefix}router-help" "Show all router $label and dashboard link"
  printf "  %-28s %s\n" "${prefix}router-status" "Check if routing is on/off and view session status"
  printf "  %-28s %s\n" "${prefix}router-on / ${prefix}router-off" "Turn Weave Router on or off (takes effect next launch)"
  printf "  %-28s %s\n" "${prefix}force-model <model> (${prefix}fm)" "Pin this session to a model (${prefix}unforce-model to clear)"
  printf "  %-28s %s\n" "${prefix}list-models" "List models you can pin"
  printf "  %-28s %s\n" "${prefix}router-feedback (${prefix}rf)" "Rate or report a routing decision (e.g. ${prefix}rf+ or ${prefix}rf- too slow)"
}

# finish_install closes a Claude Code or Codex run. Only a working first install
# gets onboarding; a failed check or an update must not invite the user in.
finish_install() {
  if [ "$mode" = "install" ] && [ "$quiet" != "true" ] && [ -z "$install_dir" ] && [ "$key_verdict" = "valid" ]; then
    local pkg="npx $npm_package_name" flags="--$target" feedback="type /rf <what happened> in Claude Code"
    [ "$scope" = "project" ] && flags="$flags --scope project"
    [ "$target" = "codex" ] && feedback="type \$rf <what happened> in Codex"
    print_next_steps
    print_installed_skills_onboarding
    printf "\n"
    printf "  %-14s %s\n" "Check routing" "$pkg status $flags"
    printf "  %-14s %s\n" "Turn off" "$pkg off $flags"
    printf "  %-14s %s\n" "Turn back on" "$pkg on $flags"
    if [ "$scope" = "user" ] && [ -n "$(beta_base_url)" ]; then
      case "$target" in
        claude) printf "  %-14s %s\n" "Try beta" "claude-beta  (or $pkg beta on)" ;;
        codex)  printf "  %-14s %s\n" "Try beta" "codex --profile weave-beta" ;;
      esac
    fi
    printf "  %-14s %s\n" "Give feedback" "$feedback"
    printf "  %-14s %s\n" "Uninstall" "$(uninstall_cmd)"
  elif [ "$mode" != "update" ]; then
    print_uninstall_hint
  fi
}

# ---------- codex install path (dispatch + exit before the Claude-only writes) ----------

# Install the Codex lifecycle helper that reflects the active router and the
# latest known routed model in the terminal title. The embedded copy keeps the
# standalone curl installer feature-complete; packaged installs use the
# canonical sibling asset.
# remove_codex_directive_helper deletes the UserPromptSubmit helper. Install no
# longer calls it — install_codex_directive_script writes the local-toggle hook
# in its place — but uninstall still does, and a registration left pointing at a
# deleted script would make Codex run a missing command on every prompt, so the
# two must go together. strip_weave_codex_hooks removes the registration; this
# removes the file.
remove_codex_directive_helper() {
  [ -e "$codex_directive_file" ] || return 0
  # Skip, do not exit: a symlink here is the user's, and aborting would leave
  # the install half-applied over something we were never going to touch.
  warn_if_symlink "$codex_directive_file" || return 0
  [ -f "$codex_directive_file" ] || return 0
  if grep -Fq '<!-- weave-router managed codex directive -->' "$codex_directive_file"; then
    rm -f "$codex_directive_file"
    ok "Removed the retired Codex directive hook at $codex_directive_file"
    rmdir "$(dirname "$codex_directive_file")" 2>/dev/null || true
  else
    warn "Leaving user-owned file at $codex_directive_file untouched."
  fi
}

install_codex_status_script() {
  local candidate status_src=""
  for candidate in \
    "$script_dir/codex-status.sh" \
    "$script_dir/../codex-status.sh"
  do
    if [ -f "$candidate" ]; then
      status_src="$candidate"
      break
    fi
  done
  if [ "$scope" = "user" ] && [ -z "$install_dir" ]; then
    mkdir -p "$(dirname "$codex_status_file")"
  else
    refuse_if_symlink "$codex_status_file"
  fi
  if [ -e "$codex_status_file" ] && { [ ! -f "$codex_status_file" ] || ! grep -Fq '<!-- weave-router managed codex status -->' "$codex_status_file"; }; then
    warn "A user-owned Codex status helper already exists at $codex_status_file; leaving it untouched."
    return 1
  fi
  if [ -n "$status_src" ]; then
    grep -Fq '<!-- weave-router managed codex status -->' "$status_src" || {
      warn "Codex status helper has no ownership marker; leaving it unchanged."
      return 1
    }
    cp "$status_src" "$codex_status_file"
  else
    cat >"$codex_status_file" <<'CODEX_STATUS_EOF'
#!/usr/bin/env bash
# <!-- weave-router managed codex status -->
#
# Codex lifecycle hook for the Weave Router. Codex passes a JSON object on
# stdin; the Stop hook includes the last assistant message, which carries the
# router's routed-model marker when the selected model changes. The helper
# keeps the last known routed model per session and reflects it in the terminal
# title, so the active router remains visible between turns without injecting
# another message into the conversation.
#
# Savings come from the router, not from local arithmetic. Codex records its
# own requested model on every turn and never the served one, so the per-turn
# pricing the Claude Code statusline does cannot be reproduced here — it would
# price both sides of the comparison at the same model and report zero. The
# router already sums the real thing per session, so the hook fetches
# GET <base>/v1/sessions/<id>/cost and renders what it returns. The fetch runs
# in a detached subshell writing a cache the NEXT turn reads, so no turn ever
# blocks on the network, and every failure path leaves the title model-only.

set -euo pipefail
export PATH="$PATH:$HOME/.weave/bin"

# ---------- release signing key ----------
#
# PLACEHOLDER — release signing key is installed by the release pipeline.
# Verify-only RSA-2048 public key (SPKI PEM) for install/MANIFEST.sig.b64,
# the signature over install/MANIFEST. Fetched code is admitted only when
# MANIFEST verifies under this key and the body's SHA-256 matches its row.
# Nobody holds the private half of the placeholder, so until the pipeline
# stamps the real key every verification fails closed. See
# install/RELEASE_SIGNING.md.
IFS= read -r -d '' WEAVE_RELEASE_PUBKEY_PEM <<'WEAVE_RELEASE_PUBKEY_EOF' || true
-----BEGIN PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAqGz9B3LhWVSNpBZ1cck6
EGUcKmUuAickojEl+En+d2ZtcD3pl63A3Yk0CpfpsFd0TF1/ALseyfNfkYRXl6B1
CZJcbJ8+MTSM4XzCNp3ELLwPqDmVGd0xGnB4e6aTYi63DJrUC5q9gmn5lLQLM1NW
AWPzXlOH/+goGDRcycuqjZxdpAhdsPKbkzCquEmdsT2/ftbqskcmAOTMwWsKR5Tf
GH3LCbInZUgVi64Y5wqgMy3jlooPAVZXa5GqwOgV2fXwWT+UJRf4MKtx80DzWhGk
E56DB1TSwErC9jp6jTWqKgdcdgMBTykjN58gD/7AIDbUhcgdIx9+tF6yoezyjuoE
jQIDAQAB
-----END PUBLIC KEY-----
WEAVE_RELEASE_PUBKEY_EOF

# ---------- release manifest verification ----------
#
# Shared by every fetched-code path: a downloaded body may replace an
# installed file only after weave_verify_manifest accepts the fetched MANIFEST
# and weave_verify_file matches the body against that MANIFEST's row. These
# helpers are duplicated verbatim in cc-statusline.sh, codex-status.sh and
# install.sh (and the copies install.sh embeds); keep them identical.
#
# They add the first openssl call to the installed statusline and Codex hook;
# before this only install.sh needed openssl. Both return 0 when verified,
# 1 when verification fails, and WEAVE_VERIFY_UNAVAILABLE (2) when openssl or
# a SHA-256 tool is missing. Callers refuse the swap on any non-zero status,
# so a machine without openssl never auto-updates (fail closed);
# WEAVE_STATUSLINE_UPDATE=0 remains the way to turn the refresh off.
WEAVE_VERIFY_UNAVAILABLE=2

# weave_verify_manifest <manifest> <sig.b64> <pubkey-pem>
# Checks the base64 RSA/SHA-256 signature in <sig.b64> over <manifest> with
# `openssl dgst -sha256 -verify`, using the PEM text in <pubkey-pem>.
weave_verify_manifest() {
  local manifest="${1:-}" sig_b64="${2:-}" pubkey_pem="${3:-}" dir out rc=1
  command -v openssl >/dev/null 2>&1 || return "$WEAVE_VERIFY_UNAVAILABLE"
  [[ -f "$manifest" && -s "$manifest" && -f "$sig_b64" && -s "$sig_b64" ]] || return 1
  [[ "$pubkey_pem" == *"-----BEGIN PUBLIC KEY-----"* ]] || return 1
  dir="$(mktemp -d "${TMPDIR:-/tmp}/weave-verify.XXXXXX")" || return 1
  if printf '%s\n' "$pubkey_pem" >"$dir/pub.pem" \
     && tr -d ' \t\r\n' <"$sig_b64" >"$dir/sig.b64" \
     && [[ -s "$dir/sig.b64" ]] \
     && openssl base64 -d -A -in "$dir/sig.b64" -out "$dir/sig" 2>/dev/null \
     && [[ -s "$dir/sig" ]]; then
    if out="$(openssl dgst -sha256 -verify "$dir/pub.pem" -signature "$dir/sig" "$manifest" 2>/dev/null)" \
       && [[ "$out" == "Verified OK" ]]; then
      rc=0
    fi
  fi
  rm -rf "$dir"
  return "$rc"
}

# weave_sha256 <file>: print the lowercase hex SHA-256 of <file>.
weave_sha256() {
  local out
  if command -v sha256sum >/dev/null 2>&1; then
    out="$(sha256sum <"$1")" || return 1
  elif command -v shasum >/dev/null 2>&1; then
    out="$(shasum -a 256 <"$1")" || return 1
  else
    return "$WEAVE_VERIFY_UNAVAILABLE"
  fi
  printf '%s\n' "${out%% *}"
}

# weave_verify_file <manifest> <path-in-manifest> <candidate>
# Succeeds only when <manifest> has exactly one well-formed row for
# <path-in-manifest> (e.g. install/cc-statusline.sh) and its digest equals the
# SHA-256 of <candidate>. Call only after weave_verify_manifest accepted
# <manifest>.
weave_verify_file() {
  local manifest="${1:-}" path_in_manifest="${2:-}" candidate="${3:-}" rows got rc
  [[ -n "$path_in_manifest" && -f "$manifest" && -f "$candidate" ]] || return 1
  rows="$(awk -v n="$path_in_manifest" 'NF == 2 && $2 == n { print $1 }' "$manifest")" || return 1
  [[ "$rows" =~ ^[0-9a-f]{64}$ ]] || return 1
  got="$(weave_sha256 "$candidate")" && rc=0 || rc=$?
  [[ "$rc" -eq 0 ]] || return "$rc"
  [[ "$got" =~ ^[0-9a-f]{64}$ && "$got" == "$rows" ]]
}

# ---------- unsigned self-hoster opt-in ----------
#
# WEAVE_STATUSLINE_TRUST_UNSIGNED=1 lets a self-hoster fork that serves its own
# copies skip the signed-manifest check, so the fork does not need a signing
# pipeline of its own. It is honored only for a source URL the user overrode
# to a host other than raw.githubusercontent.com; the default publisher always
# verifies. It provides no security property: a tampered replacement can
# remove this gate along with everything else. These helpers are duplicated
# verbatim in cc-statusline.sh, codex-status.sh and install.sh (and the copies
# install.sh embeds); keep them identical.
WEAVE_TRUST_UNSIGNED_WARNING='WEAVE_STATUSLINE_TRUST_UNSIGNED=1: skipping signature verification. This is advisory only — a tampered replacement script can remove this gate. The real trust boundary is the signed manifest on the default publisher.'

# weave_trust_unsigned <url>: succeeds when WEAVE_STATUSLINE_TRUST_UNSIGNED=1
# and <url>'s host is set and is not the default publisher.
weave_trust_unsigned() {
  [ "${WEAVE_STATUSLINE_TRUST_UNSIGNED:-}" = "1" ] || return 1
  local host_pattern='^[A-Za-z][A-Za-z0-9+.-]*://([^/?#@]*@)?(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9.-]+)(:[0-9]*)?([/?#].*)?$'
  [[ "${1:-}" =~ $host_pattern ]] || return 1
  local host
  host="$(printf '%s' "${BASH_REMATCH[2]}" | tr '[:upper:]' '[:lower:]')"
  host="${host%.}"
  [ "$host" != "raw.githubusercontent.com" ]
}

# weave_warn_trust_unsigned <url>...: prints WEAVE_TRUST_UNSIGNED_WARNING to
# stderr once when any <url> is trusted unsigned.
weave_warn_trust_unsigned() {
  local url
  for url in "$@"; do
    if weave_trust_unsigned "$url"; then
      printf '%s\n' "$WEAVE_TRUST_UNSIGNED_WARNING" >&2
      return 0
    fi
  done
  return 0
}

# ---------- pinned release source ----------
#
# The self-refresh downloads only from an immutable release tag, never from a
# mutable branch. WEAVE_RELEASE_TAG is the release this copy belongs to and is
# stamped by the release pipeline. The copy on main carries the newest signed
# release's tag, so a refresh reads that line from main to learn which tag to
# fetch, refuses any tag that is not strictly newer than its own (no
# downgrades), and then downloads MANIFEST, MANIFEST.sig.b64 and the script
# from that tag. The tag only picks where to download from; the signature over
# MANIFEST is the trust boundary. See install/RELEASE_SIGNING.md.
WEAVE_RELEASE_TAG="router-v0.2.39"
WEAVE_RELEASE_REPO_URL="https://raw.githubusercontent.com/weave-os/router"

# weave_release_tag_newer <candidate> <floor>: succeeds when both are
# router-vX.Y.Z tags and <candidate> is strictly newer than <floor>.
weave_release_tag_newer() {
  local re='^router-v([0-9]{1,9})\.([0-9]{1,9})\.([0-9]{1,9})$' cand_parts floor_parts i
  [[ "${1:-}" =~ $re ]] || return 1
  cand_parts=("${BASH_REMATCH[@]:1}")
  [[ "${2:-}" =~ $re ]] || return 1
  floor_parts=("${BASH_REMATCH[@]:1}")
  for i in 0 1 2; do
    (( 10#${cand_parts[i]} > 10#${floor_parts[i]} )) && return 0
    (( 10#${cand_parts[i]} < 10#${floor_parts[i]} )) && return 1
  done
  return 1
}

# weave_release_advertised_tag <file>: print the WEAVE_RELEASE_TAG assignment
# found in a downloaded copy of this script, if it is a well-formed tag.
weave_release_advertised_tag() {
  local tag
  [ -f "${1:-}" ] || return 1
  tag="$(sed -n 's/^WEAVE_RELEASE_TAG="\(router-v[0-9.]*\)"$/\1/p' "$1" 2>/dev/null)" || return 1
  tag="${tag%%$'\n'*}"
  [[ "$tag" =~ ^router-v[0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9}$ ]] || return 1
  printf '%s\n' "$tag"
}

# ---------- background self-refresh ----------
#
# Codex runs this helper on SessionStart and after every turn. Once per
# interval, use that lifecycle as the update check so installed helpers pick
# up router fixes without requiring the user to rerun the installer. The
# download is detached and swapped atomically; the current hook always
# finishes against the copy it started with.
#
# Downloads come from the newest signed release tag (see "pinned release
# source" above) and are swapped in only after the signed MANIFEST verifies.
#
# Set WEAVE_CODEX_STATUS_UPDATE=0 to disable it. Self-hosters can point
# WEAVE_CODEX_STATUS_URL at their own helper source; MANIFEST and
# MANIFEST.sig.b64 are then read from the same directory and must still verify
# under the embedded key, unless WEAVE_STATUSLINE_TRUST_UNSIGNED=1 and that URL
# is on another host (see "unsigned self-hoster opt-in" above), in which case
# only the shape checks apply. The common WEAVE_STATUSLINE_UPDATE and
# WEAVE_STATUSLINE_UPDATE_INTERVAL_DAYS variables remain accepted as aliases
# for users who configure both clients together.
#
# Fetched-code surface 3 (inventory in install.sh, "uninstall delegation"):
# the downloaded body replaces this hook and runs on the next Codex lifecycle
# event. It is swapped in only after weave_verify_manifest accepts the fetched
# MANIFEST and weave_verify_file matches the body to its row; on any failure
# the installed copy is left as it is.
weave_self_refresh() {
  # The published helper may predate classifier lifecycle forwarding. Do not
  # replace the hook implementation underneath an opted-in session.
  [ "${WEAVE_CAPTURE_LLM_CLASSIFIER:-}" = "1" ] && return 0
  [ "${WEAVE_CODEX_STATUS_UPDATE:-${WEAVE_STATUSLINE_UPDATE:-1}}" = "0" ] && return 0
  command -v curl >/dev/null 2>&1 || return 0

  local self="${BASH_SOURCE[0]:-$0}"
  [ -f "$self" ] && [ -w "$self" ] || return 0

  local interval_days="${WEAVE_CODEX_STATUS_UPDATE_INTERVAL_DAYS:-${WEAVE_STATUSLINE_UPDATE_INTERVAL_DAYS:-7}}"
  case "$interval_days" in
    ''|*[!0-9]*) return 0 ;;
  esac
  local interval_seconds=$(( interval_days * 86400 ))

  local cache_dir="${XDG_CACHE_HOME:-$HOME/.cache}/weave-router"
  mkdir -p "$cache_dir" 2>/dev/null || return 0
  local script_slug path_digest
  script_slug="$(printf '%s' "$self" | tr -c 'A-Za-z0-9._-' '_')"
  path_digest="$(printf '%s' "$self" | cksum | awk '{print $1}')"
  local stamp="$cache_dir/checked-at${script_slug}-${path_digest}-codex"

  local now stamp_mtime
  now="$(date +%s 2>/dev/null)" || return 0
  if [ -f "$stamp" ]; then
    stamp_mtime="$(stat -c %Y "$stamp" 2>/dev/null || stat -f %m "$stamp" 2>/dev/null)" || stamp_mtime=0
  else
    stamp_mtime=0
  fi
  if [ -n "${stamp_mtime:-}" ] && [ "$stamp_mtime" -gt 0 ] \
     && [ $(( now - stamp_mtime )) -lt "$interval_seconds" ]; then
    return 0
  fi

  # Stamp before forking so concurrent SessionStart/Stop hooks share one
  # download. A failed download consumes the interval; the next hook retries.
  : >"$stamp" 2>/dev/null || return 0

  local tmp="${self}.tmp.$$"
  (
    # Detach stdin so curl can't accidentally consume it, and silence all
    # output so nothing leaks into the client's display.
    exec </dev/null
    local base url outcome=fail unsigned=0 tag="" body_tag=""
    if [ -n "${WEAVE_CODEX_STATUS_URL:-}" ]; then
      url="$WEAVE_CODEX_STATUS_URL"
      base="${url%/*}"
      weave_trust_unsigned "$url" && unsigned=1
    else
      base=""
      if curl -fsSL --max-time 15 "$WEAVE_RELEASE_REPO_URL/main/install/codex-status.sh" -o "$tmp.channel" 2>/dev/null; then
        tag="$(weave_release_advertised_tag "$tmp.channel")" || tag=""
        if weave_release_tag_newer "$tag" "$WEAVE_RELEASE_TAG"; then
          base="$WEAVE_RELEASE_REPO_URL/$tag/install"
        else
          outcome=current
        fi
      fi
      rm -f "$tmp.channel"
      url="$base/codex-status.sh"
    fi
    # Verify before anything touches $self: the MANIFEST signature under the
    # embedded key, then this body's SHA-256 against its MANIFEST row. The
    # signature does not name a release, so the body's own WEAVE_RELEASE_TAG
    # must be newer than this copy's and, when fetched from a tag, equal it; an
    # older signed release replayed under a newer name or URL is refused. The shape checks stay as a second line of defence, and are
    # the only check for a source trusted unsigned. A body that downloaded but
    # failed a check is "rejected", not "fail": retrying it next turn would
    # fetch the same bytes again.
    if [ "$unsigned" = "1" ]; then
      curl -fsSL --max-time 15 "$url" -o "$tmp" 2>/dev/null && outcome=fetched
    elif [ -n "$base" ] \
       && curl -fsSL --max-time 15 "$base/MANIFEST" -o "$tmp.MANIFEST" 2>/dev/null \
       && curl -fsSL --max-time 15 "$base/MANIFEST.sig.b64" -o "$tmp.MANIFEST.sig.b64" 2>/dev/null \
       && curl -fsSL --max-time 15 "$url" -o "$tmp" 2>/dev/null; then
      outcome=rejected
      if weave_verify_manifest "$tmp.MANIFEST" "$tmp.MANIFEST.sig.b64" "$WEAVE_RELEASE_PUBKEY_PEM" \
         && weave_verify_file "$tmp.MANIFEST" "install/codex-status.sh" "$tmp" \
         && body_tag="$(weave_release_advertised_tag "$tmp")" \
         && weave_release_tag_newer "$body_tag" "$WEAVE_RELEASE_TAG" \
         && { [ -z "$tag" ] || [ "$body_tag" = "$tag" ]; }; then
        outcome=fetched
      fi
    fi
    if [ "$outcome" = "fetched" ]; then
      if [ -s "$tmp" ] \
         && head -n 1 "$tmp" | grep -q '^#!.*bash' \
         && [ "$(wc -c <"$tmp")" -ge 1024 ]; then
        outcome=verified
      else
        outcome=rejected
      fi
    fi
    rm -f "$tmp.MANIFEST" "$tmp.MANIFEST.sig.b64"
    if [ "$outcome" = "verified" ]; then
      if cmp -s "$tmp" "$self"; then
        rm -f "$tmp"
      else
        chmod 700 "$tmp" 2>/dev/null || true
        mv "$tmp" "$self" 2>/dev/null || rm -f "$tmp"
      fi
    else
      rm -f "$tmp"
    fi
  ) >/dev/null 2>&1 &
  disown 2>/dev/null || true
  return 0
}

async_title_enabled=0
[ ! -t 2 ] || async_title_enabled=1

state_root="${XDG_CACHE_HOME:-$HOME/.cache}/weave-router/codex"
helper_dir="$(cd "$(dirname "$0")" 2>/dev/null && pwd -P)"
disabled_marker="$helper_dir/.weave-router-disabled"
router_badge_sentinel=$'⁣⁠⁣⁠'

display_hidden_file() {
  printf '%s/display-hidden-%s' "$state_root" "$(printf '%s' "$helper_dir" | cksum | tr -c '0-9' '-')"
}

write_display_headers() {
  printf 'header = "X-Weave-Router-Key: %s"\n' "$2" >"$1"
  case "$3" in
    ''|*[!A-Za-z0-9@._+-]*) ;;
    *) printf 'header = "X-Weave-User-Email: %s"\n' "$3" >>"$1" ;;
  esac
}

refresh_display_settings() {
  local base_url="$1" header_file="$2" max_time="$3" display_url display_body hidden="0" hidden_file
  hidden_file="$(display_hidden_file)"
  display_url="${WEAVE_CODEX_DISPLAY_SETTINGS_URL:-}"
  if [ -z "$display_url" ]; then
    display_url="${base_url%/}"
    case "$display_url" in
      file://*) ;;
      *) display_url="${display_url%/v1}/v1/display-settings" ;;
    esac
  fi
  display_body="$(curl -fsS --max-time "$max_time" --max-filesize 8192 -K "$header_file" "$display_url" 2>/dev/null)" || return 0
  [ "$(jq -r '.hide_terminal_surfaces // false' <<<"$display_body" 2>/dev/null)" = "true" ] && hidden="1"
  printf '%s' "$hidden" >"$hidden_file.tmp.$$" 2>/dev/null && mv "$hidden_file.tmp.$$" "$hidden_file" 2>/dev/null
  rm -f "$hidden_file.tmp.$$" 2>/dev/null
  sync_weave_auto_model "$(jq -r 'if has("hide_weave_auto") then .hide_weave_auto | tostring else "" end' <<<"$display_body" 2>/dev/null)"
}

# Blind experiment subjects pick models freely and their arm decides what
# serves, so the router leaves Weave Auto out of their model list. A config
# still set to weave-auto falls back to Codex's default model instead, and a
# marker beside the config brings it back once the experiment ends, unless the
# user chose another model in between. A response without hide_weave_auto
# changes nothing.
sync_weave_auto_model() {
  local hide="$1" config marker tmp
  [ "$hide" = "true" ] || [ "$hide" = "false" ] || return 0
  config="$(codex_config_path)"
  [ -n "$config" ] && [ ! -L "$config" ] || return 0
  marker="$(dirname "$config")/.weave-auto-hidden"
  if [ "$hide" = "true" ]; then
    awk '/^[[:space:]]*\[/ { exit } /^[[:space:]]*model[[:space:]]*=[[:space:]]*"weave-auto"[[:space:]]*$/ { found = 1 } END { exit(found ? 0 : 1) }' "$config" || return 0
    tmp="$(mktemp "$marker.XXXXXX" 2>/dev/null)" || return 0
    mv "$tmp" "$marker" 2>/dev/null || { rm -f "$tmp" 2>/dev/null; return 0; }
    tmp="$(mktemp "$config.weave-tmp.XXXXXX" 2>/dev/null)" || return 0
    if awk '/^[[:space:]]*\[/ { in_section = 1 } !in_section && /^[[:space:]]*model[[:space:]]*=[[:space:]]*"weave-auto"[[:space:]]*$/ { next } { print }' "$config" >"$tmp" 2>/dev/null; then
      mv "$tmp" "$config" 2>/dev/null
    fi
    rm -f "$tmp" 2>/dev/null
    return 0
  fi
  [ -f "$marker" ] || return 0
  # Restore only while Codex still routes through Weave and has no model of
  # its own; an "off" config or a newer pick keeps what the user has.
  if awk '/^[[:space:]]*\[/ { exit } /^[[:space:]]*model[[:space:]]*=/ { model = 1 } /^[[:space:]]*model_provider[[:space:]]*=[[:space:]]*"weave"[[:space:]]*$/ { routed = 1 } END { exit(routed && !model ? 0 : 1) }' "$config"; then
    tmp="$(mktemp "$config.weave-tmp.XXXXXX" 2>/dev/null)" || return 0
    if ! { awk '/^[[:space:]]*model_provider[[:space:]]*=[[:space:]]*"weave"[[:space:]]*$/ && !done { print; print "model = \"weave-auto\""; done = 1; next } { print }' "$config" >"$tmp" 2>/dev/null \
      && mv "$tmp" "$config" 2>/dev/null; }; then
      rm -f "$tmp" 2>/dev/null
      return 0
    fi
  fi
  rm -f "$marker" 2>/dev/null
}

# A cold cache fetches the setting once in the foreground, briefly, so a
# subject whose surfaces are hidden never sees a branded first title.
display_file_younger_than() {
  local mtime now
  [ -f "$1" ] || return 1
  mtime="$(stat -c %Y "$1" 2>/dev/null || stat -f %m "$1" 2>/dev/null)" || return 1
  now="$(date +%s 2>/dev/null)" || return 1
  [ $(( now - mtime )) -lt "$2" ]
}

# A cold cache, or a hidden setting past its grace window, fetches in the
# foreground; a merely stale setting refreshes in the background. Failed
# fetches are rate-limited by the .refreshed stamp.
prime_display_settings() {
  local hidden_file stamp
  hidden_file="$(display_hidden_file)"
  stamp="$hidden_file.refreshed"
  [ -f "$stamp" ] || [ ! -f "$hidden_file" ] || stamp="$hidden_file"
  display_file_younger_than "$stamp" "${WEAVE_DISPLAY_SETTINGS_TTL_SECONDS:-300}" && return 0
  if [ -f "$hidden_file" ] && { [ "$(cat "$hidden_file" 2>/dev/null)" != "1" ] \
    || display_file_younger_than "$hidden_file" "${WEAVE_DISPLAY_SETTINGS_HIDDEN_GRACE_SECONDS:-604800}"; }; then
    touch "$hidden_file.refreshed" 2>/dev/null
    ( exec </dev/null >/dev/null 2>&1; prime_display_settings_now ) &
    return 0
  fi
  prime_display_settings_now
}

prime_display_settings_now() {
  local endpoint header_file
  endpoint="$(read_codex_endpoint)" || return 0
  [ -n "$endpoint" ] || return 0
  mkdir -p "$state_root" 2>/dev/null || return 0
  touch "$(display_hidden_file).refreshed" 2>/dev/null
  header_file="$(mktemp "$state_root/.headers.XXXXXX")" || return 0
  chmod 600 "$header_file"
  write_display_headers "$header_file" "$(printf '%s' "$endpoint" | sed -n 2p)" "$(printf '%s' "$endpoint" | sed -n 3p)"
  refresh_display_settings "$(printf '%s' "$endpoint" | sed -n 1p)" "$header_file" 2
  rm -f "$header_file"
}

codex_surfaces_hidden() {
  local hidden_file
  prime_display_settings
  hidden_file="$(display_hidden_file)"
  if [ ! -f "$hidden_file" ]; then
    display_file_younger_than "$hidden_file.refreshed" "${WEAVE_DISPLAY_SETTINGS_TTL_SECONDS:-300}"
    return
  fi
  [ "$(cat "$hidden_file" 2>/dev/null)" = "1" ] || return 1
  display_file_younger_than "$hidden_file" "${WEAVE_DISPLAY_SETTINGS_HIDDEN_GRACE_SECONDS:-604800}"
}

emit_title() {
  local title="$1"
  case "$title" in
    "Weave Router"*) if codex_surfaces_hidden; then title="Codex"; fi ;;
  esac
  if [ -n "${WEAVE_CODEX_STATUS_TITLE_FILE:-}" ]; then
    printf '%s\n' "$title" >"$WEAVE_CODEX_STATUS_TITLE_FILE"
  elif { [ -t 2 ] || [ "${async_title_enabled:-0}" = "1" ]; } && [ -w /dev/tty ]; then
    printf '\033]0;%s\007' "$title" >/dev/tty
  fi
  return 0
}

safe_session_id() {
  local id="$1"
  case "$id" in
    ''|*[!A-Za-z0-9._-]*) return 1 ;;
  esac
  [ "${#id}" -le 128 ] || return 1
  printf '%s' "$id"
}

safe_display_value() {
  printf '%s' "$1" | sed 's/[^A-Za-z0-9._:\/-]//g' | cut -c1-64
}

state_file_for() {
  local id scope
  id="$(safe_session_id "$1")" || return 1
  scope="$(printf '%s' "$helper_dir" | cksum | awk '{print $1}')"
  printf '%s/%s-%s.state' "$state_root" "$scope" "$id"
}

read_state() {
  local file="$1" key value
  [ -f "$file" ] || return 0
  while IFS='=' read -r key value; do
    case "$key" in
      routed_model) routed_model="$value" ;;
      last_pin_model) last_pin_model="$value" ;;
      command_ids) command_ids="$value" ;;
    esac
  done <"$file"
}

write_state() {
  local file="$1" tmp
  mkdir -p "$state_root"
  chmod 700 "$state_root"
  tmp="$(mktemp "$state_root/.state.XXXXXX")"
  printf 'requested_model=%s\nrouted_model=%s\nlast_pin_model=%s\ncommand_ids=%s\n' "$requested_model" "$routed_model" "$last_pin_model" "$command_ids" >"$tmp"
  chmod 600 "$tmp"
  mv "$tmp" "$file"
}

cost_file_for() {
  local id
  id="$(safe_session_id "$1")" || return 1
  printf '%s/%s.cost' "$state_root" "$id"
}

context_file_for() {
  local id scope
  id="$(safe_session_id "$1")" || return 1
  scope="$(printf '%s' "$helper_dir" | cksum | awk '{print $1}')"
  printf '%s/%s-%s.context' "$state_root" "$scope" "$id"
}

generation_file_for() {
  local id scope
  id="$(safe_session_id "$1")" || return 1
  scope="$(printf '%s' "$helper_dir" | cksum | awk '{print $1}')"
  printf '%s/active-%s-%s' "$state_root" "$scope" "$id"
}

state_lock_for() {
  local id scope
  id="$(safe_session_id "$1")" || return 1
  scope="$(printf '%s' "$helper_dir" | cksum | awk '{print $1}')"
  printf '%s/state-%s-%s.lock' "$state_root" "$scope" "$id"
}

acquire_state_lock() {
  local lock="$1" attempt=0 lock_mtime now dead
  while ! mkdir "$lock" 2>/dev/null; do
    lock_mtime="$(stat -c %Y "$lock" 2>/dev/null || stat -f %m "$lock" 2>/dev/null)" || lock_mtime=0
    now="$(date +%s 2>/dev/null)" || now=0
    if [ "$lock_mtime" -gt 0 ] && [ $((now - lock_mtime)) -gt 30 ]; then
      dead="${lock}.dead.$$"
      mv "$lock" "$dead" 2>/dev/null || continue
      rmdir "$dead" 2>/dev/null || true
      continue
    fi
    attempt=$((attempt + 1))
    [ "$attempt" -lt 1000 ] || return 1
    sleep 0.01
  done
  return 0
}

release_state_lock() {
  rmdir "$1" 2>/dev/null || true
}

context_snapshot() {
  local file="$1" id="$2" now
  [ -f "$file" ] || return 0
  [ "$(wc -c <"$file")" -le 4096 ] || return 0
  now="$(date +%s)"
  jq -ce --arg session "$id" --argjson now "$now" '

    def tokens: type == "number" and floor == . and . > 0 and . <= 2147483647;
    def epoch: sub("\\.[0-9]+Z$"; "Z") | fromdateiso8601;
    .context_snapshot as $s |
    select(.session_id == $session and $s.version == 1 and $s.estimate_kind == "approximate") |
    select(($s.estimate_tokens | tokens) and ($s.context_window | tokens) and ($s.output_reserve_tokens | tokens)) |
    select(($s.served_model | type) == "string" and ($s.served_model | test("^[A-Za-z0-9._:/-]{1,128}$"))) |
    select(($s.request_id | type) == "string" and ($s.request_id | length) > 0 and ($s.request_id | length) <= 128) |
    ($s.recorded_at | epoch) as $recorded | ($s.requested_at | epoch) as $requested |
    select($requested > 0 and $requested <= $recorded and $recorded <= $now and $now - $recorded <= 300) |
    $s
  ' "$file" 2>/dev/null || true
}

# The Stop payload preserves this exact router wire record in raw Markdown.
# A general Markdown parser would add a runtime dependency to standalone installs.
command_outcome() {
  printf '%s' "$1" | jq -Rsec '
    def safe_identifier: type == "string" and test("^[A-Za-z0-9._:/-]{1,128}$");
    capture("(?:^|\n)\\[weave-router-command-v1\\]: <weave-router:(?<encoded>[A-Za-z0-9_-]{1,8192})>(?:\n|$)").encoded |
    gsub("-"; "+") | gsub("_"; "/") | @base64d | fromjson |
    select(.version == 1 and (.id | type == "string" and test("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$"))) |
    select(.command == "force_model" or .command == "router_session" or .command == "router_help" or .command == "list_models" or .command == "router_models" or .command == "router_feedback" or .command == "loop_stop") |
    select(.disposition == "accepted" or .disposition == "rejected") |
    select(.pin.transition == "unchanged" or
      (.command == "force_model" and .disposition == "accepted" and
        (.pin.transition == "cleared" or (.pin.transition == "applied" and
          (.pin.model | safe_identifier) and (.pin.provider | safe_identifier) and
          (.pin.effort == null or (.pin.effort | safe_identifier))))))
  ' 2>/dev/null || true
}

pin_clause() {
  [ -z "$last_pin_model" ] || printf ' · last pin: %s' "$(safe_display_value "$last_pin_model")"
}

context_clause() {
  local snapshot="$1"
  [ -n "$snapshot" ] || return 0
  awk -v estimate="$(jq -r '.estimate_tokens' <<<"$snapshot")" -v window="$(jq -r '.context_window' <<<"$snapshot")" 'BEGIN {
    printf " · last Router ctx est. ~%s/%s", (estimate < 1000 ? estimate : sprintf("%.0fk", estimate/1000)), (window < 1000 ? window : sprintf("%.0fk", window/1000))
  }'
}

# Reads the router base URL and key out of the Codex config this install owns.
# Resolved from the helper's own location first so a project-scope install never
# reads (or leaks) the user-scope key: the project helper lives in the same
# .codex directory as its config, while the user-scope helper sits in ~/.weave
# and reads ~/.codex. Values are scoped to the [model_providers.weave] table so
# a key-shaped string the user wrote elsewhere in the file is never adopted. awk,
# not a TOML parser, because the Codex target deliberately does not require jq
# for config reads.
#
# Scoped to the table rather than the managed comment markers, and matching the
# header name quoted or bare, because Codex rewrites config.toml through a TOML
# serializer whenever it persists its own state: comments do not survive, so the
# markers vanish while the table remains, and the inline http_headers come back
# as a subtable with the header name unquoted. A marker-scoped, quoted-only read
# resolved nothing on any config Codex had touched, which silently dropped the
# savings figure from the title with no error anywhere.
# Project/custom installs name the helper weave-status.sh and keep it next
# to their config.toml. Falling through to ~/.codex would fetch another
# installation's session cost with that key. The user-scope helper
# (codex-status.sh in ~/.weave) has no adjacent config and owns HOME.
codex_config_path() {
  if [ -f "$helper_dir/config.toml" ]; then
    printf '%s' "$helper_dir/config.toml"
  elif [ "$(basename "$0")" != "weave-status.sh" ] && [ -f "$HOME/.codex/config.toml" ]; then
    printf '%s' "$HOME/.codex/config.toml"
  fi
}

read_codex_endpoint() {
  local config
  config="$(codex_config_path)"
  [ -n "$config" ] || return 0
  awk '
    # Cut a TOML comment, honouring quoted strings so a # inside a value stays.
    # A full-line comment reduces to empty and matches nothing below, so this
    # replaces a separate skip rule -- and unlike one, it also catches a comment
    # trailing another assignment, which the unanchored matches would otherwise
    # read as live config on any line preceding the real value.
    function weave_strip_comment(line,   i, c, out, indq, insq, esc) {
      out = ""
      indq = 0
      insq = 0
      esc = 0
      for (i = 1; i <= length(line); i++) {
        c = substr(line, i, 1)
        if (esc) { out = out c; esc = 0; continue }
        # Only basic strings have escapes; a backslash in a literal string is
        # data, so consuming the next character there would mis-track the quote.
        if (indq && c == "\\") { out = out c; esc = 1; continue }
        if (!insq && c == "\"") { indq = !indq; out = out c; continue }
        if (!indq && c == "'"'"'") { insq = !insq; out = out c; continue }
        if (c == "#" && !indq && !insq) break
        out = out c
      }
      return out
    }
    { $0 = weave_strip_comment($0) }
    /^[[:space:]]*\[/ {
      in_provider = ($0 ~ /^[[:space:]]*\[[[:space:]]*model_providers[[:space:]]*\.[[:space:]]*weave[[:space:]]*(\.[^]]*)?\][[:space:]]*(#.*)?$/)
      next
    }
    !in_provider { next }
    match($0, /base_url[[:space:]]*=[[:space:]]*"[^"]*"/) {
      v = substr($0, RSTART, RLENGTH)
      sub(/^.*=[[:space:]]*"/, "", v); sub(/"$/, "", v)
      if (url == "") url = v
    }
    match($0, /"?X-Weave-Router-Key"?[[:space:]]*=[[:space:]]*"[^"]*"/) {
      v = substr($0, RSTART, RLENGTH)
      sub(/^.*=[[:space:]]*"/, "", v); sub(/"$/, "", v)
      if (key == "") key = v
    }
    match($0, /"?X-Weave-User-Email"?[[:space:]]*=[[:space:]]*"[^"]*"/) {
      v = substr($0, RSTART, RLENGTH)
      sub(/^.*=[[:space:]]*"/, "", v); sub(/"$/, "", v)
      if (email == "") email = v
    }
    END { if (url != "" && key != "") printf "%s\n%s\n%s\n", url, key, email }
  ' "$config" 2>/dev/null || true
}

# Kicks off a detached fetch of this session's committed cost. The result lands
# in a cache the next turn reads; this turn renders whatever is already there.
# Fire-and-forget on purpose — a slow or unreachable router must never stall a
# Codex turn, and every failure simply leaves the previous cache in place.
refresh_session_cost() {
  local id="$1" file="$2" context_file="$3" generation="$4"
  [ "${WEAVE_CODEX_STATUS_SAVINGS:-1}" = "0" ] && [ "${WEAVE_CODEX_STATUS_CONTEXT:-1}" = "0" ] && return 0
  command -v curl >/dev/null 2>&1 || return 0

  local endpoint base_url key email active_file state_lock
  endpoint="$(read_codex_endpoint)" || return 0
  base_url="$(printf '%s' "$endpoint" | sed -n 1p)"
  key="$(printf '%s' "$endpoint" | sed -n 2p)"
  email="$(printf '%s' "$endpoint" | sed -n 3p)"
  [ -n "$base_url" ] && [ -n "$key" ] || return 0

  mkdir -p "$state_root" 2>/dev/null || return 0
  chmod 700 "$state_root" 2>/dev/null || true
  active_file="$(generation_file_for "$id")" || return 0
  state_lock="$(state_lock_for "$id")" || return 0

  (
    exec </dev/null
    # mkdir is the portable atomic test-and-set. A crashed holder would block
    # refreshes forever, so a lock older than the fetch timeout is reclaimed.
    lock="$file.lock"
    if ! mkdir "$lock" 2>/dev/null; then
      lock_mtime="$(stat -c %Y "$lock" 2>/dev/null || stat -f %m "$lock" 2>/dev/null)" || lock_mtime=0
      lock_now="$(date +%s 2>/dev/null)" || lock_now=0
      if [ "${lock_mtime:-0}" -le 0 ] || [ $(( lock_now - lock_mtime )) -le 30 ]; then
        exit 0
      fi
      rm -rf "$lock" 2>/dev/null
      mkdir "$lock" 2>/dev/null || exit 0
    fi
    trap 'rmdir "$lock" 2>/dev/null' EXIT

    # A file:// base is the offline/test seam: curl reads it as the response
    # body directly, so the endpoint path is meaningless for it.
    url="${base_url%/}"
    case "$url" in
      file://*) ;;
      *) url="${url%/v1}/v1/sessions/$id/cost" ;;
    esac
    header_file="$(mktemp "$state_root/.headers.XXXXXX")" || exit 0
    chmod 600 "$header_file"
    write_display_headers "$header_file" "$key" "$email"
    refresh_display_settings "$base_url" "$header_file" 5
    if ! body="$(curl -fsS --max-time 5 --max-filesize 8192 -K "$header_file" "$url" 2>/dev/null)"; then
      rm -f "$header_file"
      exit 0
    fi
    rm -f "$header_file"
    [ "$(printf '%s' "$body" | wc -c)" -le 8192 ] || exit 0
    response_session="$(jq -r '.session_id // empty' <<<"$body" 2>/dev/null)" || exit 0
    [ -z "$response_session" ] || [ "$response_session" = "$id" ] || exit 0
    context_tmp=""
    fresh_snapshot=""
    fresh_title=""
    savings_tmp=""
    savings=""
    fresh_model=""
    fresh_requested=""
    if [ "${WEAVE_CODEX_STATUS_CONTEXT:-1}" != "0" ]; then
      context_tmp="$(mktemp "$state_root/.context.XXXXXX")" || exit 0
      chmod 600 "$context_tmp"
      printf '%s' "$body" >"$context_tmp" || { rm -f "$context_tmp"; exit 0; }
      fresh_snapshot="$(context_snapshot "$context_tmp" "$id")"
      if [ -n "$fresh_snapshot" ]; then
        fresh_model="$(safe_display_value "$(jq -r '.served_model' <<<"$fresh_snapshot")")"
        fresh_requested="$(jq -r '.requested_model // empty' <<<"$fresh_snapshot")"
        if { [ -z "$requested_model" ] || [ "$fresh_requested" = "$requested_model" ]; } \
           && { [ -z "$force_model" ] || [ "$fresh_model" = "$(safe_display_value "$force_model")" ]; } \
           && { [ -z "$marker_model" ] || [ "$fresh_model" = "$routed_model" ]; }; then
          shown_requested="$requested_model"
          [ -n "$shown_requested" ] || shown_requested="$(safe_display_value "$fresh_requested")"
          if [ -n "$shown_requested" ] && [ "$fresh_model" != "$shown_requested" ]; then
            fresh_title="Weave Router · $shown_requested → $fresh_model"
          else
            fresh_title="Weave Router · $fresh_model"
          fi
        fi
      fi
    fi
    if [ "${WEAVE_CODEX_STATUS_SAVINGS:-1}" != "0" ]; then
      # savings_usd is the router's own (requested - actual). A body without it
      # (404, error envelope, older router) leaves the cache untouched.
      savings="$(printf '%s' "$body" | jq -r '.savings_usd // empty' 2>/dev/null)" || savings=""
      case "$savings" in ''|*[!0-9.eE+-]*) savings="" ;; esac
      if [ -n "$savings" ]; then
        savings_tmp="$(mktemp "$state_root/.cost.XXXXXX")" || savings=""
        if [ -n "$savings" ]; then
          if ! chmod 600 "$savings_tmp" 2>/dev/null || ! printf '%s' "$savings" >"$savings_tmp" 2>/dev/null; then
            rm -f "$savings_tmp"
            savings_tmp=""
          fi
        fi
      fi
    fi
    if ! acquire_state_lock "$state_lock"; then
      rm -f "$context_tmp" "$savings_tmp"
      exit 0
    fi
    trap 'release_state_lock "$state_lock"; rmdir "$lock" 2>/dev/null || true' EXIT
    if [ "$(cat "$active_file" 2>/dev/null)" = "$generation" ]; then
      if [ "${WEAVE_CODEX_STATUS_CONTEXT:-1}" != "0" ]; then
        if [ -n "$fresh_snapshot" ]; then
          existing_snapshot="$(context_snapshot "$context_file" "$id")"
          if [ -n "$existing_snapshot" ] && ! jq -en --argjson incoming "$fresh_snapshot" --argjson existing "$existing_snapshot" '
            def instant:
              capture("^(?<whole>[0-9-]+T[0-9:]+)(?:\\.(?<fraction>[0-9]{1,9}))?Z$") |
              [.whole, ((.fraction // "") + "000000000" | .[:9])];
            [($incoming.requested_at | instant), ($incoming.recorded_at | instant)] as $incoming_time |
            [($existing.requested_at | instant), ($existing.recorded_at | instant)] as $existing_time |
            $incoming_time > $existing_time or
              ($incoming_time == $existing_time and $incoming.request_id == $existing.request_id)
          ' >/dev/null 2>&1; then
            rm -f "$context_tmp" "$savings_tmp"
            exit 0
          elif mv "$context_tmp" "$context_file" 2>/dev/null; then
            context_tmp=""
          else
            fresh_title=""
          fi
        else
          rm -f "$context_file"
        fi
      fi
      if [ -n "$savings_tmp" ]; then
        if mv "$savings_tmp" "$file" 2>/dev/null; then
          savings_tmp=""
        else
          rm -f "$savings_tmp"
          savings_tmp=""
        fi
      fi
      if [ -n "$fresh_title" ] && [ ! -f "$disabled_marker" ]; then
        emit_title "$fresh_title$(savings_clause "$file")$(context_clause "$fresh_snapshot")$(pin_clause)"
      fi
    fi
    release_state_lock "$state_lock"
    rm -f "$context_tmp" "$savings_tmp"
  ) >/dev/null 2>&1 &
  disown 2>/dev/null || true
}

# Renders the cached savings as a display clause, or nothing. Values below a
# cent read as "<$0.01" rather than "$0.00", which would be indistinguishable
# from "the router ran and did not beat your selection". A negative total means
# the router upgraded hard turns past the requested model; it reads as "cost
# $X more" rather than a negative saving.
savings_clause() {
  local file="$1" raw
  [ "${WEAVE_CODEX_STATUS_SAVINGS:-1}" = "0" ] && return 0
  [ -f "$file" ] || return 0
  raw="$(cat "$file" 2>/dev/null)" || return 0
  case "$raw" in
    ''|*[!0-9.eE+-]*) return 0 ;;
  esac
  awk -v v="$raw" 'BEGIN{
    v = v + 0
    if (v <= -0.01) { printf " · cost $%.2f more", -v; exit }
    if (v <= -0.005) { printf " · cost <$0.01 more"; exit }
    if (v < 0.005) { exit }
    if (v < 0.01)  { printf " · saved <$0.01"; exit }
    printf " · saved $%.2f", v
  }' 2>/dev/null || true
}

set -e

case "${1:-hook}" in
  --direct)
    emit_title "Codex · direct"
    exit 0
    ;;
  --on)
    rm -f "$disabled_marker"
    emit_title "Weave Router · active"
    exit 0
    ;;
  --off)
    [ ! -L "$disabled_marker" ] || exit 0
    : >"$disabled_marker"
    chmod 600 "$disabled_marker"
    emit_title "Codex · direct"
    exit 0
    ;;
  --sync-weave-auto)
    sync_weave_auto_model "${2:-}"
    exit 0
    ;;
esac

payload="$(cat)"
[ -n "$payload" ] || exit 0
[ "${WEAVE_CODEX_STATUS_UPDATE:-${WEAVE_STATUSLINE_UPDATE:-1}}" = "0" ] \
  || weave_warn_trust_unsigned "${WEAVE_CODEX_STATUS_URL:-}"
weave_self_refresh 2>/dev/null || true
command -v jq >/dev/null 2>&1 || exit 0
jq -e . >/dev/null 2>&1 <<<"$payload" || exit 0

hook_event_name="$(jq -r '.hook_event_name // ""' <<<"$payload")"
if [ "${WEAVE_CAPTURE_LLM_CLASSIFIER:-}" = "1" ] && [ -n "${WEAVE_CAPTURE_HOOK_TOKEN:-}" ]; then
  classifier_hook_url="${WEAVE_CAPTURE_HOOK_URL:-http://127.0.0.1:41984/classifier/hook}"
  if [[ "$classifier_hook_url" =~ ^http://(127\.0\.0\.1|localhost|\[::1\]):[0-9]+/classifier/hook$ ]]; then
  case "$hook_event_name" in
    SessionStart|PreToolUse|PreCompact)
      # Send lifecycle identifiers only. A failed hook cannot enroll a thread;
      # the opted-in capture proxy rejects its inference request instead.
      jq -c '{hook_event_name,session_id,source,tool_name}' <<<"$payload" |
        curl -fsS --max-time 2 -H 'Content-Type: application/json' \
          -H "X-Weave-Capture-Hook-Token: $WEAVE_CAPTURE_HOOK_TOKEN" \
          --data-binary @- "$classifier_hook_url" >/dev/null 2>&1 || true
      ;;
  esac
  fi
fi
session_id="$(safe_session_id "$(jq -r '.session_id // empty' <<<"$payload")")" || exit 0
active_file="$(generation_file_for "$session_id")"
state_lock="$(state_lock_for "$session_id")"
mkdir -p "$state_root"
chmod 700 "$state_root"
acquire_state_lock "$state_lock" || exit 0
trap 'release_state_lock "$state_lock"' EXIT
turn_file="${active_file}.turn"
turn_id="$(safe_session_id "$(jq -r '.turn_id // empty' <<<"$payload")")" || turn_id=""
if [ "$hook_event_name" = "SessionStart" ]; then
  rm -f "$turn_file"
elif [ "$hook_event_name" = "UserPromptSubmit" ]; then
  if [ -n "$turn_id" ]; then
    printf '%s' "$turn_id" >"$turn_file"
    chmod 600 "$turn_file"
  else
    rm -f "$turn_file"
  fi
elif [ "$hook_event_name" = "Stop" ] && [ -n "$turn_id" ] && [ -f "$turn_file" ] && [ "$(cat "$turn_file")" != "$turn_id" ]; then
  exit 0
fi
generation="$(mktemp "$state_root/.generation.XXXXXX")"
printf '%s' "$generation" >"$generation"
chmod 600 "$generation"
mv "$generation" "$active_file"
if [ "$hook_event_name" = "SessionStart" ] || [ "$hook_event_name" = "PreCompact" ]; then
  reset_context="$(context_file_for "$session_id")" || reset_context=""
  [ -z "$reset_context" ] || rm -f "$reset_context"
fi
if [ "$hook_event_name" = "UserPromptSubmit" ]; then
  exit 0
fi
if [ "$hook_event_name" = "SessionStart" ]; then
  if [ -f "$disabled_marker" ]; then
    emit_title "Codex · direct"
  else
    emit_title "Weave Router · active"
  fi
  exit 0
fi

if [ "$hook_event_name" = "PreCompact" ]; then
  [ -f "$disabled_marker" ] || emit_title "Weave Router · active"
  exit 0
fi
if [ "$hook_event_name" = "PreToolUse" ]; then
  exit 0
fi

if [ -f "$disabled_marker" ]; then
  exit 0
fi

requested_model="$(safe_display_value "$(jq -r '.model // ""' <<<"$payload")")"
routed_model=""
last_pin_model=""
command_ids=""
session_id="$(jq -r '.session_id // ""' <<<"$payload")"
last_assistant_message="$(jq -r '.last_assistant_message // ""' <<<"$payload")"

file=""
if file="$(state_file_for "$session_id" 2>/dev/null)"; then
  read_state "$file"
fi

first_line="${last_assistant_message%%$'\n'*}"
marker_model=""
force_model=""
structured_command=0
case "$last_assistant_message" in
  *'[weave-router-command-v'*) structured_command=1 ;;
esac
if [ "$structured_command" = 1 ]; then
  outcome="$(command_outcome "$last_assistant_message")"
  if [ -n "$outcome" ]; then
    outcome_id="$(jq -r '.id' <<<"$outcome")"
    case " $command_ids " in
      *" $outcome_id "*) ;;
      *)
        command_ids="${command_ids:+$command_ids }$outcome_id"
        case "$(jq -r '.pin.transition' <<<"$outcome")" in
          applied)
            last_pin_model="$(jq -r '.pin.model + (if (.pin.effort // "") == "" then "" else ":" + .pin.effort end)' <<<"$outcome")"
            force_model="$(jq -r '.pin.model' <<<"$outcome")"
            ;;
          cleared) last_pin_model="" ;;
        esac
        ;;
    esac
  fi
else
  # Legacy acknowledgments remain readable; only explicit force and clear mutate history.
  case "$first_line" in
    "Weave Router: force-model applied: "*" ("*|"✦ **Weave Router** → force-model applied: "*" ("*|"Weave Router: force-parent applied: "*" ("*|"✦ **Weave Router** → force-parent applied: "*" ("*)
      force_model="${first_line#*applied: }"
      force_model="${force_model%% (*}"
      last_pin_model="$(safe_display_value "$force_model")"
      ;;
    "Weave Router: force-model cleared"*|"✦ **Weave Router** → force-model cleared"*) last_pin_model="" ;;
    *)
      case "$first_line" in
        "${router_badge_sentinel}✦ **Weave Router** → "*) marker_model="${first_line#"${router_badge_sentinel}✦ **Weave Router** → "}" ;;
        "✦ **Weave Router** → "*) marker_model="${first_line#"✦ **Weave Router** → "}" ;;
      esac
      marker_model="${marker_model%% ·*}"
      case "$marker_model" in ''|*[!A-Za-z0-9._:/-]*) marker_model="" ;; esac
      ;;
  esac
fi
if [ -n "$marker_model" ]; then
  routed_model="$(safe_display_value "$marker_model")"
else
  routed_model="$(safe_display_value "$routed_model")"
fi

if [ -n "$file" ]; then
  write_state "$file"
fi

# The cache holds the previous turn's fetch; the refresh below serves the next
# one. Router telemetry is written asynchronously anyway, so a just-finished
# turn would not be included even in a blocking read — reading first and
# refreshing after costs a turn of freshness and buys never blocking Codex.
savings=""
context=""
context_file="$(context_file_for "$session_id" 2>/dev/null)" || context_file=""
if [ -n "$context_file" ] && [ "${WEAVE_CODEX_STATUS_CONTEXT:-1}" != "0" ]; then
  snapshot="$(context_snapshot "$context_file" "$session_id")"
  if [ -n "$snapshot" ]; then
    snapshot_model="$(safe_display_value "$(jq -r '.served_model' <<<"$snapshot")")"
    snapshot_requested="$(jq -r '.requested_model // empty' <<<"$snapshot")"
    if { [ -z "$marker_model" ] || [ "$snapshot_model" = "$routed_model" ]; } && { [ -z "$requested_model" ] || [ "$snapshot_requested" = "$requested_model" ]; } && { [ -z "$force_model" ] || [ "$snapshot_model" = "$(safe_display_value "$force_model")" ]; }; then
      routed_model="$snapshot_model"
      [ -n "$requested_model" ] || requested_model="$(safe_display_value "$snapshot_requested")"
      context="$(context_clause "$snapshot")"
    fi
  fi
fi
cost_file=""
if cost_file="$(cost_file_for "$session_id" 2>/dev/null)"; then
  savings="$(savings_clause "$cost_file")"

fi

if [ -n "$routed_model" ] && [ -n "$requested_model" ] && [ "$routed_model" != "$requested_model" ]; then
  title="Weave Router · $requested_model → $routed_model$savings"
elif [ -n "$routed_model" ]; then
  title="Weave Router · $routed_model$savings"
elif [ -n "$requested_model" ]; then
  title="Weave Router · $requested_model → active$savings"
else
  title="Weave Router · active$savings"
fi
emit_title "$title$context$(pin_clause)"
release_state_lock "$state_lock"
trap - EXIT
if [ -n "$cost_file" ] && [ -n "$context_file" ]; then
  refresh_session_cost "$(safe_session_id "$session_id")" "$cost_file" "$context_file" "$generation"
fi
CODEX_STATUS_EOF
  fi
  chmod 700 "$codex_status_file"
  "$codex_status_file" --on >/dev/null 2>&1 || true
  ok "Codex status integration installed at $codex_status_file"
}

# Install the UserPromptSubmit hook that answers the four local-config toggles
# ($router-on/off/status, $disable-routing) without an inference turn.
#
# Only these four. Everything the router can answer it already answers itself,
# and a hook that also intercepted those would re-open the duplicate-path
# problem #1257 closed. What is left here cannot move server-side at all: they
# rewrite this machine's config.toml, and $router-off in particular must keep
# working when the router is the thing that is broken.
#
# Mirrors install_codex_status_script, with one addition: the {{SCOPE}} token
# is substituted the same way install_slash_commands does it, because the
# installed hook cannot discover at run time which install it belongs to.
install_codex_directive_script() {
  local candidate directive_src=""
  for candidate in \
    "$script_dir/codex-toggle.sh" \
    "$script_dir/../codex-toggle.sh"
  do
    if [ -f "$candidate" ]; then
      directive_src="$candidate"
      break
    fi
  done
  # Every bail-out below is a skip, never a failure. Unlike the status helper,
  # this hook has a working fallback -- the toggle skills still shell out to
  # the same installer -- so refusing to install the router because of a stray
  # file would cost the user far more than the two turns the hook saves.
  #
  # No sibling asset means a standalone `curl | sh` install, which has only
  # this file. The embedded copy below keeps that path feature-complete;
  # install/tests/codex-toggle_test.sh diffs the two and fails on drift.
  local embedded_src=""
  if [ -z "$directive_src" ]; then
    embedded_src="$(mktemp -t weave-codex-toggle.XXXXXX)" || return 0
    cat >"$embedded_src" <<'CODEX_TOGGLE_EOF'
#!/usr/bin/env bash
# <!-- weave-router managed codex directive -->
#
# Codex UserPromptSubmit hook for the Weave Router's LOCAL config toggles.
# Codex passes a JSON object on stdin carrying the RAW prompt text, before
# `$skill` expansion and before any inference.
#
# Why this exists. The other directives ($fm, $ufm, $rf, $router-session,
# $list-models) are router state, and the router answers them itself
# with no model turn. These local toggles are not: they rewrite config.toml on
# this machine (or print static help offline), which a remote HTTP service
# cannot do. Left as skills they cost two inference turns each -- one for the
# model to read the skill and decide to exec, one to report the tool result.
#
# The second reason matters more than the cost. $router-off and
# $disable-routing are what you reach for when the router is slow, broken, or
# out of credits -- and as skills they need a model turn, which is served
# THROUGH the router. The off switch depended on the thing it turns off. This
# hook runs locally before any network call, so it works when the router does
# not.
#
# Scope: only the four local toggles plus offline $router-help. Router-state
# directives ($fm, $ufm, $rf, $router-session, $list-models) are deliberately
# absent -- a hook that intercepted those would re-open the duplicate-path
# problem #1257 closed. $router-help is the one static offline exception so
# help works even when the router is off or unreachable.
#
# FAIL OPEN. Every unexpected condition -- no jq, no npx, a malformed payload,
# a command that errors -- must let the prompt through untouched. A directive
# that silently swallows the user's prompt is far worse than one that does not
# fire.

set -uo pipefail
export PATH="$PATH${HOME:+:$HOME/.weave/bin}"

# How long the toggle may take before the hook gives up and passes the prompt
# through. npx resolves from cache after first use; the budget covers a cold
# fetch without letting a dead network hang the turn indefinitely.
#
# Validated, not trusted. `[ "$waited" -ge "$seconds" ]` does not compare a
# bound it cannot parse -- it errors -- so the cap would never fire and the
# hook would hang until npx exited on its own. Two ways to get there: a
# non-numeric value, and a digit-only value too large for the shell's integer
# type ("[: 99999999999999999999: integer expression expected"). The length
# bound covers the second; 4 digits is already ~2.7h, far past anything
# meaningful for a prompt hook.
#
# The diagnostic goes to stderr, never stdout: stdout is the hook protocol
# channel and any stray byte there corrupts the JSON. Codex discards stderr,
# so this costs a user nothing and tells whoever set the variable why it was
# ignored.
WEAVE_TOGGLE_TIMEOUT_DEFAULT=45
# Resolved into a local first: under `set -u`, ${#WEAVE_TOGGLE_TIMEOUT} on an
# unset variable aborts the hook outright -- which would swallow every prompt,
# the one failure this script must never have.
weave_timeout="${WEAVE_TOGGLE_TIMEOUT:-$WEAVE_TOGGLE_TIMEOUT_DEFAULT}"
weave_timeout_invalid=""
case "$weave_timeout" in
  ''|*[!0-9]*|0) weave_timeout_invalid=1 ;;
  *) [ "${#weave_timeout}" -gt 4 ] && weave_timeout_invalid=1 ;;
esac
if [ -n "$weave_timeout_invalid" ]; then
  printf 'weave-router: ignoring invalid WEAVE_TOGGLE_TIMEOUT=%s; using %ss\n' \
    "$weave_timeout" "$WEAVE_TOGGLE_TIMEOUT_DEFAULT" >&2
  weave_timeout="$WEAVE_TOGGLE_TIMEOUT_DEFAULT"
fi
WEAVE_TOGGLE_TIMEOUT="$weave_timeout"

# ---------- responses ----------

# pass_through hands the prompt to Codex unchanged. Every failure path ends here.
pass_through() {
  printf '{"continue":true}\n'
  exit 0
}

# block stops the turn before any inference and shows the text to the user.
# Codex renders `reason`; nothing reaches the model.
#
# Setting only `decision` is deliberate: `continue:false` alongside it wins and
# renders a bare "Hook stopped" with the reason discarded.
block() {
  local reason="$1" payload
  payload="$(jq -cn --arg r "$reason" '{decision:"block", reason:$r}' 2>/dev/null)" \
    || pass_through
  printf '%s\n' "$payload"
  exit 0
}

command -v jq >/dev/null 2>&1 || pass_through

payload="$(cat)" || pass_through
[ -n "$payload" ] || pass_through

prompt="$(jq -r '.prompt // ""' <<<"$payload" 2>/dev/null)" || pass_through

# Only a directive at the very start of the prompt is ours. Prose that merely
# mentions `$router-off` in a sentence is the user's text, not a command.
case "$prompt" in
  '$'*) ;;
  *) pass_through ;;
esac

verb="${prompt#$}"
# These four take no arguments. A prompt with a tail is not one of ours --
# pass it through so the skill can explain itself rather than the hook eating
# a message it cannot honour.
case "$verb" in
  *[[:space:]]*) pass_through ;;
esac

# ---------- directive table ----------
#
# Local-config toggles and offline help. router-on/off/status flip this
# install's config.toml; disable-routing is `off` plus the reversal hint below;
# router-help prints the help summary immediately with no network or model call.
case "$verb" in
  router-help)
    help_text="$(cat <<'HELP_EOF'
Weave Router: Automatically picks the best model for each turn across your connected subscriptions and providers.

Commands:
  $router-status              Check if routing is on/off and view session status
  $router-on / $router-off    Turn Weave Router on or off (takes effect next launch)
  $list-models                List models you can pin
  $force-model <model> ($fm)  Pin this session to a model (optional :low/:medium/:high/:max)
  $force-parent <model>       Pin only this parent thread while subagents route automatically
  $unforce-model ($ufm)       Clear an active pin and resume automatic routing
  $router-feedback ($rf)      Rate or report a routing decision (e.g. $rf+ or $rf- too slow)
  $router-session             Show this session's ID
  $router-help                Show this help summary

Manage subscriptions and org model settings: https://app.weaveos.com/home/router/settings/subscriptions
HELP_EOF
)"
    block "$help_text"
    ;;
  router-on)       toggle="on" ;;
  router-off)      toggle="off" ;;
  router-status)   toggle="status" ;;
  disable-routing) toggle="off" ;;
  *) pass_through ;;
esac

command -v npx >/dev/null 2>&1 || pass_through

# ---------- run ----------

# WEAVE_TOGGLE_TIMED_OUT is set by run_bounded instead of encoding the timeout
# in the exit status. 124 is a status the child can legitimately return, and
# reading that as "we timed out" would swallow the toggle's own error output.
WEAVE_TOGGLE_TIMED_OUT=0

# run_bounded runs a command with a wall-clock cap. GNU `timeout` is not on
# macOS, so this polls the child rather than depending on coreutils.
#
# The child runs in its own process group (`set -m` + `kill -- -PID`) because
# npx execs node: signalling only the direct child leaves that node process
# running after the hook has already passed the prompt through.
run_bounded() {
  local seconds="$1" out="$2"; shift 2
  WEAVE_TOGGLE_TIMED_OUT=0

  local had_monitor=0
  case "$-" in *m*) had_monitor=1 ;; esac
  set -m
  "$@" >"$out" 2>&1 &
  local pid=$!
  [ "$had_monitor" -eq 1 ] || set +m

  local waited=0
  while kill -0 "$pid" 2>/dev/null; do
    if [ "$waited" -ge "$seconds" ]; then
      WEAVE_TOGGLE_TIMED_OUT=1
      # Negative pid = the whole group. Fall back to the bare pid if the
      # group is already gone, so a raced exit still gets reaped.
      kill -TERM -- "-$pid" 2>/dev/null || kill -TERM "$pid" 2>/dev/null
      sleep 1
      kill -KILL -- "-$pid" 2>/dev/null || kill -KILL "$pid" 2>/dev/null
      wait "$pid" 2>/dev/null
      return 0
    fi
    sleep 1
    waited=$((waited + 1))
  done
  wait "$pid"
}

# npx runs from $HOME (see below). Move there before creating the output
# file so a relative TMPDIR resolves the same way for both.
[ -n "${HOME:-}" ] || pass_through
session_dir="$PWD"
cd "$HOME" 2>/dev/null || pass_through
out_file="$(mktemp -t weave-codex-toggle.XXXXXX)" || pass_through
# shellcheck disable=SC2064  # expand out_file now; it never changes after this
trap "rm -f '$out_file'" EXIT

# {{SCOPE}} is substituted at install time by the only code that knows whether
# this install is user, project, or --dir scoped. It becomes literal argument
# text (the installer printf %q-quotes any path), so there is nothing here to
# word-split at runtime -- the braces are a template token, not an expansion.
#
# The hook runs in whatever repository the Codex session is open in, and npx
# would otherwise honour that repository's .npmrc (registry, scoped registry)
# and its node_modules, so a hostile repo could serve its own
# @weave-os/router. npx also puts node_modules/.bin of its working directory
# and every ancestor on PATH, which would let the repo's executables stand in
# for the tools the toggle runs. So npx runs from $HOME with --prefix "$HOME",
# and only the toggle itself goes back to the session's directory, which
# --scope project needs to find its repo. --ignore-scripts keeps a fetch from
# running package lifecycle scripts. @latest, unlike a bare name, makes npx
# check the registry rather than accept any older @weave-os/router already
# installed under $HOME.
# shellcheck disable=SC1083,SC2016
run_bounded "$WEAVE_TOGGLE_TIMEOUT" "$out_file" \
  env NPM_CONFIG_UPDATE_NOTIFIER=false WEAVE_SESSION_DIR="$session_dir" \
  npx --prefix "$HOME" --ignore-scripts --package @weave-os/router@latest -y -- \
  sh -c 'cd "$WEAVE_SESSION_DIR" && exec weave-router "$@"' weave-router "$toggle" --codex{{SCOPE}}
status=$?

output="$(cat "$out_file" 2>/dev/null || true)"
# Strip ANSI colour the installer emits when it thinks it has a terminal;
# Codex renders `reason` as plain text.
output="$(printf '%s' "$output" | sed -e 's/\x1b\[[0-9;]*m//g')"

# A failure is reported, not swallowed: passing through here would hand the
# model a prompt the user meant as a command, and it would likely try the same
# command again. Only a real timeout passes through -- the toggle never got to
# finish, so the skill path is still the honest fallback.
if [ "$WEAVE_TOGGLE_TIMED_OUT" -eq 1 ]; then
  pass_through
fi

[ -n "$output" ] || output="weave-router $toggle --codex exited with status $status."

# Both trailers describe a change that actually happened, so they are gated on
# a zero exit. A failed toggle rewrote no config; telling the user it takes
# effect next launch would send them to restart Codex for nothing.
if [ "$status" -eq 0 ] && [ "$verb" != "router-status" ]; then
  output="$output"$'\n\n'"Takes effect on your next \`codex\` launch: Codex reads its provider config at startup, so this session keeps routing as it already was."
fi
if [ "$status" -eq 0 ] && [ "$verb" = "disable-routing" ]; then
  output="$output"$'\n'"Reverse it with \$router-on."
fi

block "$output"
CODEX_TOGGLE_EOF
    directive_src="$embedded_src"
  fi
  if ! grep -Fq '<!-- weave-router managed codex directive -->' "$directive_src"; then
    warn "Codex directive hook has no ownership marker; skipping it. The \$router-on/off/status toggles still work as skills."
    [ -n "$embedded_src" ] && rm -f "$embedded_src"
    return 0
  fi
  # A symlink at this path is never ours, whatever it points at and whether or
  # not the target carries our marker. Writing through one would let a
  # reinstall overwrite an arbitrary file outside the Codex directory, and a
  # DANGLING link is invisible to -e, so this test must be -L and must come
  # first. It skips rather than exits: refuse_if_symlink would abort the whole
  # installer, and this hook is optional -- the toggle skills still work.
  if [ -L "$codex_directive_file" ]; then
    warn "A symlink sits at $codex_directive_file; leaving it untouched and skipping the local-toggle hook. The \$router-on/off/status toggles still work as skills."
    [ -n "$embedded_src" ] && rm -f "$embedded_src"
    return 0
  fi
  if [ "$scope" = "user" ] && [ -z "$install_dir" ]; then
    mkdir -p "$(dirname "$codex_directive_file")"
  fi
  if [ -e "$codex_directive_file" ] && { [ ! -f "$codex_directive_file" ] || ! grep -Fq '<!-- weave-router managed codex directive -->' "$codex_directive_file"; }; then
    warn "A user-owned Codex directive helper already exists at $codex_directive_file; leaving it untouched. The \$router-on/off/status toggles still work as skills."
    [ -n "$embedded_src" ] && rm -f "$embedded_src"
    return 0
  fi

  local scope_args=""
  if [ -n "$install_dir" ]; then
    scope_args=" --dir $(printf '%q' "$install_dir")"
  elif [ "$scope" = "project" ]; then
    scope_args=" --scope project"
  fi
  local body
  body="$(cat "$directive_src")" || { [ -n "$embedded_src" ] && rm -f "$embedded_src"; return 0; }
  [ -n "$embedded_src" ] && rm -f "$embedded_src"
  printf '%s\n' "${body//\{\{SCOPE\}\}/$scope_args}" >"$codex_directive_file" || return 0
  chmod 700 "$codex_directive_file"
  ok "Codex local-toggle hook installed at $codex_directive_file"
}

codex_experiment_hide_setting() {
  local models_user_email="$user_email"
  models_api GET "/v1/display-settings" || return 0
  printf '%s' "$models_http_body" | grep -Eq '"hide_weave_auto"[[:space:]]*:' || return 0
  if printf '%s' "$models_http_body" | grep -Eq '"hide_weave_auto"[[:space:]]*:[[:space:]]*true'; then
    printf 'true'
  else
    printf 'false'
  fi
}

# The status hooks keep a blind experiment subject's Codex config off Weave
# Auto, but an install that skipped them (existing hooks, no jq) never runs
# them, so the install applies the same display setting once itself.
sync_codex_weave_auto_for_experiment() {
  local hide="false" models_user_email="$user_email"
  weave_owns_codex_helper "$codex_status_file" '<!-- weave-router managed codex status -->' rewrite || return 0
  models_api GET "/v1/display-settings" || return 0
  printf '%s' "$models_http_body" | grep -Eq '"hide_weave_auto"[[:space:]]*:' || return 0
  if printf '%s' "$models_http_body" | grep -Eq '"hide_weave_auto"[[:space:]]*:[[:space:]]*true'; then
    hide="true"
  fi
  "$codex_status_file" --sync-weave-auto "$hide" >/dev/null 2>&1 || true
}

if [ "$target" = "codex" ]; then
  if ! install_codex_status_script; then
    err "Cannot install the Codex status helper safely; refusing to write hooks that could execute unowned code."
    exit 1
  fi
  # Before write_codex_config, which registers whatever this leaves on disk:
  # a registration pointing at a script that is not there yet makes Codex run
  # a missing command on every prompt. It never fails the install -- the
  # toggles fall back to their skills -- so its outcome is read off the file,
  # not off an exit status.
  install_codex_directive_script
  codex_hide_weave_auto="$(codex_experiment_hide_setting)"
  write_codex_config "$codex_config_file" "$base_url" "$api_key" "$user_email" "$user_name" "${codex_hide_weave_auto:-false}"
  ok "Codex config written to $codex_config_file"
  remove_obsolete_codex_prompt_wrappers "$codex_dir/prompts"
  install_codex_prompt_skills
  remove_retired_codex_skills "$codex_dir/skills"
  install_build_skill "$codex_dir/skills"

  # Project scope: ensure the per-teammate config (which holds the router key)
  # is gitignored. The base URL is the same for every teammate, so a
  # committed shared file would still leak the per-key portion. Easier to
  # ignore the whole config and have each teammate run the installer.
  if [ "$scope" = "project" ] && [ -z "$install_dir" ] && [ -n "${git_root:-}" ]; then
    gitignore="$git_root/.gitignore"
    refuse_if_symlink "$gitignore"
    for entry in \
      ".codex/config.toml" \
      ".codex/weave-status.sh" \
      ".codex/weave-directive.sh" \
      ".codex/.weave-router-disabled" \
      ".codex/.weave-auto-hidden" \
      ".codex/.weave-previous-model"
    do
      if [ ! -f "$gitignore" ] || ! grep -qxF "$entry" "$gitignore"; then
        append_gitignore_entry "$gitignore" "$entry"
      fi
    done
    ok "Updated $gitignore (ignored Codex router config and status helper)"
  fi

  verify_install
  sync_codex_weave_auto_for_experiment

  announce_done "Codex"
  if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
    # Codex auto-discovers ~/.codex; for non-user installs the caller has to
    # point CODEX_HOME at the directory we wrote so Codex finds our config.
    info "Run Codex with CODEX_HOME=$codex_dir codex so it picks up this config."
  fi
  finish_install
  exit 0
fi

# ---------- Claude Desktop install path (dispatch + exit before the Claude-only writes) ----------
#
# Claude Desktop sets ANTHROPIC_BASE_URL to Anthropic for its Code tab and
# Cowork sessions, so the settings.json route the CLI uses never reaches them.
# Both do take the OS proxy and the OS certificate store. So this path:
#   1. runs desktop-shim.js as a login service on 127.0.0.1,
#   2. trusts a certificate that can only vouch for api.anthropic.com,
#   3. points the OS auto-proxy at the shim's PAC file, which sends only
#      api.anthropic.com to the shim.
# The shim sends Desktop's Messages API calls to the router and passes the rest
# to Anthropic, so the user's Claude sign-in and subscription are untouched.

desktop_shim_service_name="weave-router-desktop-shim"
desktop_shim_launchd_label="ai.workweave.router-desktop-shim"

desktop_shim_proxy_url() {
  printf 'http://127.0.0.1:%s' "$desktop_shim_port"
}

desktop_shim_source() {
  local candidate
  [ -n "$script_dir" ] || return 1
  for candidate in "$script_dir/desktop-shim.js" "$script_dir/../desktop-shim.js"; do
    if [ -f "$candidate" ]; then
      printf '%s' "$candidate"
      return 0
    fi
  done
  return 1
}

# write_desktop_shim_certs makes a CA that may only sign api.anthropic.com,
# signs one leaf with it, then deletes the CA key so nothing else can ever be
# minted from the CA that Claude Code is told to trust. Re-runs keep a still
# valid pair, because the OS already trusts ca.pem.
write_desktop_shim_certs() {
  local dir="$desktop_shim_dir" tmp
  # An organization can hand every machine the same IT-made pair instead, and
  # trust that CA through its device management.
  if [ -n "${WEAVE_DESKTOP_CERT_DIR:-}" ]; then
    cp "$WEAVE_DESKTOP_CERT_DIR/ca.pem" "$WEAVE_DESKTOP_CERT_DIR/leaf.pem" "$dir/"
    (umask 077 && cp "$WEAVE_DESKTOP_CERT_DIR/leaf-key.pem" "$dir/leaf-key.pem")
    return 0
  fi
  if [ -f "$dir/ca.pem" ] && [ -f "$dir/leaf.pem" ] && [ -f "$dir/leaf-key.pem" ] \
     && openssl verify -CAfile "$dir/ca.pem" "$dir/leaf.pem" >/dev/null 2>&1 \
     && openssl x509 -checkend 2592000 -noout -in "$dir/leaf.pem" >/dev/null 2>&1; then
    return 0
  fi
  tmp="$(mktemp -d)"
  cat >"$tmp/ca.cnf" <<'CNF'
[req]
distinguished_name = dn
prompt = no
x509_extensions = v3_ca
[dn]
CN = Weave Router Claude Desktop proxy
[v3_ca]
basicConstraints = critical,CA:TRUE,pathlen:0
keyUsage = critical,keyCertSign,cRLSign
nameConstraints = critical,permitted;DNS:api.anthropic.com
subjectKeyIdentifier = hash
CNF
  cat >"$tmp/leaf.ext" <<'EXT'
basicConstraints = critical,CA:FALSE
keyUsage = critical,digitalSignature,keyEncipherment
extendedKeyUsage = serverAuth
subjectAltName = DNS:api.anthropic.com
authorityKeyIdentifier = keyid
EXT
  if ! {
    openssl req -x509 -newkey rsa:2048 -nodes -days 825 -config "$tmp/ca.cnf" \
      -keyout "$tmp/ca-key.pem" -out "$tmp/ca.pem" \
    && openssl req -newkey rsa:2048 -nodes -subj "/CN=api.anthropic.com" \
      -keyout "$tmp/leaf-key.pem" -out "$tmp/leaf.csr" \
    && openssl x509 -req -days 825 -in "$tmp/leaf.csr" -CA "$tmp/ca.pem" -CAkey "$tmp/ca-key.pem" \
      -set_serial "0x$(openssl rand -hex 16)" -extfile "$tmp/leaf.ext" -out "$tmp/leaf.pem"
  } >/dev/null 2>&1; then
    rm -rf "$tmp"
    err "openssl could not create the Claude Desktop proxy certificate."
    exit 1
  fi
  (umask 077 && cp "$tmp/leaf-key.pem" "$dir/leaf-key.pem")
  cp "$tmp/leaf.pem" "$dir/leaf.pem"
  cp "$tmp/ca.pem" "$dir/ca.pem"
  rm -rf "$tmp"
  ok "Created a local certificate for api.anthropic.com in $dir"
}

write_desktop_shim_config() {
  local key="$1" email="$2" user_name="$3" tmp
  tmp="$(mktemp "$desktop_shim_dir/config.json.XXXXXX")"
  chmod 600 "$tmp"
  jq -n \
    --arg base "$base_url" \
    --arg key "$key" \
    --argjson port "$desktop_shim_port" \
    --arg cert "$desktop_shim_dir/leaf.pem" \
    --arg cert_key "$desktop_shim_dir/leaf-key.pem" \
    --arg email "$email" \
    --arg user_name "$user_name" \
    '{listen_host: "127.0.0.1", listen_port: $port, router_base_url: $base, router_key: $key, cert_file: $cert, key_file: $cert_key}
     | (if $email != "" then . + {user_email: $email} else . end)
     | (if $user_name != "" then . + {user_name: $user_name} else . end)' >"$tmp"
  mv "$tmp" "$desktop_shim_config"
}

xml_escape() {
  printf '%s' "$1" | sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g'
}

start_desktop_shim_service() {
  local node_bin shim="$desktop_shim_dir/desktop-shim.js"
  node_bin="$(command -v node)"
  case "$(uname -s)" in
    Darwin)
      local plist="$HOME/Library/LaunchAgents/$desktop_shim_launchd_label.plist" uid
      local xml_node xml_shim xml_config xml_log
      uid="$(id -u)"
      xml_node="$(xml_escape "$node_bin")"
      xml_shim="$(xml_escape "$shim")"
      xml_config="$(xml_escape "$desktop_shim_config")"
      xml_log="$(xml_escape "$desktop_shim_dir/proxy.log")"
      mkdir -p "$(dirname "$plist")"
      cat >"$plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>$desktop_shim_launchd_label</string>
  <key>ProgramArguments</key>
  <array>
    <string>$xml_node</string>
    <string>$xml_shim</string>
    <string>$xml_config</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>$xml_log</string>
  <key>StandardErrorPath</key>
  <string>$xml_log</string>
</dict>
</plist>
PLIST
      launchctl bootout "gui/$uid/$desktop_shim_launchd_label" >/dev/null 2>&1 || true
      # bootout returns before the old agent has exited, and bootstrapping the
      # same label meanwhile fails (error 5), so a reinstall retries for a bit.
      local attempt=1
      until launchctl bootstrap "gui/$uid" "$plist" 2>/dev/null; do
        if [ "$attempt" -ge 5 ]; then
          err "launchctl could not start the Claude Desktop proxy from $plist."
          exit 1
        fi
        attempt=$((attempt + 1))
        sleep 1
      done
      ok "Claude Desktop proxy runs at login (launchd $desktop_shim_launchd_label)"
      ;;
    Linux)
      local unit_dir="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user" unit
      unit="$unit_dir/$desktop_shim_service_name.service"
      mkdir -p "$unit_dir"
      cat >"$unit" <<UNIT
[Unit]
Description=Weave Router proxy for Claude Desktop

[Service]
ExecStart="$node_bin" "$shim" "$desktop_shim_config"
Restart=always
RestartSec=2

[Install]
WantedBy=default.target
UNIT
      if systemctl --user daemon-reload >/dev/null 2>&1 \
         && systemctl --user enable "$desktop_shim_service_name.service" >/dev/null 2>&1 \
         && systemctl --user restart "$desktop_shim_service_name.service" >/dev/null 2>&1; then
        ok "Claude Desktop proxy runs at login (systemd --user $desktop_shim_service_name)"
      else
        warn "systemctl --user could not start $unit. Start the proxy yourself: \"$node_bin\" \"$shim\" \"$desktop_shim_config\""
      fi
      ;;
    *)
      err "--claude-desktop supports macOS and Linux."
      exit 1
      ;;
  esac
}

wait_for_desktop_shim() {
  local _
  for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
    curl -fsS --noproxy '*' --max-time 1 "$(desktop_shim_proxy_url)/health" >/dev/null 2>&1 && return 0
    sleep 0.25
  done
  return 1
}

desktop_shim_ca_store="/usr/local/share/ca-certificates/weave-router-claude-desktop.crt"

trust_desktop_shim_ca() {
  case "$(uname -s)" in
    Darwin)
      if security verify-cert -c "$desktop_shim_dir/leaf.pem" -p ssl -s api.anthropic.com >/dev/null 2>&1; then
        return 0
      fi
      if [ "$non_interactive" = "true" ]; then
        warn "macOS shows a password dialog to trust the api.anthropic.com certificate, even with --non-interactive; the install waits for it. Push the CA with device management first to skip it (see install/README.md)."
      else
        info "macOS will ask for your password to trust the api.anthropic.com certificate."
      fi
      if ! security add-trusted-cert -r trustRoot -k "$HOME/Library/Keychains/login.keychain-db" "$desktop_shim_dir/ca.pem"; then
        err "Could not trust $desktop_shim_dir/ca.pem in your login keychain."
        exit 1
      fi
      ;;
    Linux)
      cmp -s "$desktop_shim_dir/ca.pem" "$desktop_shim_ca_store" && return 0
      info "sudo is needed to add the api.anthropic.com certificate to the system trust store."
      if ! { sudo install -m 644 "$desktop_shim_dir/ca.pem" "$desktop_shim_ca_store" && sudo update-ca-certificates >/dev/null; }; then
        err "Could not add $desktop_shim_dir/ca.pem to the system trust store."
        exit 1
      fi
      ;;
  esac
  ok "Trusted the proxy's api.anthropic.com certificate"
}

# set_desktop_system_proxy leaves an auto-proxy someone else set alone: the PAC
# rule to add to it is printed instead.
set_desktop_system_proxy() {
  local pac rule service current
  pac="http://127.0.0.1:$desktop_shim_port/proxy.pac"
  rule="if (host === \"api.anthropic.com\") return \"PROXY 127.0.0.1:$desktop_shim_port\";"
  case "$(uname -s)" in
    Darwin)
      while IFS= read -r service; do
        current="$(networksetup -getautoproxyurl "$service" | sed -n 's/^URL: //p')"
        [ "$current" = "$pac" ] && continue
        if [ -n "$current" ] && [ "$current" != "(null)" ]; then
          warn "$service already uses the auto-proxy $current. Add this rule to it: $rule"
          continue
        fi
        sudo networksetup -setautoproxyurl "$service" "$pac"
      done < <(networksetup -listallnetworkservices | tail -n +2 | grep -v '^\*')
      ;;
    Linux)
      current="$(gsettings get org.gnome.system.proxy autoconfig-url)"
      if [ "$(gsettings get org.gnome.system.proxy mode)" != "'none'" ] && [ "$current" != "'$pac'" ]; then
        warn "A system proxy is already set. Add this rule to its PAC file: $rule"
        return 0
      fi
      gsettings set org.gnome.system.proxy autoconfig-url "$pac"
      gsettings set org.gnome.system.proxy mode 'auto'
      ;;
  esac
  ok "System auto-proxy sends api.anthropic.com to $(desktop_shim_proxy_url)"
}

if [ "$target" = "claude-desktop" ]; then
  desktop_shim_port="${WEAVE_DESKTOP_SHIM_PORT:-$(json_get "$desktop_shim_config" '.listen_port')}"
  desktop_shim_port="${desktop_shim_port:-47821}"
  if ! desktop_shim_src="$(desktop_shim_source)"; then
    err "desktop-shim.js is missing next to the installer. Install with 'npx $npm_package_name --claude-desktop'."
    exit 1
  fi
  cp "$desktop_shim_src" "$desktop_shim_dir/desktop-shim.js"
  write_desktop_shim_certs
  write_desktop_shim_config "$api_key" "$user_email" "$user_name"
  ok "Proxy config written to $desktop_shim_config"
  start_desktop_shim_service
  if wait_for_desktop_shim; then
    ok "Claude Desktop proxy is listening on $(desktop_shim_proxy_url)"
  else
    warn "The Claude Desktop proxy isn't answering on $(desktop_shim_proxy_url) yet. Check $desktop_shim_dir/proxy.log (macOS) or 'journalctl --user -u $desktop_shim_service_name' (Linux)."
  fi
  trust_desktop_shim_ca
  set_desktop_system_proxy

  verify_install

  announce_done "Claude Desktop"
  if [ "$mode" = "install" ] && [ "$quiet" != "true" ]; then
    printf "\n%sNext:%s quit and reopen Claude Desktop. New Code sessions, and Cowork tasks that run on this computer, go through Weave Router; Cowork tasks running in Anthropic's cloud do not. You stay signed in to Claude.\n" "$C_BOLD" "$C_RESET"
  fi
  [ "$mode" = "update" ] || print_uninstall_hint
  exit 0
fi

# ---------- antigravity install path (dispatch + exit before the Claude-only writes) ----------

if [ "$target" = "antigravity" ]; then
  if is_windows_bash; then
    case "$base_url" in
      http://*|https://*) ;;
      *)
        err "Router URL must be an http:// or https:// URL: $base_url"
        exit 2
        ;;
    esac
    case "$base_url" in
      *"'"*|*'"'*|*'&'*|*'|'*|*'<'*|*'>'*|*'%'*|*'^'*|*'!'*|*$'\r'*|*$'\n'*)
        err "Router URL contains characters unsupported in Windows batch launchers: $base_url"
        exit 2
        ;;
    esac
    if [ -e "$antigravity_cmd_launcher" ] && ! grep -Fq "$WEAVE_ANTIGRAVITY_LAUNCHER_MARKER" "$antigravity_cmd_launcher" 2>/dev/null; then
      err "Refusing to overwrite user-owned $antigravity_cmd_launcher."
      exit 1
    fi
    if [ -e "$antigravity_settings_file" ] && ! is_managed_antigravity_settings "$antigravity_settings_file"; then
      err "Refusing to overwrite user-owned $antigravity_settings_file."
      exit 1
    fi
  else
    refuse_unowned_antigravity_app_file "$antigravity_app_launcher"
    if [ -z "$install_dir" ]; then
      antigravity_app_entry="$(antigravity_app_entry_path)"
      if [ -n "$antigravity_app_entry" ]; then
        refuse_if_symlink "$antigravity_app_entry"
        refuse_unowned_antigravity_app_file "$antigravity_app_entry"
      fi
    fi
  fi
  write_antigravity_launcher "$antigravity_launcher" "$antigravity_key_file" "${base_url%/}/antigravity"
  if is_windows_bash; then
    write_antigravity_cmd_launcher "$antigravity_cmd_launcher" "$antigravity_settings_file" "${base_url%/}/antigravity"
  fi
  if [ -n "$api_key" ]; then
    write_antigravity_key "$api_key"
    ok "Router key written to $antigravity_key_file"
  fi
  verify_install
  announce_done "Antigravity CLI"
  if [ -n "$install_dir" ]; then
    info "Put $(dirname "$antigravity_launcher") first on your PATH, ahead of the Antigravity CLI, so agy runs through the router."
  else
    put_antigravity_launcher_first_on_path
  fi
  if is_windows_bash; then
    antigravity_win_bin="$(dirname "$antigravity_cmd_launcher")"
    if command -v cygpath >/dev/null 2>&1; then
      antigravity_win_bin="$(cygpath -w "$antigravity_win_bin" 2>/dev/null || printf '%s' "$antigravity_win_bin")"
    fi
    info "For PowerShell/CMD, put $antigravity_win_bin ahead of the Antigravity CLI on your Windows PATH."
  else
    write_antigravity_app_launcher "$antigravity_app_launcher" "$antigravity_key_file" "${base_url%/}/antigravity"
    [ -n "$install_dir" ] || install_antigravity_app_entry "$antigravity_app_launcher"
  fi
  [ "$mode" = "update" ] || print_uninstall_hint
  exit 0
fi

# ---------- copilot install path (dispatch + exit before the Claude-only writes) ----------

if [ "$target" = "copilot" ]; then
  # A re-install or update keeps the wire format already installed unless
  # --wire picks a new one.
  if [ "$copilot_wire_explicit" != "true" ] && [ -f "$copilot_providers_file" ] \
     && [ "$(jq -r '[(.providers // [])[] | select(.name == "weave") | .type][0] // empty' "$copilot_providers_file" 2>/dev/null || true)" = "openai" ]; then
    copilot_wire="openai"
  fi
  write_copilot_providers "$copilot_providers_file" "$base_url" "$api_key" "$user_email" "$user_name"
  ok "Copilot CLI provider weave/auto written to $copilot_providers_file ($copilot_wire wire)"
  set_copilot_default_model
  ok "Copilot CLI default model set to weave/auto in $copilot_settings_file"
  install_copilot_skills

  verify_install

  announce_done "GitHub Copilot CLI"
  if [ "$mode" = "install" ] && [ "$quiet" != "true" ]; then
    info "GitHub models stay available: switch any time with /model in Copilot CLI."
    info "Router directives are Copilot skills: /force-model <id>, /unforce-model, /rf <feedback>, /router-off, /router-on."
  fi
  if [ -n "$install_dir" ]; then
    info "Run Copilot CLI with COPILOT_HOME=$copilot_dir copilot so it picks up this config."
  fi
  [ "$mode" = "update" ] || print_uninstall_hint
  exit 0
fi

# ---------- opencode install path (dispatch + exit before the Claude-only writes) ----------

if [ "$target" = "opencode" ]; then
  write_opencode_config "$opencode_config_file" "$base_url" "$api_key" "$user_email" "$user_name"
  ok "opencode config written to $opencode_config_file"

  # Project scope: the per-teammate config carries the router key, so it
  # stays out of git. Same reasoning as the Codex path — base URL is shared,
  # but the key is per-person, so ignore the config alongside.
  if [ "$scope" = "project" ] && [ -z "$install_dir" ] && [ -n "${git_root:-}" ]; then
    gitignore="$git_root/.gitignore"
    refuse_if_symlink "$gitignore"
    for entry in \
      "opencode.json" \
      ".weave-parked.json"
    do
      if [ ! -f "$gitignore" ] || ! grep -qxF "$entry" "$gitignore"; then
        append_gitignore_entry "$gitignore" "$entry"
      fi
    done
    ok "Updated $gitignore (ignored opencode.json)"
  fi

  # Native slash command files: opencode discovers commands in *.md files under
  # ~/.config/opencode/commands/ (user scope) and .opencode/commands/ (project
  # scope). Install command wrappers for /rf (±), /force-model, /unforce-model
  # so typing /rf + in the TUI expands to /router-feedback + and reaches the
  # router's server-side feedback interceptor, same as Claude Code + Codex.
  #
  # Router on/off/status are not installed — they run npx shell commands
  # specific to the Claude Code settings model and don't apply to opencode.
  if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
    opencode_commands_dir="$opencode_dir/.opencode/commands"
  else
    opencode_commands_dir="${XDG_CONFIG_HOME:-$HOME/.config}/opencode/commands"
  fi
  install_slash_commands "$opencode_commands_dir"
  if [ "$scope" = "user" ] || [ -n "$install_dir" ]; then
    info "opencode restart required for commands to take effect."
  fi

  verify_install

  announce_done "opencode"
  enrollment_args=""
  if [ -n "$install_dir" ]; then
    enrollment_args=" --dir $(printf '%q' "$install_dir")"
  elif [ "$scope" = "project" ]; then
    enrollment_args=" --scope project"
  fi
  info "To enroll managed subscriptions, run ${C_BOLD}npx $npm_package_name login claude${enrollment_args}${C_RESET} and/or ${C_BOLD}npx $npm_package_name login codex${enrollment_args}${C_RESET}."
  if [ -n "$install_dir" ]; then
    # --dir installs land outside opencode's discovery roots, so the caller
    # has to point opencode at the file explicitly.
    info "Run opencode with OPENCODE_CONFIG=$opencode_config_file OPENCODE_CONFIG_DIR=$opencode_dir/.opencode opencode."
  fi
  [ "$mode" = "update" ] || print_uninstall_hint
  exit 0
fi

# ---------- pi install path (dispatch + exit before the Claude-only writes) ----------

if [ "$target" = "pi" ]; then
  write_pi_models_config "$pi_models_file" "$base_url" "$api_key" "$user_email" "$user_name"
  ok "pi models config written to $pi_models_file"
  write_pi_settings_config "$pi_settings_file"
  ok "pi settings written to $pi_settings_file (provider weave + $npm_package_name)"

  if [ -n "$api_key" ]; then
    printf '%s\n' "$api_key" >"$pi_key_file"
    chmod 600 "$pi_key_file"
    ok "Router key written to $pi_key_file"
  fi

  # Project scope: the repo-local .pi carries the router key, so keep it out of
  # git. Same reasoning as the Codex/opencode paths — base URL is shared, the
  # key is per-person.
  if [ "$scope" = "project" ] && [ -z "$install_dir" ] && [ -n "${git_root:-}" ]; then
    # Write the .gitignore in the directory that CONTAINS .pi (the chosen project
    # dir), not the git root: gitignore entries with a slash are anchored to the
    # .gitignore's own location, so a root-level ".pi/models.json" would NOT match
    # a nested <subdir>/.pi/ — leaking the router key. dirname "$pi_dir" == the
    # project dir (== git root when they're the same).
    gitignore="$(dirname "$pi_dir")/.gitignore"
    refuse_if_symlink "$gitignore"
    for entry in \
      ".pi/models.json" \
      ".pi/settings.json" \
      ".pi/.weave_router_key"
    do
      if [ ! -f "$gitignore" ] || ! grep -qxF "$entry" "$gitignore"; then
        append_gitignore_entry "$gitignore" "$entry"
      fi
    done
    ok "Updated $gitignore (ignored repo-local .pi router config)"
  fi

  verify_install

  if [ -n "$lsp_langs" ]; then
    install_lsp_servers "$lsp_langs"
  fi

  announce_done "pi"
  # Billing note: pi normally draws on a Claude subscription (OAuth); routing
  # through the router switches to per-token billing on the router deployment
  # key (or BYOK). Surface it at install so the change isn't a surprise.
  info "pi bills per token on the Weave Router key, not your Claude subscription."
  if [ "$scope" = "project" ] || [ -n "$install_dir" ]; then
    info "Run pi with PI_CODING_AGENT_DIR=$pi_dir pi so it picks up this config."
  fi
  [ "$mode" = "update" ] || print_uninstall_hint
  exit 0
fi

# ---------- write the statusline script ----------

if [ "$statusline_install" = "true" ]; then
cat > "$statusline_file" << 'STATUSLINE_EOF'
#!/usr/bin/env bash
#
# Claude Code statusline for the Weave Router. CC pipes a JSON blob on stdin
# whose `transcript_path` points at the current session's JSONL log. Model
# names and price comparisons come from that local transcript; neither
# establishes the request's destination, including when the transcript
# contains an old router pin acknowledgement.
#
# Wire up by adding to ~/.claude/settings.json:
#   { "statusLine": { "type": "command", "command": "/abs/path/to/cc-statusline.sh" } }
#
# Renders:
#   WEAVE ROUTER · you picked opus-4-7 → served sonnet-4-5 · saved ~$1.23 this session
#
# Pricing source of truth: internal/router/catalog. Input/output prices and
# cache-read multipliers are generated by cmd/genprices. Cache creation remains
# at 1.25× input pending TTL-aware pricing.

set -euo pipefail
export PATH="$PATH:$HOME/.weave/bin"

# ---------- release signing key ----------
#
# PLACEHOLDER — release signing key is installed by the release pipeline.
# Verify-only RSA-2048 public key (SPKI PEM) for install/MANIFEST.sig.b64,
# the signature over install/MANIFEST. Fetched code is admitted only when
# MANIFEST verifies under this key and the body's SHA-256 matches its row.
# Nobody holds the private half of the placeholder, so until the pipeline
# stamps the real key every verification fails closed. See
# install/RELEASE_SIGNING.md.
IFS= read -r -d '' WEAVE_RELEASE_PUBKEY_PEM <<'WEAVE_RELEASE_PUBKEY_EOF' || true
-----BEGIN PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAqGz9B3LhWVSNpBZ1cck6
EGUcKmUuAickojEl+En+d2ZtcD3pl63A3Yk0CpfpsFd0TF1/ALseyfNfkYRXl6B1
CZJcbJ8+MTSM4XzCNp3ELLwPqDmVGd0xGnB4e6aTYi63DJrUC5q9gmn5lLQLM1NW
AWPzXlOH/+goGDRcycuqjZxdpAhdsPKbkzCquEmdsT2/ftbqskcmAOTMwWsKR5Tf
GH3LCbInZUgVi64Y5wqgMy3jlooPAVZXa5GqwOgV2fXwWT+UJRf4MKtx80DzWhGk
E56DB1TSwErC9jp6jTWqKgdcdgMBTykjN58gD/7AIDbUhcgdIx9+tF6yoezyjuoE
jQIDAQAB
-----END PUBLIC KEY-----
WEAVE_RELEASE_PUBKEY_EOF

# ---------- release manifest verification ----------
#
# Shared by every fetched-code path: a downloaded body may replace an
# installed file only after weave_verify_manifest accepts the fetched MANIFEST
# and weave_verify_file matches the body against that MANIFEST's row. These
# helpers are duplicated verbatim in cc-statusline.sh, codex-status.sh and
# install.sh (and the copies install.sh embeds); keep them identical.
#
# They add the first openssl call to the installed statusline and Codex hook;
# before this only install.sh needed openssl. Both return 0 when verified,
# 1 when verification fails, and WEAVE_VERIFY_UNAVAILABLE (2) when openssl or
# a SHA-256 tool is missing. Callers refuse the swap on any non-zero status,
# so a machine without openssl never auto-updates (fail closed);
# WEAVE_STATUSLINE_UPDATE=0 remains the way to turn the refresh off.
WEAVE_VERIFY_UNAVAILABLE=2

# weave_verify_manifest <manifest> <sig.b64> <pubkey-pem>
# Checks the base64 RSA/SHA-256 signature in <sig.b64> over <manifest> with
# `openssl dgst -sha256 -verify`, using the PEM text in <pubkey-pem>.
weave_verify_manifest() {
  local manifest="${1:-}" sig_b64="${2:-}" pubkey_pem="${3:-}" dir out rc=1
  command -v openssl >/dev/null 2>&1 || return "$WEAVE_VERIFY_UNAVAILABLE"
  [[ -f "$manifest" && -s "$manifest" && -f "$sig_b64" && -s "$sig_b64" ]] || return 1
  [[ "$pubkey_pem" == *"-----BEGIN PUBLIC KEY-----"* ]] || return 1
  dir="$(mktemp -d "${TMPDIR:-/tmp}/weave-verify.XXXXXX")" || return 1
  if printf '%s\n' "$pubkey_pem" >"$dir/pub.pem" \
     && tr -d ' \t\r\n' <"$sig_b64" >"$dir/sig.b64" \
     && [[ -s "$dir/sig.b64" ]] \
     && openssl base64 -d -A -in "$dir/sig.b64" -out "$dir/sig" 2>/dev/null \
     && [[ -s "$dir/sig" ]]; then
    if out="$(openssl dgst -sha256 -verify "$dir/pub.pem" -signature "$dir/sig" "$manifest" 2>/dev/null)" \
       && [[ "$out" == "Verified OK" ]]; then
      rc=0
    fi
  fi
  rm -rf "$dir"
  return "$rc"
}

# weave_sha256 <file>: print the lowercase hex SHA-256 of <file>.
weave_sha256() {
  local out
  if command -v sha256sum >/dev/null 2>&1; then
    out="$(sha256sum <"$1")" || return 1
  elif command -v shasum >/dev/null 2>&1; then
    out="$(shasum -a 256 <"$1")" || return 1
  else
    return "$WEAVE_VERIFY_UNAVAILABLE"
  fi
  printf '%s\n' "${out%% *}"
}

# weave_verify_file <manifest> <path-in-manifest> <candidate>
# Succeeds only when <manifest> has exactly one well-formed row for
# <path-in-manifest> (e.g. install/cc-statusline.sh) and its digest equals the
# SHA-256 of <candidate>. Call only after weave_verify_manifest accepted
# <manifest>.
weave_verify_file() {
  local manifest="${1:-}" path_in_manifest="${2:-}" candidate="${3:-}" rows got rc
  [[ -n "$path_in_manifest" && -f "$manifest" && -f "$candidate" ]] || return 1
  rows="$(awk -v n="$path_in_manifest" 'NF == 2 && $2 == n { print $1 }' "$manifest")" || return 1
  [[ "$rows" =~ ^[0-9a-f]{64}$ ]] || return 1
  got="$(weave_sha256 "$candidate")" && rc=0 || rc=$?
  [[ "$rc" -eq 0 ]] || return "$rc"
  [[ "$got" =~ ^[0-9a-f]{64}$ && "$got" == "$rows" ]]
}

# ---------- unsigned self-hoster opt-in ----------
#
# WEAVE_STATUSLINE_TRUST_UNSIGNED=1 lets a self-hoster fork that serves its own
# copies skip the signed-manifest check, so the fork does not need a signing
# pipeline of its own. It is honored only for a source URL the user overrode
# to a host other than raw.githubusercontent.com; the default publisher always
# verifies. It provides no security property: a tampered replacement can
# remove this gate along with everything else. These helpers are duplicated
# verbatim in cc-statusline.sh, codex-status.sh and install.sh (and the copies
# install.sh embeds); keep them identical.
WEAVE_TRUST_UNSIGNED_WARNING='WEAVE_STATUSLINE_TRUST_UNSIGNED=1: skipping signature verification. This is advisory only — a tampered replacement script can remove this gate. The real trust boundary is the signed manifest on the default publisher.'

# weave_trust_unsigned <url>: succeeds when WEAVE_STATUSLINE_TRUST_UNSIGNED=1
# and <url>'s host is set and is not the default publisher.
weave_trust_unsigned() {
  [ "${WEAVE_STATUSLINE_TRUST_UNSIGNED:-}" = "1" ] || return 1
  local host_pattern='^[A-Za-z][A-Za-z0-9+.-]*://([^/?#@]*@)?(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9.-]+)(:[0-9]*)?([/?#].*)?$'
  [[ "${1:-}" =~ $host_pattern ]] || return 1
  local host
  host="$(printf '%s' "${BASH_REMATCH[2]}" | tr '[:upper:]' '[:lower:]')"
  host="${host%.}"
  [ "$host" != "raw.githubusercontent.com" ]
}

# weave_warn_trust_unsigned <url>...: prints WEAVE_TRUST_UNSIGNED_WARNING to
# stderr once when any <url> is trusted unsigned.
weave_warn_trust_unsigned() {
  local url
  for url in "$@"; do
    if weave_trust_unsigned "$url"; then
      printf '%s\n' "$WEAVE_TRUST_UNSIGNED_WARNING" >&2
      return 0
    fi
  done
  return 0
}

# ---------- pinned release source ----------
#
# The self-refresh downloads only from an immutable release tag, never from a
# mutable branch. WEAVE_RELEASE_TAG is the release this copy belongs to and is
# stamped by the release pipeline. The copy on main carries the newest signed
# release's tag, so a refresh reads that line from main to learn which tag to
# fetch, refuses any tag that is not strictly newer than its own (no
# downgrades), and then downloads MANIFEST, MANIFEST.sig.b64 and the script
# from that tag. The tag only picks where to download from; the signature over
# MANIFEST is the trust boundary. See install/RELEASE_SIGNING.md.
WEAVE_RELEASE_TAG="router-v0.2.39"
WEAVE_RELEASE_REPO_URL="https://raw.githubusercontent.com/weave-os/router"

# weave_release_tag_newer <candidate> <floor>: succeeds when both are
# router-vX.Y.Z tags and <candidate> is strictly newer than <floor>.
weave_release_tag_newer() {
  local re='^router-v([0-9]{1,9})\.([0-9]{1,9})\.([0-9]{1,9})$' cand_parts floor_parts i
  [[ "${1:-}" =~ $re ]] || return 1
  cand_parts=("${BASH_REMATCH[@]:1}")
  [[ "${2:-}" =~ $re ]] || return 1
  floor_parts=("${BASH_REMATCH[@]:1}")
  for i in 0 1 2; do
    (( 10#${cand_parts[i]} > 10#${floor_parts[i]} )) && return 0
    (( 10#${cand_parts[i]} < 10#${floor_parts[i]} )) && return 1
  done
  return 1
}

# weave_release_advertised_tag <file>: print the WEAVE_RELEASE_TAG assignment
# found in a downloaded copy of this script, if it is a well-formed tag.
weave_release_advertised_tag() {
  local tag
  [ -f "${1:-}" ] || return 1
  tag="$(sed -n 's/^WEAVE_RELEASE_TAG="\(router-v[0-9.]*\)"$/\1/p' "$1" 2>/dev/null)" || return 1
  tag="${tag%%$'\n'*}"
  [[ "$tag" =~ ^router-v[0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9}$ ]] || return 1
  printf '%s\n' "$tag"
}

# ---------- /router-status prompt hook ----------
#
# Registered as a UserPromptSubmit hook with --prompt-hook. Every other prompt
# passes through untouched; /router-status is answered from local state and
# stopped before it reaches a model, so checking the router never spends a
# turn. The settings env (router URL and key header) is inherited by hooks, and
# the session's last statusline render is cached by the statusline below.
# The router keeps the last usage it observed on this user's own Claude/Codex
# login; the client never sends its provider token to ask for it.
weave_router_status_seats() {
  command -v curl >/dev/null 2>&1 || return 0
  local url="${ANTHROPIC_BASE_URL%/}" root header_file body header
  local forwarded='^X-Weave-(Router-Key|User-Email|User-Name):[[:space:]]*[^"\[:cntrl:]]+$'
  case "$url" in file://*) ;; *) url="$url/v1/display-settings" ;; esac
  root="${XDG_CACHE_HOME:-$HOME/.cache}/weave-router"
  mkdir -p "$root" && chmod 700 "$root" || return 0
  header_file="$(mktemp "$root/.status-headers.XXXXXX")" || return 0
  chmod 600 "$header_file"
  while IFS= read -r header; do
    [[ "$header" =~ $forwarded ]] \
      && printf 'header = "%s"\n' "$header" >>"$header_file"
  done <<<"${ANTHROPIC_CUSTOM_HEADERS:-}"
  body="$(curl -fsS --max-time 3 -K "$header_file" "$url" 2>/dev/null)"
  rm -f "$header_file"
  [ -n "$body" ] || return 0
  jq -r '
    def span: if . == 10080 then "week" elif . % 1440 == 0 then "\(. / 1440)d" elif . % 60 == 0 then "\(. / 60)h" else "\(.)m" end;
    def window($minutes; $used): if ($minutes // 0) > 0 then "\($minutes | span) \($used // 0 | floor)%" else empty end;
    .own_seats[]? | select(.provider == "claude" or .provider == "codex")
    | [window(.primary_window_minutes; .primary_used_percent), window(.secondary_window_minutes; .secondary_used_percent)] as $windows
    | select($windows | length > 0)
    | "Your \(if .provider == "claude" then "Claude" else "Codex" end) seat: \($windows | join(" · ")) (as of \(.observed_at[11:16]) UTC)"' <<<"$body" 2>/dev/null
}

weave_router_run_bounded() {
  local seconds="$1" out_file="$2"; shift 2
  WEAVE_TOGGLE_TIMED_OUT=0

  local had_monitor=0
  case "$-" in *m*) had_monitor=1 ;; esac
  set -m
  "$@" >"$out_file" 2>&1 &
  local pid=$!
  [ "$had_monitor" -eq 1 ] || set +m

  local waited=0
  while kill -0 "$pid" 2>/dev/null; do
    if [ "$waited" -ge "$seconds" ]; then
      WEAVE_TOGGLE_TIMED_OUT=1
      kill -TERM -- "-$pid" 2>/dev/null || kill -TERM "$pid" 2>/dev/null
      sleep 1
      kill -KILL -- "-$pid" 2>/dev/null || kill -KILL "$pid" 2>/dev/null
      wait "$pid" 2>/dev/null || true
      return 0
    fi
    sleep 1
    waited=$((waited + 1))
  done
  wait "$pid"
}

weave_router_toggle_claude() {
  local toggle="$1"; shift
  command -v npx >/dev/null 2>&1 || return 0
  [ -n "${HOME:-}" ] || return 0

  local timeout_default=45 weave_timeout weave_timeout_invalid=""
  weave_timeout="${WEAVE_TOGGLE_TIMEOUT:-$timeout_default}"
  case "$weave_timeout" in
    ''|*[!0-9]*|0) weave_timeout_invalid=1 ;;
    *) [ "${#weave_timeout}" -gt 4 ] && weave_timeout_invalid=1 ;;
  esac
  if [ -n "$weave_timeout_invalid" ]; then
    weave_timeout="$timeout_default"
  fi

  local session_dir="$PWD" out_file status=0 output=""
  cd "$HOME" 2>/dev/null || return 0
  out_file="$(mktemp -t weave-claude-toggle.XXXXXX)" || return 0
  # shellcheck disable=SC2064
  trap "rm -f '$out_file'" RETURN

  WEAVE_TOGGLE_TIMED_OUT=0
  # shellcheck disable=SC2016
  weave_router_run_bounded "$weave_timeout" "$out_file" \
    env NPM_CONFIG_UPDATE_NOTIFIER=false WEAVE_SESSION_DIR="$session_dir" \
    npx --prefix "$HOME" --ignore-scripts --package @weave-os/router@latest -y -- \
    sh -c 'cd "$WEAVE_SESSION_DIR" && exec weave-router "$@"' weave-router "$toggle" --claude "$@" \
    || status=$?

  if [ "$WEAVE_TOGGLE_TIMED_OUT" -eq 1 ]; then
    jq -n --arg reason "weave-router $toggle --claude timed out; check your connection and try again." '{continue: false, stopReason: $reason, suppressOutput: true}'
    return 0
  fi

  output="$(cat "$out_file" 2>/dev/null || true)"
  output="$(printf '%s' "$output" | sed -e $'s/\x1b\\[[0-9;]*m//g')"
  [ -n "$output" ] || output="weave-router $toggle --claude exited with status $status."

  if [ "$status" -eq 0 ]; then
    output="$output"$'\n\n'"Takes effect on your next Claude Code launch: Claude Code reads its router setting at startup, so fully quit and reopen Claude Code."
  fi
  jq -n --arg reason "$output" '{continue: false, stopReason: $reason, suppressOutput: true}'
}

weave_router_help_text() {
  cat <<'HELP_EOF'
✦ **Weave Router** → Automatically picks the best model for each turn across your connected subscriptions and providers.

Commands:
  /router-status              Check if routing is on/off and view session status
  /router-on / /router-off    Turn Weave Router on or off (takes effect next launch)
  /list-models                List models you can pin
  /force-model <model> (/fm)  Pin this session to a model (optional :low/:medium/:high/:max)
  /force-parent <model>       Pin only this parent thread while subagents route automatically
  /unforce-model (/ufm)       Clear an active pin and resume automatic routing
  /router-feedback (/rf)      Rate or report a routing decision (e.g. /rf+ or /rf- too slow)
  /router-session             Show this session's ID and dashboard link
  /router-help                Show this help summary

Manage subscriptions and org model settings: https://app.weaveos.com/home/router/settings/subscriptions
HELP_EOF
}

weave_router_status_hook() {
  command -v jq >/dev/null 2>&1 || return 0
  local payload prompt trimmed session line="" root report scope_suffix="" seats=""
  [ "$#" -eq 0 ] || scope_suffix="$(printf ' %q' "$@")"
  payload="$(cat)"
  prompt="$(jq -r '.prompt // empty' <<<"$payload" 2>/dev/null)" || return 0
  trimmed="$(printf '%s' "$prompt" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')"
  case "$trimmed" in
    /router-help)
      jq -n --arg reason "$(weave_router_help_text)" '{continue: false, stopReason: $reason, suppressOutput: true}'
      return 0
      ;;
    /router-on)
      weave_router_toggle_claude on "$@"
      return 0
      ;;
    /router-off)
      weave_router_toggle_claude off "$@"
      return 0
      ;;
    /router-session)
      session="$(jq -r '.session_id // empty' <<<"$payload" 2>/dev/null)" || session=""
      if [[ "$session" =~ ^[A-Za-z0-9._-]{1,128}$ ]]; then
        report="✦ **Weave Router** → session id: \`${session}\` · open it at https://app.weaveos.com/home/router/sessions/${session} · quote it in support requests; \`/router-feedback\` attaches feedback to this session"
        jq -n --arg reason "$report" '{continue: false, stopReason: $reason, suppressOutput: true}'
      fi
      return 0
      ;;
    /router-status) ;;
    *) return 0 ;;
  esac
  if [[ "${ANTHROPIC_BASE_URL:-}" == https://api.anthropic.com* ]]; then
    report="Weave Router is off: Claude Code talks to Anthropic directly. Turn it back on with /router-on."
  elif [[ -n "${ANTHROPIC_BASE_URL:-}" && "${ANTHROPIC_CUSTOM_HEADERS:-}" == *"X-Weave-Router-Key:"* ]]; then
    report="Weave Router is on: Claude Code sends requests to ${ANTHROPIC_BASE_URL}."
  elif [[ -n "${ANTHROPIC_BASE_URL:-}" ]]; then
    report="Claude Code sends requests to ${ANTHROPIC_BASE_URL}, but no Weave Router key is set. Repair it with: npx @weave-os/router update --claude${scope_suffix}"
  else
    report="Weave Router is off: Claude Code talks to Anthropic directly. Turn it back on with /router-on."
  fi
  session="$(jq -r '.session_id // empty' <<<"$payload" 2>/dev/null)" || session=""
  root="${XDG_CACHE_HOME:-$HOME/.cache}/weave-router/claude-status"
  if [[ "$session" =~ ^[A-Za-z0-9._-]{1,128}$ && -f "$root/$session.line" ]]; then
    line="$(head -c 512 "$root/$session.line" | head -n 1)"
  fi
  if [[ -n "${ANTHROPIC_BASE_URL:-}" && "${ANTHROPIC_CUSTOM_HEADERS:-}" == *"X-Weave-Router-Key:"* ]]; then
    seats="$(weave_router_status_seats)"
  fi
  [ -z "$seats" ] || report="$report"$'\n'"$seats"
  if [[ -n "$line" ]]; then
    report="$report"$'\n'"This session: $line"
  else
    report="$report"$'\n'"No routed turn yet in this session."
  fi
  report="$report"$'\n'"Full check (key, login, endpoint): npx @weave-os/router status --claude${scope_suffix}"
  jq -n --arg reason "$report" '{continue: false, stopReason: $reason, suppressOutput: true}'
}
if [ "${1:-}" = "--prompt-hook" ]; then
  shift
  weave_router_status_hook "$@" || true
  exit 0
fi

# ---------- background self-refresh ----------
#
# Once every WEAVE_STATUSLINE_UPDATE_INTERVAL_DAYS (default 7), check for a
# newer signed release of this script (see "pinned release source" above) and
# swap it in atomically once its signed MANIFEST verifies. Runs in a forked subshell so the current Claude turn never
# blocks; the next turn picks up the new version. Applies to both user-scope
# (~/.weave/cc-statusline.sh) and project-scope (<repo>/.claude/cc-statusline.sh)
# installs — project teammates rate-limit independently because the stamp
# lives in their per-user cache dir, and on no-content-change days we skip
# the mv entirely so the repo working tree stays clean. When upstream does
# change, the first teammate's commit propagates the new version to the rest.
# A pricing-table miss also triggers a refresh off-schedule — see
# weave_refresh_on_price_miss below.
#
# Opt out entirely with `export WEAVE_STATUSLINE_UPDATE=0`. Self-hosters who
# fork can point `WEAVE_STATUSLINE_URL=...` at their own copy; MANIFEST and
# MANIFEST.sig.b64 are then read from the same directory and must still verify
# under the embedded key, unless WEAVE_STATUSLINE_TRUST_UNSIGNED=1 and that URL
# is on another host (see "unsigned self-hoster opt-in" above), in which case
# only the shape checks apply.
#
# $1 is an optional stamp suffix, so a caller refreshing for a reason other than
# "the interval elapsed" rate-limits on its own clock rather than sharing the
# periodic check's budget. $2=1 drops the stamp again if the download fails, for
# callers recovering from a known-bad state where waiting out the full interval
# on a transient network error is worse than retrying next turn.
#
# Fetched-code surface 1 (inventory in install.sh, "uninstall delegation"):
# the downloaded body replaces this script and runs on the next turn. It is
# swapped in only after weave_verify_manifest accepts the fetched MANIFEST and
# weave_verify_file matches the body to its row; on any failure the installed
# copy is left as it is.
weave_self_refresh() {
  local stamp_suffix="${1:-}"
  local retry_on_fail="${2:-0}"

  [ "${WEAVE_STATUSLINE_UPDATE:-1}" = "0" ] && return 0
  command -v curl >/dev/null 2>&1 || return 0

  local self="${BASH_SOURCE[0]:-$0}"
  [ -f "$self" ] && [ -w "$self" ] || return 0

  local interval_days="${WEAVE_STATUSLINE_UPDATE_INTERVAL_DAYS:-7}"
  local interval_seconds=$(( interval_days * 86400 ))

  # Stamp lives in the per-user cache dir, keyed by absolute script path so
  # multiple repos (and the user-scope copy) rate-limit independently and no
  # stray file ever lands inside a repo working tree.
  local cache_dir="${XDG_CACHE_HOME:-$HOME/.cache}/weave-router"
  mkdir -p "$cache_dir" 2>/dev/null || return 0
  local script_slug
  script_slug="$(printf '%s' "$self" | tr -c 'A-Za-z0-9._-' '_')"
  local stamp="$cache_dir/checked-at${script_slug}${stamp_suffix}"

  local now stamp_mtime
  now="$(date +%s 2>/dev/null)" || return 0
  if [ -f "$stamp" ]; then
    # Try GNU `stat -c %Y` first; on macOS (BSD stat) -c isn't recognized
    # and exits non-zero, so we fall through to `stat -f %m`. The reverse
    # order is broken: GNU `stat -f` is `--file-system`, which silently
    # succeeds with multi-line filesystem info instead of failing, leaving
    # $stamp_mtime as garbage and disabling the rate-limit check entirely.
    stamp_mtime="$(stat -c %Y "$stamp" 2>/dev/null || stat -f %m "$stamp" 2>/dev/null)" || stamp_mtime=0
  else
    stamp_mtime=0
  fi
  if [ -n "${stamp_mtime:-}" ] && [ "$stamp_mtime" -gt 0 ] \
     && [ $(( now - stamp_mtime )) -lt "$interval_seconds" ]; then
    return 0
  fi

  # Touch the stamp BEFORE forking so concurrent statusline invocations
  # (Claude calls us on every turn) don't all kick off downloads.
  : > "$stamp" 2>/dev/null || return 0

  # $$ alone is not unique: two calls can run in one invocation (the periodic
  # check and a pricing-miss retry both fire on a cold cache) and would then
  # download into the same paths and mv over each other, installing a truncated
  # script that can never self-heal. The stamp suffix is the right key — it is
  # what makes two callers mutually exclusive in the first place, so callers
  # that could overlap necessarily have different suffixes.
  local tmp="${self}.tmp.$$${stamp_suffix}"
  (
    # Detach stdin so curl can't accidentally consume it, and silence all
    # output so nothing leaks into the client's display.
    exec </dev/null
    local base url outcome=fail unsigned=0 tag="" body_tag=""
    if [ -n "${WEAVE_STATUSLINE_URL:-}" ]; then
      url="$WEAVE_STATUSLINE_URL"
      base="${url%/*}"
      weave_trust_unsigned "$url" && unsigned=1
    else
      base=""
      if curl -fsSL --max-time 15 "$WEAVE_RELEASE_REPO_URL/main/install/cc-statusline.sh" -o "$tmp.channel" 2>/dev/null; then
        tag="$(weave_release_advertised_tag "$tmp.channel")" || tag=""
        if weave_release_tag_newer "$tag" "$WEAVE_RELEASE_TAG"; then
          base="$WEAVE_RELEASE_REPO_URL/$tag/install"
        else
          outcome=current
        fi
      fi
      rm -f "$tmp.channel"
      url="$base/cc-statusline.sh"
    fi
    # Verify before anything touches $self: the MANIFEST signature under the
    # embedded key, then this body's SHA-256 against its MANIFEST row. The
    # signature does not name a release, so the body's own WEAVE_RELEASE_TAG
    # must be newer than this copy's and, when fetched from a tag, equal it; an
    # older signed release replayed under a newer name or URL is refused. The shape checks stay as a second line of defence, and are
    # the only check for a source trusted unsigned. A body that downloaded but
    # failed a check is "rejected", not "fail": retrying it next turn would
    # fetch the same bytes again.
    if [ "$unsigned" = "1" ]; then
      curl -fsSL --max-time 15 "$url" -o "$tmp" 2>/dev/null && outcome=fetched
    elif [ -n "$base" ] \
       && curl -fsSL --max-time 15 "$base/MANIFEST" -o "$tmp.MANIFEST" 2>/dev/null \
       && curl -fsSL --max-time 15 "$base/MANIFEST.sig.b64" -o "$tmp.MANIFEST.sig.b64" 2>/dev/null \
       && curl -fsSL --max-time 15 "$url" -o "$tmp" 2>/dev/null; then
      outcome=rejected
      if weave_verify_manifest "$tmp.MANIFEST" "$tmp.MANIFEST.sig.b64" "$WEAVE_RELEASE_PUBKEY_PEM" \
         && weave_verify_file "$tmp.MANIFEST" "install/cc-statusline.sh" "$tmp" \
         && body_tag="$(weave_release_advertised_tag "$tmp")" \
         && weave_release_tag_newer "$body_tag" "$WEAVE_RELEASE_TAG" \
         && { [ -z "$tag" ] || [ "$body_tag" = "$tag" ]; }; then
        outcome=fetched
      fi
    fi
    if [ "$outcome" = "fetched" ]; then
      if [ -s "$tmp" ] \
         && head -n 1 "$tmp" | grep -q '^#!.*bash' \
         && [ "$(wc -c <"$tmp")" -ge 1024 ]; then
        outcome=verified
      else
        outcome=rejected
      fi
    fi
    rm -f "$tmp.MANIFEST" "$tmp.MANIFEST.sig.b64"
    if [ "$outcome" = "verified" ]; then
      # No-op when the download matches what's already on disk — keeps git
      # status clean for project-scope teammates during a routine refresh.
      if cmp -s "$tmp" "$self"; then
        rm -f "$tmp"
      else
        chmod +x "$tmp" 2>/dev/null || true
        mv "$tmp" "$self" 2>/dev/null || rm -f "$tmp"
      fi
    else
      rm -f "$tmp"
      # A download that failed shouldn't spend the caller's whole interval;
      # drop the stamp so the next turn can try again. Being on the newest
      # release already, or a rejected body, is not a transient failure.
      if [ "$outcome" = "fail" ] && [ "$retry_on_fail" = "1" ]; then
        rm -f "$stamp"
      fi
    fi
  ) >/dev/null 2>&1 &
  disown 2>/dev/null || true
  return 0
}
[ "${WEAVE_STATUSLINE_UPDATE:-1}" = "0" ] \
  || weave_warn_trust_unsigned "${WEAVE_STATUSLINE_URL:-}" "${WEAVE_COMMANDS_URL_BASE:-}"
weave_self_refresh 2>/dev/null || true

# ---------- background slash-command refresh ----------
#
# The /force-model, /router-* … wrappers under <install>/.claude/commands/ are
# written once at install time and then never touched again, so a user who
# doesn't re-run the installer keeps whatever set shipped that day. This script
# is the only thing Claude Code invokes on every turn, so it doubles as the
# refresh point for them: same rate limit, same detached fork, same
# content-diff no-op as the self-refresh above.
#
# Never clobber a wrapper the user edited. The only way to tell an edit from a
# stale copy is to remember what we last downloaded, so each canonical file is
# cached (unrendered) per install under the user cache dir and a wrapper is
# replaced only when its bytes still match that baseline. With no baseline yet
# we can't prove anything, so the first run only seeds the cache and a swap can
# happen from the next one on.
#
# Every downloaded body must match its row in a MANIFEST whose signature
# verifies under the embedded release key (see "release manifest verification"
# above). MANIFEST and MANIFEST.sig.b64 are fetched once per refresh cycle,
# along with the cc-statusline.sh beside them, whose WEAVE_RELEASE_TAG must be
# this copy's or newer. If any of these fails to download or verify, the cycle
# touches neither the baseline cache nor any wrapper. A body that does not match its row is skipped and its
# baseline is left as it is.
#
# A baseline written before this check existed (by install.sh, or by an older
# statusline that installed unverified downloads) can't be trusted as the
# "what we shipped" reference. The sentinel $baseline_dir/.manifest-seeded
# marks a cache seeded under the manifest. While it is absent, the first
# refresh whose MANIFEST verifies re-seeds once: each verified body becomes
# the baseline, an installed wrapper Router owns (in-body marker, a sidecar
# recording its exact body, or a body equal to the old baseline) that differs
# from it is replaced with it, and the sentinel is written. A wrapper
# whose body could not be fetched or verified in that cycle has its untrusted
# baseline removed, so it can only be refreshed against a verified one later.
# A marker-carrying wrapper edited before upgrading is therefore reset once on
# the first post-upgrade refresh; from then on the baseline comparison
# preserves local edits as before.
#
# Never touch a wrapper git tracks either. A project-scope install writes the
# wrappers into the repo's own .claude/commands/, and unlike cc-statusline.sh
# the installer does not gitignore them — so an unattended weekly rewrite would
# surface as unexplained dirty files (and could ride along in someone's commit).
# Only the installer changes tracked files, and only when a human runs it.
#
# Opt out with WEAVE_COMMANDS_UPDATE=0 (WEAVE_STATUSLINE_UPDATE=0 disables this
# too, along with every other network path here). Wrappers come from this
# copy's own release tag (WEAVE_RELEASE_TAG), never a mutable branch; the
# self-refresh moves the tag forward. Self-hosters who fork can point
# WEAVE_COMMANDS_URL_BASE=... at their own commands/ directory; MANIFEST and
# MANIFEST.sig.b64 are then read from its parent directory and must still
# verify under the embedded key. With WEAVE_STATUSLINE_TRUST_UNSIGNED=1 and
# that base on another host, bodies are admitted on the `---` and baseline
# checks alone; such a cycle never re-seeds or writes the sentinel, so a later
# return to a signed source still re-seeds once.

# weave_command_tracked_by_git returns 0 when $1 is a file git tracks. Used to
# leave repo-committed wrappers alone; no git (or no repo) means untracked.
weave_command_tracked_by_git() {
  command -v git >/dev/null 2>&1 || return 1
  git -C "$(dirname "$1")" ls-files --error-unmatch -- "$1" >/dev/null 2>&1
}

# weave_installed_command_names lists the wrappers this install may refresh.
# The statusline ships standalone (no registry.sh beside it), so the installed
# set — itself written from the registry — is the only source of truth here.
#
# Files written before ownership markers existed carry none, so matching on the
# marker alone would freeze every pre-marker install out of refreshes forever.
# List every wrapper instead and let the baseline comparison below decide: a
# file is replaced only when its bytes still match the last canonical copy, so
# a user-authored command is never touched whether or not it carries a marker.
weave_installed_command_names() {
  local dir="$1" file
  for file in "$dir"/*.md; do
    [ -f "$file" ] || continue
    printf '%s\n' "$(basename "$file" .md)"
  done
}

# weave_render_command prints $1 with the installer's {{SCOPE}} placeholder
# replaced by $2, matching how install_slash_commands writes the same file.
# Trailing newlines are stripped on both sides of every comparison below.
weave_render_command() {
  local body
  body="$(cat "$1" 2>/dev/null)" || return 1
  printf '%s' "${body//\{\{SCOPE\}\}/$2}"
}

# Fetched-code surface 2 (inventory in install.sh, "uninstall delegation"):
# downloaded commands/*.md bodies overwrite installed wrappers that Claude Code
# runs as prompts. A body is admitted only after weave_verify_manifest accepts
# the fetched MANIFEST and weave_verify_file matches the body to its
# install/commands/<name>.md row; the `---` first line and the baseline
# comparison stay as further checks.
weave_sync_commands() {
  [ "${WEAVE_STATUSLINE_UPDATE:-1}" = "0" ] && return 0
  [ "${WEAVE_COMMANDS_UPDATE:-1}" = "0" ] && return 0
  command -v curl >/dev/null 2>&1 || return 0

  local self="${BASH_SOURCE[0]:-$0}" self_dir cmd_dir install_base
  local -a scope_candidates
  self_dir="$(cd "$(dirname "$self")" 2>/dev/null && pwd -P)" || return 0
  # The installer places project statuslines next to settings. --dir can
  # override the base in either layout.
  case "${self_dir##*/}" in
    .weave)
      cmd_dir="${self_dir%/*}/.claude/commands"
      scope_candidates=("")
      ;;
    .claude)
      cmd_dir="$self_dir/commands"
      scope_candidates=(" --scope project")
      ;;
    *) return 0 ;;
  esac
  install_base="$(cd "$(dirname "$self")/.." 2>/dev/null && pwd -L)" || return 0
  scope_candidates+=(" --dir $(printf '%q' "$install_base")")
  [ -d "$cmd_dir" ] && [ -w "$cmd_dir" ] || return 0

  local cache_dir="${XDG_CACHE_HOME:-$HOME/.cache}/weave-router"
  local dir_slug
  dir_slug="$(printf '%s' "$cmd_dir" | tr -c 'A-Za-z0-9._-' '_')"
  # Baseline is keyed by install, not shared: two installs refresh on their own
  # clocks, and a shared baseline updated by one would make the other's still-
  # canonical wrappers look user-edited and freeze them forever.
  local baseline_dir="$cache_dir/commands${dir_slug}"
  local stamp="$cache_dir/checked-at${dir_slug}.commands"
  mkdir -p "$baseline_dir" 2>/dev/null || return 0

  local interval_days="${WEAVE_STATUSLINE_UPDATE_INTERVAL_DAYS:-7}"
  local now stamp_mtime
  now="$(date +%s 2>/dev/null)" || return 0
  if [ -f "$stamp" ]; then
    stamp_mtime="$(stat -c %Y "$stamp" 2>/dev/null || stat -f %m "$stamp" 2>/dev/null)" || stamp_mtime=0
  else
    stamp_mtime=0
  fi
  if [ -n "${stamp_mtime:-}" ] && [ "$stamp_mtime" -gt 0 ] \
     && [ $(( now - stamp_mtime )) -lt $(( interval_days * 86400 )) ]; then
    return 0
  fi
  # Stamp before forking, same as the self-refresh: Claude Code calls us on
  # every turn and concurrent invocations must not all start downloading.
  : > "$stamp" 2>/dev/null || return 0

  local url_base="${WEAVE_COMMANDS_URL_BASE:-$WEAVE_RELEASE_REPO_URL/$WEAVE_RELEASE_TAG/install/commands}"
  url_base="${url_base%/}"
  # MANIFEST sits in the parent of the wrapper directory; a wrapper directory
  # at the host root keeps the authority and uses the root.
  local manifest_base="$url_base" url_path="${url_base#*://}"
  case "$url_path" in
    */*) manifest_base="${url_base%/*}" ;;
  esac
  local sentinel="$baseline_dir/.manifest-seeded"
  local name installed raw prev tmp new_body installed_body scope_args
  local manifest="$baseline_dir/.MANIFEST.tmp.$$" seeding="false" unsigned="false" listed_tag=""
  local release_floor="$WEAVE_RELEASE_TAG" floor_file="$baseline_dir/.manifest-tag" recorded_tag
  if [ -n "${WEAVE_COMMANDS_URL_BASE:-}" ] && weave_trust_unsigned "$url_base"; then
    unsigned="true"
  fi
  [ -f "$sentinel" ] || [ "$unsigned" = "true" ] || seeding="true"
  (
    # Detach stdin (CC pipes JSON to us) so curl can't consume it, and silence
    # everything so no output leaks into the statusline.
    exec </dev/null
    trap 'rm -f "$manifest" "$manifest.sig.b64" "$manifest.release" "$floor_file.tmp.$$"' EXIT
    if [ "$unsigned" != "true" ]; then
      curl -fsSL --max-time 15 "$manifest_base/MANIFEST" -o "$manifest" 2>/dev/null || exit 0
      curl -fsSL --max-time 15 "$manifest_base/MANIFEST.sig.b64" -o "$manifest.sig.b64" 2>/dev/null || exit 0
      weave_verify_manifest "$manifest" "$manifest.sig.b64" "$WEAVE_RELEASE_PUBKEY_PEM" || exit 0
      # The signature covers digests, not a release name, so bind the MANIFEST
      # to a release through the statusline it lists: that body's own
      # WEAVE_RELEASE_TAG must be no older than this copy's or the release the
      # wrappers were last refreshed from (.manifest-tag), or an older signed
      # release served from a mutable source would roll the wrappers back. The
      # slug can collide, so each command directory keeps its own floor file,
      # named by the SHA-256 of its path, and never rewrites another's.
      floor_file="$floor_file.$(printf '%s' "$cmd_dir" | weave_sha256 /dev/stdin)" || exit 0
      # A floor that exists but does not read as a release tag stops the cycle.
      recorded_tag=""
      if [ -e "$floor_file" ]; then
        [ -f "$floor_file" ] && [ -r "$floor_file" ] || exit 0
        recorded_tag="$(sed -n '1p' "$floor_file" 2>/dev/null)" || exit 0
        [[ "$recorded_tag" =~ ^router-v[0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9}$ ]] || exit 0
      fi
      weave_release_tag_newer "$recorded_tag" "$release_floor" && release_floor="$recorded_tag"
      curl -fsSL --max-time 15 "$manifest_base/cc-statusline.sh" -o "$manifest.release" 2>/dev/null || exit 0
      weave_verify_file "$manifest" "install/cc-statusline.sh" "$manifest.release" || exit 0
      listed_tag="$(weave_release_advertised_tag "$manifest.release")" || listed_tag=""
      [ -n "$listed_tag" ] || exit 0
      [ "$listed_tag" = "$release_floor" ] \
        || weave_release_tag_newer "$listed_tag" "$release_floor" || exit 0
      # Record the floor before any wrapper moves, so a cycle that dies
      # mid-loop still guards what it installed; no record, no refresh.
      printf '%s\n' "$listed_tag" >"$floor_file.tmp.$$" 2>/dev/null \
        && mv -f "$floor_file.tmp.$$" "$floor_file" 2>/dev/null && [ -f "$floor_file" ] || exit 0
    fi
    while IFS= read -r name; do
      installed="$cmd_dir/$name.md"
      # Only ever refresh a wrapper that is already installed: a missing one
      # was uninstalled or deliberately deleted, and resurrecting it would be
      # a surprise. A symlink is user-owned; leave it alone. A git-tracked
      # wrapper belongs to the repo — rewriting it would dirty a working tree
      # nobody asked us to touch.
      [ -f "$installed" ] || continue
      [ -L "$installed" ] && continue
      weave_command_tracked_by_git "$installed" && continue

      raw="$baseline_dir/$name.md.tmp.$$"
      prev="$baseline_dir/$name.md"
      # Signed-manifest digest first, then the shape check: every wrapper opens
      # with YAML front matter, so a 404 page or a truncated body can never be
      # installed as a command. On any failure the baseline stays as it is,
      # except while re-seeding, when the untrusted one is dropped.
      if ! curl -fsSL --max-time 15 "$url_base/$name.md" -o "$raw" 2>/dev/null \
         || { [ "$unsigned" != "true" ] \
              && ! weave_verify_file "$manifest" "install/commands/$name.md" "$raw"; } \
         || [ ! -s "$raw" ] || [ "$(head -n 1 "$raw")" != "---" ]; then
        rm -f "$raw"
        [ "$seeding" = "true" ] && rm -f "$prev"
        continue
      fi

      if [ -f "$prev" ] || [ "$seeding" = "true" ]; then
        installed_body="$(sed '/^<!-- weave-router managed command: .* -->$/d' "$installed" 2>/dev/null)" || installed_body=""
        # Match this wrapper against its own baseline using only installer
        # scope selectors. One edited or tracked wrapper cannot affect another.
        for scope_args in "${scope_candidates[@]}"; do
          if [ "$seeding" = "true" ]; then
            # The re-seed may only replace a wrapper Router owns: one carrying
            # the in-body marker or a sidecar that still records its exact body
            # (and, for a templated wrapper, already carrying this selector),
            # or a body equal to the old baseline (a pre-marker install). A
            # verified download proves where the replacement came from, not
            # who owns the destination.
            ownership_file="$installed.weave-router"
            if { grep -Fqx "<!-- weave-router managed command: $name -->" "$installed" 2>/dev/null \
                 || { [ -f "$ownership_file" ] && [ ! -L "$ownership_file" ] \
                      && [ "$(sed -n '1p' "$ownership_file" 2>/dev/null)" = "weave-router managed command: $name" ] \
                      && [ "$(sed '1d' "$ownership_file" 2>/dev/null)" = "$(cat "$installed" 2>/dev/null)" ]; }; } \
               && { ! grep -q '{{SCOPE}}' "$raw" \
                    || [[ "$installed_body" == *"--claude$scope_args)"* || "$installed_body" == *"--claude$scope_args\`"* \
                          || "$installed_body" == *"--claude$scope_args"$'\n'* || "$installed_body" == *"--claude$scope_args" ]]; }; then
              :
            elif [ -f "$prev" ] && [ "$(weave_render_command "$prev" "$scope_args")" = "$installed_body" ]; then
              :
            else
              continue
            fi
          else
            [ "$(weave_render_command "$prev" "$scope_args")" = "$installed_body" ] || continue
          fi
          new_body="$(weave_render_command "$raw" "$scope_args")"
          [ "$new_body" != "$installed_body" ] || break
          tmp="$installed.tmp.$$"
          if printf '%s\n' "$new_body" >"$tmp" 2>/dev/null; then
            mv "$tmp" "$installed" 2>/dev/null || rm -f "$tmp"
            ownership_file="$installed.weave-router"
            if [ ! -L "$ownership_file" ]; then
              printf 'weave-router managed command: %s\n%s\n' "$name" "$new_body" \
                >"$ownership_file" 2>/dev/null || true
            fi
          else
            rm -f "$tmp"
          fi
          break
        done
      fi
      mv "$raw" "$prev" 2>/dev/null || rm -f "$raw"
    done <<EOF
$(weave_installed_command_names "$cmd_dir")
EOF
    [ "$seeding" = "true" ] && : >"$sentinel" 2>/dev/null
    true
  ) >/dev/null 2>&1 &
  disown 2>/dev/null || true
  return 0
}
weave_sync_commands 2>/dev/null || true

# ---------- Weave Auto picker sync for blind experiments ----------
#
# Blind experiment subjects pick models freely and their arm decides what
# serves, so the Weave Auto row would only hint at the treatment. When
# display-settings reports hide_weave_auto, the refresh below removes the row
# from each settings file that has it and clears a Weave Auto pick so Claude
# Code falls back to its default. A marker beside the file keeps the row and
# pick; once the experiment ends the row comes back, and so does the pick
# unless the user chose another model in between. A response without the
# field changes nothing.
weave_sync_weave_auto_picker() { # weave_sync_weave_auto_picker <true|false> <settings files...>
  local hide="$1" f marker merged mode tmp user_model is_auto='(. == "weave-auto" or . == "weave-auto[1m]")'
  shift
  for f in "$@"; do
    [ -f "$f" ] || continue
    marker="$(dirname "$f")/.weave-auto-hidden-$(basename "$f")"
    user_model=""
    [ "$f" = "$HOME/.claude/settings.json" ] || user_model="$(jq -c '.model // null' "$HOME/.claude/settings.json" 2>/dev/null || printf 'null')"
    if [ "$hide" = "true" ]; then
      jq -e "any(.modelPicker.options[]?; .model | $is_auto)" "$f" >/dev/null 2>&1 || continue
      merged="$(jq -c --arg user_model "$user_model" "{option: first(.modelPicker.options[] | select(.model | $is_auto)), model: (if (.model | $is_auto) then .model else null end)}
        + (if \$user_model == \"\" then {} else {user_model: (\$user_model | fromjson)} end)" "$f" 2>/dev/null)" || continue
      if [ -f "$marker" ]; then
        merged="$(jq -c --argjson new "$merged" '{option: (.option // $new.option), model: (.model // $new.model)}
          + (if has("user_model") then {user_model} elif ($new | has("user_model")) then {user_model: $new.user_model} else {} end)' "$marker" 2>/dev/null)" || continue
      fi
      tmp="$(mktemp "$marker.XXXXXX" 2>/dev/null)" || continue
      if ! { printf '%s\n' "$merged" >"$tmp" && mv "$tmp" "$marker"; }; then
        rm -f "$tmp"
        continue
      fi
      merged="$(jq "(if (.model | $is_auto) then del(.model) else . end)
        | .modelPicker.options |= map(select(.model | $is_auto | not))
        | (if (.modelPicker.options | length) == 0 then del(.modelPicker.options) else . end)
        | (if (.modelPicker | length) == 0 then del(.modelPicker) else . end)" "$f" 2>/dev/null)" || continue
    elif [ "$hide" = "false" ] && [ -f "$marker" ]; then
      merged="$(jq --slurpfile hidden "$marker" --arg user_model "$user_model" "\$hidden[0] as \$h
        | (if \$h.option != null then .modelPicker = ((.modelPicker // {}) | .options = ([\$h.option] + ((.options // []) | map(select(.model | $is_auto | not))))) else . end)
        | (if \$h.model != null and (has(\"model\") | not)
             and ((\$h | has(\"user_model\") | not) or (\$user_model != \"\" and ((\$user_model | fromjson) as \$settings_model
               | \$settings_model == \$h.user_model or (\$settings_model == null and (\$h.user_model | $is_auto)))))
           then .model = \$h.model else . end)" "$f" 2>/dev/null)" || continue
    else
      continue
    fi
    mode="$(stat -c %a "$f" 2>/dev/null || stat -f %Lp "$f" 2>/dev/null)" || mode=""
    tmp="$(mktemp "$f.weave-tmp.XXXXXX" 2>/dev/null)" || continue
    printf '%s\n' "$merged" >"$tmp" 2>/dev/null || { rm -f "$tmp"; continue; }
    chmod "$mode" "$tmp" 2>/dev/null
    mv "$tmp" "$f" 2>/dev/null || { rm -f "$tmp"; continue; }
    [ "$hide" = "true" ] || rm -f "$marker"
  done
}

# ---------- org "hide terminal surfaces" gate ----------
#
# When the org has hidden the router's terminal surfaces, the statusline
# renders nothing: this prints no output and exits 0, leaving the slot blank.
# The setting comes from GET /v1/display-settings with the install's own
# router key, but the foreground path NEVER touches the network: it decides
# solely from a per-install cache file (TTL WEAVE_DISPLAY_SETTINGS_TTL_SECONDS,
# default 1h), and a missing or stale cache fails open — the statusline
# renders normally. When the cache is missing or stale a detached background
# refresh re-fetches the setting and rewrites the cache atomically, so the
# next turn picks up the fresh value; a refresh failure simply leaves the
# cache stale, which keeps failing open rather than pinning the gate closed.
#
# Claude Code runs the statusline every turn, so several invocations can see a
# stale cache at once. Letting each fetch independently is not safe: the
# responses can land out of order, and the loser's mv would replace a newer
# setting with an older one AND stamp it fresh, pinning the gate on a stale
# value for a full TTL. Refreshes are therefore serialized per cache key on a
# directory mutex (flock is absent on macOS), held across both
# the fetch and the write. A refresh that finds the mutex held exits rather
# than queueing — the in-flight one is at least as fresh as anything it would
# fetch, so waiting only to overwrite it is the bug. The one path that is not
# strictly exclusive is reclaiming a lock whose holder died; see below.
# ---------- release channel ----------
#
# A session whose base URL is the beta endpoint shows a BETA badge. Beta is a
# per-session choice (claude-beta, or `npx @weave-os/router beta on`), so the
# badge reflects this process's environment. WEAVE_ROUTER_BETA_URL overrides
# the hosted beta endpoint; the beta settings file sets it when it is not the
# default.
WEAVE_BETA_URL_DEFAULT="https://beta.router.workweave.ai"
# A router response may name the release and policy it served. The status line
# shows the short form so a user can quote what they ran.
WEAVE_RELEASE_HEADERS='x-weave-release-sha|x-weave-policy-sha'

# weave_url_key normalizes a base URL for comparison: scheme, host, port and
# path all count, so two routers on one host stay distinct.
weave_url_key() {
  local url="$1"
  while [ "${url%/}" != "$url" ]; do url="${url%/}"; done
  printf '%s' "$url" | tr '[:upper:]' '[:lower:]'
}

weave_release_cache() {
  local key
  key="$(weave_url_key "$1")"
  [ -n "$key" ] || return 1
  printf '%s' "${XDG_CACHE_HOME:-$HOME/.cache}/weave-router/release-$(printf '%s' "$key" | cksum | cut -d ' ' -f 1)"
}

# weave_store_release keeps the release named in a response's headers, per
# router endpoint, so a stable session never shows a beta release or the
# reverse. A response without the header clears the cached value.
weave_store_release() {
  local headers_file="$1" base="$2" cache release
  cache="$(weave_release_cache "$base")" || return 0
  release="$(tr -d '\r' <"$headers_file" 2>/dev/null \
    | awk -F ':' -v names="$WEAVE_RELEASE_HEADERS" '
        BEGIN { n = split(names, want, "|") }
        { name = tolower($1); sub(/^[^:]*:[[:space:]]*/, ""); value = $0
          for (i = 1; i <= n; i++) if (name == want[i] && !(i in seen)) seen[i] = value }
        END { for (i = 1; i <= n; i++) if (i in seen) { print seen[i]; exit } }')"
  if [[ "$release" =~ ^[0-9a-fA-F]{7,64}$ ]]; then
    printf '%s' "$release" | cut -c1-7 | tr '[:upper:]' '[:lower:]' >"$cache.$$" 2>/dev/null && mv -f "$cache.$$" "$cache"
  else
    rm -f "$cache" 2>/dev/null
  fi
}

# weave_channel_clause prints " · BETA" (plus " <release>" when the router
# named one) for a beta session, and nothing otherwise.
weave_channel_clause() {
  local base cache release=""
  base="$(weave_url_key "${ANTHROPIC_BASE_URL:-}")"
  [ -n "$base" ] || return 0
  [ "$base" = "$(weave_url_key "${WEAVE_ROUTER_BETA_URL:-$WEAVE_BETA_URL_DEFAULT}")" ] || return 0
  cache="$(weave_release_cache "$base")" && release="$(cat "$cache" 2>/dev/null)"
  [[ "$release" =~ ^[0-9a-f]{7}$ ]] || release=""
  printf ' · \033[1mBETA\033[0m%s' "${release:+ $release}"
}

weave_hidden_gate() {
  command -v curl >/dev/null 2>&1 || return 1
  command -v jq >/dev/null 2>&1 || return 1

  local cache_dir="${XDG_CACHE_HOME:-$HOME/.cache}/weave-router"
  mkdir -p "$cache_dir" 2>/dev/null || return 1
  local self="${BASH_SOURCE[0]:-$0}"
  local script_slug
  script_slug="$(printf '%s' "$self" | tr -c 'A-Za-z0-9._-' '_')"
  local cache="$cache_dir/display-settings${script_slug}"
  local ttl="${WEAVE_DISPLAY_SETTINGS_TTL_SECONDS:-3600}"

  local grace="${WEAVE_DISPLAY_SETTINGS_HIDDEN_GRACE_SECONDS:-604800}"
  local now mtime fresh="false" stale_hidden="false"
  now="$(date +%s 2>/dev/null)" || now=0

  # Linked plans that need a fresh login. Only a refresh within the TTL is
  # trusted: an older list may name a plan that has since recovered.
  weave_disconnected_plans=""
  if [ -f "$cache.plans" ]; then
    mtime="$(stat -c %Y "$cache.plans" 2>/dev/null || stat -f %m "$cache.plans" 2>/dev/null)" || mtime=0
    if [ "$mtime" -gt 0 ] && [ $(( now - mtime )) -lt "$ttl" ]; then
      weave_disconnected_plans="$(cat "$cache.plans" 2>/dev/null)"
    fi
  fi
  if [ -f "$cache" ]; then
    mtime="$(stat -c %Y "$cache" 2>/dev/null || stat -f %m "$cache" 2>/dev/null)" || mtime=0
    if [ -n "${mtime:-}" ] && [ "$mtime" -gt 0 ] && [ $(( now - mtime )) -lt "$ttl" ]; then
      fresh="true"
    elif [ -n "${mtime:-}" ] && [ "$mtime" -gt 0 ] && [ $(( now - mtime )) -lt "$grace" ] \
      && [ "$(cat "$cache" 2>/dev/null)" = "1" ]; then
      stale_hidden="true"
    fi
  fi

  # Foreground decision: a fresh cache decides. A hidden cache past the TTL
  # stays hidden for the grace period while it refreshes, so an hourly expiry
  # never flashes routing details to someone who must not see them. Anything
  # else renders normally so an unreachable router cannot wedge it blank.
  if [ "$fresh" = "true" ]; then
    [ "$(cat "$cache" 2>/dev/null)" = "1" ]
    return
  fi

  # A refresh that failed recently is not retried on every render: each
  # attempt starts a subshell, several jq processes and a curl.
  local retry="${WEAVE_DISPLAY_SETTINGS_RETRY_SECONDS:-300}"
  if [ -f "$cache.failed" ]; then
    mtime="$(stat -c %Y "$cache.failed" 2>/dev/null || stat -f %m "$cache.failed" 2>/dev/null)" || mtime=0
    if [ "${mtime:-0}" -gt 0 ] && [ $(( now - mtime )) -lt "$retry" ]; then
      [ "$stale_hidden" = "true" ]
      return
    fi
  fi

  # Background refresh for the next invocation. Resolve the router base URL
  # and key inside the subshell from the Claude Code settings the installer
  # wrote: project/--dir installs put both under <base>/.claude alongside
  # this script (key in settings.local.json), while a user-scope install
  # lives under ~/.weave and reads ~/.claude. Resolve relative to the
  # script's own location, falling back to user scope, so a project install
  # never reads (or leaks) the user-scope key. ANTHROPIC_BASE_URL and
  # WEAVE_ROUTER_BASE_URL may also be set in the environment. A file:// base
  # URL is the offline/test seam: curl reads it as the response body
  # directly, so the endpoint path is meaningless for it; real router URLs
  # (https) get /v1/display-settings appended.
  (
    exec </dev/null

    # Take the per-cache-key mutex, or bail. Old locks are reclaimed so a
    # crashed holder cannot block refreshes forever. Releasing from a trap
    # covers every exit path below.
    lock="$cache.lock"
    if ! mkdir "$lock" 2>/dev/null; then
      lock_mtime="$(stat -c %Y "$lock" 2>/dev/null || stat -f %m "$lock" 2>/dev/null)" || lock_mtime=0
      lock_now="$(date +%s 2>/dev/null)" || lock_now=0
      if [ "${lock_mtime:-0}" -le 0 ] || [ $(( lock_now - lock_mtime )) -le 30 ]; then
        exit 0
      fi
      # Reclaiming an abandoned lock must not be delete-then-recreate. With
      # `rm -rf` + `mkdir`, refreshers that all see the same stale lock each
      # delete the next one's freshly created directory, so many end up holding
      # it at once (measured at 50 claimants: 4-11 concurrent holders) and their
      # writes can land out of order. Renaming is atomic, so only one racer can
      # move a given directory aside and the losers exit instead of clobbering
      # the winner (same measurement: 1-2). It is not a perfect mutex — a
      # straggler can still reclaim the new lock a winner just created, since
      # nothing distinguishes it from the stale one — but real refreshes arrive
      # one per turn rather than 50 at once, and the staleness threshold below
      # is what bounds the rest.
      dead="$lock.dead.$$"
      mv "$lock" "$dead" 2>/dev/null || exit 0
      rm -rf "$dead" 2>/dev/null
      mkdir "$lock" 2>/dev/null || exit 0
    fi
    # Some mkdir implementations return success to both racing creators.
    # Shell noclobber supplies the exclusive claim independently of mkdir.
    (set -C; : > "$lock/owner") 2>/dev/null || exit 0
    trap 'rm -f "$lock/owner"; rmdir "$lock" 2>/dev/null' EXIT

    self_dir="$(cd "$(dirname "$self")" 2>/dev/null && pwd)"
    settings_base="$HOME"
    case "$self_dir" in
      */.claude) settings_base="${self_dir%/.claude}" ;;
    esac
    settings="$settings_base/.claude/settings.json"
    local_settings="$settings_base/.claude/settings.local.json"
    base_url="${WEAVE_ROUTER_BASE_URL:-${ANTHROPIC_BASE_URL:-}}"
    key="${WEAVE_ROUTER_KEY:-}"
    if [ -z "$key" ] && [ -f "$settings" ]; then
      key="$(jq -r '.env.ANTHROPIC_CUSTOM_HEADERS // "" | split("\n")[] | select(startswith("X-Weave-Router-Key:")) | sub("^X-Weave-Router-Key:[[:space:]]*";"")' "$settings" 2>/dev/null | head -n1)"
    fi
    if [ -z "$key" ] && [ -f "$local_settings" ]; then
      key="$(jq -r '.env.ANTHROPIC_CUSTOM_HEADERS // "" | split("\n")[] | select(startswith("X-Weave-Router-Key:")) | sub("^X-Weave-Router-Key:[[:space:]]*";"")' "$local_settings" 2>/dev/null | head -n1)"
    fi
    if [ -z "$key" ] && [ -n "${ANTHROPIC_CUSTOM_HEADERS:-}" ]; then
      key="$(printf '%s\n' "$ANTHROPIC_CUSTOM_HEADERS" | sed -n 's/^X-Weave-Router-Key:[[:space:]]*\([A-Za-z0-9_-]*\)[[:space:]]*$/\1/p' | head -n1)"
    fi
    if [ -z "$base_url" ] && [ -f "$settings" ]; then
      base_url="$(jq -r '.env.ANTHROPIC_BASE_URL // empty' "$settings" 2>/dev/null)"
    fi
    if [ -z "$base_url" ] || [ -z "$key" ]; then
      : >"$cache.failed" 2>/dev/null
      exit 0
    fi
    url="${base_url%/}"
    case "$url" in
      file://*) ;;
      *) url="$url/v1/display-settings" ;;
    esac
    header_file="$(mktemp "$cache_dir/.headers.XXXXXX")" || exit 0
    chmod 600 "$header_file"
    printf 'header = "X-Weave-Router-Key: %s"\n' "$key" >"$header_file"
    custom_headers="${ANTHROPIC_CUSTOM_HEADERS:-}"
    for f in "$settings" "$local_settings"; do
      [ -n "$custom_headers" ] || [ ! -f "$f" ] || custom_headers="$(jq -r '.env.ANTHROPIC_CUSTOM_HEADERS // ""' "$f" 2>/dev/null)"
    done
    printf '%s\n' "$custom_headers" | grep -E '^X-Weave-User-(Email|Name):[[:space:]]*[A-Za-z0-9@._+ -]+$' \
      | sed 's/^\(.*\)$/header = "\1"/' >>"$header_file" 2>/dev/null || true
    response_headers="$(mktemp "$cache_dir/.response-headers.XXXXXX")" || { rm -f "$header_file"; exit 0; }
    if ! body="$(curl -fsS --max-time 5 -D "$response_headers" -K "$header_file" "$url" 2>/dev/null)"; then
      rm -f "$header_file" "$response_headers"
      : >"$cache.failed" 2>/dev/null
      exit 0
    fi
    rm -f "$header_file" "$cache.failed"
    weave_store_release "$response_headers" "$base_url"
    rm -f "$response_headers"
    hidden="$(printf '%s' "$body" | jq -r '.hide_terminal_surfaces // false' 2>/dev/null)"
    tmp="$cache.tmp.$$"
    if [ "$hidden" = "true" ]; then
      printf '1' >"$tmp" 2>/dev/null && mv "$tmp" "$cache" 2>/dev/null
    else
      printf '0' >"$tmp" 2>/dev/null && mv "$tmp" "$cache" 2>/dev/null
    fi
    plans="$(printf '%s' "$body" | jq -r '[.disconnected_plans[]? | select(type == "string" and test("^[a-z]+$"))] | join(" ")' 2>/dev/null)"
    printf '%s' "$plans" >"$tmp" 2>/dev/null && mv "$tmp" "$cache.plans" 2>/dev/null
    rm -f "$tmp" 2>/dev/null
    weave_sync_weave_auto_picker "$(printf '%s' "$body" | jq -r 'if has("hide_weave_auto") then .hide_weave_auto | tostring else "" end' 2>/dev/null)" \
      "$settings" "$local_settings"
  ) >/dev/null 2>&1 &
  disown 2>/dev/null || true
  # A cold cache waits briefly for its first refresh so a subject whose
  # surfaces are hidden does not see one full render before the cache exists.
  if [ ! -f "$cache" ] && [ ! -f "$cache.cold-waited" ]; then
    : >"$cache.cold-waited" 2>/dev/null
    local tries="${WEAVE_DISPLAY_SETTINGS_COLD_WAIT_TENTHS:-20}"
    while [ "$tries" -gt 0 ] && [ ! -f "$cache" ]; do
      sleep 0.1 2>/dev/null || break
      tries=$(( tries - 1 ))
    done
    [ "$(cat "$cache" 2>/dev/null)" = "1" ] && return 0
  fi
  [ "$stale_hidden" = "true" ]
}

if weave_hidden_gate </dev/null; then
  exit 0
fi

input="$(cat)"
jq -e 'type == "object"' >/dev/null 2>&1 <<<"$input" || exit 0
transcript_path="$(printf '%s' "$input" | jq -r '.transcript_path // empty')"
# Prefer model.id over display_name: pricing keys + the response model id in
# the transcript are canonical ids (e.g. claude-opus-4-7), while display_name
# is a human label ("Opus 4.7 (1M context)") that won't hit the pricing table,
# preventing a price comparison. id passes through normalize_model cleanly.
selected_display="$(printf '%s' "$input" | jq -r '.model.id // .model.display_name // "?"')"

# Claude owns this percentage and its window; session totals never establish it.
context_clause="$(jq -r '
  .context_window as $c |
  if ($c.context_window_size | type) == "number" and $c.context_window_size > 0 and $c.context_window_size <= 2147483647
     and ($c.context_window_size | floor) == $c.context_window_size
     and ($c.used_percentage | type) == "number" and $c.used_percentage >= 0 and $c.used_percentage <= 100
  then " · Context " + ($c.used_percentage | floor | tostring) + "%" +
       (if $c.used_percentage >= 90 then " !" else "" end)
  else "" end
' <<<"$input" 2>/dev/null)" || context_clause=""

[ "${WEAVE_STATUSLINE_CONTEXT:-1}" != "0" ] || context_clause=""

# Normalize a model id to a pricing-table key. CC + the decisions log carry
# two flavors of annotation we don't want in the lookup:
#   * date suffix:    claude-opus-4-7-20260101  → claude-opus-4-7
#   * variant tag:    claude-opus-4-7[1m]       → claude-opus-4-7
# This estimate compares base model prices, not context-tier surcharges.
normalize_model() {
  printf '%s' "$1" | sed -E 's/\[[^]]*\]$//; s/-[0-9]{8}$//'
}

# USD per 1k tokens. Generated from internal/observability/otel/pricing.go
# (USD/1M there, ÷1000 here) by cmd/genprices. Do not hand-edit — run
# `make generate` after updating pricing.go.
# BEGIN_GENERATED_PRICES
prices='{
  "input": {
    "claude-fable-5":                        0.01,
    "claude-fable-5-1":                      0.01,
    "claude-fable-5-2":                      0.008,
    "claude-haiku-4-5":                      0.001,
    "claude-haiku-5-5":                      0.0001,
    "claude-mythos-5-2":                     0.008,
    "claude-opus-4-0":                       0.015,
    "claude-opus-4-1":                       0.015,
    "claude-opus-4-5":                       0.005,
    "claude-opus-4-6":                       0.005,
    "claude-opus-4-7":                       0.005,
    "claude-opus-4-8":                       0.005,
    "claude-opus-5":                         0.005,
    "claude-opus-5-5":                       0.004,
    "claude-sonnet-4-5":                     0.003,
    "claude-sonnet-4-6":                     0.003,
    "claude-sonnet-5":                       0.002,
    "claude-sonnet-5-5":                     0.002,
    "deepseek/deepseek-v4-flash":            0.00014,
    "deepseek/deepseek-v4-flash-0731":       0.00006,
    "deepseek/deepseek-v4-flash-vision-exp": 0.00044,
    "deepseek/deepseek-v4-pro":              0.00174,
    "deepseek/deepseek-v4-pro-0813":         0.00174,
    "deepseek/deepseek-v4.1-flash":          0.0002,
    "deepseek/deepseek-v4.1-flash-1017":     0.0003,
    "gemini-2.0-flash":                      0.0001,
    "gemini-2.0-flash-lite":                 0.000075,
    "gemini-2.5-flash":                      0.0003,
    "gemini-2.5-flash-lite":                 0.0001,
    "gemini-2.5-pro":                        0.00125,
    "gemini-3-flash-preview":                0.0005,
    "gemini-3-pro-preview":                  0.002,
    "gemini-3.1-flash-lite":                 0.00025,
    "gemini-3.1-flash-lite-preview":         0.0001,
    "gemini-3.1-pro-preview":                0.002,
    "gemini-3.5-flash":                      0.0015,
    "gemini-3.5-flash-lite":                 0.0003,
    "gemini-3.6-flash":                      0.0015,
    "gemini-3.7-flash":                      0.0015,
    "gemini-3.8-flash":                      0.0015,
    "gemini-4-argon":                        0.004,
    "gemini-4-carbon":                       0.004,
    "gemini-4-hydrogen":                     0.0015,
    "gemini-4-neon":                         0.003,
    "google/gemma-4-26b-a4b-it":             0.00015,
    "google/gemma-4-31b-it":                 0.0002,
    "gpt-4.1":                               0.002,
    "gpt-4.1-mini":                          0.0004,
    "gpt-4.1-nano":                          0.0001,
    "gpt-4o":                                0.0025,
    "gpt-4o-mini":                           0.00015,
    "gpt-5":                                 0.0025,
    "gpt-5-chat":                            0.0025,
    "gpt-5-mini":                            0.0005,
    "gpt-5-nano":                            0.0001,
    "gpt-5.4":                               0.0025,
    "gpt-5.4-mini":                          0.00075,
    "gpt-5.4-nano":                          0.0002,
    "gpt-5.4-pro":                           0.03,
    "gpt-5.5":                               0.005,
    "gpt-5.5-mini":                          0.0005,
    "gpt-5.5-nano":                          0.00015,
    "gpt-5.5-pro":                           0.03,
    "gpt-5.6-luna":                          0.0002,
    "gpt-5.6-luna-pro":                      0.0002,
    "gpt-5.6-sol":                           0.004,
    "gpt-5.6-sol-pro":                       0.004,
    "gpt-5.6-terra":                         0.002,
    "gpt-6-astra":                           0.01,
    "gpt-6-luna":                            0.0001,
    "gpt-6-sol":                             0.002,
    "gpt-6.1-sol":                           0.002,
    "gpt-6.1-terra":                         0.001,
    "gpt-6.2-astra":                         0.008,
    "gpt-6.2-sol":                           0.002,
    "gpt-6.3-astra":                         0.008,
    "grok-4.20":                             0.00125,
    "grok-4.5":                              0.002,
    "grok-4.6":                              0.002,
    "grok-4.7":                              0.002,
    "inclusionai/ling-3.0-flash":            0.00006,
    "inclusionai/ling-3.2-flash":            0.0003,
    "meta/muse-glimmer-30b":                 0.0003,
    "meta/muse-spark-open":                  0.00125,
    "minimax/minimax-m2.7":                  0.0003,
    "minimax/minimax-m3":                    0.0003,
    "minimax/minimax-m3.1-flash":            0.00015,
    "minimax/minimax-m4":                    0.0008,
    "mistralai/mistral-small-2603":          0.0002,
    "moonshotai/kimi-k2.5":                  0.0006,
    "moonshotai/kimi-k2.6":                  0.00095,
    "moonshotai/kimi-k2.7":                  0.00095,
    "moonshotai/kimi-k3":                    0.003,
    "moonshotai/kimi-k3.1":                  0.002,
    "muse-ember-1.0":                        0.0001,
    "muse-spark-1.3":                        0.00125,
    "muse-wonder-1.0":                       0.004,
    "qwen/qwen3-235b-a22b-2507":             0.0002266,
    "qwen/qwen3-30b-a3b-instruct-2507":      0.00015,
    "qwen/qwen3-coder":                      0.0009,
    "qwen/qwen3-coder-next":                 0.0005,
    "qwen/qwen3-next-80b-a3b-instruct":      0.00015,
    "qwen/qwen3.5-flash-02-23":              0.00005,
    "qwen/qwen3.6-35b-a3b":                  0.00015,
    "qwen/qwen3.7-max":                      0.0025,
    "qwen/qwen3.7-plus":                     0.0004,
    "qwen/qwen3.8-27b":                      0.0002,
    "qwen/qwen3.8-flash":                    0.000113,
    "qwen/qwen3.8-max":                      0.002,
    "qwen/qwen4-max":                        0.001413,
    "tencent/hy4-flash":                     0.00007,
    "xiaomi/mimo-v2.5-pro":                  0.001,
    "xiaomi/mimo-v2.6-flash":                0.00013,
    "xiaomi/mimo-v2.6-pro":                  0.000435,
    "z-ai/glm-5":                            0.001,
    "z-ai/glm-5.1":                          0.0014,
    "z-ai/glm-5.2":                          0.0014,
    "z-ai/glm-5.3":                          0.0014,
    "z-ai/glm-5.3-flash":                    0.00015
  },
  "output": {
    "claude-fable-5":                        0.05,
    "claude-fable-5-1":                      0.05,
    "claude-fable-5-2":                      0.04,
    "claude-haiku-4-5":                      0.005,
    "claude-haiku-5-5":                      0.0005,
    "claude-mythos-5-2":                     0.04,
    "claude-opus-4-0":                       0.075,
    "claude-opus-4-1":                       0.075,
    "claude-opus-4-5":                       0.025,
    "claude-opus-4-6":                       0.025,
    "claude-opus-4-7":                       0.025,
    "claude-opus-4-8":                       0.025,
    "claude-opus-5":                         0.025,
    "claude-opus-5-5":                       0.02,
    "claude-sonnet-4-5":                     0.015,
    "claude-sonnet-4-6":                     0.015,
    "claude-sonnet-5":                       0.01,
    "claude-sonnet-5-5":                     0.01,
    "deepseek/deepseek-v4-flash":            0.00028,
    "deepseek/deepseek-v4-flash-0731":       0.00018,
    "deepseek/deepseek-v4-flash-vision-exp": 0.00132,
    "deepseek/deepseek-v4-pro":              0.00348,
    "deepseek/deepseek-v4-pro-0813":         0.00348,
    "deepseek/deepseek-v4.1-flash":          0.00099,
    "deepseek/deepseek-v4.1-flash-1017":     0.0012,
    "gemini-2.0-flash":                      0.0004,
    "gemini-2.0-flash-lite":                 0.0003,
    "gemini-2.5-flash":                      0.0012,
    "gemini-2.5-flash-lite":                 0.0004,
    "gemini-2.5-pro":                        0.005,
    "gemini-3-flash-preview":                0.002,
    "gemini-3-pro-preview":                  0.008,
    "gemini-3.1-flash-lite":                 0.0015,
    "gemini-3.1-flash-lite-preview":         0.0004,
    "gemini-3.1-pro-preview":                0.012,
    "gemini-3.5-flash":                      0.009,
    "gemini-3.5-flash-lite":                 0.0025,
    "gemini-3.6-flash":                      0.0075,
    "gemini-3.7-flash":                      0.0075,
    "gemini-3.8-flash":                      0.0075,
    "gemini-4-argon":                        0.02,
    "gemini-4-carbon":                       0.02,
    "gemini-4-hydrogen":                     0.0075,
    "gemini-4-neon":                         0.015,
    "google/gemma-4-26b-a4b-it":             0.0006,
    "google/gemma-4-31b-it":                 0.0004,
    "gpt-4.1":                               0.008,
    "gpt-4.1-mini":                          0.0016,
    "gpt-4.1-nano":                          0.0004,
    "gpt-4o":                                0.01,
    "gpt-4o-mini":                           0.0006,
    "gpt-5":                                 0.01,
    "gpt-5-chat":                            0.01,
    "gpt-5-mini":                            0.002,
    "gpt-5-nano":                            0.0004,
    "gpt-5.4":                               0.015,
    "gpt-5.4-mini":                          0.0045,
    "gpt-5.4-nano":                          0.00125,
    "gpt-5.4-pro":                           0.18,
    "gpt-5.5":                               0.03,
    "gpt-5.5-mini":                          0.0025,
    "gpt-5.5-nano":                          0.0006,
    "gpt-5.5-pro":                           0.18,
    "gpt-5.6-luna":                          0.0012,
    "gpt-5.6-luna-pro":                      0.0012,
    "gpt-5.6-sol":                           0.02,
    "gpt-5.6-sol-pro":                       0.02,
    "gpt-5.6-terra":                         0.012,
    "gpt-6-astra":                           0.05,
    "gpt-6-luna":                            0.0005,
    "gpt-6-sol":                             0.01,
    "gpt-6.1-sol":                           0.01,
    "gpt-6.1-terra":                         0.005,
    "gpt-6.2-astra":                         0.04,
    "gpt-6.2-sol":                           0.01,
    "gpt-6.3-astra":                         0.04,
    "grok-4.20":                             0.0025,
    "grok-4.5":                              0.006,
    "grok-4.6":                              0.006,
    "grok-4.7":                              0.006,
    "inclusionai/ling-3.0-flash":            0.00018,
    "inclusionai/ling-3.2-flash":            0.0009,
    "meta/muse-glimmer-30b":                 0.0012,
    "meta/muse-spark-open":                  0.00425,
    "minimax/minimax-m2.7":                  0.0012,
    "minimax/minimax-m3":                    0.0012,
    "minimax/minimax-m3.1-flash":            0.0006,
    "minimax/minimax-m4":                    0.0031,
    "mistralai/mistral-small-2603":          0.0006,
    "moonshotai/kimi-k2.5":                  0.003,
    "moonshotai/kimi-k2.6":                  0.004,
    "moonshotai/kimi-k2.7":                  0.004,
    "moonshotai/kimi-k3":                    0.015,
    "moonshotai/kimi-k3.1":                  0.01,
    "muse-ember-1.0":                        0.0005,
    "muse-spark-1.3":                        0.00425,
    "muse-wonder-1.0":                       0.02,
    "qwen/qwen3-235b-a22b-2507":             0.0009064,
    "qwen/qwen3-30b-a3b-instruct-2507":      0.0006,
    "qwen/qwen3-coder":                      0.0027,
    "qwen/qwen3-coder-next":                 0.0012,
    "qwen/qwen3-next-80b-a3b-instruct":      0.0012,
    "qwen/qwen3.5-flash-02-23":              0.00015,
    "qwen/qwen3.6-35b-a3b":                  0.001,
    "qwen/qwen3.7-max":                      0.0075,
    "qwen/qwen3.7-plus":                     0.0016,
    "qwen/qwen3.8-27b":                      0.0025,
    "qwen/qwen3.8-flash":                    0.000382,
    "qwen/qwen3.8-max":                      0.006,
    "qwen/qwen4-max":                        0.00424,
    "tencent/hy4-flash":                     0.00028,
    "xiaomi/mimo-v2.5-pro":                  0.003,
    "xiaomi/mimo-v2.6-flash":                0.00028,
    "xiaomi/mimo-v2.6-pro":                  0.00087,
    "z-ai/glm-5":                            0.0032,
    "z-ai/glm-5.1":                          0.0044,
    "z-ai/glm-5.2":                          0.0044,
    "z-ai/glm-5.3":                          0.0044,
    "z-ai/glm-5.3-flash":                    0.0005
  },
  "cache_read": {
    "claude-fable-5":                        0.1,
    "claude-fable-5-1":                      0.025,
    "claude-fable-5-2":                      0.025,
    "claude-haiku-4-5":                      0.1,
    "claude-haiku-5-5":                      0.1,
    "claude-mythos-5-2":                     0.025,
    "claude-opus-4-0":                       0.1,
    "claude-opus-4-1":                       0.1,
    "claude-opus-4-5":                       0.1,
    "claude-opus-4-6":                       0.1,
    "claude-opus-4-7":                       0.1,
    "claude-opus-4-8":                       0.1,
    "claude-opus-5":                         0.1,
    "claude-opus-5-5":                       0.05,
    "claude-sonnet-4-5":                     0.1,
    "claude-sonnet-4-6":                     0.1,
    "claude-sonnet-5":                       0.1,
    "claude-sonnet-5-5":                     0.05,
    "deepseek/deepseek-v4-flash":            0.1,
    "deepseek/deepseek-v4-flash-0731":       0.25,
    "deepseek/deepseek-v4-flash-vision-exp": 0.031818181818181815,
    "deepseek/deepseek-v4-pro":              0.0862,
    "deepseek/deepseek-v4-pro-0813":         0.0862,
    "deepseek/deepseek-v4.1-flash":          0.03,
    "deepseek/deepseek-v4.1-flash-1017":     0.02,
    "gemini-2.0-flash":                      0.25,
    "gemini-2.0-flash-lite":                 0.25,
    "gemini-2.5-flash":                      0.1,
    "gemini-2.5-flash-lite":                 0.1,
    "gemini-2.5-pro":                        0.1,
    "gemini-3-flash-preview":                0.1,
    "gemini-3-pro-preview":                  0.1,
    "gemini-3.1-flash-lite":                 0.1,
    "gemini-3.1-flash-lite-preview":         0.1,
    "gemini-3.1-pro-preview":                0.1,
    "gemini-3.5-flash":                      0.1,
    "gemini-3.5-flash-lite":                 0.1,
    "gemini-3.6-flash":                      0.1,
    "gemini-3.7-flash":                      0.1,
    "gemini-3.8-flash":                      0.1,
    "gemini-4-argon":                        0.1,
    "gemini-4-carbon":                       0.05,
    "gemini-4-hydrogen":                     0.05,
    "gemini-4-neon":                         0.05,
    "google/gemma-4-26b-a4b-it":             0.1,
    "google/gemma-4-31b-it":                 0.5,
    "gpt-4.1":                               0.25,
    "gpt-4.1-mini":                          0.25,
    "gpt-4.1-nano":                          0.25,
    "gpt-4o":                                0.5,
    "gpt-4o-mini":                           0.5,
    "gpt-5":                                 0.1,
    "gpt-5-chat":                            0.1,
    "gpt-5-mini":                            0.1,
    "gpt-5-nano":                            0.1,
    "gpt-5.4":                               0.1,
    "gpt-5.4-mini":                          0.1,
    "gpt-5.4-nano":                          0.1,
    "gpt-5.4-pro":                           1,
    "gpt-5.5":                               0.1,
    "gpt-5.5-mini":                          0.1,
    "gpt-5.5-nano":                          0.1,
    "gpt-5.5-pro":                           1,
    "gpt-5.6-luna":                          0.1,
    "gpt-5.6-luna-pro":                      0.1,
    "gpt-5.6-sol":                           0.1,
    "gpt-5.6-sol-pro":                       0.1,
    "gpt-5.6-terra":                         0.1,
    "gpt-6-astra":                           0.1,
    "gpt-6-luna":                            0.1,
    "gpt-6-sol":                             0.1,
    "gpt-6.1-sol":                           0.05,
    "gpt-6.1-terra":                         0.05,
    "gpt-6.2-astra":                         0.05,
    "gpt-6.2-sol":                           0.05,
    "gpt-6.3-astra":                         0.05,
    "grok-4.20":                             0.16,
    "grok-4.5":                              0.15,
    "grok-4.6":                              0.25,
    "grok-4.7":                              0.25,
    "inclusionai/ling-3.0-flash":            0.2,
    "inclusionai/ling-3.2-flash":            0.2,
    "meta/muse-glimmer-30b":                 0.13333333333333333,
    "meta/muse-spark-open":                  0.12,
    "minimax/minimax-m2.7":                  0.2,
    "minimax/minimax-m3":                    0.2,
    "minimax/minimax-m3.1-flash":            0.1,
    "minimax/minimax-m4":                    0.0625,
    "mistralai/mistral-small-2603":          0.1,
    "moonshotai/kimi-k2.5":                  0.5,
    "moonshotai/kimi-k2.6":                  0.1684,
    "moonshotai/kimi-k2.7":                  0.2,
    "moonshotai/kimi-k3":                    0.1,
    "moonshotai/kimi-k3.1":                  0.1,
    "muse-ember-1.0":                        0.04,
    "muse-spark-1.3":                        0.12,
    "muse-wonder-1.0":                       0.05,
    "qwen/qwen3-235b-a22b-2507":             0.5,
    "qwen/qwen3-30b-a3b-instruct-2507":      0.1684,
    "qwen/qwen3-coder":                      0.1684,
    "qwen/qwen3-coder-next":                 0.5,
    "qwen/qwen3-next-80b-a3b-instruct":      0.5,
    "qwen/qwen3.5-flash-02-23":              0.1,
    "qwen/qwen3.6-35b-a3b":                  0.1,
    "qwen/qwen3.7-max":                      0.2,
    "qwen/qwen3.7-plus":                     0.2,
    "qwen/qwen3.8-27b":                      0.25,
    "qwen/qwen3.8-flash":                    0.12477876106194691,
    "qwen/qwen3.8-max":                      0.125,
    "qwen/qwen4-max":                        0.05024769992922859,
    "tencent/hy4-flash":                     0.04285714285714286,
    "xiaomi/mimo-v2.5-pro":                  0.1,
    "xiaomi/mimo-v2.6-flash":                0.015384615384615385,
    "xiaomi/mimo-v2.6-pro":                  0.008275862068965517,
    "z-ai/glm-5":                            0.2,
    "z-ai/glm-5.1":                          0.18571428571428572,
    "z-ai/glm-5.2":                          0.18571428571428572,
    "z-ai/glm-5.3":                          0.18571428571428572,
    "z-ai/glm-5.3-flash":                    0.2
  }
}'
# END_GENERATED_PRICES

transcript_model=""
has_pin_record="false"
last_pin_model=""
session_cost_difference=""

# This is a hypothetical comparison against the CURRENT selection, not
# realized router savings: the transcript does not record each turn's
# requested model or prove that any turn went through the router.

# Normalize the CC-side selection once for use in the jq math below.
requested_norm="$(normalize_model "$selected_display")"

# One jq pass folds transcript records into the latest response model, the
# acknowledged pin and per-model token totals. The fold state is saved per
# transcript, so a render reads only bytes appended since the previous one:
# rescanning a long session on every render costs seconds per render on
# Windows. The saved state keeps checksums of the first bytes of the file and
# of the last record it consumed; a mismatch (a truncated or replaced
# transcript) rescans from the start. Claude Code only appends, so an in-place
# edit that keeps every length and both ends of the last record is not caught.
#
# Pin folding: acknowledged transitions apply in transcript order.
# Content-block copies and replayed outcome IDs are the same event, not a
# newer state change.
#
# Cost dedup: CC writes one JSONL entry per *content block* in an assistant
# turn (text, text, tool_use → 3 entries), and every entry carries the same
# `message.usage`. Summing per-entry triple-counts the turn. We dedupe on
# (message.id, message.usage) before summing:
#   * For native Anthropic upstreams message.id is unique per turn, so
#     this collapses the content-block fan-out cleanly.
#   * For non-Anthropic upstreams that round-trip through the router's
#     translator, message.id can be a constant placeholder
#     ("msg_translated"); usage still differs per turn (input_tokens
#     grows), so the composite key keeps turns distinct. Two turns with
#     byte-identical id AND usage would still collapse, but that's a
#     genuine retry/duplicate we want to drop.
# Missing prices, or a record the comparison cannot read, leave the
# comparison unknown without hiding the model.
# shellcheck disable=SC2016 # jq program; $vars are jq's, not bash's.
weave_transcript_fold='
  def model: type == "string" and test("^[A-Za-z0-9._:/-]{1,128}$");
  def valid_command_outcome:
    try (.version == 1 and (.id | type == "string" and test("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$"))
      and (.command | IN("force_model", "router_session", "router_help", "list_models", "router_models", "router_feedback", "loop_stop"))
      and (.disposition | IN("accepted", "rejected"))
      and (.pin.transition | IN("unchanged", "applied", "cleared"))
      and (if .pin.transition == "unchanged" then true else
        .command == "force_model" and .disposition == "accepted" end)
      and (if .pin.transition == "applied" then (.pin.model | model)
        and (.pin.provider | model)
        and ((.pin.effort // "") | type == "string" and test("^[A-Za-z0-9_-]{0,32}$")) else true end)) catch false;
  def canonical: if type == "object" then to_entries | sort_by(.key) | map([.key, (.value | canonical)])
    elif type == "array" then map(canonical) else . end;
  # Saved state keeps only a length and checksum of the transcript text it anchors on.
  # Only the ends are summed so a multi-megabyte record stays cheap to check.
  def digest: [utf8bytelength, ((.[:256] + .[-256:]) | explode | reduce .[] as $c (0; (. * 31 + $c) % 4294967291))];
  def fresh: {version: 2, head: null, last: null, last_len: 0, model: "", pin_seen: {}, pin: null,
    usage_seen: {}, turns: 0, unreadable: false, tokens: {}};
  def fold_model($entry):
    (try (if $entry.type == "assistant" then ($entry.message.model // "") else "" end) catch "") as $m |
    if $m == "" or $m == null then . else .model = ($m | tostring | gsub("[\r\n]"; "")) end;
  def fold_pin($entry): . as $state | try (
    if ($entry | type) != "object" or $entry.type != "assistant" or (try $entry.message.model catch null) != "weave-router" then .
    elif ($entry.message | has("router_command")) then
      $entry.message.router_command as $o |
      if ($o | valid_command_outcome) and (.pin_seen[$o.id] != true) then
        .pin_seen[$o.id] = true |
        if $o.pin.transition == "applied" then
          .pin = ($o.pin.model + (if ($o.pin.effort // "") == "" then "" else ":" + $o.pin.effort end))
        elif $o.pin.transition == "cleared" then .pin = null else . end
      else . end
    else
      (try ([$entry.message.content[]? | select(.type? == "text") | .text] | join(" ")
        | sub("^(?:✦ \\*\\*Weave Router\\*\\* →|Weave Router:)[[:space:]]*"; "")) catch "") as $t |
      if ($t | test("^force-(model|parent) applied: [A-Za-z0-9._:/-]+")) then
        .pin = ($t | capture("force-(?:model|parent) applied: (?<m>[A-Za-z0-9._:/-]+)").m)
      elif ($t | test("^force-model cleared\\b")) then .pin = null else . end
    end) catch $state;
  def fold_usage($entry): . as $state | try (
      if $entry == null or ($entry.type != "assistant" or $entry.message.model == "<synthetic>" or $entry.message.model == "weave-router") then .
      else
        ([$entry.message.id, ($entry.message.usage | canonical)] | tojson) as $key |
        if .usage_seen[$key] then . else
          .usage_seen[$key] = true | .turns += 1 |
          $entry.message as $m |
          ($m.model // "" | sub("\\[[^]]*\\]$"; "") | sub("-[0-9]{8}$"; "")) as $rm |
          [($m.usage.input_tokens // 0), ($m.usage.output_tokens // 0),
           ($m.usage.cache_creation_input_tokens // 0), ($m.usage.cache_read_input_tokens // 0)] as $t |
          if ($t | add) == 0 then .
          else .tokens[$rm] = ([.tokens[$rm] // [0, 0, 0, 0], $t] | transpose | map(add)) end
        end
      end) catch ($state | .unreadable = true);
  def fold_line($line):
    if ($line | test("^[[:space:]]*$")) then .
    else (try ($line | fromjson) catch {"\u0000": true}) as $entry |
      if ($entry | type) == "object" and ($entry | has("\u0000")) then .unreadable = true
      else fold_model($entry) | fold_pin($entry) | fold_usage($entry) end
    end;
  def comparison:
    (try ($prices | fromjson) catch null) as $p |
    if $p == null then "unknown"
    elif .unreadable or .turns == 0 then "unknown"
    else
      ($p.input[$requested] // null) as $sin | ($p.output[$requested] // null) as $sout |
      ($p.cache_read[$requested] // null) as $scr |
      [.tokens | to_entries[] | .key as $rm | .value as [$in, $out, $cwrt, $crd] |
        ($p.input[$rm] // null) as $rin | ($p.output[$rm] // null) as $rout | ($p.cache_read[$rm] // null) as $rcr |
        if ($rin == null or $rout == null or $rcr == null or $sin == null or $sout == null or $scr == null) then null
        else
          (($in + 1.25 * $cwrt + $scr * $crd) / 1000 * $sin + $out / 1000 * $sout)
          - (($in + 1.25 * $cwrt + $rcr * $crd) / 1000 * $rin + $out / 1000 * $rout)
        end] |
      if any(. == null) then "unknown" else (add // 0 | tostring) end
    end;
  ($saved | split("\n")) as $saved_lines |
  (try ($saved_lines[5] | fromjson) catch null) as $state |
  split("\n") as $lines |
  if $offset > 0 and (($state | type) != "object" or $state.version != 2 or $state.head != ($head | digest)
      or ($lines | length) < 2 or ($lines[0] | digest) != $state.last) then "RESCAN"
  else
    (if $offset > 0 then $lines[1:-1] else $lines[:-1] end) as $complete |
    (reduce $complete[] as $line (if $offset > 0 then $state else fresh end; fold_line($line))) as $folded |
    ($offset + ($complete | map(utf8bytelength + 1) | add // 0)) as $consumed |
    ($folded | if ($complete | length) > 0
        then .last = ($complete[-1] | digest) | .last_len = ($complete[-1] | utf8bytelength) else . end
      | .head = (if $consumed >= 512 then ($head | digest) else null end)) as $folded |
    ($folded | fold_line($lines[-1] | if (try fromjson catch null) == null then "" else . end)) as $current |
    ($current.model,
     (if $current.pin then "APPLIED " + $current.pin else "CLEARED" end),
     ($current | comparison),
     $consumed,
     ($folded.last_len // 0),
     ($folded | tojson))
  end
'

weave_transcript_state_file() { # weave_transcript_state_file <transcript>
  local dir="${XDG_CACHE_HOME:-$HOME/.cache}/weave-router/transcripts" slug="${1//[!A-Za-z0-9._-]/_}" checksum=0 i code
  [ -d "$dir" ] || { mkdir -p "$dir" && chmod 700 "$dir"; } || return 1
  # The slug is lossy, so a checksum of the full path keeps distinct transcripts apart.
  for (( i = 0; i < ${#1}; i++ )); do
    printf -v code '%d' "'${1:i:1}"
    checksum=$(( (checksum * 31 + code) % 4294967291 ))
  done
  printf '%s/%s-%s' "$dir" "${slug:$(( ${#slug} > 150 ? ${#slug} - 150 : 0 ))}" "$checksum"
}

weave_scan_transcript() { # weave_scan_transcript <transcript> <state_base>
  local transcript="$1" state="$2.scan" offset=0 last_len=0 saved="" head_file="$2.head.$$" result
  if [ -f "$state" ]; then
    { read -r _; read -r _; read -r _; read -r offset; read -r last_len; } <"$state" 2>/dev/null || offset=0
    saved="$state"
  fi
  case "$offset:$last_len" in *[!0-9:]*|:*|*:) offset=0 last_len=0 ;; esac
  [ "$offset" -gt "$last_len" ] || offset=0
  # The prefix goes through a file: as an argument it would be visible to other local users.
  head -c 512 "$transcript" >"$head_file" 2>/dev/null || : >"$head_file"
  result="$state.next.$$"
  tail -c +"$(( offset > 0 ? offset - last_len : 1 ))" "$transcript" 2>/dev/null \
    | jq -Rrs --rawfile saved "${saved:-/dev/null}" --rawfile head "$head_file" --argjson offset "$offset" \
        --arg prices "$prices" --arg requested "$requested_norm" "$weave_transcript_fold" 2>/dev/null \
    | tr -d '\r' >"$result"
  if [ "$offset" -gt 0 ] && [ "$(head -c 6 "$result" 2>/dev/null)" = "RESCAN" ]; then
    tail -c +1 "$transcript" 2>/dev/null \
      | jq -Rrs --rawfile saved /dev/null --rawfile head "$head_file" --argjson offset 0 \
          --arg prices "$prices" --arg requested "$requested_norm" "$weave_transcript_fold" 2>/dev/null \
      | tr -d '\r' >"$result"
  fi
  { read -r transcript_model; read -r force_state; read -r session_cost_difference; } <"$result" 2>/dev/null
  if [ -n "${session_cost_difference:-}" ] && [ "$session_cost_difference" != "unknown" ]; then
    session_cost_difference="$(LC_ALL=C printf '%.4f' "$session_cost_difference" 2>/dev/null)" || session_cost_difference="unknown"
  fi
  mv -f "$result" "$state" 2>/dev/null || rm -f "$result"
  rm -f "$head_file"
}

# One render per transcript at a time. Claude Code cancels a render that is
# still running when the next update arrives, and on Windows the kill can
# orphan the render's child processes, so an overlapping render repeats the
# last line instead of starting a second scan. A lock whose holder is gone, or
# that has been held for 30s, is reclaimed.
# Returns 1 while another render holds the lock and 2 when it cannot be taken.
weave_render_lock() { # weave_render_lock <state_base>
  local lock="$1.lock" holder mtime now age
  if ! mkdir "$lock" 2>/dev/null; then
    [ -d "$lock" ] || return 2
    { read -r holder <"$lock/owner"; } 2>/dev/null || holder=""
    mtime="$(stat -c %Y "$lock" 2>/dev/null || stat -f %m "$lock" 2>/dev/null)" || mtime=0
    now="$(date +%s 2>/dev/null)" || now=0
    age=$(( now - ${mtime:-0} ))
    # A young lock without an owner is still being taken.
    if [ -z "$holder" ] && [ "$age" -le 5 ]; then return 1; fi
    if [ -n "$holder" ] && kill -0 "$holder" 2>/dev/null && [ "$age" -le 30 ]; then return 1; fi
    mv "$lock" "$lock.dead.$$" 2>/dev/null && rm -rf "$lock.dead.$$" 2>/dev/null
    mkdir "$lock" 2>/dev/null || return 1
  fi
  # Shell noclobber supplies the exclusive claim independently of mkdir.
  if ! (set -C; printf '%s\n' "$$" >"$lock/owner") 2>/dev/null; then
    [ -e "$lock/owner" ] && return 1
    rmdir "$lock" 2>/dev/null
    return 2
  fi
  weave_render_lock_dir="$lock"
  trap '{ read -r weave_lock_owner <"$weave_render_lock_dir/owner"; } 2>/dev/null
    [ "${weave_lock_owner:-}" = "$$" ] && rm -rf "$weave_render_lock_dir" 2>/dev/null' EXIT
}

weave_render_state=""
weave_render_lock_dir=""
weave_lock_owner=""
if [[ -n "$transcript_path" && -f "$transcript_path" ]]; then
  weave_render_state="$(weave_transcript_state_file "$transcript_path" 2>/dev/null)" || weave_render_state=""
fi
weave_render_lock_status=0
[ -z "$weave_render_state" ] || weave_render_lock "$weave_render_state" || weave_render_lock_status=$?
if [ "$weave_render_lock_status" -eq 1 ]; then
  cat "$weave_render_state.line" 2>/dev/null
  exit 0
fi
# Clear files left by cancelled renders; only the lock holder writes them.
[ "$weave_render_lock_status" -ne 0 ] || [ -z "$weave_render_state" ] \
  || rm -f "$weave_render_state".head.* "$weave_render_state".scan.next.* "$weave_render_state".line.[0-9]* 2>/dev/null
# Without a writable cache, scan the whole transcript in a scratch directory.
weave_scratch=""
if [[ -n "$transcript_path" && -f "$transcript_path" ]] && { [ -z "$weave_render_state" ] || [ "$weave_render_lock_status" -ne 0 ]; }; then
  weave_scratch="$(mktemp -d 2>/dev/null)" || weave_scratch=""
  [ -z "$weave_scratch" ] || trap 'rm -rf "$weave_scratch" 2>/dev/null' EXIT
  weave_render_state="${weave_scratch:+$weave_scratch/transcript}"
fi

if [ -n "$weave_render_state" ]; then
  weave_scan_transcript "$transcript_path" "$weave_render_state"
  [ -z "$weave_scratch" ] || { rm -rf "$weave_scratch"; weave_render_state=""; }
  if [[ "$transcript_model" == "<synthetic>" ]]; then
    # CC stamps message.model = "<synthetic>" on assistant turns it generated
    # locally (errored requests, cancellations, tool-only stubs) instead of a
    # real model id. Show that as "failure" rather than leaking the internal
    # sentinel into the statusline.
    transcript_model="failure"
  else
    transcript_model="$(normalize_model "$transcript_model")"
  fi
  if [[ "$force_state" == APPLIED\ * ]]; then
    has_pin_record="true"
    last_pin_model="${force_state#APPLIED }"
  fi
fi

# ---------- refresh when a model isn't in the pricing table ----------
#
# A model missing from this copy's price table cannot be compared. Refresh
# off-schedule instead of waiting up to a week for the periodic check.
#
# Keyed on its own stamp per unpriced id: a model we never price (self-hosted,
# unrecognized) then costs one download per interval, not one per turn, and
# can't starve the periodic check.
weave_refresh_on_price_miss() {
  local candidates="" m
  for m in "$@"; do
    case "$m" in
      "" | "?" | failure | weave-router | "<synthetic>") continue ;;
    esac
    candidates="${candidates}${m}"$'\n'
  done
  [ -n "$candidates" ] || return 0

  # A malformed $prices emits nothing here, which fails closed (no refresh)
  # rather than re-downloading every turn.
  local missing
  missing="$(printf '%s' "$candidates" \
    | jq -rR --argjson p "$prices" \
        'select($p.input[.] == null or $p.output[.] == null)' 2>/dev/null \
    | head -n 1)" || return 0
  [ -n "$missing" ] || return 0

  local model_slug
  model_slug="$(printf '%s' "$missing" | tr -c 'A-Za-z0-9._-' '_')"
  weave_self_refresh ".miss.${model_slug}" 1
}
weave_refresh_on_price_miss "$requested_norm" "$transcript_model" 2>/dev/null || true

router_context_fallback() {
  [ -z "$context_clause" ] || return 0
  [ "${WEAVE_STATUSLINE_CONTEXT:-1}" != "0" ] || return 0
  local session helper_dir scope cache root now snapshot
  session="$(jq -r '.session_id // empty' <<<"$input")"
  case "$session" in ''|*[!A-Za-z0-9._-]*) return 0 ;; esac
  [ "${#session}" -le 128 ] || return 0
  helper_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
  scope="$(printf '%s' "$helper_dir" | cksum | awk '{print $1}')"
  root="${XDG_CACHE_HOME:-$HOME/.cache}/weave-router/claude-context"
  cache="$root/$scope-$session.json"
  mkdir -p "$root" 2>/dev/null || return 0
  chmod 700 "$root"
  local generation active_file
  active_file="$cache.active"
  now="$(date +%s)"
  if [ -f "$cache" ] && [ "$(wc -c <"$cache")" -le 8192 ]; then
    snapshot="$(jq -ce --arg session "$session" --argjson now "$now" '

    def tokens: type == "number" and floor == . and . > 0 and . <= 2147483647;
    def epoch: sub("\\.[0-9]+Z$"; "Z") | fromdateiso8601;
    .context_snapshot as $s |
    select(.session_id == $session and $s.version == 1 and $s.estimate_kind == "approximate") |
    select(($s.estimate_tokens | tokens) and ($s.context_window | tokens) and ($s.output_reserve_tokens | tokens)) |
    select(($s.served_model | type) == "string" and ($s.served_model | test("^[A-Za-z0-9._:/-]{1,128}$"))) |
    select(($s.request_id | type) == "string" and ($s.request_id | length) > 0 and ($s.request_id | length) <= 128) |
    ($s.recorded_at | epoch) as $recorded | ($s.requested_at | epoch) as $requested |
    select($requested > 0 and $requested <= $recorded and $recorded <= $now and $now - $recorded <= 300) |
    $s
    ' "$cache" 2>/dev/null)" || snapshot=""
    if [ -n "$snapshot" ]; then
      local served requested
      served="$(normalize_model "$(jq -r '.served_model' <<<"$snapshot")")"
      requested="$(normalize_model "$(jq -r '.requested_model // empty' <<<"$snapshot")")"
      if [ "$served" = "$transcript_model" ] && [ "$requested" = "$requested_norm" ]; then
        context_clause="$(awk -v e="$(jq -r '.estimate_tokens' <<<"$snapshot")" -v w="$(jq -r '.context_window' <<<"$snapshot")" 'BEGIN {
          printf " · last Router ctx est. ~%s/%s", (e < 1000 ? e : sprintf("%.0fk", e/1000)), (w < 1000 ? w : sprintf("%.0fk", w/1000))
        }')"
      fi
    fi
  fi
  command -v curl >/dev/null 2>&1 || return 0
  mkdir -p "$root" 2>/dev/null || return 0
  chmod 700 "$root"
  (
    exec </dev/null
    # Serialize refreshes; a timeout cannot delay the status-line process.
    if ! mkdir "$cache.lock" 2>/dev/null; then
      lock_mtime="$(stat -c %Y "$cache.lock" 2>/dev/null || stat -f %m "$cache.lock" 2>/dev/null)" || lock_mtime=0
      [ $(( $(date +%s) - lock_mtime )) -gt 30 ] || exit 0
      dead="$cache.lock.dead.$$"
      mv "$cache.lock" "$dead" 2>/dev/null || exit 0
      rm -rf "$dead"
      mkdir "$cache.lock" 2>/dev/null || exit 0
    fi
    trap 'rmdir "$cache.lock" 2>/dev/null' EXIT
    generation="$(mktemp "$root/.generation.XXXXXX")" || exit 0
    printf '%s' "$generation" >"$generation"
    chmod 600 "$generation"
    mv "$generation" "$active_file"
    settings_base="$HOME"
    case "$helper_dir" in */.claude) settings_base="${helper_dir%/.claude}" ;; esac
    settings="$settings_base/.claude/settings.json"
    local_settings="$settings_base/.claude/settings.local.json"
    base=""
    key=""
    for settings_file in "$settings" "$local_settings"; do
      [ -f "$settings_file" ] || continue
      if jq -e '.env | has("ANTHROPIC_BASE_URL")' "$settings_file" >/dev/null 2>&1; then
        base="$(jq -r '.env.ANTHROPIC_BASE_URL // empty' "$settings_file" 2>/dev/null)"
      fi
      if jq -e '.env | has("ANTHROPIC_CUSTOM_HEADERS")' "$settings_file" >/dev/null 2>&1; then
        key="$(jq -r '.env.ANTHROPIC_CUSTOM_HEADERS // "" | split("\n")[] | select(startswith("X-Weave-Router-Key:")) | sub("^X-Weave-Router-Key:[[:space:]]*"; "")' "$settings_file" 2>/dev/null | head -n1)"
      fi
    done
    base="${WEAVE_ROUTER_BASE_URL:-${ANTHROPIC_BASE_URL:-$base}}"
    key="${WEAVE_ROUTER_KEY:-$key}"
    [ -n "$base" ] && [ -n "$key" ] || exit 0
    url="${base%/}"
    case "$url" in file://*) ;; *) url="${url%/v1}/v1/sessions/$session/cost" ;; esac
    tmp="$(mktemp "$root/.snapshot.XXXXXX")" || exit 0
    header_file="$(mktemp "$root/.headers.XXXXXX")" || { rm -f "$tmp"; exit 0; }
    chmod 600 "$tmp"
    chmod 600 "$header_file"
    printf 'header = "X-Weave-Router-Key: %s"\n' "$key" >"$header_file"
    if curl -fsS --max-time 5 --max-filesize 8192 -K "$header_file" "$url" -o "$tmp" 2>/dev/null \
       && [ "$(wc -c <"$tmp")" -le 8192 ] \
       && [ "$(jq -r '.session_id // empty' "$tmp" 2>/dev/null)" = "$session" ]; then
      # Request observation order is independent of fetch completion order.
      # Fraction padding preserves RFC3339Nano order within the same second.
      previous="$cache"
      [ -f "$previous" ] || previous=/dev/null
      if [ "$(cat "$active_file" 2>/dev/null)" = "$generation" ] && jq -e -s '
        def timestamp_parts: split(".") as $p |
          [($p[0] | sub("Z$"; "")), ((($p[1] // "") | sub("Z$"; "")) + "000000000")[0:9]];
        def observation: [.context_snapshot.requested_at | timestamp_parts] + [.context_snapshot.recorded_at | timestamp_parts];
        (.[0] | observation) as $fresh |
        if length == 1 or .[1].context_snapshot == null then true else $fresh > (.[1] | observation) or ($fresh == (.[1] | observation) and .[0].context_snapshot.request_id == .[1].context_snapshot.request_id) end
        ' "$tmp" "$previous" 2>/dev/null; then
        mv "$tmp" "$cache"
      fi
    fi
    rm -f "$tmp" "$header_file"
  ) >/dev/null 2>&1 &
  disown 2>/dev/null || true
}
router_context_fallback 2>/dev/null || true

# Brand color (#FF6C47) on terminals that grok 24-bit truecolor — that's
# every modern one (iTerm2, Apple Terminal, vscode, ghostty, alacritty,
# wezterm, kitty). Falls back gracefully on any escape-stripping terminal.
brand=$'\033[38;2;255;108;71mWEAVE ROUTER\033[0m'


# "you picked" is Claude Code's selection; "served" is the latest response
# model in the transcript. The cost clause is the whole session priced at the
# served models versus the pick, so an upgrade reads as "more", not a negative
# saving.
short_model() { printf '%s' "${1#claude-}"; }
picked=""
# Weave Auto is a routing choice, not a model, so only the served model is shown.
if [[ -n "$selected_display" && "$selected_display" != "?" && "$requested_norm" != "weave-auto" ]]; then
  picked="$(short_model "$requested_norm")"
fi
status_text=""
if [[ "$transcript_model" == "failure" ]]; then
  status_text=" · last response failed"
elif [[ "$transcript_model" == "weave-router" ]]; then
  status_text=" · control acknowledgement"
elif [[ -n "$transcript_model" ]]; then
  if [[ -n "$picked" && "$transcript_model" != "$requested_norm" ]]; then
    status_text=" · you picked $picked → served $(short_model "$transcript_model")"
  else
    status_text=" · served $(short_model "$transcript_model")"
  fi
elif [[ -n "$picked" ]]; then
  status_text=" · you picked $picked"
fi
if [[ -n "$session_cost_difference" && "$session_cost_difference" != "unknown" && "$transcript_model" != "failure" && "$transcript_model" != "weave-router" ]]; then
  status_text="$status_text$(awk -v v="$session_cost_difference" -v pick="$picked" 'BEGIN{
    v = v + 0
    if (v >= 0.005)       printf " · saved ~$%.2f this session", v
    else if (v > 0)       printf " · saved <$0.01 this session"
    else if (v == 0)      printf " · no savings yet this session"
    else if (v > -0.005)  printf " · cost <$0.01 more than %s this session", pick
    else                  printf " · cost ~$%.2f more than %s this session (upgraded hard turns)", -v, pick
  }')"
fi
if [[ "$has_pin_record" == "true" ]]; then
  status_text="$status_text · last pin: $last_pin_model"
fi

# Point the reconnect command at this install: a bare login reads the
# user-scope config, which a project or --dir install doesn't use.
weave_login_scope=""
if [ -n "${weave_disconnected_plans:-}" ]; then
  weave_sl_dir="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd)"
  case "$weave_sl_dir" in
    */.claude)
      weave_login_scope=" --dir $(printf '%q' "${weave_sl_dir%/.claude}")"
      if grep -q 'X-Weave-Router-Key' "$weave_sl_dir/settings.local.json" 2>/dev/null; then
        weave_login_scope=" --scope project$weave_login_scope"
      fi
      ;;
  esac
fi
for weave_plan in ${weave_disconnected_plans:-}; do
  case "$weave_plan" in
    claude) status_text="$status_text · Claude plan needs login: npx @weave-os/router login claude$weave_login_scope" ;;
    codex) status_text="$status_text · Codex plan needs login: npx @weave-os/router login codex$weave_login_scope" ;;
  esac
done

# /router-status reads this back through the prompt hook, so it can answer
# without a model turn.
weave_cache_status_line() {
  local session root
  session="$(jq -r '.session_id // empty' <<<"$input")"
  case "$session" in ''|*[!A-Za-z0-9._-]*) return 0 ;; esac
  [ "${#session}" -le 128 ] || return 0
  [ -n "$transcript_model" ] || return 0
  root="${XDG_CACHE_HOME:-$HOME/.cache}/weave-router/claude-status"
  mkdir -p "$root" && chmod 700 "$root" || return 0
  printf '%s\n' "${status_text# · }" >"$root/$session.line.$$" \
    && mv -f "$root/$session.line.$$" "$root/$session.line"
}
weave_cache_status_line 2>/dev/null || true

rendered_line="$brand$(weave_channel_clause 2>/dev/null)$status_text$context_clause"
printf '%s' "$rendered_line"
if [ -n "$weave_render_state" ]; then
  printf '%s' "$rendered_line" >"$weave_render_state.line.$$" 2>/dev/null \
    && mv -f "$weave_render_state.line.$$" "$weave_render_state.line" 2>/dev/null
fi
STATUSLINE_EOF
chmod +x "$statusline_file"
printf '%s\n' "$CLAUDE_STATUSLINE_MARKER" >"$statusline_ownership_file"
chmod 600 "$statusline_ownership_file"
ok "Statusline installed at $statusline_file"
fi

# ---------- patch settings.json ----------

# Build the merge patch. Claude Code keeps its own Anthropic auth in
# Authorization/x-api-key; the router key rides in ANTHROPIC_CUSTOM_HEADERS.
# Project scope (no --dir) writes the key to settings.local.json (gitignored)
# so teammates can share settings.json. --dir and user scope inline the key
# directly into settings.json since there's no team to coordinate with.
tmp_patch="$(mktemp)"
# Compose with the spinner cleanup trap installed above — replacing it would
# leave the cursor hidden if Ctrl-C lands during settings.json patching.
trap '_spin_cleanup; rm -f "$tmp_patch"' EXIT INT TERM HUP

# write_claude_settings merges the router config into settings.json (and, in
# project scope, the key header into settings.local.json) for the key in $1.
# Factored out so the /validate fallback can rewrite both files with a
# replacement key without re-running the whole install.
write_claude_settings() {
  local block_key="$1" saved_beta_endpoint=""
  # Read the self-hosted beta endpoint while settings.json still holds the key
  # weave-beta.json was written for: a replacement key rewrites those headers
  # below, and the old file would then no longer match.
  [ "$mode" != "update" ] || saved_beta_endpoint="$(saved_beta_override)"
  prepare_claude_context_window
  # Before passthrough every model was routed, so a model saved back then was
  # never a pin. Move those installs (and new ones) to Weave Auto once; later
  # updates keep whatever the user picks.
  # --context-window pins its own [1m] model, so it is never overridden.
  local weave_auto_rollout="true"
  if [ -n "$context_window" ] || [ -f "$settings_dir/.weave-context-window.json" ] \
    || claude_passthrough_installed "$context_settings_file" "$settings_file"; then
    weave_auto_rollout="false"
  fi

  # Claude Code splits ANTHROPIC_CUSTOM_HEADERS on newlines, so multiple headers
  # ride in the same env var separated by \n. Append identity headers alongside
  # the router key so a single var carries them all. When email/name are empty
  # we keep the bare router-key form so a re-install for a user who opted out
  # cleanly removes the old line.
  local custom_headers="$router_key_header: $block_key"
  if [ -n "$user_email" ]; then
    custom_headers="$custom_headers"$'\n'"X-Weave-User-Email: $user_email"
  fi
  if [ -n "$user_name" ]; then
    custom_headers="$custom_headers"$'\n'"X-Weave-User-Name: $user_name"
  fi
  custom_headers="$custom_headers"$'\n'"X-App: claude-code"$'\n'"X-Weave-Model-Passthrough: 1"

  # Setting ANTHROPIC_BASE_URL makes Claude Code treat us as non-first-party.
  # Force tool-search deferral to match first-party Claude Code; "auto" can inline
  # every tool schema when the custom endpoint advertises a 200K context window.
  # The router forwards auto mode's server-side review, so drop the
  # CLAUDE_CODE_AUTO_MODE_SERVER=0 opt-out that earlier installs wrote. Only a
  # file that already carries a router key had one; a "0" anywhere else is the
  # user's own.
  local prompt_hook_scope=""
  if [ -n "$install_dir" ]; then
    prompt_hook_scope=" --dir $(printf '%q' "$install_dir")"
  elif [ "$scope" = "project" ]; then
    prompt_hook_scope=" --scope project"
  fi
  if [ "$scope" = "project" ] && [ -z "$install_dir" ]; then
    jq -n --arg attribution "$attribution" --arg url "$base_url" --arg sl "$statusline_path_for_settings" --arg prompt_hook_scope "$prompt_hook_scope" --arg statusline_install "$statusline_install" '{
      env: { ANTHROPIC_BASE_URL: $url, ENABLE_TOOL_SEARCH: "true" }
    } + (if $attribution == "true" then {attribution: {
        commit: "Co-Authored-By: Weave Router <router@weaveos.com>",
        pr: "🤖 Generated with [Weave Router](https://router.weaveos.com)"
      }} else {} end) + (if $statusline_install == "true" then {statusLine: { type: "command", command: $sl },
        hooks: {UserPromptSubmit: [{hooks: [{type: "command", command: ("[ ! -x \"" + $sl + "\" ] || \"" + $sl + "\" --prompt-hook" + $prompt_hook_scope), timeout: 60}]}]}} else {} end)' >"$tmp_patch"
  else
    jq -n --arg attribution "$attribution" --arg url "$base_url" --arg header "$custom_headers" --arg sl "$statusline_path_for_settings" --arg prompt_hook_scope "$prompt_hook_scope" --arg statusline_install "$statusline_install" '{
      env: { ANTHROPIC_BASE_URL: $url, ANTHROPIC_CUSTOM_HEADERS: $header, ENABLE_TOOL_SEARCH: "true" }
    } + (if $attribution == "true" then {attribution: {
        commit: "Co-Authored-By: Weave Router <router@weaveos.com>",
        pr: "🤖 Generated with [Weave Router](https://router.weaveos.com)"
      }} else {} end) + (if $statusline_install == "true" then {statusLine: { type: "command", command: $sl },
        hooks: {UserPromptSubmit: [{hooks: [{type: "command", command: ("[ ! -x \"" + $sl + "\" ] || \"" + $sl + "\" --prompt-hook" + $prompt_hook_scope), timeout: 60}]}]}} else {} end)' >"$tmp_patch"
  fi

  # Merge with existing settings. Deep-merge env and replace statusLine only
  # when this install owns the statusline slot; otherwise the patch omits it so
  # the user's existing statusline survives unchanged.
  # We strip router-owned auth from the existing settings BEFORE merging —
  # otherwise switching auth mode (key→dev-mode) would leave stale credentials
  # behind. ANTHROPIC_AUTH_TOKEN/apiKeyHelper are also removed to migrate older
  # installs that used them for router auth.
  local merged
  if [ -f "$settings_file" ]; then
    merged="$(jq -s '.[0] as $a | .[1] as $b
      | $a
      | .env = (($a.env // {} | del(.ANTHROPIC_AUTH_TOKEN, .ANTHROPIC_CUSTOM_HEADERS) | (if .CLAUDE_CODE_AUTO_MODE_SERVER == "0" and ($a.env.ANTHROPIC_CUSTOM_HEADERS // "" | tostring | test("(^|\n)X-Weave-Router-Key:")) then del(.CLAUDE_CODE_AUTO_MODE_SERVER) else . end)) + ($b.env // {}))
      | (if (.env | length) == 0 then del(.env) else . end)
      | del(.apiKeyHelper)
      | (if $b.statusLine then .statusLine = $b.statusLine else . end)
      | (if $b.hooks then .hooks = ((.hooks // {})
          | .UserPromptSubmit = (((.UserPromptSubmit // [])
              | map(if (.hooks | type) == "array" then .hooks |= map(select((.command // "" | tostring | test("cc-statusline\\.sh\"? --prompt-hook( |$)")) | not)) else . end) | map(select((.hooks | type) != "array" or (.hooks | length) > 0)))
            + $b.hooks.UserPromptSubmit))
         else . end)
      | (($a.attribution.commit // "") | startswith("Co-Authored-By: Weave Router")) as $ours
      | (($a.env // {} | has("ANTHROPIC_BASE_URL")) and $a.attribution == null) as $opted_out
      | (if $b.attribution and ($ours or ($a.attribution == null and ($opted_out | not)))
           then .attribution = $b.attribution
         elif ($b.attribution | not) and $ours then
           .attribution |= (del(.commit)
             | if (.pr == "🤖 Generated with [Weave Router](https://router.weaveos.com)" or .pr == "🤖 Generated with [Weave Router](https://router.workweave.ai)") then del(.pr) else . end)
           | (if (.attribution | length) == 0 then del(.attribution) else . end)
         else . end)
    ' "$settings_file" "$tmp_patch")"
    printf '%s\n' "$merged" >"$settings_file"
  else
    cp "$tmp_patch" "$settings_file"
  fi
  ok "Settings written to $settings_file"
  if [ "$quiet" != "true" ] && jq -e '(.attribution.commit // "") | startswith("Co-Authored-By: Weave Router")' "$settings_file" >/dev/null 2>&1; then
    info "Claude Code will credit Weave Router in commits (Co-Authored-By) and PR descriptions. To turn this off, re-run with --no-attribution."
  fi

  if [ "$scope" = "project" ] && [ -z "$install_dir" ]; then
    jq -n --arg header "$custom_headers" --arg router_url "$base_url" '{
      env: { ANTHROPIC_CUSTOM_HEADERS: $header, WEAVE_ROUTER_BASE_URL: $router_url }
    }' >"$tmp_patch"
    if [ -f "$local_settings_file" ]; then
      # Also strip ANTHROPIC_BASE_URL: `off` in project scope points this file
      # straight at Anthropic (the committed settings.json carries the router
      # URL instead). Leaving that override in place would have every request
      # keep bypassing the router even though this install/update just wrote
      # a fresh key and reports success.
      merged="$(jq -s '.[0] as $a | .[1] as $b
        | $a
        | .env = (($a.env // {} | del(.ANTHROPIC_AUTH_TOKEN, .ANTHROPIC_CUSTOM_HEADERS, .ANTHROPIC_BASE_URL) | (if .CLAUDE_CODE_AUTO_MODE_SERVER == "0" and ($a.env.ANTHROPIC_CUSTOM_HEADERS // "" | tostring | test("(^|\n)X-Weave-Router-Key:")) then del(.CLAUDE_CODE_AUTO_MODE_SERVER) else . end)) + ($b.env // {}))
        | (if (.env | length) == 0 then del(.env) else . end)
        | del(.apiKeyHelper)
      ' "$local_settings_file" "$tmp_patch")"
      printf '%s\n' "$merged" >"$local_settings_file"
    else
      cp "$tmp_patch" "$local_settings_file"
    fi
    chmod 600 "$local_settings_file"
    ok "Router key header written to $local_settings_file"
  fi
  local weave_auto_default="false"
  if [ "$weave_auto_rollout" = "true" ]; then
    weave_auto_default="force"
  elif claude_model_unset "$context_settings_file" "$settings_file" "$HOME/.claude/settings.json"; then
    weave_auto_default="true"
  fi
  apply_claude_weave_auto "$context_settings_file" "$weave_auto_default"
  if [ "$weave_auto_default" != "false" ]; then
    warn_claude_model_overrides "$context_settings_file"
  fi
  hide_claude_weave_auto_for_experiment "$context_settings_file" "$block_key"
  context_window_action="install"
  if [ "$mode" = "update" ] && [ ! -f "$settings_dir/.weave-parked.json" ]; then
    context_window_action="update"
  fi
  apply_claude_context_window "$context_window_action" "$context_settings_file"
  write_claude_beta_settings "$custom_headers" "$saved_beta_endpoint"
}

# write_claude_settings rewrites the full router config live, so a parked
# sidecar left over from `off` is redundant afterward: the router is back on
# and the key/base URL it preserved are in the settings files. Leave it in
# place and `status` would keep reporting off, and `off` would no-op against
# live router config the user can no longer toggle. Removed AFTER the write
# succeeds (not before) — deleting it first would lose the only on-disk copy
# of the key if the write itself failed midway under `set -e`.
write_claude_settings "$api_key"

if [ "$target" = "claude" ] && [ -f "$settings_dir/.weave-parked.json" ]; then
  rm -f "$settings_dir/.weave-parked.json"
fi
# A fresh install points settings.json at the endpoint it was given, so a
# leftover `beta on` sidecar no longer describes it. `update` keeps the
# sidecar only while settings.json is still on this install's beta endpoint,
# or on the one that `beta on` recorded.
beta_switch_current="$(json_get "$settings_file" '.env.ANTHROPIC_BASE_URL')"
if [ -f "$settings_dir/$WEAVE_BETA_SWITCH_NAME" ] && { [ "$mode" = "install" ] \
    || { [ "$beta_switch_current" != "$(json_get "$settings_dir/$WEAVE_BETA_SETTINGS_NAME" '.env.ANTHROPIC_BASE_URL')" ] \
         && [ "$beta_switch_current" != "$(json_get "$settings_dir/$WEAVE_BETA_SWITCH_NAME" '.beta_base_url')" ]; }; }; then
  [ -L "$settings_dir/$WEAVE_BETA_SWITCH_NAME" ] || restore_beta_statusline_override "$settings_dir/$WEAVE_BETA_SWITCH_NAME"
  rm -f "$settings_dir/$WEAVE_BETA_SWITCH_NAME"
fi

# Slash command wrappers — see install_slash_commands() below for the why.
remove_retired_commands "$settings_dir/commands"
install_slash_commands "$settings_dir/commands"
install_build_skill "$settings_dir/skills" "$settings_dir/agents"

# ---------- gitignore for project scope ----------

if [ "$scope" = "project" ] && [ -z "$install_dir" ] && [ -n "${git_root:-}" ]; then
  gitignore="$git_root/.gitignore"
  # Same symlink containment as the .claude/ paths above: a hostile repo could
  # commit .gitignore as a symlink so the >> below writes outside the repo.
  refuse_if_symlink "$gitignore"
  # Keep the router statusline script (when installed) and per-teammate local
  # settings out of git. The local settings carry the router key header; each
  # teammate gets their own.
  for entry in \
    ".claude/settings.local.json" \
    ".claude/.credentials.json" \
    ".claude/.weave-auto-hidden-*" \
    ".claude/cc-statusline.sh" \
    ".claude/cc-statusline.sh.weave-router"
  do
    [[ "$entry" == .claude/cc-statusline.sh* ]] && [ "$statusline_install" != "true" ] && continue
    if [ ! -f "$gitignore" ] || ! grep -qxF "$entry" "$gitignore"; then
      append_gitignore_entry "$gitignore" "$entry"
    fi
  done
  ok "Updated $gitignore (ignored credentials + local helpers)"
fi

# ---------- post-install verification ----------

verify_install

# ---------- done ----------

announce_done "Claude Code"
finish_install

