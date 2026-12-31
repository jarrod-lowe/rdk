#!/usr/bin/env bash
# release.sh: the steps of .github/workflows/release.yml. docs/releases/README.md says
# how to release.
#
# The version is v<series>.<number of the workflow's run>. The series is in
# docs/releases/SERIES. So a run has one version, however often it is tried.
#
#   release.sh check      says whether the version can be published from GITHUB_SHA
#   release.sh rehearse   does what `verify` does, with the commit instead of the version
#   release.sh publish    checks again, and publishes the tag and the release
#   release.sh verify     installs the published version, and upgrades projects to it
#
# Only `publish` changes anything outside the runner.
set -euo pipefail

module=github.com/jarrod-lowe/rdk
commit=${GITHUB_SHA:?GITHUB_SHA is not set}
run=${GITHUB_RUN_NUMBER:?GITHUB_RUN_NUMBER is not set}
number='(0|[1-9][0-9]*)'
plain="v$number\\.$number\\.$number"
series_file=docs/releases/SERIES

cd "$(dirname "${BASH_SOURCE[0]}")/.."
root=$PWD

die() {
  printf '::error::%s\n' "$*"
  exit 1
}

summary() { printf '%s\n' "$*" | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"; }

# remote_ref <ref> prints the commit that a branch or a tag is at on GitHub, or nothing.
# It asks git and not Go: Go's proxy remembers for a while that a version is not there.
# For a tag with a message, the commit is on the second line, whose ref ends in ^{}.
remote_ref() {
  local line
  line=$(git ls-remote origin "$1" "$1^{}" | tail -n 1) || return 1
  printf '%s' "${line%%[[:space:]]*}"
}

# set_version sets the version of this run. It checks the series before that goes into
# the name of a ref or a file.
set_version() {
  local form='write it as X.Y, such as 0.2, in a pull request'
  [ -f "$series_file" ] || die "$series_file, which has the series of the version, is missing: $form"
  series=$(<"$series_file")
  [[ $series =~ ^$number\.$number$ ]] ||
    die "$series_file has $(printf '%q' "$series"), which is not a series: $form"
  [[ $series =~ ^[01]\. ]] ||
    die "the series $series cannot be released: from v2 on, Go needs the major version in the module's path, as in $module/v2, which has to be changed first"
  version=v$series.$run
  [[ $version =~ ^$plain$ ]] || die "$(printf '%q' "$run") is not the number of a run"
}

# read_tags sets `tags`, and `last`: the last release before this version. A prerelease
# is not a release. `last` is empty if there is none.
read_tags() {
  tags=$(git ls-remote --refs --tags origin | sed 's|.*refs/tags/||') ||
    die "cannot read the tags from GitHub: run the job again"
  last=$({
    grep -Ex -- "$plain" <<<"$tags" || true
    echo "$version"
  } |
    sort -V | sed "/^$version\$/,\$d" | tail -n 1)
}

need_last() { [ -n "$last" ] || die "GitHub has no tag of a release before $version, to upgrade from"; }

# check sets `published` if an earlier try of this run published the version, although
# GitHub's answer may have been an error. Then the run goes on, so that `verify` tries it.
check() {
  local main at numbers highest
  [ "${GITHUB_REF:-}" = refs/heads/main ] ||
    die "a release is made from main only, and this was started on ${GITHUB_REF:-no branch}: start it again, and choose main"
  published=
  at=$(remote_ref "refs/tags/$version") || die "cannot read the tags from GitHub: run the job again"
  if [ "$at" = "$commit" ]; then
    published=yes
    return
  fi

  main=$(remote_ref refs/heads/main) || die "cannot read main from GitHub: run the job again"
  # What was merged since is for the next release: every job uses the commit that this was
  # started on. But GitHub refuses this job's token a release of a commit whose workflows
  # differ from those of main, and no permission changes that. So say it before the tests.
  if [ "$main" != "$commit" ]; then
    git fetch -q origin refs/heads/main || die "cannot read main from GitHub: run the job again"
    main=$(git rev-parse FETCH_HEAD)
    git merge-base --is-ancestor "$commit" "$main" ||
      die "this was started on $commit, which main does not have now: start it again, to release what main has"
    git diff --quiet "$commit" "$main" -- .github/workflows ||
      die "main has moved from $commit, where this was started, to $main, and .github/workflows has changed. GitHub does not let a workflow release a commit whose workflows are not those of main: start it again, to release what main has now"
    echo "main has moved to $main since this was started. This releases $commit, and the rest is for the next release"
  fi

  read_tags
  # The version has no tag yet, unless at another commit. A prerelease counts as its
  # release, which is higher than it.
  numbers=$(sed -nE "s/^($plain)([-+].*)?\$/\\1/p" <<<"$tags")
  highest=$(printf '%s\n' "$numbers" "$version" | sort -V | tail -n 1)
  if [ "$highest" != "$version" ] || [ -n "$at" ]; then
    # Name the tag that is there, which may be only a prerelease.
    highest=$(grep -E "^${highest//./\\.}([-+].*)?\$" <<<"$tags" | sort | sed -n 1p)
    die "$version is not higher than $highest, which has a tag. If a later run was published, start a new one. If the runs count from 1 again, or the series was lowered, raise the series in $series_file, in a pull request"
  fi
  need_last
  last_commit=$(remote_ref "refs/tags/$last") || die "cannot read the tags from GitHub: run the job again"
  [ "$last_commit" != "$commit" ] || die "there is nothing new to release: $last was published from the same commit, $commit"
  # By hand, or main has moved. A tag that is newer than this checkout is not in it.
  if git merge-base --is-ancestor "$commit" "$last_commit" 2>/dev/null; then
    die "there is nothing new to release: $last was published from $last_commit, which has all of $commit"
  fi

  echo "$version can be published from $commit; the last release is $last"
}

# choose_notes sets `notes`, the text that comes before GitHub's list of the merged pull
# requests. It has each file of docs/releases/v*/ that was added since the last release:
# those named upgrade-*.md first, and each group in the order in which main got the files.
# A published file that was edited or renamed since is not new, and nor is 0-until-*.md,
# with all notes from before each change had a file. `any` is empty if there are no files.
choose_notes() {
  local files=':(glob)docs/releases/v*/*.md' added order file text upgrade='' other='' newline=$'\n'
  [ "$(git rev-parse --is-shallow-repository)" = false ] ||
    die "the notes are chosen by the history of main, and this checkout does not have all of it: give actions/checkout fetch-depth: 0"
  added=$(git -c core.quotePath=false diff --find-renames --diff-filter=A --name-only "$last_commit" "$commit" -- "$files") ||
    die "cannot compare $commit with $last"
  # A merge counts, and not the commits that it brings, whose dates can be older.
  order=$(git -c core.quotePath=false log --first-parent -m --no-renames --reverse --diff-filter=A --format= --name-only "$commit" -- "$files") ||
    die "cannot read the history of $commit"
  while IFS= read -r file; do
    if [ -z "$file" ] || ! grep -Fqx -- "$file" <<<"$added"; then continue; fi
    text=$(git show "$commit:$file") || die "cannot read $file"
    [[ $text == *[![:space:]]* ]] || continue
    case ${file##*/} in
      0-until-*) ;;
      upgrade-*) upgrade+=$text$newline ;;
      *) other+=$text$newline ;;
    esac
  done < <(awk '!seen[$0]++' <<<"$order")
  any=$upgrade$other
  notes=$other
  if [ -n "$upgrade" ]; then
    notes="## To do when you upgrade$newline$newline$upgrade"
    [ -z "$other" ] || notes+="$newline## What is new$newline$newline$other"
  fi
  [ -z "$any" ] || notes+=$newline
  notes+="[What changed since $last](https://$module/compare/$last...$version). If you upgrade from an earlier version, read the notes of [each release](https://$module/releases) after that one."
  # GitHub takes 125000 characters, with its own list.
  [ "${#notes}" -le 100000 ] || die "the notes have ${#notes} characters, which is too long for a release on GitHub: shorten the new files in docs/releases"
}

# warn puts a warning on the run's page and in the summary. It stops nothing.
warn() {
  printf '::warning::%s\n' "$*"
  summary "**Warning:** $*"
  summary ""
}

# show writes the summary of `check`.
show() {
  local previous
  summary "# rdk $version"
  summary ""
  if [ -n "$published" ]; then
    summary "An earlier try of this run published $version, from $commit."
    return
  fi
  if [ "${DRY_RUN:-}" = true ]; then
    summary "This is a practice run: it publishes nothing, and nobody will get $version. **The real run has a higher number**: v$series.$((run + 1)), if it is the next one. Numbers that are left out do no harm."
  else
    summary "This run publishes $version, if its other checks pass."
  fi
  summary ""
  summary "The commit is $commit, and the last release is $last."
  summary ""

  previous=$(sed -nE 's/^const previousRdk = "([^"]*)"$/\1/p' upgrade_test.go)
  [ "$previous" = "$last" ] ||
    warn "the upgrade test in CI starts from ${previous:-an unknown version}, and the last release is $last. This run tries the upgrade from $last too, but less closely. When it suits you, raise previousRdk in upgrade_test.go"

  choose_notes
  summary "## The notes"
  summary ""
  [ -n "$any" ] ||
    warn "no file with notes was added to docs/releases/v$series since $last. If an upgrade needs a bootstrap or an edit, or users should know of something new, add one first"
  summary "GitHub makes a list of the pull requests merged since $last when the release is published. It cannot be shown here, as GitHub gives it only to a job that can write. It comes from [these changes](https://$module/compare/$last...$commit). Before the list there will be this:"
  summary ""
  summary "---"
  summary ""
  summary "$notes"
}

# release_there says whether GitHub has a release for the tag. A draft does not count.
release_there() {
  local out
  if out=$(gh api --silent "repos/$repository/releases/tags/$version" 2>&1); then return 0; fi
  [[ $out == *"HTTP 404"* ]] || die "the tag $version is at $commit, so $version IS published, but GitHub does not say whether its release is there: run this job again. $out"
  return 1
}

publish() {
  local at repository=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
  check
  if [ -n "$published" ]; then
    release_there ||
      die "$version IS published, as its tag is at $commit, but it has no release. Make the release by hand for that tag, on GitHub's Releases page, and then run this job again. Do not move or delete the tag"
    summary "$version was published already, from $commit: https://$module/releases/tag/$version"
    return
  fi
  choose_notes
  if ! gh release create "$version" --repo "$repository" \
    --target "$commit" --title "$version" \
    --generate-notes --notes-start-tag "$last" --notes "$notes"; then
    at=$(remote_ref "refs/tags/$version") ||
      die "publishing failed, and GitHub does not say whether the tag $version is there. Look at the repository's tags. If it is there, $version IS published. Either way, use Re-run failed jobs"
    [ -z "$at" ] || die "$version IS published, as its tag is there, but GitHub reported an error. Use Re-run failed jobs: it goes on if all is there, and says what to do if not. Do not move or delete the tag"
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
  local try log=$tmp/install.log
  for try in 1 2 3 4 5; do
    if (cd "$tmp" && GOBIN=$2 go install "$module@$1") >"$log" 2>&1; then
      cat "$log"
      return
    fi
    cat "$log"
    if [ "$try" -lt 5 ]; then sleep 30; fi
  done
  # Go's proxy and its list of hashes remember, for up to 30 minutes, that a version
  # was not there when someone asked for it.
  if [ "$1" = "$version" ] && grep -Eq 'unknown revision|404 Not Found|410 Gone' "$log"; then
    die "Go cannot find $version yet. Wait 30 minutes, and then use Re-run failed jobs. This is not a reason to release a new version"
  fi
  die "cannot install $module@$1, in five tries"
}

# try_rdk <version or commit>: the golden projects, written by the last release, must
# pass the pipeline's check when this rdk is applied over them. A project that the last
# release refuses uses something new.
try_rdk() {
  local case name project got tested=0
  tmp=$(mktemp -d)
  trap 'rm -rf -- "$tmp"' EXIT
  read_tags
  need_last
  install_rdk "$last" "$tmp/old"
  install_rdk "$1" "$tmp/new"
  got=$("$tmp/new/rdk" version)
  got=${got#rdk version }
  # A commit's version ends in the start of its hash, unless the commit has a tag.
  [ "$got" = "$version" ] || [ "${got##*-}" = "${1:0:12}" ] ||
    die "$module@$1 calls itself $got"

  for case in testdata/golden/*/; do
    name=$(basename "$case")
    [ -f "$case/want/pipeline/check.sh" ] || continue # it has no pipeline
    project=$tmp/projects/$name
    mkdir -p "$project"
    cp -R "$case/rdk" "$project/"
    if [ -d "$case/filled" ]; then cp -R "$case/filled/." "$project/"; fi
    if [ -d "$case/api" ]; then cp -R "$case/api" "$project/"; fi
    if [ -f "$case/go.mod" ]; then cp "$case/go.mod" "$project/"; fi
    cd "$project"
    if "$tmp/old/rdk" apply >old.log 2>&1; then
      rm old.log
      git init -q
      commit_all "rdk $last"
      "$tmp/new/rdk" apply || die "rdk $got cannot be applied to the project $name of rdk $last"
      commit_all "rdk $got"
      bash rdk-managed/pipeline/check.sh || die "the project $name of rdk $last, upgraded to $got, fails the pipeline's check"
      tested=$((tested + 1))
    else
      echo "rdk $last refuses the project $name, so its upgrade is not tried"
    fi
    cd "$root"
  done
  [ "$tested" -gt 0 ] || die "rdk $last refuses every golden project, so no upgrade was tried"
  summary "rdk $got installs, and upgrades $tested projects from rdk $last."
}

commit_all() {
  git add -A
  git -c user.name=release -c user.email=release@example.invalid -c commit.gpgsign=false \
    commit -q --allow-empty -m "$1"
}

set_version
case ${1:-} in
  check)
    check
    show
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
