#!/usr/bin/env bash
# update-versions.sh raises the versions that rdk pins and Dependabot does not see: the tools
# of the code checks, Terraform, its AWS provider, govulncheck and cfn-lint (DD-33), and what
# tests and builds TypeScript: Vite, Vitest and happy-dom, with the lock file of all that they
# use, and the image of Node (DD-52). And what tests a deployment in a browser: Playwright, with its
# lock file, and Microsoft's image of the same version, which has its browser (DD-63).
#
#   scripts/update-versions.sh --check [<name>...]   what is behind, a line for each
#   scripts/update-versions.sh [<name>...]           raises them, in the files
#
#   --now   also a version that is less than a week old, such as one that corrects a
#           vulnerability. A bad release is usually found out in its first week.
#
# npm-lock, which has to be named, makes those lock files again with the same versions, for a
# correction in a package that they use.
#
# Terraform and its AWS provider are raised only if they are named. HashiCorp's CI was
# broken into on 5 December 2026 (HCSEC-2026-64), and until HashiCorp has said that its
# signing key is safe, or has another, a signature from after that day proves little. Read
# the bulletin first. When that is settled, take needs_a_name out.
#
# --check exits with 0 if nothing is behind, and with 10 if something is. Any other code
# means that it could not find out, so it says nothing about the versions.
#
# It takes the hashes from the downloads, and compares them with the publisher's own list
# where there is one. HashiCorp's list has a signature, which it checks if gpg is there. It
# runs nothing from a download, but for pnpm, which makes the lock file: it is the one that
# tools.txt pins, with its hash checked, and it runs nothing of a package. It works on laptops, so it keeps to bash 3.2.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

tools_txt=internal/pipeline/static/scripts/tools.txt
pipeline_go=internal/pipeline/pipeline.go
ci_yml=.github/workflows/ci.yml
tfjson_go=internal/generate/tfjson.go
lockfile_go=internal/generate/lockfile.go
provider_test=terraform_test.go
go_vuln=internal/pipeline/static/scripts/checks/go-vuln.sh

packages_lib=internal/pipeline/static/scripts/packages-lib.sh
npm_tools=internal/kind/typescript/tools
browser_tools=internal/kind/browsertests/runtime

hashicorp=https://releases.hashicorp.com
# HashiCorp's key, by which it signs its lists: https://www.hashicorp.com/en/trust/security
hashicorp_signer=C874011F0AB405110D02105534365D9472D7468F
platforms="linux_amd64 linux_arm64 darwin_amd64 darwin_arm64"
week=$((7 * 24 * 60 * 60))

say() { printf '%s\n' "$*" >&2; }
die() {
  say "error: $*"
  exit 1
}

check=no
now=no
names=
for arg in "$@"; do
  case $arg in
    --check) check=yes ;;
    --now) now=yes ;;
    -*) die "usage: scripts/update-versions.sh [--check] [--now] [<name>...]" ;;
    *) names+="$arg " ;;
  esac
done
for command in awk curl git jq openssl sort unzip; do
  command -v "$command" >/dev/null || die "this needs $command"
done

work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

needs_a_name=" terraform aws-provider "
# The packages in $npm_tools/package.json.
npm_packages=" vite vitest happy-dom "

# stays_at prints the major version that a tool is held at, if it is. docs/backlog.md says why.
stays_at() { # <name>
  case $1 in
    betterleaks) echo 1 ;;
    node-image) echo 24 ;;
  esac
}

all="$(awk '!/^#/ && !seen[$1]++ { printf "%s ", $1 }' "$tools_txt")aws-provider govulncheck cfn-lint vite vitest happy-dom node-image playwright"
for name in $names; do
  case " $all npm-lock " in *" $name "*) ;; *) die "there is no $name here. There are: $all npm-lock" ;; esac
done
named=$names
[ -n "$names" ] || names=$all

# --- asking ---

fetch() { # <url> <file>
  curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
    --retry 4 --retry-all-errors --connect-timeout 20 --max-time 900 --output "$2" "$1" || die "could not download $1"
}

# repository prints where the versions of a tool are tags. A tool that tools.txt has, and
# this does not, stops the script, so that none is forgotten.
repository() { # <name>
  case $1 in
    actionlint) echo rhysd/actionlint ;;
    aws-provider) echo hashicorp/terraform-provider-aws ;;
    betterleaks) echo betterleaks/betterleaks ;;
    golangci-lint) echo golangci/golangci-lint ;;
    osv-scanner) echo google/osv-scanner ;;
    oxfmt | oxlint) echo oxc-project/oxc ;;
    rumdl) echo rvben/rumdl ;;
    shellcheck) echo koalaman/shellcheck ;;
    shfmt) echo mvdan/sh ;;
    terraform) echo hashicorp/terraform ;;
    tflint) echo terraform-linters/tflint ;;
    tflint-ruleset-aws) echo terraform-linters/tflint-ruleset-aws ;;
    trivy) echo aquasecurity/trivy ;;
    vacuum) echo daveshanley/vacuum ;;
    zizmor) echo zizmorcore/zizmor ;;
    *) die "nothing here says where the versions of $1 are: add it to scripts/update-versions.sh" ;;
  esac
}

# checksums prints the URL of the publisher's list for a download, and nothing if the
# publisher has none.
checksums() { # <name> <version> <URL of the download>
  case $1 in
    actionlint | trivy) echo "${3%/*}/$1_$2_checksums.txt" ;;
    aws-provider) echo "${3%/*}/terraform-provider-aws_$2_SHA256SUMS" ;;
    betterleaks | tflint | tflint-ruleset-aws | vacuum) echo "${3%/*}/checksums.txt" ;;
    golangci-lint) echo "${3%/*}/golangci-lint-$2-checksums.txt" ;;
    rumdl) echo "$3.sha256" ;;
    osv-scanner) echo "${3%/*}/osv-scanner_SHA256SUMS" ;;
    oxfmt | oxlint | shellcheck | shfmt | zizmor) ;;
    terraform) echo "${3%/*}/terraform_$2_SHA256SUMS" ;;
    *) die "nothing here says whether $1 has a list of checksums: add it to scripts/update-versions.sh" ;;
  esac
}

# npm_package prints the package of the npm registry that is a tool, or that has its program
# for a platform, and nothing if it is not from there.
npm_package() { # <name> [<platform>]
  local on=${2:-linux_amd64}
  on=${on%_*}-${on#*_}
  on=${on/amd64/x64}
  case $1 in
    pnpm) echo "@pnpm/exe.$on" ;;
    tsgolint) echo "@oxlint-tsgolint/$on" ;;
    typescript) echo "@typescript/typescript-$on" ;;
    playwright) echo @playwright/test ;;
    *) case $npm_packages in *" $1 "*) echo "$1" ;; esac ;;
  esac
}

provider_url() { # <version> <platform>
  echo "$hashicorp/terraform-provider-aws/$1/terraform-provider-aws_$1_$2.zip"
}

# only prints what a pattern finds in a file, which has to be one line.
only() { # <file> <sed expression that prints it>
  local found
  found=$(sed -nE "$2" "$1")
  if [ -z "$found" ] || [ "$found" != "${found%%$'\n'*}" ]; then die "cannot find the version in $1"; fi
  printf '%s\n' "$found"
}

current() { # <name>
  local version
  case $1 in
    aws-provider) version=$(only "$tfjson_go" 's/^[[:space:]]*awsProviderVersion = "(.*)"$/\1/p') ;;
    cfn-lint) version=$(only "$ci_yml" 's/^.*pipx install cfn-lint==([^ ]*)$/\1/p') ;;
    govulncheck) version=$(only "$go_vuln" 's/^version=v(.*)$/\1/p') ;;
    node-image)
      # With the hash, as an image is made again for corrections in Debian, under the same name.
      version=$(only "$packages_lib" 's/^node_version=(.*)$/\1/p')@$(only "$packages_lib" 's/^node_image=.*@(sha256:[0-9a-f]{64})$/\1/p')
      [[ $version =~ ^[0-9.]+@sha256:[0-9a-f]{64}$ ]] || die "cannot find the image of Node in $packages_lib"
      printf '%s\n' "$version"
      return 0
      ;;
    playwright)
      version=$(jq -r '.dependencies["@playwright/test"]' "$browser_tools/package.json")
      [ "$(only "$packages_lib" 's/^playwright_version=(.*)$/\1/p')" = "$version" ] || die "the image in $packages_lib is not for Playwright $version, which $browser_tools/package.json has"
      ;;
    vite | vitest | happy-dom) version=$(jq -r --arg n "$1" '.dependencies[$n]' "$npm_tools/package.json") ;;
    *) version=$(awk -v name="$1" '$1 == name && !seen[$2]++ { print $2 }' "$tools_txt") ;;
  esac
  [[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "the version of $1 here is not one version: $version"
  printf '%s\n' "$version"
}

# versions writes the published versions to $work/versions: those of three numbers, so
# none that comes before a release.
versions() { # <name>
  local major latest npm
  npm=$(npm_package "$1")
  case $1 in
    cfn-lint)
      fetch https://pypi.org/pypi/cfn-lint/json "$work/pypi"
      jq -r '.releases | to_entries[] | select(.value | any(.yanked | not)) | .key' "$work/pypi" >"$work/tags"
      ;;
    govulncheck) fetch https://proxy.golang.org/golang.org/x/vuln/@v/list "$work/tags" ;;
    node-image)
      fetch https://nodejs.org/dist/index.json "$work/node"
      jq -r '.[].version' "$work/node" >"$work/tags"
      ;;
    pnpm | tsgolint | typescript | vite | vitest | happy-dom | playwright)
      fetch "https://registry.npmjs.org/$npm" "$work/npm"
      jq -r '.versions | to_entries[] | select(.value.deprecated | not) | .key' "$work/npm" >"$work/tags"
      ;;
    *)
      git ls-remote --refs --tags "https://github.com/$(repository "$1")" >"$work/tags" || die "could not ask for the versions of $1"
      ;;
  esac || die "could not ask for the versions of $1"
  sed -nE "s#^(.*refs/tags/)?(${1}_)?v?([0-9]+\.[0-9]+\.[0-9]+)\$#\\3#p" "$work/tags" >"$work/versions"
  [ -s "$work/versions" ] || die "nobody gave a version of $1"
  major=$(stays_at "$1")
  [ -n "$major" ] || return 0
  latest=$(LC_ALL=C sort -Vr "$work/versions" | awk 'NR == 1')
  [ "${latest%%.*}" = "$major" ] || say "$1 stays at version $major, and there is $latest: see docs/backlog.md"
  awk -F . -v major="$major" '$1 == major' "$work/versions" >"$work/held"
  [ -s "$work/held" ] || die "nobody gave a version $major of $1"
  cat "$work/held" >"$work/versions"
}

# published sets seconds to when a version came out, and to nothing if there is a tag, and
# not the download that this expects.
published() { # <name> <current version> <version>
  local url code
  seconds=
  case $1 in
    pnpm | tsgolint | typescript | vite | vitest | happy-dom | playwright)
      seconds=$(jq -r --arg v "$3" '.time[$v] | .[:19] + "Z" | fromdate' "$work/npm")
      ;;
    cfn-lint) seconds=$(jq -r --arg v "$3" '.releases[$v] | map(.upload_time[:19] + "Z" | fromdate) | max' "$work/pypi") ;;
    govulncheck)
      fetch "https://proxy.golang.org/golang.org/x/vuln/@v/v$3.info" "$work/info"
      seconds=$(jq -r '.Time[:19] + "Z" | fromdate' "$work/info")
      ;;
    *)
      if [ "$1" = aws-provider ]; then
        url=$(provider_url "$3" linux_amd64)
      else
        url=$(awk -v name="$1" '$1 == name && $3 == "linux_amd64" { print $6 }' "$tools_txt")
        url=${url//"$2"/$3}
      fi
      code=$(curl --head --silent --show-error --location --proto '=https' --proto-redir '=https' --retry 4 \
        --connect-timeout 20 --max-time 60 --output "$work/head" --write-out '%{http_code}' "$url") || die "could not ask about $url"
      case $code in
        200) ;;
        403 | 404) return 0 ;; # HashiCorp's answer for a file that is not there is 403
        *) die "$url answered $code" ;;
      esac
      # The last one, after GitHub sent it to where the file is.
      seconds=$(tr -d '\r' <"$work/head" | sed -nE 's/^[Ll]ast-[Mm]odified: *//p' | tail -n 1 |
        jq -Rr 'strptime("%a, %d %b %Y %H:%M:%S GMT") | mktime')
      ;;
  esac
  [[ $seconds =~ ^[0-9]+$ ]] || die "nothing says when $1 $3 came out"
}

# newest sets target to the version to raise to, which is the current one if there is none,
# and remarks to what a person should know about newer ones.
newest() { # <name> <current version>
  local version age
  target=$2
  remarks=
  versions "$1"
  if [ "$1" = node-image ]; then
    newest_image "$2"
    return 0
  fi
  while IFS= read -r version; do
    [ "$version" != "$2" ] || break
    published "$1" "$2" "$version"
    if [ -z "$seconds" ]; then
      remarks+="$1: there is a $version, and not the file of it that rdk downloads. Look at its release by hand."$'\n'
      continue
    fi
    age=$(($(date +%s) - seconds))
    if [ "$now" = no ] && [ "$age" -lt "$week" ]; then
      say "$1: $version is less than a week old, so it waits"
      continue
    fi
    target=$version
    break
  done < <(printf '%s\n' "$2" | cat - "$work/versions" | LC_ALL=C sort -Vru)
}

# newest_image is newest for the image of Node. That of the current version may also have been
# made again.
newest_image() { # <current version>@<hash>
  local version age tag=https://hub.docker.com/v2/repositories/library/node/tags code
  while IFS= read -r version; do
    code=$(curl --silent --show-error --location --proto '=https' --proto-redir '=https' --retry 4 \
      --connect-timeout 20 --max-time 60 --output "$work/image" --write-out '%{http_code}' "$tag/$version-slim") || die "could not ask about $tag/$version-slim"
    case $code in
      200)
        jq -e '(.digest | test("^sha256:[0-9a-f]{64}$")) and (.tag_last_pushed | type == "string")' "$work/image" >/dev/null || die "Docker Hub's answer about node:$version-slim is not what this expects"
        age=$(($(date +%s) - $(jq -r '.tag_last_pushed[:19] + "Z" | fromdate' "$work/image")))
        if [ "$now" = yes ] || [ "$age" -ge "$week" ]; then
          target=$version@$(jq -r .digest "$work/image")
          return 0
        fi
        say "node-image: that of $version is less than a week old, so it waits"
        ;;
      404) say "node-image: there is a Node $version, and no image of it yet" ;;
      *) die "$tag/$version-slim answered $code" ;;
    esac
    [ "$version" != "${1%@*}" ] || return 0
  done < <(printf '%s\n' "${1%@*}" | cat - "$work/versions" | LC_ALL=C sort -Vru)
}

# --- raising ---

sha256() { openssl dgst -sha256 -r | cut -d ' ' -f 1; }

# replace changes a text in a file, wherever it is, and stops if it is not there.
replace() { # <file> <old> <new>
  local text
  text=$(cat "$1" && printf x)
  text=${text%x}
  case $text in *"$2"*) ;; *) die "$1 has no $2" ;; esac
  printf '%s' "${text//"$2"/$3}" >"$1"
}

# signed stops if HashiCorp did not sign a list of its checksums.
signed() { # <file> <URL>
  if ! command -v gpg >/dev/null; then
    say "NOT CHECKED: there is no gpg here, so nothing shows that HashiCorp signed $2"
    return 0
  fi
  local home=$work/gnupg
  if [ ! -d "$home" ]; then
    mkdir -m 700 "$home"
    fetch https://www.hashicorp.com/.well-known/pgp-key.txt "$work/key"
    gpg --homedir "$home" --batch --quiet --no-autostart --import "$work/key" 2>"$work/gpg" || die "gpg cannot read HashiCorp's key: $(cat "$work/gpg")"
  fi
  fetch "$2.sig" "$1.sig"
  # GOODSIG is not there for a key that was revoked, and VALIDSIG is. Its last word is the
  # fingerprint of the primary key.
  gpg --homedir "$home" --batch --no-autostart --status-fd 1 --verify "$1.sig" "$1" >"$work/status" 2>"$work/gpg" || true
  if ! grep -q '^\[GNUPG:\] GOODSIG ' "$work/status" || ! grep -Eq "^\\[GNUPG:\\] VALIDSIG .* $hashicorp_signer\$" "$work/status"; then
    die "HashiCorp did not sign $2: $(cat "$work/gpg")"
  fi
}

# download fetches a file to $work/file and sets hash to its hash, which has to be that of
# the publisher's list, if there is one.
download() { # <name> <version> <url> <platform>
  local list listed
  say "downloading $3"
  fetch "$3" "$work/file"
  hash=$(sha256 <"$work/file")
  # The npm registry has a SHA-512 hash of each file, in base64.
  if [ -n "$(npm_package "$1")" ]; then
    fetch "https://registry.npmjs.org/$(npm_package "$1" "$4")" "$work/npm-file"
    listed=$(jq -r --arg v "$2" --arg url "$3" '.versions[$v].dist | select(.tarball == $url) | .integrity' "$work/npm-file")
    [ "$listed" = "sha512-$(openssl dgst -sha512 -binary "$work/file" | openssl base64 -A)" ] ||
      die "$3 is not the file that the npm registry has the hash of: ${listed:-it has none}"
    return 0
  fi
  list=$(checksums "$1" "$2" "$3")
  [ -n "$list" ] || return 0
  if [ "$list" != "$(cat "$work/list-of" 2>/dev/null)" ]; then
    fetch "$list" "$work/list"
    case $list in "$hashicorp"/*) signed "$work/list" "$list" ;; esac
    printf '%s\n' "$list" >"$work/list-of"
  fi
  # Some have a * before the name, and rumdl has a file for each download.
  listed=$(awk -v file="${3##*/}" '{ sub(/^\*/, "", $2) } $2 == file { print $1 }' "$work/list")
  [ "$listed" = "$hash" ] || die "$3 has the hash $hash, and its publisher's list says ${listed:-nothing about it}"
}

# raise_tool changes the files only when it has every download, and each is right. A stop
# half-way would leave files that this could not raise again.
raise_tool() { # <name> <current version> <version>
  local lines platform old_hash member url runner_old='' runner_new=''
  lines=$(awk -v name="$1" '$1 == name' "$tools_txt")
  : >"$work/raised"
  while read -r _ _ platform old_hash member url; do
    url=${url//"$2"/$3}
    download "$1" "$3" "$url" "$platform"
    printf '%s\n' "$1 $3 $platform $hash ${member//"$2"/$3} $url" >>"$work/raised"
    if [ "$platform" = linux_amd64 ]; then
      runner_old=$old_hash
      runner_new=$hash
    fi
  done <<<"$lines"
  [ -n "$(npm_package "$1")" ] || [ -n "$(checksums "$1" "$3" x/y)" ] || say "NOT CHECKED: $1 has no list of checksums, so the hashes are those of the files today"
  if [ "$1" = terraform ]; then
    replace "$pipeline_go" "TerraformVersion = \"$2\"" "TerraformVersion = \"$3\""
    replace "$pipeline_go" "$runner_old" "$runner_new"
    replace "$ci_yml" "install-terraform.sh $2 $runner_old" "install-terraform.sh $3 $runner_new"
  fi
  awk -v name="$1" -v raised="$work/raised" '$1 == name { getline < raised } { print }' "$tools_txt" >"$work/tools"
  cat "$work/tools" >"$tools_txt"
}

# h1 prints Terraform's own hash of a provider's archive: that of a list of the hashes and
# the names of the files in it, in order.
h1() { # <archive>
  local file
  unzip -Z1 "$1" | LC_ALL=C sort >"$work/names"
  [ -s "$work/names" ] || die "$1 has no files"
  while IFS= read -r file; do
    printf '%s  %s\n' "$(unzip -p "$1" "$file" | sha256)" "$file"
  done <"$work/names" | openssl dgst -sha256 -binary | openssl base64 -A | sed 's/^/h1:/'
  echo
}

provider_hashes() { # <version>
  local platform
  : >"$work/h1"
  for platform in $platforms; do
    download aws-provider "$1" "$(provider_url "$1" "$platform")" "$platform"
    h1 "$work/file" >>"$work/h1"
  done
  { LC_ALL=C sort "$work/h1" && sed -nE 's/^([0-9a-f]{64})  .*$/zh:\1/p' "$work/list" | LC_ALL=C sort; } >"$work/hashes"
}

raise_provider() { # <current version> <version>
  provider_hashes "$2"
  awk -v hashes="$work/hashes" '
    /^var awsProviderHashes = / { print; while ((getline line < hashes) > 0) printf "\t\"%s\",\n", line; inside = 1; next }
    /^}/ { inside = 0 }
    !inside' "$lockfile_go" >"$work/lockfile"
  cat "$work/lockfile" >"$lockfile_go"
  replace "$tfjson_go" "awsProviderVersion = \"$1\"" "awsProviderVersion = \"$2\""
  replace "$provider_test" "\"version\":\"$1\"" "\"version\":\"$2\""
}

# npm_lock makes the lock file of rdk's npm packages from nothing, with rdk's own settings for
# pnpm: only the registry, nothing that is less than 7 days old, and no scripts.
npm_lock() { # <package.json> [<package that may be newer>...]
  local dir=$work/npm-lock pnpm variable keep package
  pnpm=$(internal/pipeline/static/scripts/install-tool.sh pnpm) || die "could not install pnpm"
  rm -rf -- "$dir"
  mkdir -- "$dir" "$dir/home"
  cp "$1" "$dir/package.json"
  cat "$npm_tools/pnpm-workspace.yaml" >"$dir/pnpm-workspace.yaml"
  shift
  [ $# -eq 0 ] || echo "minimumReleaseAgeExclude:" >>"$dir/pnpm-workspace.yaml"
  for package in "$@"; do printf "  - '%s'\n" "$package" >>"$dir/pnpm-workspace.yaml"; done
  keep=(PATH=/usr/bin:/bin "HOME=$dir/home" CI=true NO_COLOR=1)
  for variable in HTTPS_PROXY https_proxy NO_PROXY no_proxy SSL_CERT_FILE NODE_EXTRA_CA_CERTS; do
    [ -z "${!variable:-}" ] || keep+=("$variable=${!variable}")
  done
  env -i "${keep[@]}" "$pnpm" -C "$dir" --store-dir "$dir/home/store" install --lockfile-only --ignore-scripts >&2 ||
    die "pnpm could not make the lock file. If what a package uses is less than 7 days old, wait"
  awk -f internal/pipeline/static/scripts/typescript/pnpm-lock.awk "$dir/pnpm-lock.yaml" >&2 || die "pnpm made a lock file that rdk's own check refuses"
}

raise_npm() { # <name> <version>
  jq --arg n "$1" --arg v "$2" '.dependencies[$n] = $v' "$npm_tools/package.json" >"$work/package.json"
  if [ "$now" = yes ]; then npm_lock "$work/package.json" "$1@$2"; else npm_lock "$work/package.json"; fi
  cat "$work/package.json" >"$npm_tools/package.json"
  cat "$work/npm-lock/pnpm-lock.yaml" >"$npm_tools/pnpm-lock.yaml"
}

# raise_playwright raises the package and the image together, as a browser works only with its own
# version of Playwright. The hash of an image is that of the list of its platforms.
raise_playwright() { # <version>
  local image="https://mcr.microsoft.com/v2/playwright/manifests/v$1-noble" old new too=()
  curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --retry 4 --connect-timeout 20 --max-time 60 \
    --header 'Accept: application/vnd.oci.image.index.v1+json' --output "$work/index" "$image" || die "there is no image of Playwright $1 yet: $image"
  jq -e '[.manifests[].platform | select(.os == "linux") | .architecture] | index("amd64") != null and index("arm64") != null' "$work/index" >/dev/null 2>&1 ||
    die "$image is not a list with an image for amd64 and one for arm64"
  new=$(sha256 <"$work/index")
  old=$(only "$packages_lib" 's/^playwright_image=.*@sha256:([0-9a-f]{64})$/\1/p')
  [ -n "$old" ] || die "cannot find the image of Playwright in $packages_lib"
  jq --arg v "$1" '.dependencies["@playwright/test"] = $v' "$browser_tools/package.json" >"$work/package.json"
  [ "$now" = no ] || too=("@playwright/test@$1" "playwright@$1" "playwright-core@$1")
  npm_lock "$work/package.json" ${too[@]+"${too[@]}"}
  cat "$work/package.json" >"$browser_tools/package.json"
  cat "$work/npm-lock/pnpm-lock.yaml" >"$browser_tools/pnpm-lock.yaml"
  replace "$packages_lib" "playwright_version=$(only "$packages_lib" 's/^playwright_version=(.*)$/\1/p')" "playwright_version=$1"
  replace "$packages_lib" "$old" "$new"
}

raise() { # <name> <current version> <version>
  case $1 in
    aws-provider) raise_provider "$2" "$3" ;;
    cfn-lint) replace "$ci_yml" "cfn-lint==$2" "cfn-lint==$3" ;;
    vite | vitest | happy-dom) raise_npm "$1" "$3" ;;
    playwright) raise_playwright "$3" ;;
    node-image)
      replace "$packages_lib" "node_version=${2%@*}" "node_version=${3%@*}"
      replace "$packages_lib" "${2#*@}" "${3#*@}"
      ;;
    govulncheck) replace "$go_vuln" "version=v$2" "version=v$3" ;; # Go's checksum database has the hash
    *) raise_tool "$1" "$2" "$3" ;;
  esac
}

# --- all of them ---

# What to raise is known for all before anything is changed.
behind=
notes=
for name in $names; do
  [ "$name" != npm-lock ] || continue
  version=$(current "$name")
  newest "$name" "$version"
  notes+=$remarks
  if [ "$target" != "$version" ]; then behind+="$name $version $target"$'\n'; fi
done

if [ "$check" = yes ]; then
  while read -r name version target; do
    [ -n "$name" ] || continue
    case $needs_a_name in
      *" $name "*) echo "- $name $version: there is $target. Read HashiCorp's bulletin HCSEC-2026-64 before you raise it, by its name" ;;
      *) echo "- $name $version: there is $target" ;;
    esac
  done <<<"$behind"
  [ -z "$notes" ] || printf '%s' "$notes" | sed 's/^/- /'
  if [ -n "$behind$notes" ]; then exit 10; fi
  say "nothing is behind"
  exit 0
fi

[ -z "$notes" ] || printf '%s' "$notes" >&2
if [ -z "$behind" ] && [[ " $named" != *" npm-lock "* ]]; then
  say "nothing to raise"
  exit 0
fi
raised=no
while read -r name version target; do
  [ -n "$name" ] || continue
  case $needs_a_name in *" $name "*)
    if [ -z "$named" ]; then
      say "NOT RAISED: $name, to $target. Read HashiCorp's bulletin HCSEC-2026-64 first, then name it: scripts/update-versions.sh $name"
      continue
    fi
    say "HashiCorp's signing key may not be safe since 5 December 2026: see HCSEC-2026-64"
    ;;
  esac
  raise "$name" "$version" "$target" </dev/null
  echo "raised $name from $version to $target"
  raised=yes
done <<<"$behind"
if [[ " $named" == *" npm-lock "* ]]; then
  npm_lock "$npm_tools/package.json"
  cat "$work/npm-lock/pnpm-lock.yaml" >"$npm_tools/pnpm-lock.yaml"
  npm_lock "$browser_tools/package.json"
  cat "$work/npm-lock/pnpm-lock.yaml" >"$browser_tools/pnpm-lock.yaml"
  echo "made $npm_tools/pnpm-lock.yaml and $browser_tools/pnpm-lock.yaml again"
  raised=yes
fi
[ "$raised" = yes ] || exit 0

cat <<'END'

Now:
1. Read the release notes of each, above all for a new major version.
2. git diff
3. go test -run TestGolden -update .
4. RDK_REQUIRE_TOOLS=1 go test ./...
   internal/pipeline/static/scripts/code-checks.sh --root . secrets markdown workflows shell go-lint go-vuln
5. For Terraform or the provider, which can change what is deployed: a live test in the
   Sandbox account, before the pull request is ready (CLAUDE.md).
END
