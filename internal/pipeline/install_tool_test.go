package pipeline

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// toolRow is a line of tools.txt.
type toolRow struct{ name, version, platform, hash, member, url string }

func toolTable(t *testing.T) []toolRow {
	t.Helper()
	b, err := os.ReadFile("static/scripts/tools.txt")
	if err != nil {
		t.Fatal(err)
	}
	var rows []toolRow
	for line := range strings.Lines(string(b)) {
		if strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 6 {
			t.Fatalf("a line of tools.txt has %d columns: %s", len(f), line)
		}
		rows = append(rows, toolRow{f[0], f[1], f[2], f[3], f[4], f[5]})
	}
	return rows
}

func TestToolTable(t *testing.T) {
	t.Parallel()
	platforms, versions, hashes := map[string][]string{}, map[string]string{}, map[string]string{}
	for _, r := range toolTable(t) {
		platforms[r.name] = append(platforms[r.name], r.platform)
		if v := versions[r.name]; v != "" && v != r.version {
			t.Errorf("%s has two versions, %s and %s", r.name, v, r.version)
		}
		versions[r.name] = r.version
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(r.hash) {
			t.Errorf("%s for %s: %q is not a SHA-256 hash", r.name, r.platform, r.hash)
		}
		if other := hashes[r.hash]; other != "" {
			t.Errorf("%s and %s have the same hash", other, r.url)
		}
		hashes[r.hash] = r.url
		if !regexp.MustCompile(`^https://(github\.com|releases\.hashicorp\.com|registry\.npmjs\.org)/`).MatchString(r.url) {
			t.Errorf("%s comes from %s", r.name, r.url)
		}
		if !strings.Contains(r.url, r.version) {
			t.Errorf("%s %s comes from a URL of another version: %s", r.name, r.version, r.url)
		}
		if r.name == "terraform" && r.platform == "linux_amd64" && r.hash != TerraformSHA256 {
			t.Errorf("Terraform's hash is %s here, and %s for the plan and apply jobs", r.hash, TerraformSHA256)
		}
	}
	if versions["terraform"] != TerraformVersion {
		t.Errorf("Terraform is %s here, and %s for the plan and apply jobs", versions["terraform"], TerraformVersion)
	}
	for name, got := range platforms {
		slices.Sort(got)
		if want := []string{"darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64"}; !slices.Equal(got, want) {
			t.Errorf("%s is there for %v, want %v", name, got, want)
		}
	}
	// Every tool that a check asks for is there, and no other.
	asked := map[string]bool{}
	scripts, _ := filepath.Glob("static/scripts/checks/*.sh")
	scripts = append(scripts, "static/scripts/packages-lib.sh")
	for _, s := range scripts {
		b, err := os.ReadFile(s)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`\$\(tool ([a-z0-9-]+)\)`).FindAllStringSubmatch(string(b), -1) {
			asked[m[1]] = true
		}
	}
	if got, want := keys(asked), keys(versions); !slices.Equal(got, want) {
		t.Errorf("the checks ask for %v, and tools.txt has %v", got, want)
	}
}

// toolSandbox serves one small archive as a tool called thing, which says "the real
// thing" if it is run, and puts its hash in tools.txt.
func toolSandbox(t *testing.T, ext string) (*sandbox, string) {
	t.Helper()
	s := newSandbox(t, sample())
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "thing-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := testfile.Write(filepath.Join(src, "thing-1", "thing"), []byte("#!/bin/sh\necho the real thing\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	served, member := filepath.Join(t.TempDir(), "served"), "thing-1/thing"
	var cmd *exec.Cmd
	switch ext {
	case ".tar.gz":
		cmd = exec.Command("tar", "-czf", served, "-C", src, "thing-1")
	case ".tar.xz":
		cmd = exec.Command("tar", "-cJf", served, "-C", src, "thing-1")
	case ".tgz": // the tool needs what is beside it
		member = "thing-1//thing"
		if err := os.WriteFile(filepath.Join(src, "thing-1", "beside"), []byte("it is here\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd = exec.Command("tar", "-czf", served, "-C", src, "thing-1")
	case ".zip":
		served += ".zip"
		cmd = exec.Command("python3", "-I", "-c", "import sys,zipfile; zipfile.ZipFile(sys.argv[1],'w').write(sys.argv[2],'thing-1/thing')", served, filepath.Join(src, "thing-1", "thing"))
	default:
		member = "-"
		cmd = exec.Command("cp", filepath.Join(src, "thing-1", "thing"), served)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("cannot make a %s here: %v\n%s", ext, err, out)
	}
	b, err := os.ReadFile(served)
	if err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(b))
	s.write("rdk-managed/pipeline/tools.txt", "# a comment\nother 1 linux_amd64 00 - https://example.com/other\n"+
		"thing 1 darwin_arm64 00 - https://example.com/mac\nthing 1 linux_amd64 "+sum+" "+member+" https://example.com/thing"+ext+"\n")
	for name, body := range map[string]string{
		"uname": "#!/bin/sh\ncase $1 in -s) echo \"${FAKE_OS:-Linux}\" ;; *) echo \"${FAKE_ARCH:-x86_64}\" ;; esac\n",
		"curl": `#!/bin/sh
echo "curl $*" >> "$CALLS"
[ -z "${FAKE_CURL_FAIL:-}" ] || exit 22
while [ "$1" != --output ]; do shift; done
cp "$FAKE_ARCHIVE" "$2"
`,
	} {
		if err := testfile.Write(filepath.Join(s.bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.set("FAKE_ARCHIVE=" + served)
	return s, sum
}

// One that needs the files beside it gets the whole directory, and another version, or another
// download, a directory of its own.
func TestInstallToolKeepsADirectory(t *testing.T) {
	t.Parallel()
	s, sum := toolSandbox(t, ".tgz")
	got, said, err := s.installTool("thing")
	dir := filepath.Join(s.tmp, "rdk-tools", "thing-1-"+sum)
	if err != nil || got != filepath.Join(dir, "thing")+"\n" {
		t.Fatalf("%v: %q\n%s", err, got, said)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "beside")); err != nil || string(b) != "it is here\n" {
		t.Errorf("%v: %q", err, b)
	}
	if again, _, err := s.installTool("thing"); err != nil || again != got || strings.Count(s.log(), "curl") != 1 {
		t.Errorf("the second time: %v %q\n%s", err, again, s.log())
	}
	if left, _ := filepath.Glob(filepath.Join(s.tmp, "rdk-tools", ".new.*")); len(left) != 0 {
		t.Errorf("files are left: %v", left)
	}
}

// installTool runs install-tool.sh with its two outputs apart.
func (s *sandbox) installTool(args ...string) (path, said string, err error) {
	cmd := exec.Command(filepath.Join(s.repo, "rdk-managed", "pipeline", "install-tool.sh"), args...)
	cmd.Env = append(os.Environ(), s.env...)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	return stdout.String(), stderr.String(), err
}

func TestInstallToolUnpacksEverySortOfDownload(t *testing.T) {
	t.Parallel()
	for _, ext := range []string{".tar.gz", ".tar.xz", ".zip", ""} {
		t.Run("thing"+ext, func(t *testing.T) {
			s, sum := toolSandbox(t, ext)
			got, said, err := s.installTool("thing")
			want := filepath.Join(s.tmp, "rdk-tools", "thing-1-"+sum, "thing")
			if err != nil || got != want+"\n" {
				t.Fatalf("%v: %q, want %q\n%s", err, got, want, said)
			}
			if out, err := exec.Command(want).CombinedOutput(); err != nil || string(out) != "the real thing\n" {
				t.Errorf("the tool: %v\n%s", err, out)
			}
			mustContain(t, "calls", s.log(), "--retry 4 --retry-all-errors", "--proto =https --proto-redir =https", "https://example.com/thing"+ext)
			// It is there now, so nothing is downloaded.
			if again, _, err := s.installTool("thing"); err != nil || again != got || strings.Count(s.log(), "curl") != 1 {
				t.Errorf("the second time: %v %q\n%s", err, again, s.log())
			}
			if left, _ := filepath.Glob(filepath.Join(s.tmp, "rdk-tools", ".new.*")); len(left) != 0 {
				t.Errorf("files are left: %v", left)
			}
		})
	}
}

// What came from somewhere else is not unpacked, and so not run.
func TestInstallToolRefuses(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		prepare func(s *sandbox)
		args    []string
		want    string
	}{
		"another hash": {func(s *sandbox) {
			s.write("rdk-managed/pipeline/tools.txt", "thing 1 linux_amd64 "+strings.Repeat("0", 64)+" thing-1/thing https://example.com/thing.tar.gz\n")
		}, []string{"thing"}, "it was not run"},
		"a failed download":   {func(s *sandbox) { s.set("FAKE_CURL_FAIL=1") }, []string{"thing"}, "could not download thing 1"},
		"an unknown tool":     {nil, []string{"nope"}, "rdk has no nope for linux_amd64"},
		"an unknown computer": {func(s *sandbox) { s.set("FAKE_ARCH=riscv64") }, []string{"thing"}, "rdk has no thing for linux_riscv64"},
		"another system":      {func(s *sandbox) { s.set("FAKE_OS=FreeBSD") }, []string{"thing"}, "rdk has no thing for FreeBSD_amd64"},
		"no name":             {nil, nil, "usage"},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := toolSandbox(t, ".tar.gz")
			if tt.prepare != nil {
				tt.prepare(s)
			}
			got, said, err := s.installTool(tt.args...)
			if err == nil || got != "" || !strings.Contains(said, tt.want) {
				t.Errorf("%v: %q, want a failure with %q:\n%s", err, got, tt.want, said)
			}
			if left, _ := filepath.Glob(filepath.Join(s.tmp, "rdk-tools", "*")); len(left) != 0 {
				t.Errorf("something was unpacked or left: %v", left)
			}
			if left, _ := filepath.Glob(filepath.Join(s.tmp, "rdk-tools", ".new.*")); len(left) != 0 {
				t.Errorf("something was left: %v", left)
			}
		})
	}
}

// macOS has no sha256sum, and names its processor in another way.
func TestInstallToolOnAMac(t *testing.T) {
	t.Parallel()
	s, sum := toolSandbox(t, ".tar.gz")
	real, err := exec.LookPath("sha256sum")
	if err != nil {
		t.Skip("sha256sum is not installed")
	}
	s.write("rdk-managed/pipeline/tools.txt", "thing 1 darwin_arm64 "+sum+" thing-1/thing https://example.com/thing.tar.gz\n")
	bin := t.TempDir()
	for _, tool := range []string{"bash", "env", "dirname", "mktemp", "rm", "cat", "tar", "gzip", "mkdir", "mv", "chmod", "cp"} {
		p := filepath.Join("/bin", tool) // not a wrapper for it that is first on the PATH
		if _, err := os.Stat(p); err != nil {
			if p, err = exec.LookPath(tool); err != nil {
				t.Skipf("%s is not installed", tool)
			}
		}
		if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	shasum := "#!/bin/sh\n[ \"$1 $2\" = '-a 256' ] || exit 9\nexec " + real + "\n"
	if err := testfile.Write(filepath.Join(bin, "shasum"), []byte(shasum), 0o755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	// On a laptop: kept in the user's cache, and not in RUNNER_TEMP.
	s.set("FAKE_OS=Darwin", "FAKE_ARCH=arm64", "PATH="+s.bin+":"+bin, "RUNNER_TEMP=", "XDG_CACHE_HOME=", "HOME="+home)
	got, said, err := s.installTool("thing")
	if want := filepath.Join(home, ".cache", "rdk", "tools", "thing-1-"+sum, "thing") + "\n"; err != nil || got != want {
		t.Errorf("%v: %q, want %q\n%s", err, got, want, said)
	}
	s.set("XDG_CACHE_HOME=" + filepath.Join(home, "other"))
	if got, said, err := s.installTool("thing"); err != nil || !strings.HasPrefix(got, filepath.Join(home, "other", "rdk", "tools")) {
		t.Errorf("%v: %q, want it in XDG_CACHE_HOME\n%s", err, got, said)
	}
}

// Two checks can want the same tool, and neither may see half of it.
func TestInstallToolManyAtOnce(t *testing.T) {
	t.Parallel()
	for _, ext := range []string{".tar.gz", ".tgz"} {
		t.Run(ext, func(t *testing.T) { manyAtOnce(t, ext) })
	}
}

func manyAtOnce(t *testing.T, ext string) {
	s, _ := toolSandbox(t, ext)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			got, said, err := s.installTool("thing")
			if err != nil {
				t.Errorf("%v\n%s", err, said)
				return
			}
			if out, err := exec.Command(strings.TrimSpace(got)).CombinedOutput(); err != nil || string(out) != "the real thing\n" {
				t.Errorf("the tool: %v\n%s", err, out)
			}
		})
	}
	wg.Wait()
	if left, _ := filepath.Glob(filepath.Join(s.tmp, "rdk-tools", "*", ".new.*")); len(left) != 0 {
		t.Errorf("one is inside another: %v", left)
	}
}
