#!/usr/bin/env bash
set -euo pipefail

# Self-contained foreground sentinel for pr-merge-ready Step 6.
# Blocks in one shell process and exits only when a PR state transition occurs
# (head_changed, review_activity, check_failed, checks_settled) or on timeout (exit 2).

usage() {
  cat <<'EOF'
Usage: pr-wait-sentinel.sh <pr_number> --owner <owner> --repo <repo> --head-sha <sha> [options]

Options:
  --owner <owner>           Repository owner (required)
  --repo <repo>             Repository name (required)
  --head-sha <sha>          Expected PR head SHA (required)
  --interval-fast <secs>       Poll interval during first 2 min (default: 15)
  --interval-slow <secs>       Poll interval after 2 min (default: 30)
  --ci-every <cycles>          Run full CI/fix-plan check every N sentinel cycles (default: 5)
  --max-secs <secs>            Max wall-clock seconds before timeout exit 2 (default: 540)
  --expected-unresolved <n>    Expected unresolved thread count from last triage (Skip/bot-ledger);
                               if current unresolved exceeds this, emit review_activity immediately
  -h, --help                   Show this help
EOF
}

if [[ $# -eq 0 ]]; then
  usage >&2
  exit 1
fi

PR_NUMBER=""
OWNER=""
REPO=""
HEAD_SHA=""
INTERVAL_FAST=15
INTERVAL_SLOW=30
CI_EVERY=5
MAX_SECS=540
EXPECTED_UNRESOLVED=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help)
      usage
      exit 0
      ;;
    --owner)
      OWNER="${2:?missing value for --owner}"
      shift 2
      ;;
    --repo)
      REPO="${2:?missing value for --repo}"
      shift 2
      ;;
    --head-sha)
      HEAD_SHA="${2:?missing value for --head-sha}"
      shift 2
      ;;
    --interval-fast)
      INTERVAL_FAST="${2:?missing value for --interval-fast}"
      shift 2
      ;;
    --interval-slow)
      INTERVAL_SLOW="${2:?missing value for --interval-slow}"
      shift 2
      ;;
    --ci-every)
      CI_EVERY="${2:?missing value for --ci-every}"
      shift 2
      ;;
    --max-secs)
      MAX_SECS="${2:?missing value for --max-secs}"
      shift 2
      ;;
    --expected-unresolved)
      EXPECTED_UNRESOLVED="${2:?missing value for --expected-unresolved}"
      shift 2
      ;;
    -*)
      echo "Unknown option: $1" >&2
      usage >&2
      exit 1
      ;;
    *)
      if [[ -z "$PR_NUMBER" ]]; then
        PR_NUMBER="$1"
        shift
      else
        echo "Unexpected argument: $1" >&2
        usage >&2
        exit 1
      fi
      ;;
  esac
done

if [[ -z "$PR_NUMBER" || -z "$OWNER" || -z "$REPO" || -z "$HEAD_SHA" ]]; then
  echo "Error: <pr_number>, --owner, --repo, and --head-sha are required." >&2
  usage >&2
  exit 1
fi

for pair in \
  "pr_number:$PR_NUMBER" \
  "interval-fast:$INTERVAL_FAST" \
  "interval-slow:$INTERVAL_SLOW" \
  "ci-every:$CI_EVERY" \
  "max-secs:$MAX_SECS"; do
  name="${pair%%:*}"
  val="${pair#*:}"
  if ! [[ "$val" =~ ^[1-9][0-9]*$ ]]; then
    echo "Error: --$name must be a positive integer (got '$val')." >&2
    exit 1
  fi
done
if [[ -n "$EXPECTED_UNRESOLVED" ]] && ! [[ "$EXPECTED_UNRESOLVED" =~ ^[0-9]+$ ]]; then
  echo "Error: --expected-unresolved must be a non-negative integer (got '$EXPECTED_UNRESOLVED')." >&2
  exit 1
fi

lower_state() {
  case "$1" in
    MERGED) echo "merged" ;;
    CLOSED) echo "closed" ;;
    *) echo "$1" | tr '[:upper:]' '[:lower:]' ;;
  esac
}

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
FIX_PLAN_SCRIPT="$SCRIPT_DIR/pr-fix-plan.sh"

read -r -d '' SENTINEL_QUERY <<'EOF' || true
  query($owner: String!, $repo: String!, $pr: Int!) {
    repository(owner: $owner, name: $repo) {
      pullRequest(number: $pr) {
        state
        headRefOid
        reviewThreads(last: 100) {
          totalCount
          edges {
            node {
              isOutdated
              isResolved
              comments(last: 1) { edges { node { updatedAt } } }
            }
          }
        }
        reviews(last: 10, states: [COMMENTED, APPROVED, CHANGES_REQUESTED]) {
          edges { node { updatedAt } }
        }
        comments(last: 1) { edges { node { updatedAt } } }
      }
    }
  }
EOF

SENTINEL_JQ='
  .data.repository.pullRequest | {
    state: .state,
    sha: .headRefOid,
    thread_total: .reviewThreads.totalCount,
    unresolved: [.reviewThreads.edges[].node | select(.isResolved == false and .isOutdated == false)] | length,
    latest_thread_timestamp: (([.reviewThreads.edges[].node.comments.edges[].node.updatedAt] | sort | last) // ""),
    latest_review_timestamp: (([.reviews.edges[].node.updatedAt] | sort | last) // ""),
    latest_conversation_comment_timestamp: (([.comments.edges[].node.updatedAt] | sort | last) // "")
  }
'

run_sentinel() {
  gh api graphql \
    -f query="$SENTINEL_QUERY" \
    -f owner="$OWNER" \
    -f repo="$REPO" \
    -F pr="$PR_NUMBER" \
    --jq "$SENTINEL_JQ"
}

FIX_PLAN_POLLS=0

emit_event() {
  local event="$1"
  local sentinel_json="$2"
  local elapsed="$3"
  local checks_json="${4:-null}"
  jq -cn \
    --arg event "$event" \
    --argjson elapsed_secs "$elapsed" \
    --argjson fix_plan_polls "$FIX_PLAN_POLLS" \
    --argjson sentinel "$sentinel_json" \
    --argjson checks_summary "$checks_json" \
    '{event: $event, elapsed_secs: $elapsed_secs, fix_plan_polls: $fix_plan_polls, sentinel: $sentinel, checks_summary: $checks_summary}'
}

START_TS=$(date +%s)
BASELINE=$(run_sentinel)

BASE_STATE=$(jq -r '.state' <<<"$BASELINE")
BASE_SHA=$(jq -r '.sha' <<<"$BASELINE")
BASE_THREAD_TOTAL=$(jq -r '.thread_total' <<<"$BASELINE")
BASE_UNRESOLVED=$(jq -r '.unresolved' <<<"$BASELINE")
BASE_THREAD_TS=$(jq -r '.latest_thread_timestamp' <<<"$BASELINE")
BASE_REVIEW_TS=$(jq -r '.latest_review_timestamp' <<<"$BASELINE")
BASE_COMMENT_TS=$(jq -r '.latest_conversation_comment_timestamp' <<<"$BASELINE")

if [[ "$BASE_STATE" == "MERGED" || "$BASE_STATE" == "CLOSED" ]]; then
  emit_event "$(lower_state "$BASE_STATE")" "$BASELINE" 0
  exit 0
fi

if [[ "$BASE_SHA" != "$HEAD_SHA" ]]; then
  emit_event "head_changed" "$BASELINE" 0
  exit 0
fi

if [[ -n "$EXPECTED_UNRESOLVED" ]] && (( BASE_UNRESOLVED > EXPECTED_UNRESOLVED )); then
  emit_event "review_activity" "$BASELINE" 0
  exit 0
fi

DISPATCHED=0
CYCLES_SINCE_CI=0
CONSECUTIVE_ERRORS=0

while true; do
  NOW=$(date +%s)
  ELAPSED=$((NOW - START_TS))
  if (( ELAPSED >= MAX_SECS )); then
    emit_event "timeout" "$BASELINE" "$ELAPSED"
    exit 2
  fi

  if (( ELAPSED < 120 )); then
    SLEEP_SECS=$INTERVAL_FAST
  else
    SLEEP_SECS=$INTERVAL_SLOW
  fi
  REMAINING=$((MAX_SECS - ELAPSED))
  if (( SLEEP_SECS > REMAINING )); then
    SLEEP_SECS=$REMAINING
  fi
  sleep "$SLEEP_SECS"

  NOW=$(date +%s)
  ELAPSED=$((NOW - START_TS))

  if ! CURRENT=$(run_sentinel); then
    CONSECUTIVE_ERRORS=$((CONSECUTIVE_ERRORS + 1))
    if (( CONSECUTIVE_ERRORS >= 3 )); then
      echo "Error: sentinel GraphQL query failed 3 times consecutively." >&2
      exit 1
    fi
    continue
  fi
  CONSECUTIVE_ERRORS=0

  CUR_STATE=$(jq -r '.state' <<<"$CURRENT")
  CUR_SHA=$(jq -r '.sha' <<<"$CURRENT")
  CUR_THREAD_TOTAL=$(jq -r '.thread_total' <<<"$CURRENT")
  CUR_UNRESOLVED=$(jq -r '.unresolved' <<<"$CURRENT")
  CUR_THREAD_TS=$(jq -r '.latest_thread_timestamp' <<<"$CURRENT")
  CUR_REVIEW_TS=$(jq -r '.latest_review_timestamp' <<<"$CURRENT")
  CUR_COMMENT_TS=$(jq -r '.latest_conversation_comment_timestamp' <<<"$CURRENT")

  if [[ "$CUR_STATE" == "MERGED" || "$CUR_STATE" == "CLOSED" ]]; then
    emit_event "$(lower_state "$CUR_STATE")" "$CURRENT" "$ELAPSED"
    exit 0
  fi

  if [[ "$CUR_SHA" != "$HEAD_SHA" ]]; then
    emit_event "head_changed" "$CURRENT" "$ELAPSED"
    exit 0
  fi

  if (( CUR_THREAD_TOTAL > BASE_THREAD_TOTAL )) || \
     (( CUR_UNRESOLVED > BASE_UNRESOLVED )) || \
     [[ "$CUR_THREAD_TS" != "$BASE_THREAD_TS" ]] || \
     [[ "$CUR_REVIEW_TS" != "$BASE_REVIEW_TS" ]] || \
     [[ "$CUR_COMMENT_TS" != "$BASE_COMMENT_TS" ]]; then
    emit_event "review_activity" "$CURRENT" "$ELAPSED"
    exit 0
  fi

  if (( DISPATCHED == 0 )); then
    CHECK_RUN_COUNT=$(gh api "repos/$OWNER/$REPO/commits/$HEAD_SHA/check-runs" --jq '.total_count' 2>/dev/null || echo 0)
    if [[ "$CHECK_RUN_COUNT" =~ ^[0-9]+$ ]] && (( CHECK_RUN_COUNT > 0 )); then
      DISPATCHED=1
    else
      continue
    fi
  fi

  CYCLES_SINCE_CI=$((CYCLES_SINCE_CI + 1))
  if (( CYCLES_SINCE_CI >= CI_EVERY )); then
    CYCLES_SINCE_CI=0
    if FIX_JSON=$("$FIX_PLAN_SCRIPT" "$PR_NUMBER" --owner "$OWNER" --repo "$REPO" --max-comments 0 --json 2>/dev/null); then
      FIX_PLAN_POLLS=$((FIX_PLAN_POLLS + 1))
      PLAN_UNRESOLVED=$(jq -r '[.unresolved_comments // [] | .[] | select((.is_outdated // false) == false)] | length' <<<"$FIX_JSON")
      THRESHOLD="${EXPECTED_UNRESOLVED:-$BASE_UNRESOLVED}"
      if (( PLAN_UNRESOLVED > THRESHOLD )); then
        emit_event "review_activity" "$CURRENT" "$ELAPSED"
        exit 0
      fi
      FETCH_FAILED=$(jq -r '.checks_fetch_failed // false' <<<"$FIX_JSON")
      if [[ "$FETCH_FAILED" != "true" ]]; then
        CHECKS_SUMMARY=$(jq -c '.checks_summary // {}' <<<"$FIX_JSON")
        FAILED=$(jq -r '.checks_summary.failed // 0' <<<"$FIX_JSON")
        PENDING=$(jq -r '.checks_summary.pending // 0' <<<"$FIX_JSON")
        TOTAL=$(jq -r '.checks_summary.total // 0' <<<"$FIX_JSON")
        if (( FAILED > 0 )); then
          emit_event "check_failed" "$CURRENT" "$ELAPSED" "$CHECKS_SUMMARY"
          exit 0
        fi
        if (( TOTAL > 0 && PENDING == 0 )); then
          emit_event "checks_settled" "$CURRENT" "$ELAPSED" "$CHECKS_SUMMARY"
          exit 0
        fi
      fi
    fi
  fi
done
