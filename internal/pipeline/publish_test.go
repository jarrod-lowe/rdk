package pipeline

import (
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// fakeS3 is an aws with one bucket in files: $FAKE_S3 has a file for each object, whose name is
// the object's in base64. It knows only what the deploy role may do with files, and refuses
// everything else, as AWS would. $FAKE_REFUSED is part of a call that is refused, and
// $FAKE_REFUSALS, if it is there, a file with a line for each time that this still happens.
const fakeS3 = `#!/bin/sh
printf '%s\n' "aws $*" >> "$CALLS"
fail() { echo "An error occurred ($1) when calling the operation: no" >&2; exit 254; }
case "$1 $2" in
"sts get-caller-identity") echo "$FAKE_LOGIN"; exit 0 ;;
"s3api list-objects-v2" | "s3api put-object" | "s3api delete-object") call=$2 ;;
*) printf '%s\n' "not a call for the deploy role: $*" >> "$CALLS"; fail AccessDenied ;;
esac
if [ -n "$FAKE_REFUSED" ]; then
  case "$*" in *"$FAKE_REFUSED"*)
    if [ -z "${FAKE_REFUSALS:-}" ]; then fail "${FAKE_CODE:-AccessDenied}"; fi
    if [ -s "$FAKE_REFUSALS" ]; then sed 1d "$FAKE_REFUSALS" > "$FAKE_REFUSALS.left"; mv "$FAKE_REFUSALS.left" "$FAKE_REFUSALS"; fail AccessDenied; fi ;;
  esac
fi
bucket= key= body= type= cache=
for a in "$@"; do
  case "$last" in
  --bucket) bucket=$a ;; --key) key=$a ;; --body) body=$a ;; --content-type) type=$a ;; --cache-control) cache=$a ;;
  --cli-input-json) bucket=$(printf %s "$a" | jq -r .Bucket); key=$(printf %s "$a" | jq -j '.Key + "."'); key=${key%.} ;;
  esac
  last=$a
done
[ "$bucket" = "$FAKE_BUCKET" ] || fail NoSuchBucket
file=$FAKE_S3/$(printf %s "$key" | base64 | tr -d '\n' | tr '/+' '_-')
case $call in
list-objects-v2)
  [ -n "$(ls "$FAKE_S3")" ] || exit 0
  find "$FAKE_S3" -type f -exec cat {} + | jq -s '{Contents: map({Key, LastModified, Size: 0}), RequestCharged: null}' ;;
put-object)
  if [ -n "$body" ]; then text=$(cat "$body") || exit 252; else text=; fi
  jq -n --arg key "$key" --arg at "$(date -u +%Y-%m-%dT%H:%M:%S+00:00)" --arg type "$type" --arg cache "$cache" --arg text "$text" \
    '{Key: $key, LastModified: $at, Type: $type, Cache: $cache, Text: $text}' > "$file.new.$$" && mv "$file.new.$$" "$file" ;;
delete-object) rm -f "$file" ;;
esac
`

const (
	forEver = "public, max-age=31536000, immutable"
	noCache = "no-cache"
	rdkMark = ".rdk/published"
)

type object struct{ Key, LastModified, Type, Cache, Text string }

// appRepo is a repository whose app web is built, and whose bucket is empty.
func appRepo(t *testing.T, build ...string) *sandbox {
	t.Helper()
	spec := sample()
	spec.PublishedApps = []schema.PublishedApp{{Name: "web", Bucket: "site-files", KeepOldFilesDays: 30}}
	s := newSandbox(t, spec)
	s.useS3("acme-dev-site-files-" + account + "-ap-southeast-2-an")
	s.write("rdk-managed/terraform/environments/dev.tfvars.json",
		`{"names": {"site-files": {"name": "acme-dev-site-files-{account}-{region}-an"}, "admin-files": {"name": "acme-dev-admin-files"}, "people": {"name": "acme-dev-people"}}}`)
	s.build("web", build...)
	return s
}

func (s *sandbox) useS3(bucket string) {
	s.t.Helper()
	for name, body := range map[string]string{"aws": fakeS3, "sleep": "#!/bin/sh\necho \"sleep $*\" >> \"$CALLS\"\n"} {
		if err := testfile.Write(filepath.Join(s.bin, name), []byte(body), 0o755); err != nil {
			s.t.Fatal(err)
		}
	}
	s.set("FAKE_S3="+s.t.TempDir(), "FAKE_BUCKET="+bucket, "FAKE_REFUSED=", "FAKE_LOGIN="+account)
}

// build replaces what the build job made of an app. Each file has its own name in it.
func (s *sandbox) build(app string, files ...string) {
	s.t.Helper()
	dir := filepath.Join(s.repo, ".rdk/typescript", app)
	if err := os.RemoveAll(dir); err != nil {
		s.t.Fatal(err)
	}
	for _, f := range files {
		s.write(filepath.Join(".rdk/typescript", app, f), f)
	}
}

func (s *sandbox) s3() string {
	for _, kv := range slices.Backward(s.env) {
		if dir, ok := strings.CutPrefix(kv, "FAKE_S3="); ok {
			return dir
		}
	}
	s.t.Fatal("there is no bucket")
	return ""
}

// has puts an object in the bucket, as it was written some days ago.
func (s *sandbox) has(key string, daysAgo int) {
	s.t.Helper()
	b, err := json.Marshal(object{Key: key, LastModified: time.Now().UTC().AddDate(0, 0, -daysAgo).Format("2006-01-02T15:04:05+00:00")})
	if err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.s3(), base64.URLEncoding.EncodeToString([]byte(key))), b, 0o644); err != nil {
		s.t.Fatal(err)
	}
}

// replaced is the mark of a file that a newer version replaced some days ago.
func replaced(name string, daysAgo int) string {
	return ".rdk/replaced/" + time.Now().UTC().AddDate(0, 0, -daysAgo).Format(time.DateOnly) + "/" + name
}

func (s *sandbox) objects() map[string]object {
	s.t.Helper()
	files, err := os.ReadDir(s.s3())
	if err != nil {
		s.t.Fatal(err)
	}
	out := map[string]object{}
	for _, f := range files {
		var o object
		if err := json.Unmarshal([]byte(s.file(filepath.Join(s.s3(), f.Name()))), &o); err != nil {
			s.t.Fatal(f.Name(), err)
		}
		out[o.Key] = o
	}
	return out
}

func (s *sandbox) wantObjects(what string, want ...string) {
	s.t.Helper()
	got := slices.Sorted(maps.Keys(s.objects()))
	if slices.Sort(want); !slices.Equal(got, want) {
		s.t.Errorf("%s: the bucket has\n%q, want\n%q", what, got, want)
	}
}

// onlyAllowedCalls checks that nothing was asked of AWS that the deploy role is refused.
func (s *sandbox) onlyAllowedCalls() {
	s.t.Helper()
	allowed := regexp.MustCompile(`^aws (s3api (list-objects-v2|put-object|delete-object) .*--region ap-southeast-2 |sts get-caller-identity )`)
	n := 0
	for line := range strings.Lines(s.log()) {
		if strings.HasPrefix(line, "aws ") {
			n++
			if !allowed.MatchString(line) {
				s.t.Errorf("the deploy role may not do this: %s", line)
			}
		}
	}
	if n == 0 || strings.Contains(s.log(), "not a call for the deploy role") {
		s.t.Errorf("%d calls:\n%s", n, s.log())
	}
}

// puts is the files of the app that were uploaded, in that order.
func (s *sandbox) puts() []string {
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^aws s3api put-object .*--key (.*?) --body `).FindAllStringSubmatch(s.log(), -1) {
		out = append(out, m[1])
	}
	return out
}

func TestPublishAnApp(t *testing.T) {
	t.Parallel()
	s := appRepo(t, "index.html", "icon.svg", "service-worker.js", "assets/index-B1x_9.js", "assets/index-C2.css", "assets/deep/font-D3.woff2", "about/index.html", ".well-known/security.txt", ".DS_Store")
	s.set("GITHUB_ACTIONS=true")
	code, out := s.run("publish.sh", "dev")
	if code != 0 || strings.Contains(out, "::") {
		t.Fatalf("%d\n%s\n%s", code, out, s.log())
	}
	got := s.objects()
	s.wantObjects("the first time", rdkMark, "index.html", "icon.svg", "service-worker.js", "assets/index-B1x_9.js", "assets/index-C2.css", "assets/deep/font-D3.woff2", "about/index.html", ".well-known/security.txt")
	for key, cache := range map[string]string{"index.html": noCache, "icon.svg": noCache, "service-worker.js": noCache, "about/index.html": noCache,
		"assets/index-B1x_9.js": forEver, "assets/index-C2.css": forEver, "assets/deep/font-D3.woff2": forEver} {
		if got[key].Cache != cache || got[key].Text != key {
			t.Errorf("%s: %+v, want %s", key, got[key], cache)
		}
	}
	if got[rdkMark].Text != "" {
		t.Errorf("the mark: %+v", got[rdkMark])
	}

	// The files with a hash, then those that keep their names, and the start page alone at the end.
	order := s.puts()
	stage := func(name string) int {
		switch {
		case strings.HasPrefix(name, "assets/"):
			return 0
		case name == "index.html":
			return 2
		}
		return 1
	}
	if !slices.IsSortedFunc(order, func(a, b string) int { return stage(a) - stage(b) }) || order[len(order)-1] != "index.html" || len(order) != 8 {
		t.Errorf("uploaded in this order: %q", order)
	}
	first, _, _ := strings.Cut(s.log()[strings.Index(s.log(), "put-object"):], "\n")
	if !strings.Contains(first, "--key "+rdkMark+" ") {
		t.Errorf("the first upload is not the mark: %s", first)
	}
	s.onlyAllowedCalls()
	mustContain(t, "output", out, "published web to dev: 8 files\n")

	// Again: the same files, and nothing is old.
	if code, out := s.run("publish.sh", "dev"); code != 0 || len(s.objects()) != len(got) || strings.Contains(s.log(), "delete-object") {
		t.Errorf("again: %d\n%s", code, out)
	}
	s.onlyAllowedCalls()
}

// The type is rdk's own, and not the computer's.
func TestTheTypesOfFiles(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"a.html": "text/html; charset=utf-8", "a.js": "text/javascript; charset=utf-8", "a.mjs": "text/javascript; charset=utf-8", "a.css": "text/css; charset=utf-8",
		"a.txt": "text/plain; charset=utf-8", "a.xml": "text/xml; charset=utf-8", "a.json": "application/json", "a.map": "application/json", "a.webmanifest": "application/manifest+json",
		"a.svg": "image/svg+xml", "a.png": "image/png", "a.jpg": "image/jpeg", "a.jpeg": "image/jpeg", "a.webp": "image/webp", "a.avif": "image/avif", "a.gif": "image/gif", "a.ico": "image/x-icon",
		"a.woff2": "font/woff2", "a.woff": "font/woff", "a.wasm": "application/wasm", "a.pdf": "application/pdf",
		"UPPER.PNG": "image/png", "x.js/apple-app-site-association": "application/octet-stream", "a.xyz": "application/octet-stream",
	}
	for _, pipeline := range []string{"true", ""} {
		s := appRepo(t, append(slices.Collect(maps.Keys(want)), "index.html")...)
		s.set("GITHUB_ACTIONS=" + pipeline)
		code, out := s.run("publish.sh", "dev")
		if code != 0 {
			t.Fatalf("%d\n%s", code, out)
		}
		for key, typ := range want {
			if got := s.objects()[key].Type; got != typ {
				t.Errorf("%s: %q, want %q", key, got, typ)
			}
			says := strings.Contains(out, "what sort of file "+key+" is")
			if says != (typ == "application/octet-stream") {
				t.Errorf("%s: a warning: %v\n%s", key, says, out)
			}
		}
		if warnings := strings.Count(out, "::warning::"); (warnings == 2) != (pipeline == "true") {
			t.Errorf("%d annotations:\n%s", warnings, out)
		}
	}
}

func TestABucketThatIsNotOurs(t *testing.T) {
	t.Parallel()
	for name, files := range map[string][]string{"a file": {"holiday.jpg"}, "a page": {"index.html"}, "marks alone": {replaced("a", 3)}} {
		s := appRepo(t, "index.html", "a.js")
		for _, f := range files {
			s.has(f, 3)
		}
		code, out := s.run("publish.sh", "dev")
		if code == 0 || !strings.Contains(out, "error: the bucket site-files of dev already has files (1)") || !strings.Contains(out, "on purpose") || !strings.Contains(out, "Find out what they are") {
			t.Errorf("%s: %d\n%s", name, code, out)
		}
		mustNotContain(t, name, strings.ToLower(out), "delete them", "holiday.jpg", "remove them")
		mustNotContain(t, name, s.log(), "put-object", "delete-object")
		s.wantObjects(name, files...)
	}
	// After a first time that stopped halfway, the mark is there.
	s := appRepo(t, "index.html", "a.js")
	s.has(rdkMark, 0)
	s.has("assets/x-1.js", 0)
	if code, out := s.run("publish.sh", "dev"); code != 0 {
		t.Errorf("%d\n%s", code, out)
	}
}

func TestFilesOfOlderVersions(t *testing.T) {
	t.Parallel()
	s := appRepo(t, "index.html", "assets/a-1.js", "assets/both-1.css", "old name.txt", "ünï.txt")
	publish := func(what string) string {
		t.Helper()
		code, out := s.run("publish.sh", "dev")
		if code != 0 {
			t.Fatalf("%s: %d\n%s", what, code, out)
		}
		s.onlyAllowedCalls()
		return out
	}
	publish("the first version")

	s.build("web", "index.html", "assets/a-2.js", "assets/both-1.css")
	if out := publish("the second"); !strings.Contains(out, "3 marked, to be deleted after 30 days, and 0 deleted") {
		t.Error(out)
	}
	second := []string{rdkMark, "index.html", "assets/a-1.js", "assets/a-2.js", "assets/both-1.css", "old name.txt", "ünï.txt",
		replaced("assets/a-1.js", 0), replaced("old name.txt", 0), replaced("ünï.txt", 0)}
	s.wantObjects("the second", second...)
	if o := s.objects()[replaced("old name.txt", 0)]; o.Text != "" {
		t.Errorf("%+v", o)
	}
	publish("the second again")
	s.wantObjects("the second again", second...)

	// Back to the first version: its files are current, and those of the second are old.
	s.build("web", "index.html", "assets/a-1.js", "assets/both-1.css", "old name.txt", "ünï.txt")
	publish("a revert")
	s.wantObjects("a revert", rdkMark, "index.html", "assets/a-1.js", "assets/a-2.js", "assets/both-1.css", "old name.txt", "ünï.txt", replaced("assets/a-2.js", 0))
}

func TestOldFilesAreDeletedInTime(t *testing.T) {
	t.Parallel()
	const odd = "file://a b\n::error::ü"
	s := appRepo(t, "index.html", "assets/now-1.js")
	s.set("GITHUB_ACTIONS=true")
	s.has(rdkMark, 100)
	s.has("index.html", 40)
	keep, gone := []string{rdkMark, "index.html", "assets/now-1.js"}, []string{}
	old := func(name string, marked int, stays bool) {
		s.has(name, 90)
		s.has(replaced(name, marked), marked)
		if stays {
			keep = append(keep, name, replaced(name, marked))
		} else {
			gone = append(gone, name, replaced(name, marked))
		}
	}
	old("assets/yesterday.js", 1, true)
	old("assets/last-day.js", 30, true) // it can have been replaced late that day
	old("assets/over.js", 31, false)
	old(odd, 60, false)
	// It is of this version, whatever its mark says.
	s.has("assets/now-1.js", 90)
	s.has(replaced("assets/now-1.js", 80), 80)
	// It was of a version after its mark, and the deployment of that one stopped before it took the mark away.
	s.has("assets/again.js", 5)
	s.has(replaced("assets/again.js", 80), 80)
	keep = append(keep, "assets/again.js", replaced("assets/again.js", 0))
	// The file was deleted, and then the mark was not.
	s.has(replaced("assets/left.js", 50), 50)
	// Two marks: the older one counts.
	s.has("assets/twice.js", 90)
	s.has(replaced("assets/twice.js", 45), 45)
	s.has(replaced("assets/twice.js", 2), 2)
	// Not a mark, and in rdk's own directory.
	s.has(".rdk/replaced/notes", 90)
	keep = append(keep, ".rdk/replaced/notes")

	code, out := s.run("publish.sh", "dev")
	if code != 0 || strings.Contains(out, "::") {
		t.Fatalf("%d\n%s", code, out)
	}
	s.wantObjects("after", keep...)
	mustContain(t, "output", out, "1 marked, to be deleted after 30 days, and 3 deleted")
	s.onlyAllowedCalls()
	// Each file before its mark.
	log := s.log()
	for i := 0; i+1 < len(gone); i += 2 {
		call := func(key string) int {
			b, err := json.Marshal(key)
			if err != nil {
				t.Fatal(err)
			}
			return strings.Index(log, `"Key":`+string(b)+"}")
		}
		if file, mark := call(gone[i]), call(gone[i+1]); file < 0 || mark < file {
			t.Errorf("%q is deleted at %d, and its mark at %d", gone[i], file, mark)
		}
	}
}

func TestHowLongOldFilesStayIsTheDefinitions(t *testing.T) {
	t.Parallel()
	for days, stays := range map[int]bool{4: false, 5: true} {
		s := appRepo(t, "index.html")
		s.replaceInEnvironments(`"keep_old_files_days": 30`, `"keep_old_files_days": `+strconv.Itoa(days))
		s.has(rdkMark, 9)
		s.has("a.js", 9)
		s.has(replaced("a.js", 5), 5)
		if code, out := s.run("publish.sh", "dev"); code != 0 {
			t.Fatalf("%d\n%s", code, out)
		}
		if _, there := s.objects()["a.js"]; there != stays {
			t.Errorf("%d days: it stays: %v, want %v", days, there, stays)
		}
	}
}

// Whatever fails before the start page leaves the version that was live.
func TestAFailedUploadLeavesTheOldVersion(t *testing.T) {
	t.Parallel()
	for refused, says := range map[string]string{
		"list-objects-v2":                          "could not list the bucket site-files of dev, so nothing was published",
		"--key assets/b-1.js":                      "index.html was not changed",
		"--key icon.svg":                           "index.html was not changed",
		"--key service-worker.js":                  "index.html was not changed",
		"--key index.html":                         "index.html was not changed",
		`"Key":"` + replaced("assets/old.js", 0):   "is live in dev, but its old files could not all be marked or deleted",
		`"Key":"assets/over.js"`:                   "is live in dev, but its old files could not all be marked or deleted",
		`"Key":"` + replaced("assets/over.js", 50): "is live in dev, but its old files could not all be marked or deleted",
		`"Key":"` + replaced("icon.svg", 3):        "is live in dev, but its old files could not all be marked or deleted",
	} {
		files := []string{"index.html", "icon.svg", "service-worker.js", "assets/b-1.js"}
		for i := range 20 {
			files = append(files, fmt.Sprintf("assets/more-%d.js", i))
		}
		s := appRepo(t, files...)
		s.set("GITHUB_ACTIONS=true", "FAKE_REFUSED="+refused, "FAKE_CODE=InternalError")
		for _, f := range []string{rdkMark, "index.html", "assets/old.js", "assets/over.js", "icon.svg"} {
			s.has(f, 90)
		}
		s.has(replaced("assets/over.js", 50), 50)
		s.has(replaced("icon.svg", 3), 3)
		code, out := s.run("publish.sh", "dev")
		if code == 0 || !strings.Contains(out, "::error::") || !strings.Contains(out, says) || !strings.Contains(out, "AWS says: An error occurred (InternalError)") {
			t.Errorf("%s: %d\n%s", refused, code, out)
		}
		live := s.objects()["index.html"].Text == "index.html"
		if want := strings.Contains(says, "is live"); live != want || strings.Contains(out, "published web to dev") != want {
			t.Errorf("%s: the new version is live: %v, want %v\n%s", refused, live, want, out)
		}
		if !live && strings.Contains(s.log(), "delete-object") {
			t.Errorf("%s: something was deleted", refused)
		}
		if strings.Contains(s.log(), "sleep") {
			t.Errorf("%s: it waited, and only a refusal passes by itself", refused)
		}
	}
	s := appRepo(t, "index.html")
	s.set("FAKE_REFUSED=--key " + rdkMark)
	if code, out := s.run("publish.sh", "dev"); code == 0 || !strings.Contains(out, "could not write to the bucket site-files of dev, so nothing was published") || len(s.objects()) != 0 {
		t.Errorf("the mark: %d\n%s", code, out)
	}
}

// Until S3 counts a new bucket's tags, the deploy role may do nothing in it.
func TestANewBucketRefusesForAWhile(t *testing.T) {
	t.Parallel()
	for _, refused := range []string{"list-objects-v2", "--key " + rdkMark, "--key a.js"} {
		s := appRepo(t, "index.html", "a.js")
		s.set("FAKE_REFUSED="+refused, "FAKE_REFUSALS="+s.write("refusals", strings.Repeat("no\n", 12)))
		if code, out := s.run("publish.sh", "dev"); code != 0 || strings.Count(s.log(), "sleep 10\n") != 12 || strings.Contains(out, "AWS says") {
			t.Errorf("%s: %d\n%s%s", refused, code, out, s.log())
		}
		s.wantObjects(refused, rdkMark, "index.html", "a.js")

		s = appRepo(t, "index.html", "a.js")
		s.set("FAKE_REFUSED=" + refused)
		if code, out := s.run("publish.sh", "dev"); code == 0 || strings.Count(s.log(), "sleep 10\n") != 12 || !strings.Contains(out, "AWS says: An error occurred (AccessDenied)") {
			t.Errorf("%s, for ever: %d\n%s%s", refused, code, out, s.log())
		}
	}
}

func TestSeveralApps(t *testing.T) {
	t.Parallel()
	s := appRepo(t, "index.html")
	s.replaceInEnvironments(`"published_apps": [`, `"published_apps": [{"name": "admin", "bucket": "admin-files", "keep_old_files_days": 1},`)
	// The fake has only the bucket of web. An app that cannot be done keeps the next from nothing.
	s.build("admin", "index.html")
	code, out := s.run("publish.sh", "dev")
	if code == 0 || !strings.Contains(out, "NoSuchBucket") || !strings.Contains(out, "publishing these apps to dev failed: admin. See above") {
		t.Errorf("%d\n%s", code, out)
	}
	s.wantObjects("web", rdkMark, "index.html")
	mustContain(t, "calls", s.log(), "--bucket acme-dev-admin-files ")
}

func TestWhatStopsPublishing(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	s.useS3("none")
	if code, out := s.run("publish.sh", "dev"); code != 0 || out != "" || s.log() != "" {
		t.Errorf("without an app: %d\n%s%s", code, out, s.log())
	}
	for name, tt := range map[string]struct {
		change func(s *sandbox)
		args   []string
		says   string
	}{
		"no build":      {func(s *sandbox) { s.build("web") }, []string{"dev"}, "typescript.sh build web makes it"},
		"no start page": {func(s *sandbox) { s.build("web", "a.js") }, []string{"dev"}, "there is no .rdk/typescript/web/index.html"},
		"no name":       {func(s *sandbox) { s.write("rdk-managed/terraform/environments/dev.tfvars.json", `{"names": {}}`) }, []string{"dev"}, "cannot read the name of the bucket site-files"},
		"a strange name": {func(s *sandbox) {
			s.write("rdk-managed/terraform/environments/dev.tfvars.json", `{"names": {"site-files": {"name": "a b"}}}`)
		}, []string{"dev"}, "cannot read the name of the bucket site-files"},
		"a strange list":        {func(s *sandbox) { s.replaceInEnvironments(`"web"`, `"../web"`) }, []string{"dev"}, "cannot read the list of apps"},
		"another account":       {func(s *sandbox) { s.set("FAKE_LOGIN=222222222222") }, []string{"dev"}, "your AWS login is for another account"},
		"no environment":        {func(*sandbox) {}, nil, "usage: "},
		"two environments":      {func(*sandbox) {}, []string{"dev", "prod"}, "usage: "},
		"another option":        {func(*sandbox) {}, []string{"dev", "--force"}, "usage: "},
		"an unknown deployment": {func(*sandbox) {}, []string{"dev", "--deployment", "github.com/a/b"}, "there is no deployment github.com/a/b"},
	} {
		s := appRepo(t, "index.html")
		tt.change(s)
		if code, out := s.run("publish.sh", tt.args...); code == 0 || !strings.Contains(out, "error: ") || !strings.Contains(out, tt.says) || strings.Contains(s.log(), "s3api") {
			t.Errorf("%s: %d\n%s%s", name, code, out, s.log())
		}
	}
	s = appRepo(t, "index.html")
	if code, out := s.run("publish.sh", "dev", "--deployment", "github.com/Acme-Org/acme"); code != 0 {
		t.Errorf("%d\n%s", code, out)
	}
	mustContain(t, "calls on a laptop", s.log(), "sts get-caller-identity")
}

// The app is published after Terraform, and never if that failed.
func TestApplyPublishesOnlyAfterTerraform(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		terraform, refused string
		want               int
		live               bool
	}{
		"all is well":           {"", "", 0, true},
		"terraform fails":       {"apply", "", 1, false},
		"the plan fails":        {"plan", "", 1, false},
		"the app is refused":    {"", "--key index.html", 1, false},
		"an old file is a snag": {"", "delete-object", 1, true},
	} {
		s := appRepo(t, "index.html")
		s.has(rdkMark, 90)
		s.has("a.js", 90)
		s.has(replaced("a.js", 80), 80)
		s.write("errors", "Error: something\n")
		s.set("GITHUB_ACTIONS=true", "FAKE_TF_FAIL="+tt.terraform, "FAKE_TF_STDERR="+filepath.Join(s.repo, "errors"), "FAKE_REFUSED="+tt.refused)
		code, out := s.run("apply.sh", "dev")
		_, live := s.objects()["index.html"]
		if code != tt.want || live != tt.live {
			t.Errorf("%s: %d, live: %v\n%s", name, code, live, out)
		}
		if tt.terraform != "" && strings.Contains(s.log(), "s3api") {
			t.Errorf("%s: something was asked of S3:\n%s", name, s.log())
		}
		if tt.live && strings.Index(s.log(), "terraform apply") > strings.Index(s.log(), "s3api") {
			t.Errorf("%s: published before Terraform:\n%s", name, s.log())
		}
	}
	// The secrets are replaced as before, whatever becomes of the app, and a deployment without them fails.
	s := loginsRepo(t)
	s.replaceInEnvironments(`"test_login_pools"`, `"published_apps": [{"name": "web", "bucket": "site-files", "keep_old_files_days": 30}], "test_login_pools"`)
	if code, _ := s.run("apply.sh", "dev"); code == 0 || s.secrets("c1") != "made" {
		t.Errorf("%d, the secret %s", code, s.secrets("c1"))
	}
}

func TestTheApplyJobGetsTheBuildOnlyForAnAppWithABucket(t *testing.T) {
	t.Parallel()
	for want, spec := range map[string][]schema.PublishedApp{"0": nil, "1": {{Name: "web", Bucket: "b", KeepOldFilesDays: 1}}} {
		all := sample()
		all.PublishedApps = spec
		s := newSandbox(t, all)
		if code, out := s.run("environment.sh", "dev"); code != 0 || !strings.Contains(s.outputs(), "\npublished_apps="+want+"\n") {
			t.Errorf("%d, want %s\n%s%s", code, want, out, s.outputs())
		}
	}
	raw, err := static.ReadFile("static/actions/apply/action.yml")
	if err != nil {
		t.Fatal(err)
	}
	const step = `    - if: steps.env.outputs.published_apps != '0'
      uses: actions/download-artifact@`
	_, after, ok := strings.Cut(string(raw), step)
	if !ok || !strings.Contains(after[:250], "name: rdk-typescript\n        path: .rdk/typescript\n") || strings.Count(string(raw), "rdk-typescript") != 1 {
		t.Errorf("the apply action:\n%s", raw)
	}
}

// The AWS CLI itself, with an S3 on this computer that has 1,000 objects on a page and refuses
// what AWS refuses to the deploy role. It also shows that names are sent as they are.
func TestPublishWithTheAWSCLI(t *testing.T) {
	t.Parallel()
	aws, err := exec.LookPath("aws")
	if err != nil {
		missing(t, "aws", err.Error())
	}
	const bucket = "acme-dev-site-files-" + account + "-ap-southeast-2-an"
	var mu sync.Mutex
	objects, headers, pages, refused := map[string]time.Time{}, map[string]http.Header{}, 0, []string{}
	at := time.Now().AddDate(0, 0, -90)
	objects[rdkMark] = at
	for i := range 2100 {
		name := fmt.Sprintf("old/ä b+%04d.js", i)
		objects[name], objects[replaced(name, 3)] = at, time.Now().AddDate(0, 0, -3)
	}
	last := "zz/file://x\n<ü>&"
	objects[last], objects[replaced(last, 60)] = at, time.Now().AddDate(0, 0, -60)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		key, inBucket := strings.CutPrefix(r.URL.Path, "/"+bucket)
		key = strings.TrimPrefix(key, "/")
		q := r.URL.Query()
		switch {
		case inBucket && r.Method == http.MethodGet && key == "" && q.Get("list-type") == "2":
			type contents struct{ Key, LastModified string }
			page := struct {
				XMLName               xml.Name `xml:"ListBucketResult"`
				EncodingType          string
				IsTruncated           bool
				NextContinuationToken string `xml:",omitempty"`
				Contents              []contents
			}{EncodingType: "url"}
			pages++
			names := slices.Sorted(maps.Keys(objects))
			if after := q.Get("continuation-token"); after != "" {
				i, _ := slices.BinarySearch(names, after)
				names = names[i:]
			}
			if len(names) > 1000 {
				page.IsTruncated, page.NextContinuationToken, names = true, names[1000], names[:1000]
			}
			for _, n := range names {
				page.Contents = append(page.Contents, contents{strings.ReplaceAll(url.QueryEscape(n), "+", "%20"), objects[n].UTC().Format("2006-01-02T15:04:05.000Z")})
			}
			if q.Get("encoding-type") != "url" {
				refused = append(refused, "a list whose names cannot have every character")
			}
			_ = xml.NewEncoder(w).Encode(page)
		case inBucket && r.Method == http.MethodPut && key != "" && len(q) == 0:
			objects[key], headers[key] = time.Now(), r.Header.Clone()
		case inBucket && r.Method == http.MethodDelete && key != "" && len(q) == 0:
			delete(objects, key)
			w.WriteHeader(http.StatusNoContent)
		default:
			refused = append(refused, r.Method+" "+r.URL.String())
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer server.Close()

	s := appRepo(t, "index.html", "assets/a-1.js", "two words é.txt")
	if err := os.Remove(filepath.Join(s.bin, "aws")); err != nil {
		t.Fatal(err)
	}
	// Who the login is for is not S3's to say.
	if err := testfile.Write(filepath.Join(s.bin, "aws"), []byte("#!/bin/sh\ncase $1 in sts) echo "+account+" ;; *) unset AWS_PROFILE; exec '"+aws+"' \"$@\" ;; esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.set("AWS_ENDPOINT_URL_S3="+server.URL, "AWS_ENDPOINT_URL="+server.URL, "AWS_IGNORE_CONFIGURED_ENDPOINT_URLS=", "AWS_ACCESS_KEY_ID=none", "AWS_SECRET_ACCESS_KEY=none", "AWS_SESSION_TOKEN=", "AWS_PROFILE=",
		"AWS_CONFIG_FILE=/dev/null", "AWS_SHARED_CREDENTIALS_FILE=/dev/null", "AWS_EC2_METADATA_DISABLED=true", "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1")
	code, out := s.run("publish.sh", "dev")
	if code != 0 || !strings.Contains(out, "0 marked, to be deleted after 30 days, and 1 deleted") {
		t.Fatalf("%d\n%s", code, out)
	}
	if pages != 5 || len(refused) != 0 {
		t.Errorf("%d pages, and refused %q", pages, refused)
	}
	if len(objects) != 1+4200+3 {
		t.Errorf("%d objects", len(objects))
	}
	for _, gone := range []string{last, replaced(last, 60)} {
		if _, there := objects[gone]; there {
			t.Errorf("%q is still there", gone)
		}
	}
	for key, want := range map[string][2]string{"index.html": {"text/html; charset=utf-8", noCache}, "assets/a-1.js": {"text/javascript; charset=utf-8", forEver}, "two words é.txt": {"text/plain; charset=utf-8", noCache}} {
		if h := headers[key]; h.Get("Content-Type") != want[0] || h.Get("Cache-Control") != want[1] {
			t.Errorf("%s: %v, want %q", key, h, want)
		}
	}
}
