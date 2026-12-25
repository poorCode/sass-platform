#!/usr/bin/env bash
# Apply the `master` branch protection described in
# docs/operations/testing-strategy.md §5.3:
#   - required checks: `backend` and `web` (no path filters)
#   - latest commit must pass; strict mode optional (STRICT=1)
#   - linear history (squash/rebase only)
#   - force pushes and branch deletion forbidden
#
# Usage: scripts/ci/branch-protection.sh [owner/repo]
set -euo pipefail

repo="${1:-$(gh repo view --json nameWithOwner --jq .nameWithOwner)}"
case "${STRICT:-}" in
  1 | true | TRUE | yes | YES) strict=true ;;
  *) strict=false ;;
esac

gh api --method PUT "repos/${repo}/branches/master/protection" \
  --input - <<JSON
{
  "required_status_checks": {
    "strict": ${strict},
    "contexts": ["backend", "web"]
  },
  "enforce_admins": false,
  "required_pull_request_reviews": null,
  "restrictions": null,
  "required_linear_history": true,
  "allow_force_pushes": false,
  "allow_deletions": false
}
JSON

echo "branch protection applied to ${repo}@master (required checks: backend, web)"
