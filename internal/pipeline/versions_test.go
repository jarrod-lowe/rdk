package pipeline

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fakeLambda is an aws with functions in files: $FAKE_FN/<function>.versions has the numbers of its
// versions, the newest last, as AWS lists them, .aliases what the query of the aliases gives, and .ahead is
// there if it changed since the last version. It refuses to delete what an alias points at.
const fakeLambda = `#!/bin/sh
echo "aws $*" >> "$CALLS"
refuse() { echo "An error occurred ($1) when calling the operation: no" >&2; exit 254; }
for a in "$@"; do
  case "$last" in --function-name) fn=$FAKE_FN/$a ;; --qualifier) version=$a ;; esac
  last=$a
done
case "$*" in *"$FAKE_REFUSED"*) [ -z "$FAKE_REFUSED" ] || refuse AccessDeniedException ;; esac
case "$2" in
get-caller-identity) echo "$FAKE_LOGIN"; exit ;;
esac
[ -e "$fn.versions" ] || refuse ResourceNotFoundException
case "$2" in
get-alias)
  case "$*" in *" --name canary "*) alias=canary ;; *) alias=live ;; esac
  case "$*" in *"others:"*) what='{version, others}' ;; *) what=.version ;; esac
  jq -e --arg a "$alias" ".[] | select(.name == \$a) | $what" "$fn.aliases" || refuse ResourceNotFoundException ;;
publish-version)
  if [ -e "$fn.ahead" ]; then rm "$fn.ahead"; echo $(($(tail -n 1 "$fn.versions") + 1)) >> "$fn.versions"; fi
  jq -R . "$fn.versions" | tail -n 1 ;;
list-aliases) jq 'map(del(.name))' "$fn.aliases" ;;
list-versions-by-function) jq -Rn '["$LATEST", inputs]' "$fn.versions" ;;
delete-function)
  [ -n "$version" ] || { rm "$fn".*; exit; }
  grep -qx "$version" "$fn.versions" || refuse ResourceNotFoundException
  grep -vx "$version" "$fn.versions" > "$FAKE_FN/left"; mv "$FAKE_FN/left" "$fn.versions" ;;
*) refuse InvalidAction ;;
esac
`

// versionsRepo is a repository with two functions, of which 3 versions are kept, and what AWS has of them.
func versionsRepo(t *testing.T) *sandbox {
	t.Helper()
	spec := sample()
	spec.Functions = []string{"api", "worker"}
	for i := range spec.Environments {
		spec.Environments[i].VersionsKept, spec.Environments[i].Rollout = 3, &Rollout{Name: "immediate", Strategy: "all_at_once"}
	}
	s := newSandbox(t, spec)
	s.fake("aws", fakeLambda)
	s.write("rdk-managed/terraform/environments/dev.tfvars.json", `{"names": {"api": {"name": "acme-dev-api"}, "worker": {"name": "acme-dev-worker"}, "photos": {"name": "acme-dev-photos-{account}"}}}`)
	s.write("fn/acme-dev-api.versions", "7\n8\n9\n10\n11\n")
	s.write("fn/acme-dev-api.aliases", `[{"name": "live", "version": "11", "others": null}]`)
	s.write("fn/acme-dev-worker.versions", "1\n2\n")
	s.write("fn/acme-dev-worker.aliases", `[{"name": "live", "version": "2", "others": null}]`)
	s.set("FAKE_FN="+filepath.Join(s.repo, "fn"), "FAKE_REFUSED=", "FAKE_LOGIN="+account, "GITHUB_ACTIONS=true")
	return s
}

func (s *sandbox) versions(function string) string {
	return strings.Join(strings.Fields(s.file(filepath.Join(s.repo, "fn", "acme-dev-"+function+".versions"))), " ")
}

func TestOldVersionsAreDeleted(t *testing.T) {
	t.Parallel()
	s := versionsRepo(t)
	code, out := s.run("versions.sh", "dev")
	// By number and not by letter: 10 is newer than 9.
	if code != 0 || out != "deleted old versions of acme-dev-api: 7, 8\n" || s.versions("api") != "9 10 11" || s.versions("worker") != "1 2" {
		t.Errorf("%d, %s, %s\n%s", code, s.versions("api"), s.versions("worker"), out)
	}
	for line := range strings.Lines(s.log()) {
		if !strings.Contains(line, "--query ") && !regexp.MustCompile(` delete-function --function-name acme-dev-api --qualifier [78] --region ap-southeast-2 `).MatchString(line) {
			t.Errorf("this could show a function's variables, or delete one: %s", line)
		}
	}
	mustNotContain(t, "calls", s.log(), "publish-version")
	if code, out := s.run("versions.sh", "dev"); code != 0 || out != "" {
		t.Errorf("again: %d\n%s", code, out)
	}
}

// Whatever points at a version keeps it, whether it is live or a canary's second one.
func TestAVersionThatIsUsedStays(t *testing.T) {
	t.Parallel()
	s := versionsRepo(t)
	s.write("fn/acme-dev-api.versions", "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n")
	s.write("fn/acme-dev-api.aliases", `[{"name": "live", "version": "2", "others": {"4": 0.1}}, {"name": "mine", "version": "6", "others": null}]`)
	if code, out := s.run("versions.sh", "dev"); code != 0 || s.versions("api") != "2 4 6 9 10 11" {
		t.Errorf("%d, %s\n%s", code, s.versions("api"), out)
	}
}

// Whatever AWS says, nothing but a number is ever the version in the command: without one it deletes the function.
func TestOnlyANumberIsEverDeleted(t *testing.T) {
	t.Parallel()
	for _, strange := range []string{"live", "-1", "01", "1.5", "1e3", " ", "3 4", "$LATEST.PUBLISHED"} {
		s := versionsRepo(t)
		s.write("fn/acme-dev-api.versions", strange+"\n7\n8\n9\n10\n11\n")
		code, out := s.run("versions.sh", "dev")
		for line := range strings.Lines(s.log()) {
			if strings.Contains(line, "delete-function") && !regexp.MustCompile(` --qualifier [1-9][0-9]* --region`).MatchString(line) {
				t.Errorf("%q: %s", strange, line)
			}
		}
		if code != 0 || !strings.Contains(out, "::warning::") || s.versions("api") == "" {
			t.Errorf("%q: %d\n%s", strange, code, out)
		}
	}

	// The guard by itself, as the last thing before the command.
	script := readStatic(t, "versions.sh")
	guard := regexp.MustCompile(`(?ms)^delete_version\(\) \{.*?^\}\n`).FindString(script)
	if guard == "" || strings.Count(script, "delete-function") != 1 || !strings.Contains(guard, "delete-function") {
		t.Fatal("there is another way to delete than delete_version")
	}
	for args, deletes := range map[string]bool{
		`f 7`: true, `f 120`: true,
		`f`: false, `f ""`: false, `"" 7`: false, `f 0`: false, `f 07`: false, `f '$LATEST'`: false, `f live`: false, `f "7 "`: false, `f $'7\n'`: false, `f $'7\n8'`: false, `f $'x\n7'`: false, `f 7 8`: false, `f -7`: false, `f '*'`: false,
	} {
		out, err := exec.Command("bash", "-c", "set -euo pipefail\nlambda() { echo \"asked: $*\" >&2; }\n"+guard+"delete_version "+args).CombinedOutput()
		if asked := strings.Contains(string(out), "asked: delete-function"); asked != deletes || (err == nil) != deletes {
			t.Errorf("delete_version %s: %v\n%s", args, err, out)
		}
	}
}

func TestVersionsThatCannotBeDeletedAreAWarning(t *testing.T) {
	t.Parallel()
	for refused, says := range map[string]string{
		"list-aliases --function-name acme-dev-api":              "those of acme-dev-api. ",
		"list-versions-by-function --function-name acme-dev-api": "those of acme-dev-api. ",
		"delete-function --function-name acme-dev-api":           "7 of acme-dev-api, 8 of acme-dev-api. ",
		"--qualifier 7 ": "7 of acme-dev-api. ",
	} {
		s := versionsRepo(t)
		s.write("fn/acme-dev-worker.versions", "1\n2\n3\n4\n")
		s.set("FAKE_REFUSED=" + refused)
		code, out := s.run("versions.sh", "dev")
		if code != 0 || !strings.Contains(out, "::warning::") || !strings.Contains(out, "could not be deleted: "+says) || !strings.Contains(out, "AccessDeniedException") {
			t.Errorf("%s: %d\n%s", refused, code, out)
		}
		if s.versions("worker") != "2 3 4" {
			t.Errorf("%s: a function that cannot be done keeps the next from it", refused)
		}
	}
}

func TestPublishWhatAnEarlierDeploymentLeftOut(t *testing.T) {
	t.Parallel()
	s := versionsRepo(t)
	if code, out := s.run("versions.sh", "dev", "--publish"); code != 0 || out != "" || s.versions("api") != "7 8 9 10 11" {
		t.Errorf("nothing changed: %d, %s\n%s", code, s.versions("api"), out)
	}
	s.write("fn/acme-dev-api.ahead", "")
	code, out := s.run("versions.sh", "--publish", "dev")
	if code != 0 || s.versions("api") != "7 8 9 10 11 12" || s.versions("worker") != "1 2" || !strings.Contains(out, "the newest version of acme-dev-api is 12, and the last deployment left the name live at 11, ") {
		t.Errorf("%d, %s\n%s", code, s.versions("api"), out)
	}
	mustContain(t, "calls", s.log(), "get-alias --function-name acme-dev-api --name live --query FunctionVersion ", "publish-version --function-name acme-dev-api --query Version ")
	mustNotContain(t, "calls", s.log(), "delete-function", "list-")
}

// After a rollout that went back, live is behind canary for good reason. Only what canary lacks is news.
func TestPublishWithLiveBehindCanary(t *testing.T) {
	t.Parallel()
	s := versionsRepo(t)
	s.write("fn/acme-dev-api.aliases", `[{"name": "live", "version": "8", "others": null}, {"name": "canary", "version": "11", "others": null}]`)
	if code, out := s.run("versions.sh", "dev", "--publish"); code != 0 || out != "" || s.versions("api") != "7 8 9 10 11" {
		t.Errorf("nothing changed: %d, %s\n%s", code, s.versions("api"), out)
	}
	s.write("fn/acme-dev-api.ahead", "")
	if code, out := s.run("versions.sh", "dev", "--publish"); code != 0 || s.versions("api") != "7 8 9 10 11 12" || !strings.Contains(out, "is 12, and the last deployment left the name canary at 11, ") {
		t.Errorf("%d, %s\n%s", code, s.versions("api"), out)
	}
	// Neither goes, however many came after them.
	s.write("fn/acme-dev-api.versions", "7\n8\n9\n10\n11\n12\n13\n14\n15\n")
	if code, out := s.run("versions.sh", "dev"); code != 0 || s.versions("api") != "8 11 13 14 15" {
		t.Errorf("%d, %s\n%s", code, s.versions("api"), out)
	}
}

// Terraform makes what is not there. A function from before there were versions has no live.
func TestNothingIsPublishedBeforeThereIsALive(t *testing.T) {
	t.Parallel()
	s := versionsRepo(t)
	s.write("fn/acme-dev-api.aliases", `[]`)
	s.write("fn/acme-dev-api.ahead", "")
	s.write("rdk-managed/terraform/environments/dev.tfvars.json", `{"names": {"api": {"name": "acme-dev-api"}, "worker": {"name": "acme-dev-new"}}}`)
	if code, out := s.run("versions.sh", "dev", "--publish"); code != 0 || out != "" || strings.Contains(s.log(), "publish-version") {
		t.Errorf("%d\n%s%s", code, out, s.log())
	}
	s = newSandbox(t, sample())
	for _, args := range [][]string{{"dev"}, {"dev", "--publish"}} {
		if code, out := s.run("versions.sh", args...); code != 0 || out != "" || s.log() != "" {
			t.Errorf("without functions: %d\n%s%s", code, out, s.log())
		}
	}
}

func TestWhatStopsVersions(t *testing.T) {
	t.Parallel()
	for _, refused := range []string{"get-alias", "publish-version"} {
		s := versionsRepo(t)
		s.set("FAKE_REFUSED=" + refused + " --function-name acme-dev-api")
		code, out := s.run("versions.sh", "dev", "--publish")
		if code == 0 || !strings.Contains(out, "::error::") || !strings.Contains(out, "make one: acme-dev-api. ") || !strings.Contains(out, "AccessDeniedException") {
			t.Errorf("%s: %d\n%s", refused, code, out)
		}
	}
	for name, text := range map[string]string{"no name": `{"names": {}}`, "a strange one": `{"names": {"api": {"name": "a b"}, "worker": {"name": "b"}}}`, "no JSON": "x"} {
		s := versionsRepo(t)
		s.write("rdk-managed/terraform/environments/dev.tfvars.json", text)
		if code, out := s.run("versions.sh", "dev"); code == 0 || !strings.Contains(out, "cannot read the names") || s.log() != "" {
			t.Errorf("%s: %d\n%s", name, code, out)
		}
	}
	for _, kept := range []string{"0", "1", "2.5", `"3"`, "null"} {
		s := versionsRepo(t)
		s.replaceInEnvironments(`"versions_kept": 3`, `"versions_kept": `+kept)
		if code, out := s.run("versions.sh", "dev"); code == 0 || !strings.Contains(out, "how many versions to keep") || s.log() != "" {
			t.Errorf("%s: %d\n%s", kept, code, out)
		}
	}
	s := versionsRepo(t)
	s.set("FAKE_LOGIN=222222222222", "GITHUB_ACTIONS=")
	if code, out := s.run("versions.sh", "dev"); code == 0 || !strings.Contains(out, "error: your AWS login is for another account") || strings.Contains(s.log(), "aws lambda") {
		t.Errorf("on a laptop: %d\n%s", code, out)
	}
	for _, args := range [][]string{nil, {"dev", "stage"}, {"dev", "--prune"}, {"dev", "--deployment"}} {
		if code, _ := s.run("versions.sh", args...); code == 0 {
			t.Errorf("it takes %v", args)
		}
	}
}

// A version is made before the plan, or nothing is deployed. Old ones go only after an apply that went
// well, and it does not matter to the deployment if they cannot.
func TestApplyLooksAfterVersions(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		terraform, refused string
		want               int
		versions           string
		planned            bool
	}{
		"all is well":     {"", "", 0, "10 11 12", true},
		"no version":      {"", "publish-version", 1, "7 8 9 10 11", false},
		"terraform fails": {"apply", "", 1, "7 8 9 10 11 12", true},
		"no deleting":     {"", "delete-function", 0, "7 8 9 10 11 12", true},
	} {
		s := versionsRepo(t)
		// The rollout itself has its own tests.
		s.write("fn/acme-dev-api.aliases", `[{"name": "live", "version": "11", "others": null}, {"name": "canary", "version": "11", "others": null}]`)
		s.write("fn/acme-dev-worker.aliases", `[{"name": "live", "version": "2", "others": null}, {"name": "canary", "version": "2", "others": null}]`)
		s.write("fn/acme-dev-api.ahead", "")
		s.write("errors", "Error: something\n")
		s.set("FAKE_TF_FAIL="+tt.terraform, "FAKE_TF_STDERR="+filepath.Join(s.repo, "errors"), "FAKE_REFUSED="+tt.refused)
		code, out := s.run("apply.sh", "dev")
		if code != tt.want || s.versions("api") != tt.versions {
			t.Errorf("%s: %d, %s\n%s", name, code, s.versions("api"), out)
		}
		calls := s.log()
		plan, publish := strings.Index(calls, " plan "), strings.Index(calls, "publish-version")
		if (plan >= 0) != tt.planned || publish < 0 || plan >= 0 && plan < publish {
			t.Errorf("%s: the plan is at %d and the version at %d of\n%s", name, plan, publish, calls)
		}
	}
}

func readStatic(t *testing.T, script string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("static", "scripts", script))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
