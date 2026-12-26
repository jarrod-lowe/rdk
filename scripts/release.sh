#!/usr/bin/env bash
# release.sh: the steps of .github/workflows/release.yml. docs/releases/README.md says
# how to release.
#
#   release.sh check      says whether VERSION can be published from GITHUB_SHA
#   release.sh rehearse   does what `verify` does, with the commit instead of the version
#   release.sh publish    checks again, and publishes the tag and the release
#   release.sh verify     installs the published VERSION, and upgrades projects to it
#
# Only `publish` changes anything outside the runner.
set -euo pipefail

module=github.com/jarrod-lowe/rdk
version=${VERSION:?VERSION is not set}
commit=${GITHUB_SHA:?GITHUB_SHA is not set}
notes=docs/releases/$version.md
number='(0|[1-9][0-9]*)'
plain="v$number\\.$number\\.$number"

cd "$(dirname "${BASH_SOURCE[0]}")/.."
root=$PWD

die() {
  printf '::error::%s\n' "$*"
  exit 1
}

summary() { printf '%s\n' "$*" | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"; }

# remote_ref <ref> prints the commit that a branch or a tag is at on GitHub, or nothing.
# It asks git and not Go: Go's proxy remembers for a while that a version is not there.
remote_ref() {
  local line
  line=$(git ls-remote origin "$1") || return 1
  printf '%s' "${line%%[[:space:]]*}"
}

# previous_rdk is the version that the upgrade test upgrades from.
previous_rdk() { sed -nE 's/^const previousRdk = "([^"]*)"$/\1/p' upgrade_test.go; }

check() {
  local tags numbers highest newest previous main
  [[ $version =~ ^$plain$ ]] ||
    die "$(printf '%q' "$version") is not a version to release: give it as vX.Y.Z, such as v0.2.0"
  [[ $version =~ ^v[01]\. ]] ||
    die "$version cannot be released: from v2 on, Go needs the major version in the module's path, as in $module/v2, which has to be changed first"

  [ "${GITHUB_REF:-}" = refs/heads/main ] ||
    die "a release is made from main only, and this was started on ${GITHUB_REF:-no branch}: start it again, and choose main"
  main=$(remote_ref refs/heads/main) || die "cannot read main from GitHub: run the job again"
  # GitHub also refuses a token such as this one's a tag on a commit that changed a
  # workflow, unless the commit is still the end of a branch.
  [ "$main" = "$commit" ] ||
    die "main has moved from $commit, where this was started, to ${main:-nothing}: start it again, to release what main has now"

  tags=$(git ls-remote --refs --tags origin | sed 's|.*refs/tags/||') ||
    die "cannot read the tags from GitHub: run the job again"
  if grep -Fxq -- "$version" <<<"$tags"; then
    die "$version is published already, and a version is never changed: choose the next one"
  fi
  # A prerelease counts as its release, which is higher than it.
  numbers=$(sed -nE "s/^($plain)([-+].*)?\$/\\1/p" <<<"$tags")
  highest=$(printf '%s\n' "$numbers" "$version" | sort -V | tail -n 1)
  [ "$highest" = "$version" ] ||
    die "$version is lower than $highest, which has a tag: choose a higher one"

  if ! [ -f "$notes" ] || ! grep -q '[^[:space:]]' "$notes"; then
    die "$notes is missing or empty: write the release notes there, in a pull request"
  fi
  newest=$(grep -Ex -- "$plain" <<<"$tags" | sort -V | tail -n 1) || true
  previous=$(previous_rdk)
  [ -n "$previous" ] && [ "$previous" = "$newest" ] ||
    die "previousRdk in upgrade_test.go is ${previous:-not found}, and the last release is ${newest:-not there}: raise it in a pull request, so that the upgrade from the last release is tested"

  echo "$version can be published from $commit; the last release is $newest"
}

publish() {
  local at
  check
  if ! gh release create "$version" --repo "${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}" \
    --target "$commit" --title "$version" --notes-file "$notes"; then
    at=$(remote_ref "refs/tags/$version") ||
      die "publishing failed, and GitHub does not say whether the tag $version is there. Look at the repository's tags. If it is there, $version IS published. If not, start again"
    [ -z "$at" ] || die "$version IS published, as its tag is there, but GitHub reported an error. Look at its release: if it is missing, make it by hand for that tag, with the text of $notes. Do not move or delete the tag"
    die "nothing was published: GitHub refused the release, for the reason above"
  fi
  at=$(remote_ref "refs/tags/$version") || at=unknown
  [ "$at" = "$commit" ] ||
    die "$version IS published, but its tag is at ${at:-no commit} and should be at $commit. Do not move or delete it: find out why, and if it is wrong, release a new version"
  summary "Published $version from $commit: https://$module/releases/tag/$version"
}

# install_rdk <version or commit> <directory> installs rdk as a user would. A new
# version can take a moment to reach Go's proxy.
install_rdk() {
  local try
  for try in 1 2 3 4 5; do
    if (cd "$tmp" && GOBIN=$2 go install "$module@$1"); then
      return
    fi
    if [ "$try" -lt 5 ]; then sleep 30; fi
  done
  die "cannot install $module@$1, in five tries"
}

# try_rdk <version or commit>: the golden projects, written by the last release, must
# pass the pipeline's check when this rdk is applied over them. A project that the last
# release refuses uses something new.
try_rdk() {
  local previous case name project got tested=0
  tmp=$(mktemp -d)
  trap 'rm -rf -- "$tmp"' EXIT
  previous=$(previous_rdk)
  install_rdk "$previous" "$tmp/old"
  install_rdk "$1" "$tmp/new"
  got=$("$tmp/new/rdk" version)
  got=${got#rdk version }
  # A commit's version ends in the start of its hash.
  [ "$got" = "$1" ] || [ "${got##*-}" = "${1:0:12}" ] ||
    die "$module@$1 calls itself $got"

  for case in testdata/golden/*/; do
    name=$(basename "$case")
    [ -f "$case/want/pipeline/check.sh" ] || continue # it has no pipeline
    project=$tmp/projects/$name
    mkdir -p "$project"
    cp -R "$case/rdk" "$project/"
    if [ -d "$case/filled" ]; then cp -R "$case/filled/." "$project/"; fi
    if [ -f "$case/go.mod" ]; then cp "$case/go.mod" "$project/"; fi
    cd "$project"
    if "$tmp/old/rdk" apply >old.log 2>&1; then
      rm old.log
      git init -q
      commit_all "rdk $previous"
      "$tmp/new/rdk" apply || die "rdk $got cannot be applied to the project $name of rdk $previous"
      commit_all "rdk $got"
      bash rdk-managed/pipeline/check.sh || die "the project $name of rdk $previous, upgraded to $got, fails the pipeline's check"
      tested=$((tested + 1))
    else
      echo "rdk $previous refuses the project $name, so its upgrade is not tried"
    fi
    cd "$root"
  done
  [ "$tested" -gt 0 ] || die "rdk $previous refuses every golden project, so no upgrade was tried"
  summary "rdk $got installs, and upgrades $tested projects from rdk $previous."
}

commit_all() {
  git add -A
  git -c user.name=release -c user.email=release@example.invalid -c commit.gpgsign=false \
    commit -q --allow-empty -m "$1"
}

case ${1:-} in
check)
  check
  summary "Ready: $version, from $commit, with these notes:"
  summary ""
  summary "$(<"$notes")"
  ;;
rehearse)
  # Straight from GitHub: Go's proxy would keep the commit's version for ever.
  export GOPRIVATE=$module
  try_rdk "$commit"
  ;;
publish) publish ;;
verify) try_rdk "$version" ;;
*) die "usage: release.sh check|rehearse|publish|verify" ;;
esac
