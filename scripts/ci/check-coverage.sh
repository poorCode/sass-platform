#!/usr/bin/env bash
# Coverage gate for critical packages (docs/operations/testing-strategy.md §5.1).
#
# Usage (from backend/):
#   go test -race -coverprofile=coverage.out ./...
#   ../scripts/ci/check-coverage.sh coverage.out [pkg ...]
#
# Each listed package (module-relative import path, e.g. internal/redact) must
# have >= 80% statement coverage or the script exits non-zero. With no package
# arguments the critical package list is read from
# scripts/ci/coverage-packages.txt (next to this script) — the single source
# of truth shared by .github/workflows/backend.yml and `make coverage-gate`;
# a package in the list missing from the profile fails the gate.
set -euo pipefail

profile="${1:-coverage.out}"
shift || true

if [[ "$#" -eq 0 ]]; then
  list_file="$(cd "$(dirname "$0")" && pwd)/coverage-packages.txt"
  if [[ ! -f "$list_file" ]]; then
    echo "coverage package list not found: $list_file" >&2
    exit 1
  fi
  # One package per line; ignore blank lines and # comments. (A while-read
  # loop instead of mapfile: macOS ships bash 3.2.)
  while IFS= read -r pkg || [[ -n "$pkg" ]]; do
    pkg="${pkg%%#*}"
    pkg="$(printf '%s' "$pkg" | tr -d '[:space:]')"
    [[ -z "$pkg" ]] && continue
    set -- "$@" "$pkg"
  done < "$list_file"
fi

if [[ ! -f "$profile" ]]; then
  echo "coverage profile not found: $profile" >&2
  exit 1
fi

module="$(go list -m)"
threshold="${COVERAGE_THRESHOLD:-80}"

failed=0
for pkg in "$@"; do
  prefix="${module}/${pkg}/"
  # Match only files directly in the package: subpackage files (e.g.
  # internal/errorcatalog/cataloggen/...) are not part of its coverage.
  pct="$(awk -v prefix="$prefix" '
    index($0, prefix) == 1 {
      rest = substr($0, length(prefix) + 1)
      slash = index(rest, "/")
      colon = index(rest, ":")
      if (slash != 0 && (colon == 0 || slash < colon)) next
      # file:start.col,end.col numStmt count
      split($0, parts, " ")
      stmts = parts[2] + 0
      count = parts[3] + 0
      total += stmts
      if (count > 0) covered += stmts
    }
    END {
      if (total == 0) { print "0.0"; exit }
      printf "%.1f", covered * 100 / total
    }
  ' "$profile")"
  status="ok"
  if awk -v pct="$pct" -v t="$threshold" 'BEGIN { exit !(pct < t) }'; then
    status="FAIL"
    failed=1
  fi
  printf '%-48s %6s%%  (need >= %s%%)  %s\n' "$pkg" "$pct" "$threshold" "$status"
done

exit "$failed"
