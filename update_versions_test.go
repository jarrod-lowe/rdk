package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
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
out= head= url=
while [ $# -gt 0 ]; do
  case $1 in
  --output) out=$2; shift ;;
  --head) head=1 ;;
  --proto | --proto-redir | --retry | --connect-timeout | --max-time | --write-out) shift ;;
  --*) ;;
  *) url=$1 ;;
  esac
  shift
done
echo "${head:+HEAD }$url" >>"$WEB/calls"
file=$WEB/${url#https://}
if [ -n "$FAKE_CODE" ]; then code=$FAKE_CODE; elif [ -f "$file" ]; then code=200; else code=404; fi
if [ -n "$head" ]; then
  # A redirect first, as GitHub does.
  printf 'HTTP/2 302\r\nLast-Modified: Thu, 01 Jan 1970 00:00:00 GMT\r\n\r\nHTTP/2 %s\r\nlast-modified: %s\r\n\r\n' "$code" "$(cat "$file.date" 2>/dev/null)" >"$out"
  printf '%s' "$code"
elif [ "$code" = 200 ]; then
  cp "$file" "$out"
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
	for _, f := range append([]string{"scripts/update-versions.sh", "scripts/versions-issue.sh"}, updatedFiles...) {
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
	for line := range strings.Lines(p.read("internal/pipeline/static/scripts/tools.txt")) {
		if f := strings.Fields(line); f[0] != "#" {
			if m := regexp.MustCompile(`^https://github\.com/[^/]+/([^/]+)/`).FindStringSubmatch(f[5]); m != nil {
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
