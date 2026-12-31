package pipeline

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// fakeSecretsManager is an aws with secrets in $FAKE_SM/<name in AWS>/: current and previous hold
// the versions with those labels, if there are any, and <version>.value and <version>.set are what
// each holds and when it was set. deleted is there if the secret is. It gives only what the
// script's --query leaves, as the real one does.
const fakeSecretsManager = `#!/bin/sh
echo "aws $*" >> "$CALLS"
refuse() { echo "An error occurred ($1) when calling the operation: no" >&2; exit 254; }
case "$*" in *"$FAKE_REFUSED"*) [ -z "$FAKE_REFUSED" ] || refuse AccessDeniedException ;; esac
[ "$2" != get-caller-identity ] || { echo "$FAKE_LOGIN"; exit; }
[ "$1" = secretsmanager ] || exit 0
for a in "$@"; do
  case "$last" in --secret-id) id=$a ;; --secret-string) from=$a ;; --move-to-version-id) to=$a ;; --remove-from-version-id) off=$a ;; esac
  last=$a
done
cd "$FAKE_SM/$id" 2>/dev/null || refuse ResourceNotFoundException
get() { cat "$1" 2>/dev/null || true; }
case "$2" in
describe-secret)
  stages=$(jq -n --arg c "$(get current)" --arg p "$(get previous)" '[(select($c != "") | {($c): ["AWSCURRENT"]}), (select($p != "") | {($p): ["AWSPREVIOUS"]})] | add')
  case "$*" in
  *deleted*) if [ -e deleted ]; then d='"2026-12-30T09:00:00+13:00"'; else d=null; fi; jq -n --argjson s "$stages" --argjson d "$d" '{deleted: $d, stages: $s}' ;;
  *) echo "$stages" ;;
  esac ;;
list-secret-version-ids)
  for f in *.set; do jq -n --arg id "${f%.set}" --argjson set "$(cat "$f")" '{id: $id, set: $set}'; done | jq -s . ;;
put-secret-value)
  [ ! -e deleted ] || refuse InvalidRequestException
  new=v$(($(ls | grep -c '\.set$') + 1))
  cat "${from#file://}" > "$new.value"
  echo '"2026-12-31T10:20:30.123000+13:00"' > "$new.set"
  echo "$AWS_CLI_HISTORY_FILE" > history
  [ ! -e current ] || mv current previous
  echo "$new" > current ;;
update-secret-version-stage)
  case "$*" in
  *"--version-stage AWSPREVIOUS "*) [ "$off" = "$(cat previous)" ] && rm previous || refuse InvalidParameterException ;;
  *"--version-stage AWSCURRENT "*) [ "$off" = "$(cat current)" ] || refuse InvalidParameterException; echo "$off" > previous; echo "$to" > current ;;
  esac ;;
*) refuse "NotInTheTest $2" ;;
esac
`

// madeUp is a value that must be nowhere but in Secrets Manager.
const madeUp = "made-up/VALUE \t\"é😀\\n $HOME `x` 100%"

type secretsRepo struct{ *sandbox }

// newSecretsRepo is a repository with the secrets push-key and web-key, both deployed and empty.
func newSecretsRepo(t *testing.T) secretsRepo {
	t.Helper()
	spec := sample()
	spec.Secrets = []string{"push-key", "web-key"}
	s := newSandbox(t, spec)
	if err := testfile.Write(filepath.Join(s.bin, "aws"), []byte(fakeSecretsManager), 0o755); err != nil {
		t.Fatal(err)
	}
	s.write("rdk-managed/terraform/environments/dev.tfvars.json", `{"names": {"push-key": {"name": "acme-dev-push-key"}, "web-key": {"name": "acme-dev-web-key"}}}`)
	for _, name := range []string{"push-key", "web-key"} {
		if err := os.MkdirAll(filepath.Join(s.repo, "sm", "acme-dev-"+name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.set("FAKE_SM="+filepath.Join(s.repo, "sm"), "FAKE_REFUSED=", "FAKE_LOGIN="+account, "TMPDIR="+s.tmp)
	return secretsRepo{s}
}

func (s secretsRepo) has(file string) string {
	return s.file(filepath.Join(s.repo, "sm", "acme-dev-push-key", file))
}

// values is what functions would get: the current value and the old one.
func (s secretsRepo) values() [2]string {
	var out [2]string
	for i, label := range []string{"current", "previous"} {
		if v := strings.TrimSpace(s.has(label)); v != "" {
			out[i] = s.has(v + ".value")
		}
	}
	return out
}

func (s secretsRepo) command(options []string, args ...string) *exec.Cmd {
	cmd := exec.Command("bash", append(append(options, filepath.Join(s.repo, "rdk-managed", "pipeline", "secret.sh")), args...)...)
	cmd.Env = append(os.Environ(), s.env...)
	return cmd
}

// pipe runs secret.sh with something in a pipe.
func (s secretsRepo) pipe(in string, args ...string) (int, string) {
	return s.finish(s.command(nil, args...), in)
}

func (s secretsRepo) finish(cmd *exec.Cmd, in string) (int, string) {
	s.t.Helper()
	var out bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(in), &out, &out
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		s.t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), out.String()
}

func TestSecretScript(t *testing.T) {
	t.Parallel()
	s := newSecretsRepo(t)
	step := func(in string, want [2]string, args []string, says ...string) {
		t.Helper()
		code, out := s.pipe(in, args...)
		if code != 0 || s.values() != want {
			t.Fatalf("%v: %d, and there is %q, not %q\n%s", args, code, s.values(), want, out)
		}
		mustContain(t, "output", out, says...)
	}
	status := []string{"status", "dev", "push-key"}
	step("", [2]string{}, status, "push-key has no value in dev. To set it: rdk-managed/pipeline/secret.sh set dev push-key\n")
	step("one\n", [2]string{"one", ""}, []string{"set", "dev", "push-key"}, "push-key has a value in dev now.\n")
	step("", [2]string{"one", ""}, status, "set on 2026-12-31 10:20.\nThere is no old value.\n")
	step("two\r\n\n", [2]string{"two", "one"}, []string{"set", "--replace", "dev", "push-key"}, "new value", "within five minutes", "secret.sh end-previous dev push-key\n", "secret.sh undo dev push-key\n")
	step("", [2]string{"two", "one"}, status, "Functions also get the old one, set on 2026-12-31 10:20.", "secret.sh end-previous dev push-key\n")
	step("", [2]string{"one", "two"}, []string{"undo", "dev", "push-key"}, "has the value from 2026-12-31 10:20 again")
	step("", [2]string{"one", ""}, []string{"end-previous", "dev", "push-key"}, "no longer get the old value", "five minutes more")
	step("", [2]string{"one", ""}, []string{"end-previous", "dev", "push-key"}, "there is nothing to do")
	mustNotContain(t, "calls", s.log(), "get-secret-value", "web-key", "update-secret ", "--debug")
	mustContain(t, "calls", s.log(), "put-secret-value --secret-id acme-dev-push-key --secret-string file:///dev/stdin --query VersionId --region ap-southeast-2 ")
	// The AWS CLI can be set up to keep a history of what it sends.
	if got := s.has("history"); got != "/dev/null\n" {
		t.Errorf("the AWS CLI would write what it sent to %q", got)
	}

	// The AWS CLI can also be set up to give times as numbers.
	s.write("sm/acme-dev-push-key/v1.set", "1798665630.5")
	step("", [2]string{"one", ""}, status, "set on 2026-12-30 21:20 UTC.")
}

// The value is in what the AWS CLI reads from a pipe, and nowhere else: not in an argument, not on
// the screen, and not in a file.
func TestTheValueOfASecretIsNowhereElse(t *testing.T) {
	t.Parallel()
	for name, options := range map[string][]string{"as it is": nil, "with every line shown": {"-x", "-v"}} {
		s := newSecretsRepo(t)
		var all strings.Builder
		run := func(in string, args ...string) {
			t.Helper()
			code, out := s.finish(s.command(options, args...), in)
			if code != 0 {
				t.Fatalf("%s: %v: %d\n%s", name, args, code, out)
			}
			all.WriteString(out)
		}
		run(madeUp, "set", "dev", "push-key")
		run(madeUp+" again", "set", "dev", "push-key", "--replace")
		run("", "status", "dev", "push-key")
		run("", "undo", "dev", "push-key")
		run("", "end-previous", "dev", "push-key")
		if got := s.has("v2.value"); got != madeUp+" again" {
			t.Errorf("%s: it set %q", name, got)
		}
		s.set("FAKE_REFUSED=put-secret-value")
		code, out := s.finish(s.command(options, "set", "dev", "push-key", "--replace"), madeUp)
		if code == 0 || !strings.Contains(out, "AccessDeniedException") {
			t.Errorf("%s: %d\n%s", name, code, out)
		}
		all.WriteString(out + s.log())
		mustNotContain(t, name, all.String(), "made-up")
		for _, dir := range []string{s.repo, s.tmp} {
			err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				if strings.Contains(s.file(path), "made-up") && !strings.HasSuffix(path, ".value") {
					t.Errorf("%s: it is in %s", name, path)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestWhatSecretScriptRefuses(t *testing.T) {
	t.Parallel()
	set := []string{"set", "dev", "push-key"}
	for name, c := range map[string]struct {
		in, there string // there is the value that there is
		args      []string
		set       string // an environment variable
		says      []string
	}{
		"nothing":                  {"", "", set, "", []string{"there is no value", "Nothing is changed"}},
		"only a line break":        {"\n", "", set, "", []string{"there is no value"}},
		"too long":                 {strings.Repeat("x", 65537), "", set, "", []string{"longer than AWS takes"}},
		"not text":                 {"a\xff", "", set, "", []string{"not text"}},
		"a zero":                   {"a\x00b", "", set, "", []string{"not text"}},
		"Windows line breaks":      {"a\r\nb", "", set, "", []string{"Windows line breaks", `tr -d '\r'`}},
		"one is there":             {"new", "old", set, "", []string{"has a value in dev already, set on 2026-12-31 10:20", "add --replace", "Nothing is changed"}},
		"the value as an argument": {"", "", append(set, "hunter2"), "", []string{"one argument too many"}},
		"no secret":                {"", "", []string{"set", "dev"}, "", []string{"usage: "}},
		"an unknown command":       {"", "", []string{"get", "dev", "push-key"}, "", []string{"usage: "}},
		"an unknown option":        {"", "", append(set, "--value=hunter2"), "", []string{"usage: "}},
		"replace what":             {"", "", []string{"undo", "dev", "push-key", "--replace"}, "", []string{"only for set"}},
		"an unknown environment":   {"new", "", []string{"set", "moon", "push-key"}, "", []string{"moon is not in"}},
		"an unknown secret":        {"new", "", []string{"set", "dev", "other"}, "", []string{"there is push-key, web-key"}},
		"part of a name":           {"new", "", []string{"set", "dev", "key"}, "", []string{"there is push-key, web-key"}},
		"nothing to go back to":    {"", "old", []string{"undo", "dev", "push-key"}, "", []string{"no old value"}},
		"another account":          {"new", "", set, "FAKE_LOGIN=222222222222", []string{"another account"}},
		"not deployed":             {"new", "", set, "FAKE_SM=/nowhere", []string{"ResourceNotFoundException", "deploy first"}},
		"another deployment":       {"new", "", append(set, "--deployment", "github.com/a/b"), "", []string{"there is no deployment github.com/a/b"}},
		"AWS refuses":              {"new", "", set, "FAKE_REFUSED=put-secret-value", []string{"AccessDenied", "could not set push-key"}},
	} {
		s := newSecretsRepo(t)
		if c.there != "" {
			if code, out := s.pipe(c.there, set...); code != 0 {
				t.Fatalf("%s: %s", name, out)
			}
		}
		if c.set != "" {
			s.set(c.set)
		}
		code, out := s.pipe(c.in, c.args...)
		if code == 0 || s.values() != [2]string{c.there, ""} {
			t.Errorf("%s: %d, and there is %q\n%s", name, code, s.values(), out)
		}
		mustContain(t, name, out, append(c.says, "error: ")...)
		mustNotContain(t, name, out, "hunter2")
	}
	s := newSecretsRepo(t)
	if code, out := s.pipe(strings.Repeat("x", 65536), set...); code != 0 || len(s.values()[0]) != 65536 {
		t.Errorf("the longest: %d\n%s", code, out)
	}
	s.write("sm/acme-dev-push-key/deleted", "")
	if code, out := s.pipe("", "status", "dev", "push-key"); code == 0 || !strings.Contains(out, "is deleted in dev") {
		t.Errorf("a deleted one: %d\n%s", code, out)
	}
	none := newSandbox(t, sample())
	if code, out := none.run("secret.sh", "status", "dev", "push-key"); code == 0 || !strings.Contains(out, "this repository has no secret") {
		t.Errorf("no secrets: %d\n%s", code, out)
	}
}

// A person at a terminal does not see what they type, and is asked before a value is replaced.
func TestSecretScriptAtATerminal(t *testing.T) {
	t.Parallel()
	if err := exec.Command("script", "--version").Run(); err != nil {
		t.Skip("there is no script of util-linux, to make a terminal")
	}
	s := newSecretsRepo(t)
	s.set("PS4=+ ")
	type said struct{ prompt, types string }
	// Each is typed only after its prompt, as a person would.
	run := func(talk ...said) (int, string) {
		t.Helper()
		// script gives the terminal's text as it comes, and exits as the command does.
		line := s.command(nil, "set", "dev", "push-key")
		// What the script leaves in the terminal, a shell would run and show.
		cmd := exec.Command("script", "-qec", "'"+strings.Join(line.Args, "' '")+"'; code=$?; stty -icanon -echo min 0 time 5; [ -z \"$(dd bs=4096 count=1 2>/dev/null)\" ] || echo LEFT-OVER; exit $code", "/dev/null")
		cmd.Env = line.Env
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		shown, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		b := make([]byte, 1024)
		for {
			n, err := shown.Read(b)
			out.Write(b[:n])
			if len(talk) > 0 && strings.Contains(out.String(), talk[0].prompt) {
				if _, err := in.Write([]byte(talk[0].types)); err != nil {
					t.Fatal(err)
				}
				talk = talk[1:]
			}
			if err != nil {
				break
			}
		}
		_ = cmd.Wait()
		mustNotContain(t, "terminal", out.String(), "made-up", "LEFT-OVER")
		return cmd.ProcessState.ExitCode(), out.String()
	}
	const value = "(it does not show what you type or paste): "
	if code, out := run(said{value, " made-up one\\ \n"}); code != 0 || s.values() != [2]string{" made-up one\\ ", ""} {
		t.Fatalf("%d, %q\n%s", code, s.values(), out)
	}
	if code, out := run(said{"Type yes: ", "no\n"}); code == 0 || s.values()[1] != "" || !strings.Contains(out, "nothing is changed") {
		t.Errorf("no: %d, %q\n%s", code, s.values(), out)
	}
	if code, out := run(said{"Type yes: ", "yes\n"}, said{value, "made-up two\n"}); code != 0 || s.values() != [2]string{"made-up two", " made-up one\\ "} {
		t.Errorf("yes: %d, %q\n%s", code, s.values(), out)
	}
	code, out := run(said{"Type yes: ", "yes\n"}, said{value, strings.Repeat("x", 1100) + "\n"})
	if code == 0 || s.values()[0] != "made-up two" || !strings.Contains(out, "use a pipe") {
		t.Errorf("too long for a terminal: %d, %q\n%s", code, s.values(), out)
	}
	// Only the first line of a paste would be the value, and the shell would get the others.
	for name, paste := range map[string]string{
		"several lines":                   "made-up a\nmade-up b\nmade-up c\n",
		"no line break at the end":        "made-up a\nmade-up b",
		"an empty line first":             "\nmade-up b\n",
		"more than the terminal can hold": "made-up a\n" + strings.Repeat("made-up b\n", 300),
	} {
		code, out := run(said{"Type yes: ", "yes\n"}, said{value, paste})
		if code == 0 || s.values()[0] != "made-up two" || !strings.Contains(out, "more than one line") {
			t.Errorf("%s: %d, %q\n%s", name, code, s.values(), out)
		}
	}
	mustContain(t, "terminal", out, "The old one that there is now, set on 2026-12-31 10:20, is then lost.")
}

// The deployment has done its work, so this only warns.
func TestCheckSecrets(t *testing.T) {
	t.Parallel()
	s := newSecretsRepo(t)
	s.set("GITHUB_ACTIONS=true")
	const warning = "::warning::the secret push-key has no value in dev yet"
	code, out := s.run("apply.sh", "dev")
	if code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	mustContain(t, "output", out, warning, "rdk-managed/pipeline/secret.sh set dev push-key\n", "rdk-managed/pipeline/secret.sh set dev web-key\n")
	s.write("sm/acme-dev-push-key/current", "v1\n")
	if code, out = s.run("check-secrets.sh", "dev"); code != 0 || strings.Contains(out, "push-key") || !strings.Contains(out, "::warning::the secret web-key has no value") {
		t.Errorf("%d\n%s", code, out)
	}
	mustNotContain(t, "calls", s.log(), "get-secret-value", "list-secret")

	s.set("FAKE_REFUSED=describe-secret")
	code, out = s.run("check-secrets.sh", "dev")
	if code != 0 || !strings.Contains(out, "::warning::could not see whether the secret push-key") || !strings.Contains(out, "::warning::could not see whether the secret web-key") {
		t.Errorf("when AWS refuses: %d\n%s", code, out)
	}
	s.write("rdk-managed/terraform/environments/dev.tfvars.json", "x")
	if code, out = s.run("check-secrets.sh", "dev"); code != 0 || !strings.Contains(out, "::warning::cannot say") {
		t.Errorf("with no names: %d\n%s", code, out)
	}
	none := newSandbox(t, sample())
	if code, out := none.run("check-secrets.sh", "dev"); code != 0 || out != "" || none.log() != "" {
		t.Errorf("without secrets: %d\n%s%s", code, out, none.log())
	}
}
