package launch

import (
	"os/exec"
	"strings"
	"testing"
)

// Whatever this imports is initialised in a process that has the credentials.
func TestOnlyTheStandardLibrary(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got := strings.Fields(string(out)); len(got) != 1 || !strings.HasSuffix(got[0], "/launch") {
		t.Errorf("it needs %v, and may need only itself", got)
	}
}

func TestTheProgramIsBesideThis(t *testing.T) {
	for _, name := range []string{"", ".", "..", "/bin/true", "../function", "a/b", "./function"} {
		if path, err := beside(name); err == nil {
			t.Errorf("%q is accepted, as %s", name, path)
		}
	}
	t.Chdir(t.TempDir())
	path, err := beside("function")
	if err != nil || !strings.HasPrefix(path, "/") || !strings.HasSuffix(path, "/function") || strings.HasPrefix(path, t.TempDir()) {
		t.Errorf("path = %q, %v", path, err)
	}
}

// The list is here again, so that a line that is lost from the file is noticed.
func TestEveryCredentialVariableGoes(t *testing.T) {
	names := []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_SECURITY_TOKEN", "AWS_ACCESS_KEY", "AWS_SECRET_KEY",
		"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_CONTAINER_AUTHORIZATION_TOKEN", "AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE",
		"AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_ROLE_ARN", "AWS_ROLE_SESSION_NAME",
		"AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_CONFIG_FILE", "AWS_SHARED_CREDENTIALS_FILE"}
	for _, name := range names {
		if got := withoutCredentials([]string{name + "=x", name + "=again"}); len(got) != 0 {
			t.Errorf("%v stays", got)
		}
	}
}

func TestOtherVariablesStay(t *testing.T) {
	got := withoutCredentials([]string{"AWS_REGION=r", "AWS_PROFILE=p", "AWS_PROFILE_OF_MINE=x", "aws_profile=x", pipeVariable + "=7", "AWS_EC2_METADATA_DISABLED=false", "ODD"})
	if want := "AWS_REGION=r AWS_PROFILE_OF_MINE=x aws_profile=x ODD"; strings.Join(got, " ") != want {
		t.Errorf("got %v, want %s", got, want)
	}
}
