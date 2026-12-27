#!/usr/bin/env bash
# versions-issue.sh keeps one issue about the versions that scripts/update-versions.sh can
# raise, for the weekly workflow (.github/workflows/versions.yml). If the versions cannot be
# asked for, it fails, and leaves the issue as it is.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
keep=internal/pipeline/static/scripts/keep-issue.sh

status=0
found=$(scripts/update-versions.sh --check) || status=$?
case $status in
  0)
    "$keep" versions --close "Everything is at its latest version."
    exit 0
    ;;
  10) ;;
  *)
    echo "::error::the versions could not be asked for, so the issue was left as it is: see above"
    exit 1
    ;;
esac

printf '%s\n' "$found"
body=$(mktemp)
trap 'rm -f -- "$body"' EXIT
cat >"$body" <<END
Dependabot does not see these, which rdk pins:

$found

Read the release notes, and then, on a new branch:

\`\`\`sh
scripts/update-versions.sh
\`\`\`

It raises them, with their hashes, and says what to run after it. Put names after it to raise only those. Projects get the new versions with the next release of rdk.

The weekly run changes this issue when there are others, and closes it when nothing is behind.
END
"$keep" versions "Newer versions of what rdk pins" "$body"
