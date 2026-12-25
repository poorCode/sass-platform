#!/usr/bin/env bash
# Coverage gate for critical packages (docs/operations/testing-strategy.md §5.1).
#
# Usage (from backend/):
#   go test -race -coverprofile=coverage.out ./...
#   ../scripts/ci/check-coverage.sh coverage.out [pkg ...]
#
# Each listed package (module-relative import path, e.g. internal/redact) must
# have >= 80% statement coverage or the script exits non-zero. With no package
# arguments the script only prints the overall coverage summary. The critical
# package list is grown per ticket (IMP-02 named migrations, internal/partition,
# internal/catalog and cmd/migrate; IMP-03 added the shared libraries listed in
# docs/implementation-plan.md §3 IMP-03; later tickets add their own).
set -euo pipefail

profile="${1:-coverage.out}"
shift || true

if [[ ! -f "$profile" ]]; then
  echo "coverage profile not found: $profile" >&2
  exit 1
fi

module="$(go list -m)"
threshold="${COVERAGE_THRESHOLD:-80}"

if [[ "$#" -eq 0 ]]; then
  echo "no critical packages configured yet; printing summary only"
  go tool cover -func="$profile" | tail -n 1
  exit 0
fi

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
