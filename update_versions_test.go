package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// scripts/update-versions.sh runs for real here, on a copy of the files that it changes. A
// fake curl and a fake git give it what the publishers would.

const fakePublisherCurl = `#!/usr/bin/env bash
out= head= url= fail=
while [ $# -gt 0 ]; do
  case $1 in
  --output) out=$2; shift ;;
  --head) head=1 ;;
  --fail) fail=1 ;;
  --header | --proto | --proto-redir | --retry | --connect-timeout | --max-time | --write-out) shift ;;
  --*) ;;
  *) url=$1 ;;
  esac
  shift
done
echo "${head:+HEAD }$url" >>"$WEB/calls"
file=$WEB/${url#https://}
# The registry has the files of a package below its name, where a directory cannot also be a file.
[ ! -f "$file.json" ] || file=$file.json
if [ -n "$FAKE_CODE" ]; then code=$FAKE_CODE; elif [ -f "$file" ]; then code=200; else code=404; fi
if [ -n "$head" ]; then
  # A redirect first, as GitHub does.
  printf 'HTTP/2 302\r\nLast-Modified: Thu, 01 Jan 1970 00:00:00 GMT\r\n\r\nHTTP/2 %s\r\nlast-modified: %s\r\n\r\n' "$code" "$(cat "$file.date" 2>/dev/null)" >"$out"
  printf '%s' "$code"
elif [ "$code" = 200 ]; then
  cp "$file" "$out"
  [ -n "$fail" ] || printf 200
elif [ -z "$fail" ]; then
  printf '%s' "$code"
else
  echo "curl: (22) $code" >&2; exit 22
fi
`

const fakePublisherGit = `#!/usr/bin/env bash
[ "$1 $2 $3" = "ls-remote --refs --tags" ] || { echo "unexpected: git $*" >&2; exit 1; }
cat "$WEB/tags/$(basename "$4")"
`

const fakeGpg = `#!/bin/sh
case "$*" in *--verify*) printf '%s\n' "$GPG_SAYS" ;; esac
`

// goodSignature is what gpg says of a list that HashiCorp signed.
const goodSignature = "[GNUPG:] NEWSIG\n[GNUPG:] GOODSIG C820C6D5CD27AB87 HashiCorp\n" +
	"[GNUPG:] VALIDSIG 374EC75B485913604A831CC7C820C6D5CD27AB87 2026-12-02 1796217519 0 4 0 1 8 00 C874011F0AB405110D02105534365D9472D7468F"

type publisher struct {
	t         *testing.T
	repo, web string
	env       []string
}

var updatedFiles = []string{
	"internal/pipeline/static/scripts/tools.txt", "internal/pipeline/pipeline.go", ".github/workflows/ci.yml", "internal/generate/tfjson.go",
	"internal/generate/lockfile.go", "terraform_test.go", "internal/pipeline/static/scripts/checks/go-vuln.sh",
	"internal/pipeline/static/scripts/packages-lib.sh", "internal/kind/typescript/tools/package.json", "internal/kind/typescript/tools/pnpm-lock.yaml",
	"internal/kind/browsertests/runtime/package.json", "internal/kind/browsertests/runtime/pnpm-lock.yaml",
}

// newPublisher has every version that is pinned now, and no newer one.
func newPublisher(t *testing.T) *publisher {
	t.Helper()
	for _, tool := range []string{"jq", "unzip", "openssl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	p := &publisher{t: t, repo: t.TempDir(), web: t.TempDir()}
	bin := t.TempDir()
	for _, f := range append([]string{"scripts/update-versions.sh", "scripts/versions-issue.sh", "internal/kind/typescript/tools/pnpm-workspace.yaml", "internal/pipeline/static/scripts/typescript/pnpm-lock.awk"}, updatedFiles...) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		p.put(filepath.Join(p.repo, f), string(b), 0o755)
	}
	p.put(filepath.Join(bin, "curl"), fakePublisherCurl, 0o755)
	p.put(filepath.Join(bin, "git"), fakePublisherGit, 0o755)
	p.put(filepath.Join(bin, "gpg"), fakeGpg, 0o755)
	p.env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "WEB="+p.web, "GPG_SAYS="+goodSignature)
	tags := map[string]string{"sh": "3.15.0"}
	oxc := ""
	for line := range strings.Lines(p.read("internal/pipeline/static/scripts/tools.txt")) {
		if f := strings.Fields(line); f[0] != "#" {
			if strings.Contains(f[5], "/oxc-project/oxc/") {
				oxc += "0123\trefs/tags/" + f[0] + "_v" + f[1] + "\n"
			} else if strings.Contains(f[5], "registry.npmjs.org") {
				if f[2] == "linux_amd64" {
					name, _, _ := strings.Cut(strings.TrimPrefix(f[5], "https://registry.npmjs.org/"), "/-/")
					p.npm(name, f[1], "", 30)
				}
			} else if m := regexp.MustCompile(`^https://github\.com/[^/]+/([^/]+)/`).FindStringSubmatch(f[5]); m != nil {
				tags[m[1]] = f[1]
			} else {
				tags[f[0]] = f[1]
			}
		}
	}
	tags["terraform-provider-aws"] = pinnedIn(t, "internal/generate/tfjson.go", `awsProviderVersion = "(.*)"`)
	for repo, version := range tags {
		p.tag(repo, version)
	}
	p.put(filepath.Join(p.web, "tags", "oxc"), oxc, 0o644)
	for _, name := range []string{"vite", "vitest", "happy-dom"} {
		p.npm(name, pinnedIn(t, updatedFiles[8], `"`+name+`": "(.*)"`), "", 30)
	}
	p.npm("@playwright/test", pinnedIn(t, updatedFiles[10], `"@playwright/test": "(.*)"`), "", 30)
	p.node(pinnedIn(t, updatedFiles[7], `(?m)^node_version=(.*)$`), pinnedIn(t, updatedFiles[7], `(?m)^node_image=.*@sha256:(.*)$`), 30)
	p.serve("proxy.golang.org/golang.org/x/vuln/@v/list", pinnedIn(t, updatedFiles[6], `(?m)^version=(.*)$`)+"\n", 0)
	p.serve("pypi.org/pypi/cfn-lint/json", `{"releases": {"`+pinnedIn(t, ".github/workflows/ci.yml", `cfn-lint==(\S+)`)+`": [{"yanked": false}]}}`, 0)
	return p
}

func pinnedIn(t *testing.T, file, pattern string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(pattern).FindSubmatch(b)
	if m == nil {
		t.Fatalf("%s has no %s", file, pattern)
	}
	return string(m[1])
}

func (p *publisher) put(path, content string, mode os.FileMode) {
	p.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := testfile.Write(path, []byte(content), mode); err != nil {
		p.t.Fatal(err)
	}
}

func (p *publisher) read(file string) string {
	p.t.Helper()
	b, err := os.ReadFile(filepath.Join(p.repo, file))
	if err != nil {
		p.t.Fatal(err)
	}
	return string(b)
}

func (p *publisher) tag(repo string, versions ...string) {
	var b strings.Builder
	for _, v := range versions {
		b.WriteString("0123\trefs/tags/v" + v + "\n")
	}
	p.put(filepath.Join(p.web, "tags", repo), b.String(), 0o644)
}

// serve publishes a file that is some days old, and returns its hash.
func (p *publisher) serve(url, content string, days int) string {
	p.put(filepath.Join(p.web, url), content, 0o644)
	p.put(filepath.Join(p.web, url)+".date", time.Now().UTC().AddDate(0, 0, -days).Format("Mon, 02 Jan 2006 15:04:05 GMT"), 0o644)
	return hexSum(content)
}

// npm publishes a version of a package, beside those that it has. The file has this content.
func (p *publisher) npm(name, version, content string, days int) {
	p.t.Helper()
	type packument struct {
		Time     map[string]string         `json:"time"`
		Versions map[string]map[string]any `json:"versions"`
	}
	doc := packument{map[string]string{}, map[string]map[string]any{}}
	url := "registry.npmjs.org/" + name
	index := filepath.Join(p.web, url+".json")
	if b, err := os.ReadFile(index); err == nil {
		if err := json.Unmarshal(b, &doc); err != nil {
			p.t.Fatal(err)
		}
	}
	file := url + "/-/" + path.Base(name) + "-" + version + ".tgz"
	sum := sha512.Sum512([]byte(content))
	doc.Time[version] = time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02T15:04:05.000Z")
	doc.Versions[version] = map[string]any{"dist": map[string]string{"tarball": "https://" + file, "integrity": "sha512-" + base64.StdEncoding.EncodeToString(sum[:])}}
	b, err := json.Marshal(doc)
	if err != nil {
		p.t.Fatal(err)
	}
	p.put(index, string(b), 0o644)
	p.serve(file, content, days)
}

// node publishes a version of Node, and the image of it.
func (p *publisher) node(version, digest string, days int) {
	p.serve("nodejs.org/dist/index.json", `[{"version": "v26.1.0"}, {"version": "v`+version+`"}]`, 0)
	p.serve("hub.docker.com/v2/repositories/library/node/tags/"+version+"-slim",
		`{"digest": "sha256:`+digest+`", "tag_last_pushed": "`+time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02T15:04:05.000000Z")+`"}`, 0)
}

func hexSum(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func (p *publisher) run(args ...string) (int, string) {
	p.t.Helper()
	cmd := exec.Command(filepath.Join(p.repo, "scripts", "update-versions.sh"), args...)
	cmd.Env = p.env
	out, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState == nil {
		p.t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), string(out)
}

func (p *publisher) unchanged(why string) {
	p.t.Helper()
	for _, f := range updatedFiles {
		b, err := os.ReadFile(f)
		if err != nil {
			p.t.Fatal(err)
		}
		if p.read(f) != string(b) {
			p.t.Errorf("%s: it changed %s", why, f)
		}
	}
}

// actionlint publishes a version of actionlint, with a list of checksums.
func (p *publisher) actionlint(version string, days int) (hashes map[string]string) {
	hashes = map[string]string{}
	base := "github.com/rhysd/actionlint/releases/download/v" + version + "/actionlint_" + version + "_"
	var list strings.Builder
	for _, platform := range []string{"linux_amd64", "linux_arm64", "darwin_amd64", "darwin_arm64"} {
		hashes[platform] = p.serve(base+platform+".tar.gz", version+platform, days)
		fmt.Fprintf(&list, "%s *actionlint_%s_%s.tar.gz\n", hashes[platform], version, platform)
	}
	p.serve(base+"checksums.txt", list.String(), days)
	return hashes
}

func TestUpdateVersionsChecks(t *testing.T) {
	t.Parallel()
	p := newPublisher(t)
	check := func(why string, want int, says string, args ...string) {
		t.Helper()
		if code, out := p.run(append([]string{"--check"}, args...)...); code != want || !strings.Contains(out, says) {
			t.Errorf("%s: exit %d, want %d and %q:\n%s", why, code, want, says, out)
		}
		p.unchanged(why)
	}
	check("nothing is behind", 0, "nothing is behind")

	now := pinnedIn(t, updatedFiles[0], `(?m)^actionlint (\S+)`)
	p.tag("actionlint", "0.9.0", now, "99.0.0", "99.1.0", "99.2.0-rc.1", "100.0.0")
	p.actionlint("99.0.0", 30)
	p.actionlint("99.1.0", 8)
	p.actionlint("100.0.0", 2)
	check("the newest is too new", 10, "- actionlint "+now+": there is 99.1.0\n")
	check("and it is wanted", 10, "- actionlint "+now+": there is 100.0.0\n", "--now")
	check("only another is asked for", 0, "nothing is behind", "shfmt")
	check("a name that is not one", 1, "there is no nope here", "nope")
	p.tag("actionlint", now, "101.0.0")
	check("a release with other files", 10, "- actionlint: there is a 101.0.0, and not the file of it that rdk downloads")
	p.env = append(p.env, "FAKE_CODE=500")
	check("no answer is not the answer that nothing is behind", 1, "answered 500", "actionlint")
	p.env = append(p.env, "FAKE_CODE=")
	p.tag("actionlint")
	check("no versions", 1, "nobody gave a version of actionlint")
	// A tool that Terraform's publisher has: see the script.
	p.tag("terraform", "99.0.0", pinnedIn(t, updatedFiles[0], `(?m)^terraform (\S+)`))
	p.serve("releases.hashicorp.com/terraform/99.0.0/terraform_99.0.0_linux_amd64.zip", "x", 30)
	check("HashiCorp's", 10, "there is 99.0.0. Read HashiCorp's bulletin HCSEC-2026-64 before", "terraform")
}

func TestUpdateVersionsRaisesATool(t *testing.T) {
	t.Parallel()
	p := newPublisher(t)
	now := pinnedIn(t, updatedFiles[0], `(?m)^actionlint (\S+)`)
	p.tag("actionlint", now, "99.0.0")
	hashes := p.actionlint("99.0.0", 30)
	before := p.read(updatedFiles[0])
	code, out := p.run()
	if code != 0 || !strings.Contains(out, "raised actionlint from "+now+" to 99.0.0\n") || !strings.Contains(out, "go test -run TestGolden -update .") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	got, was := strings.Split(p.read(updatedFiles[0]), "\n"), strings.Split(before, "\n")
	if len(got) != len(was) {
		t.Fatalf("%d lines, and there were %d", len(got), len(was))
	}
	for i := range got {
		want := was[i]
		if f := strings.Fields(want); len(f) == 6 && f[0] == "actionlint" {
			want = strings.ReplaceAll(strings.Replace(want, f[3], hashes[f[2]], 1), now, "99.0.0")
		}
		if got[i] != want {
			t.Errorf("line %d:\n%s\nwant\n%s", i+1, got[i], want)
		}
	}

	// The download is not what the publisher's list says.
	p = newPublisher(t)
	p.tag("actionlint", now, "99.0.0")
	p.actionlint("99.0.0", 30)
	p.serve("github.com/rhysd/actionlint/releases/download/v99.0.0/actionlint_99.0.0_darwin_arm64.tar.gz", "something else", 30)
	if code, out := p.run(); code != 1 || !strings.Contains(out, "and its publisher's list says") {
		t.Errorf("another hash: exit %d:\n%s", code, out)
	}
	p.unchanged("another hash")
}

// A new major version that would break projects is not offered, and newer ones of the old are.
func TestUpdateVersionsHoldsAMajorVersion(t *testing.T) {
	t.Parallel()
	p := newPublisher(t)
	now := pinnedIn(t, updatedFiles[0], `(?m)^betterleaks (\S+)`)
	url := regexp.MustCompile(`(?m)^betterleaks \S+ linux_amd64 \S+ \S+ https://(\S+)`).FindStringSubmatch(p.read(updatedFiles[0]))[1]
	p.tag("betterleaks", now, "2.0.3")
	p.serve(strings.ReplaceAll(url, now, "2.0.3"), "x", 30)
	if code, out := p.run("--check"); code != 0 || !strings.Contains(out, "betterleaks stays at version 1, and there is 2.0.3: see docs/backlog.md") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if code, out := p.run(); code != 0 || !strings.Contains(out, "nothing to raise") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	p.unchanged("only a new major version")

	p.tag("betterleaks", now, "1.99.0", "2.0.3")
	p.serve(strings.ReplaceAll(url, now, "1.99.0"), "x", 30)
	if code, out := p.run("--check"); code != 10 || !strings.Contains(out, "- betterleaks "+now+": there is 1.99.0\n") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// Terraform and the provider, with the hash that Terraform itself makes of a provider.
func TestUpdateVersionsRaisesHashiCorpsWhenTheyAreNamed(t *testing.T) {
	t.Parallel()
	p := newPublisher(t)
	const tf, aws = "releases.hashicorp.com/terraform/99.0.0/terraform_99.0.0_", "releases.hashicorp.com/terraform-provider-aws/98.0.0/terraform-provider-aws_98.0.0_"
	p.tag("terraform", pinnedIn(t, updatedFiles[0], `(?m)^terraform (\S+)`), "99.0.0")
	p.tag("terraform-provider-aws", pinnedIn(t, updatedFiles[3], `awsProviderVersion = "(.*)"`), "98.0.0")
	var tfList, awsList strings.Builder
	var tfHash string
	var want []string
	for _, platform := range []string{"linux_amd64", "linux_arm64", "darwin_amd64", "darwin_arm64"} {
		h := p.serve(tf+platform+".zip", "terraform "+platform, 30)
		if platform == "linux_amd64" {
			tfHash = h
		}
		fmt.Fprintf(&tfList, "%s  terraform_99.0.0_%s.zip\n", h, platform)

		var archive bytes.Buffer
		z := zip.NewWriter(&archive)
		var lines string
		for _, name := range []string{"terraform-provider-aws_v98.0.0_x5", "LICENSE.txt"} {
			f, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.Write([]byte(name + platform)); err != nil {
				t.Fatal(err)
			}
			lines = hexSum(name+platform) + "  " + name + "\n" + lines // in order
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(lines))
		h = p.serve(aws+platform+".zip", archive.String(), 30)
		want = append(want, "h1:"+base64.StdEncoding.EncodeToString(sum[:]), "zh:"+h)
		fmt.Fprintf(&awsList, "%s  terraform-provider-aws_98.0.0_%s.zip\n", h, platform)
	}
	p.serve(tf+"SHA256SUMS", tfList.String(), 30)
	p.serve(aws+"SHA256SUMS", awsList.String(), 30)

	code, out := p.run()
	if code != 0 || strings.Count(out, "NOT RAISED: ") != 2 || !strings.Contains(out, "HCSEC-2026-64") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	p.unchanged("nobody named them")

	p.serve("www.hashicorp.com/.well-known/pgp-key.txt", "a key", 0)
	p.serve(tf+"SHA256SUMS.sig", "x", 30)
	p.serve(aws+"SHA256SUMS.sig", "x", 30)
	for why, says := range map[string]string{
		"no signature":     "[GNUPG:] NODATA 4",
		"a changed list":   "[GNUPG:] BADSIG C820C6D5CD27AB87 HashiCorp",
		"another key":      strings.Replace(goodSignature, "C874011F", "11111111", 1),
		"a key taken back": strings.Replace(goodSignature, "GOODSIG", "REVKEYSIG", 1),
	} {
		p.env = append(p.env, "GPG_SAYS="+says)
		if code, out := p.run("terraform"); code != 1 || !strings.Contains(out, "HashiCorp did not sign https://"+tf+"SHA256SUMS") {
			t.Errorf("%s: exit %d:\n%s", why, code, out)
		}
		p.unchanged(why)
	}
	p.env = append(p.env, "GPG_SAYS="+goodSignature)
	// The last download is wrong. If it changed some files by then, it could not run again.
	p.serve(tf+"darwin_arm64.zip", "something else", 30)
	if code, out := p.run("terraform"); code != 1 || !strings.Contains(out, "and its publisher's list says") {
		t.Errorf("a wrong last download: exit %d:\n%s", code, out)
	}
	p.unchanged("a wrong last download")
	p.serve(tf+"darwin_arm64.zip", "terraform darwin_arm64", 30)
	if code, out = p.run("terraform", "aws-provider"); code != 0 || strings.Contains(out, "NOT CHECKED") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	slices.Sort(want)
	for file, texts := range map[string][]string{
		updatedFiles[1]: {`TerraformVersion = "99.0.0"`, `TerraformSHA256 = "` + tfHash + `"`},
		updatedFiles[2]: {"install-terraform.sh 99.0.0 " + tfHash + "\n"},
		updatedFiles[3]: {`awsProviderVersion = "98.0.0"`},
		updatedFiles[4]: {"var awsProviderHashes = []string{\n\t\"" + strings.Join(want, "\",\n\t\"") + "\",\n}\n"},
		updatedFiles[5]: {`"version":"98.0.0"`},
	} {
		for _, text := range texts {
			if !strings.Contains(p.read(file), text) {
				t.Errorf("%s has no %s", file, text)
			}
		}
	}
}

func TestUpdateVersionsRaisesWhatHasNoHash(t *testing.T) {
	t.Parallel()
	p := newPublisher(t)
	p.serve("proxy.golang.org/golang.org/x/vuln/@v/list", "v99.0.0\nv99.1.0\n", 0)
	p.serve("proxy.golang.org/golang.org/x/vuln/@v/v99.0.0.info", `{"Time": "2020-01-02T03:04:05Z"}`, 0)
	p.serve("proxy.golang.org/golang.org/x/vuln/@v/v99.1.0.info", `{"Time": "`+time.Now().UTC().Format(time.RFC3339)+`"}`, 0)
	p.serve("pypi.org/pypi/cfn-lint/json", `{"releases": {
		"99.0.0": [{"upload_time": "2020-01-02T03:04:05", "yanked": false}],
		"99.1.0": [{"upload_time": "2020-01-02T03:04:05", "yanked": true}], "99.2.0": []}}`, 0)
	if code, out := p.run("govulncheck", "cfn-lint"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if !strings.Contains(p.read(updatedFiles[6]), "\nversion=v99.0.0\n") || !strings.Contains(p.read(updatedFiles[2]), "cfn-lint==99.0.0\n") {
		t.Errorf("not raised")
	}
}

// Those from the npm registry, whose hash of each file is in what it says of the package.
func TestUpdateVersionsRaisesAnNpmTool(t *testing.T) {
	t.Parallel()
	p := newPublisher(t)
	now := pinnedIn(t, updatedFiles[0], `(?m)^typescript (\S+)`)
	before := p.read(updatedFiles[0])
	for _, platform := range []string{"linux-x64", "linux-arm64", "darwin-x64", "darwin-arm64"} {
		p.npm("@typescript/typescript-"+platform, "99.0.0", "tsc "+platform, 8)
		p.npm("@typescript/typescript-"+platform, "99.1.0", "tsc "+platform, 2)
		p.npm("@typescript/typescript-"+platform, "100.0.0-dev.1", "tsc "+platform, 30)
	}
	if code, out := p.run("--check"); code != 10 || !strings.Contains(out, "- typescript "+now+": there is 99.0.0\n") || !strings.Contains(out, "typescript: 99.1.0 is less than a week old") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if code, out := p.run(); code != 0 || strings.Contains(out, "NOT CHECKED") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	got := p.read(updatedFiles[0])
	for platform, npm := range map[string]string{"linux_amd64": "linux-x64", "darwin_arm64": "darwin-arm64"} {
		want := "\ntypescript 99.0.0 " + platform + " " + hexSum("tsc "+npm) + " package/lib//tsc https://registry.npmjs.org/@typescript/typescript-" + npm + "/-/typescript-" + npm + "-99.0.0.tgz\n"
		if !strings.Contains(got, want) {
			t.Errorf("there is no line %s", want)
		}
	}
	if strings.Count(got, "\n") != strings.Count(before, "\n") {
		t.Error("lines came or went")
	}

	p = newPublisher(t)
	for _, platform := range []string{"linux-x64", "linux-arm64", "darwin-x64", "darwin-arm64"} {
		p.npm("@typescript/typescript-"+platform, "99.0.0", "tsc "+platform, 8)
	}
	p.serve("registry.npmjs.org/@typescript/typescript-darwin-arm64/-/typescript-darwin-arm64-99.0.0.tgz", "something else", 8)
	if code, out := p.run(); code != 1 || !strings.Contains(out, "is not the file that the npm registry has the hash of") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	p.unchanged("another file")
}

// Vite and the others go in a package.json, and pnpm makes the lock file again.
func TestUpdateVersionsRaisesWhatBuildsTypeScript(t *testing.T) {
	t.Parallel()
	p := newPublisher(t)
	now := pinnedIn(t, updatedFiles[8], `"vite": "(.*)"`)
	pnpm := filepath.Join(p.repo, "pnpm")
	p.put(filepath.Join(p.repo, "internal/pipeline/static/scripts/install-tool.sh"), "#!/bin/sh\n[ \"$1\" = pnpm ] && echo "+pnpm+"\n", 0o755)
	p.put(pnpm, "#!/bin/sh\n[ -z \"$WEB$GPG_SAYS\" ] || exit 9\necho \"pnpm $*\" >"+p.web+"/pnpm\ncd \"$2\" && cat pnpm-workspace.yaml >"+p.web+"/settings\n"+
		"printf \"lockfileVersion: '9.0'\\n\\nimporters:\\n\\n  .:\\n    dependencies:\\n      vite:\\n        specifier: 99.0.0\\n        version: $(jq -r .dependencies.vite package.json)\\n\" >pnpm-lock.yaml\n", 0o755)
	p.npm("vite", "99.0.0", "x", 8)
	if code, out := p.run("--check"); code != 10 || !strings.Contains(out, "- vite "+now+": there is 99.0.0\n") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	p.unchanged("a question")
	if code, out := p.run(); code != 0 || !strings.Contains(out, "raised vite from "+now+" to 99.0.0\n") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if pkg, lock := p.read(updatedFiles[8]), p.read(updatedFiles[9]); !strings.Contains(pkg, `"vite": "99.0.0"`) || !strings.Contains(lock, "version: 99.0.0\n") {
		t.Errorf("%s\n%s", pkg, lock)
	}
	settings, _ := os.ReadFile(filepath.Join(p.web, "settings"))
	calls, _ := os.ReadFile(filepath.Join(p.web, "pnpm"))
	if !strings.Contains(string(settings), "minimumReleaseAge: 10080\n") || strings.Contains(string(settings), "minimumReleaseAgeExclude") || !strings.Contains(string(calls), "install --lockfile-only --ignore-scripts") {
		t.Errorf("%s\n%s", calls, settings)
	}

	// What pnpm makes has to be what the check of projects takes, and else nothing changes.
	was := p.read(updatedFiles[9])
	p.put(pnpm, "#!/bin/sh\ncd \"$2\" && echo 'x: git+https://example.com' >pnpm-lock.yaml\n", 0o755)
	if code, out := p.run("npm-lock"); code != 1 || !strings.Contains(out, "rdk's own check refuses") || p.read(updatedFiles[9]) != was {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// The package and the image with its browser go together, or not at all.
func TestUpdateVersionsRaisesPlaywright(t *testing.T) {
	t.Parallel()
	p := newPublisher(t)
	now := pinnedIn(t, updatedFiles[10], `"@playwright/test": "(.*)"`)
	pnpm := filepath.Join(p.repo, "pnpm")
	p.put(filepath.Join(p.repo, "internal/pipeline/static/scripts/install-tool.sh"), "#!/bin/sh\n[ \"$1\" = pnpm ] && echo "+pnpm+"\n", 0o755)
	p.put(pnpm, "#!/bin/sh\ncd \"$2\" && cat pnpm-workspace.yaml >"+p.web+"/settings\n"+
		"printf \"lockfileVersion: '9.0'\\n\\nimporters:\\n\\n  .:\\n    dependencies:\\n      '@playwright/test':\\n        specifier: 99.0.0\\n        version: 99.0.0\\n\" >pnpm-lock.yaml\n", 0o755)
	p.npm("@playwright/test", "99.0.0", "x", 2)
	if code, out := p.run("playwright"); code != 0 || !strings.Contains(out, "playwright: 99.0.0 is less than a week old, so it waits") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if code, out := p.run("playwright", "--now"); code != 1 || !strings.Contains(out, "there is no image of Playwright 99.0.0 yet") {
		t.Errorf("no image: exit %d:\n%s", code, out)
	}
	const image = "mcr.microsoft.com/v2/playwright/manifests/v99.0.0-noble"
	p.serve(image, `{"manifests": [{"platform": {"os": "linux", "architecture": "amd64"}}]}`, 2)
	if code, out := p.run("playwright", "--now"); code != 1 || !strings.Contains(out, "one for arm64") {
		t.Errorf("an image for one platform: exit %d:\n%s", code, out)
	}
	p.unchanged("no image")
	hash := p.serve(image, `{"manifests": [{"platform": {"os": "linux", "architecture": "amd64"}}, {"platform": {"os": "linux", "architecture": "arm64"}}]}`, 2)
	if code, out := p.run("playwright", "--now"); code != 0 || !strings.Contains(out, "raised playwright from "+now+" to 99.0.0\n") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	lib := p.read(updatedFiles[7])
	if !strings.Contains(lib, "\nplaywright_version=99.0.0\n# shellcheck disable=SC2034 # browser-tests.sh uses it\nplaywright_image=mcr.microsoft.com/playwright@sha256:"+hash+"\n") || !strings.Contains(p.read(updatedFiles[10]), `"@playwright/test": "99.0.0"`) || !strings.Contains(p.read(updatedFiles[11]), "version: 99.0.0\n") {
		t.Errorf("not all of it was raised:\n%s", lib)
	}
	settings, _ := os.ReadFile(filepath.Join(p.web, "settings"))
	if !strings.HasSuffix(string(settings), "minimumReleaseAgeExclude:\n  - '@playwright/test@99.0.0'\n  - 'playwright@99.0.0'\n  - 'playwright-core@99.0.0'\n") {
		t.Errorf("%s", settings)
	}
}

func TestUpdateVersionsRaisesTheImageOfNode(t *testing.T) {
	t.Parallel()
	now, digest, other := pinnedIn(t, updatedFiles[7], `(?m)^node_version=(.*)$`), pinnedIn(t, updatedFiles[7], `(?m)^node_image=.*@sha256:(.*)$`), strings.Repeat("a1", 32)
	for why, tt := range map[string]struct {
		version, digest string
		days            int
		want            bool
	}{
		"nothing new":      {now, digest, 30, false},
		"a new version":    {"24.99.0", other, 8, true},
		"made again":       {now, other, 8, true},
		"made yesterday":   {now, other, 1, false},
		"new last evening": {"24.99.0", other, 1, false},
	} {
		p := newPublisher(t)
		p.node(tt.version, tt.digest, tt.days)
		code, out := p.run("node-image")
		if code != 0 {
			t.Errorf("%s: exit %d:\n%s", why, code, out)
		}
		if !tt.want {
			p.unchanged(why)
			continue
		}
		if got := p.read(updatedFiles[7]); !strings.Contains(got, "\nnode_version="+tt.version+"\n") || !strings.Contains(got, "@sha256:"+tt.digest+"\n") || strings.Contains(got, digest) {
			t.Errorf("%s: not raised:\n%s", why, out)
		}
	}
	p := newPublisher(t)
	p.serve("hub.docker.com/v2/repositories/library/node/tags/"+now+"-slim", `{"digest": "x"}`, 0)
	if code, out := p.run("node-image"); code != 1 || !strings.Contains(out, "is not what this expects") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	p.unchanged("a strange answer")
}

// The workflow's script: no answer leaves the issue as it is.
func TestVersionsIssue(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		status, says, asks string
		code               int
	}{
		{"0", "", "versions --close Everything is at its latest version.", 0},
		{"10", "- a 1: there is 2", "versions Newer versions of what rdk pins", 0},
		{"1", "::error::the versions could not be asked for", "", 1},
	} {
		dir := t.TempDir()
		p := &publisher{t: t}
		script, err := os.ReadFile("scripts/versions-issue.sh")
		if err != nil {
			t.Fatal(err)
		}
		p.put(filepath.Join(dir, "scripts/versions-issue.sh"), string(script), 0o755)
		p.put(filepath.Join(dir, "scripts/update-versions.sh"), "#!/bin/sh\necho '- a 1: there is 2'\nexit "+tt.status+"\n", 0o755)
		p.put(filepath.Join(dir, "internal/pipeline/static/scripts/keep-issue.sh"), "#!/bin/sh\necho \"$*\" >kept\n[ ! -f \"$3\" ] || cat \"$3\" >>kept\n", 0o755)
		cmd := exec.Command(filepath.Join(dir, "scripts/versions-issue.sh"))
		out, _ := cmd.CombinedOutput()
		kept, _ := os.ReadFile(filepath.Join(dir, "kept"))
		if cmd.ProcessState.ExitCode() != tt.code || !strings.Contains(string(out), tt.says) || !strings.HasPrefix(string(kept), tt.asks) || (tt.asks == "") != (len(kept) == 0) {
			t.Errorf("%s: exit %d:\n%s\nkept:\n%s", tt.status, cmd.ProcessState.ExitCode(), out, kept)
		}
		if tt.status == "10" && !strings.Contains(string(kept), "\n- a 1: there is 2\n\nRead the release notes") {
			t.Errorf("the issue:\n%s", kept)
		}
	}
}
