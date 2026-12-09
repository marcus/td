#!/usr/bin/env bash
# Fast deterministic checks for recurring td invariants.
# Keep this loose and grounded in real failures in this codebase; loosen or
# drop any rule that breeds ceremony instead of preventing bugs.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"

failed=0
report() {
  echo "$1: $2" >&2
  failed=1
}

# 1. Local .todos/issues.db must stay on journal_mode=TRUNCATE, never WAL.
#    modernc's WAL shared memory corrupts issues.db under Sidecar + bursty CLI
#    processes (see AGENTS.md).
if ! grep -Fq 'PRAGMA journal_mode=TRUNCATE' internal/db/conn.go; then
  report "internal/db/conn.go:1" 'Local issues.db must set PRAGMA journal_mode=TRUNCATE (never WAL): modernc WAL shared memory corrupts issues.db when Sidecar runs alongside bursty td CLI calls.'
fi

while IFS= read -r file; do
  while IFS= read -r hit; do
    line_no="${hit%%:*}"
    text="${hit#*:}"
    # Skip Go single-line comments so explanatory comments stay allowed.
    case "$text" in
      *[[:space:]]//*|//*) continue ;;
    esac
    report "$file:$line_no" 'Do not switch local issues.db to journal_mode=WAL: modernc WAL shared memory corrupts issues.db under Sidecar + CLI concurrency. Keep PRAGMA journal_mode=TRUNCATE in internal/db/conn.go.'
  done < <(grep -nEi 'journal_mode[[:space:]]*=[[:space:]]*wal\b' "$file" || true)
done < <(find internal/db cmd pkg -type f -name '*.go' ! -name '*_test.go' | sort)

# 2. Issue mutations must go through logged DB helpers so action_log and sync
#    peers converge (prevents td-b12805-style silent divergence).
while IFS= read -r file; do
  case "$file" in
    internal/db/issues_logged.go|\
    internal/db/issues.go|\
    internal/db/claims.go|\
    internal/db/schema.go|\
    internal/db/*migration*.go)
      continue
      ;;
  esac
  while IFS= read -r hit; do
    line_no="${hit%%:*}"
    text="${hit#*:}"
    case "$text" in
      *[[:space:]]//*|//*) continue ;;
    esac
    report "$file:$line_no" 'Do not write bare UPDATE/DELETE against issues here: sync derives events only from action_log. Use UpdateIssueLogged / updateIssueAndLogFromPreviousStore in internal/db/issues_logged.go and verify with TestActionLogReconstructsEveryIssue.'
  done < <(grep -nEi '\b(UPDATE[[:space:]]+issues|DELETE[[:space:]]+FROM[[:space:]]+issues)\b' "$file" || true)
done < <(find internal/db cmd pkg -type f -name '*.go' ! -name '*_test.go' | sort)

# 3. VCS callers should depend on internal/vcs rather than internal/git so Git,
#    colocated jj, standalone jj, and non-VCS directories work uniformly.
while IFS= read -r file; do
  case "$file" in
    internal/git/*) continue ;;
  esac
  while IFS= read -r hit; do
    line_no="${hit%%:*}"
    report "$file:$line_no" 'Import github.com/marcus/td/internal/vcs instead of internal/git so Git, jj (standalone and colocated), and plain directories all use the same provider seam.'
  done < <(grep -nF '"github.com/marcus/td/internal/git"' "$file" || true)
done < <(find cmd pkg internal -type f -name '*.go' ! -name '*_test.go' | sort)

if ((failed != 0)); then
  exit 1
fi

echo "lint-invariants: journal_mode=TRUNCATE, logged issue writes, and internal/vcs boundary passed"
