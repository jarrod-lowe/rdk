#!/usr/bin/env bash
# try-typescript.sh: runs the tests of kind typescript with the real tools, the npm registry
# and a real container, for the computers that rdk's CI does not have: a Mac, with Docker
# Desktop, Colima or Podman. It asks nothing, uses no AWS, and changes nothing but caches. It
# needs Go and jq, and takes a few minutes the first time.
#
# RDK_BOX=podman leaves out docker, on a computer that has both.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
# The system's own programs first, so that a newer bash or awk from Homebrew is not what is tried.
export PATH="/bin:/usr/bin:$PATH"
# Colima shares only the home directory with containers.
kept=$HOME/.cache/rdk
mkdir -p "$kept"
TMPDIR=$(mktemp -d "$kept/try.XXXXXX")
export TMPDIR
trap 'chmod -R u+w "$TMPDIR"; rm -rf "$TMPDIR"' EXIT

if [ "${RDK_BOX:-docker}" = podman ]; then
  mkdir "$TMPDIR/bin"
  printf '#!/bin/sh\necho "RDK_BOX leaves docker out" >&2\nexit 1\n' >"$TMPDIR/bin/docker"
  chmod +x "$TMPDIR/bin/docker"
  export PATH="$TMPDIR/bin:$PATH"
fi

uname -sm
bash --version | head -n 1
for box in docker podman; do
  if "$box" ps -q >/dev/null 2>&1; then "$box" --version; else echo "$box: not here, or not running"; fi
done
echo "compiling the tests, which can take some minutes the first time. Then each is named as it goes"
RDK_REQUIRE_TOOLS=1 go test ./internal/pipeline -v -count=1 -timeout 30m \
  -run 'NoTypeScript|TheApps|TheScriptsArg|AnApp|ALockFile|TextOfALock|AComment|WhichProgram|TheBox|WhenVite|DevShows|OnlyPlain|RealTypeScript|RealLock|RealNew|RealTrojan|RealDev'
echo "the kind typescript works on this computer"
