#!/usr/bin/env bash
# setup-repo.sh [--yes] [--allow-protection] [--allow-security]: sets up rdk's own
# repository on GitHub, with the scripts that every rdk project gets.
#
# protect.sh: main changes only by a pull request whose CI passed, and a release's tag
# cannot be moved or deleted. Making a tag stays allowed, as release.yml does that.
# security.sh: GitHub's security features. Only here, releases are immutable too:
# release.yml publishes a tag and its release in one call, with no files to add later.
#
# Run it with gh signed in as an administrator, in a clone. Each script shows what it will
# change and asks, and it is safe to run again. --yes answers both. If one fails, the other
# still runs. The exit code is 0 only if both succeed.
set -euo pipefail

protection=
security=
for arg in "$@"; do
  case $arg in
    --allow-protection) protection=$arg ;;
    --allow-security) security=$arg ;;
    --yes) protection=$arg security=$arg ;;
    *)
      echo "usage: setup-repo.sh [--yes] [--allow-protection] [--allow-security]" >&2
      exit 1
      ;;
  esac
done

cd "$(dirname "${BASH_SOURCE[0]}")/.."
repository=$(GH_HOST=github.com gh repo view --json nameWithOwner --jq .nameWithOwner)
failed=
# "test" is the job in ci.yml.
bash internal/bootstrap/static/protect.sh "$repository" .github/workflows/ci.yml test --release-tags ${protection:+"$protection"} ||
  failed="${failed:+$failed, }protecting main"
echo
bash internal/bootstrap/static/security.sh "$repository" --immutable-releases ${security:+"$security"} ||
  failed="${failed:+$failed, }the security features"
[ -z "$failed" ] || {
  echo "error: not done, for the reasons above: $failed" >&2
  exit 1
}
