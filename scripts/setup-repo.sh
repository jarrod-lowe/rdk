#!/usr/bin/env bash
# setup-repo.sh [--allow-protection]: sets up rdk's own repository on GitHub, with the
# script that every rdk project gets. main changes only by a pull request whose CI passed,
# and a release's tag cannot be moved or deleted. Making a tag stays allowed, as
# release.yml does that.
#
# Run it with gh signed in as an administrator, in a clone. It shows what it will change
# and asks, and it is safe to run again.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
repository=$(GH_HOST=github.com gh repo view --json nameWithOwner --jq .nameWithOwner)
# "test" is the job in ci.yml.
exec bash internal/bootstrap/static/protect.sh "$repository" .github/workflows/ci.yml test --release-tags "$@"
