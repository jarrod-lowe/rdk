package lambdalimits

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// childVariable makes this test program behave as a function: the launcher starts it.
const childVariable = "LAMBDALIMITS_TEST_CHILD"

// What a function's own code can see before main: in package variables, and in init.
var (
	secretAtStart     = os.Getenv("AWS_SECRET_ACCESS_KEY")
	environAtStart, _ = os.ReadFile("/proc/self/environ")
	configAtStart     = defaultCredentials()
	environInInit     []string
)

func init() {
	environInInit = os.Environ()
	// Each start leaves a line.
	if name := os.Getenv("STARTS_FILE"); name != "" {
		if f, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_, _ = fmt.Fprintln(f, "start", os.Getenv("AWS_SECRET_ACCESS_KEY"))
			_ = f.Close()
		}
	}
}

// defaultCredentials is the error of a client of the user's own, made while the program starts.
// Only the test that has a metadata service of its own asks for it: nothing here may ask the
// real one of the computer that runs the tests.
func defaultCredentials() string {
	if os.Getenv("STARTS_FILE") == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err.Error()
	}
	c, err := cfg.Credentials.Retrieve(ctx)
	return fmt.Sprint(c.AccessKeyID, " ", err)
}

type childReport struct {
	Args                      []string
	Variable, Later           string
	AtStart, Proc             string
	Init, Environ             []string
	ConfigAtStart             string
	Marker, Descriptors       string
	ConfigError, BucketsError string
	ConfigTook                time.Duration
	Key, Printed              string
}

func TestMain(m *testing.M) {
	if os.Getenv(childVariable) == "" {
		status := m.Run()
		if launcherDir != "" {
			_ = os.RemoveAll(launcherDir)
		}
		os.Exit(status)
	}
	TakeCredentials()
	r := childReport{Args: os.Args, Variable: secretAtStart, AtStart: string(environAtStart), Init: environInInit, ConfigAtStart: configAtStart, Later: os.Getenv("AWS_SECRET_ACCESS_KEY"), Environ: os.Environ()}
	proc, err := os.ReadFile("/proc/self/environ")
	r.Proc = string(proc)
	if err != nil {
		r.Proc = err.Error()
	}
	r.Marker = os.Getenv(pipeVariable)
	fds, _ := os.ReadDir("/proc/self/fd")
	for _, fd := range fds {
		target, _ := os.Readlink("/proc/self/fd/" + fd.Name())
		if fd.Name() > "2" {
			r.Descriptors += target + " "
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	cfg, err := config.LoadDefaultConfig(ctx)
	if err == nil {
		_, err = cfg.Credentials.Retrieve(ctx)
	}
	r.ConfigError = fmt.Sprint(err)
	_, err = s3.NewFromConfig(cfg).ListBuckets(ctx, nil)
	r.BucketsError = fmt.Sprint(err)
	r.ConfigTook = time.Since(start)
	if l, err := New[order](rows()); err != nil {
		r.Key = err.Error()
	} else {
		r.Printed = fmt.Sprintf("%v %+v %#v", l, *l, *l)
		l, _ = newLimiter[order](rows(), hidden.Load(), stsAt(os.Getenv("FAKE_STS")))
		if cfg, err := configFor(l, ctx, order{"c", "s"}); err != nil {
			r.Key = err.Error()
		} else {
			c, _ := cfg.Credentials.Retrieve(ctx)
			r.Key = c.AccessKeyID
		}
	}
	_ = json.NewEncoder(os.Stdout).Encode(r)
	os.Exit(0)
}

var launcherDir string

// launcher builds a real launcher, and puts this program beside it as the function.
var launcher = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "lambdalimits-")
	if err != nil {
		return "", err
	}
	launcherDir = dir
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if err := os.Symlink(self, dir+"/function"); err != nil {
		return "", err
	}
	if out, err := exec.Command("go", "build", "-o", dir+"/bootstrap", "./testdata/launcher").CombinedOutput(); err != nil {
		return "", fmt.Errorf("%w: %s", err, out)
	}
	return dir + "/bootstrap", nil
})

// launched runs this program as a function, by the launcher, with only the variables given.
func launched(t *testing.T, environ ...string) (string, error) {
	t.Helper()
	path, err := launcher()
	if err != nil {
		t.Fatal(err)
	}
	return runChild(t, path, environ...)
}

func runChild(t *testing.T, program string, environ ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "an argument")
	cmd.Env = append([]string{childVariable + "=1", "HOME=" + t.TempDir()}, environ...)
	// Another program of that name in the working directory must not be the one that starts.
	cmd.Dir = t.TempDir()
	if err := os.WriteFile(cmd.Dir+"/function", []byte("#!/bin/sh\necho wrong program\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatal("the function did not stop")
	}
	return out.String(), err
}

func TestTheFunctionsCodeNeverSeesTheCredentials(t *testing.T) {
	f := newFakeSTS(t)
	metadata := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("something asked for credentials over HTTP") }))
	t.Cleanup(metadata.Close)
	// A profile that would work, if anything still named it.
	profile := t.TempDir() + "/config"
	if err := os.WriteFile(profile, []byte("[profile p]\naws_access_key_id=FROMFILE\naws_secret_access_key=from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	starts := t.TempDir() + "/starts"
	keep := []string{"AWS_REGION=ap-southeast-2", "ORDERS_TABLE_ARN=arn", "MINE=a=b", "AWS_LAMBDA_FUNCTION_NAME=f", "STARTS_FILE=" + starts, "_X_AMZN_TRACE_ID=Root=1", "FAKE_STS=" + f.URL}
	drop := []string{
		"AWS_ACCESS_KEY_ID=ASIABASE", "AWS_SECRET_ACCESS_KEY=" + baseSecret, "AWS_SESSION_TOKEN=" + baseToken, "AWS_SECURITY_TOKEN=" + baseToken,
		"AWS_ACCESS_KEY=ASIABASE", "AWS_SECRET_KEY=" + baseSecret,
		"AWS_CONTAINER_CREDENTIALS_FULL_URI=" + metadata.URL, // the relative one is of a fixed address
		"AWS_CONTAINER_AUTHORIZATION_TOKEN=nobody-may-see", "AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE=/x",
		"AWS_WEB_IDENTITY_TOKEN_FILE=/x", "AWS_ROLE_ARN=arn", "AWS_ROLE_SESSION_NAME=x",
		"AWS_PROFILE=p", "AWS_DEFAULT_PROFILE=p", "AWS_CONFIG_FILE=" + profile, "AWS_SHARED_CREDENTIALS_FILE=" + profile,
		"AWS_EC2_METADATA_DISABLED=false", "AWS_EC2_METADATA_SERVICE_ENDPOINT=" + metadata.URL,
	}
	out, err := launched(t, append(append([]string{}, drop...), keep...)...)
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if strings.Contains(out, "nobody-may-see") || strings.Contains(out, "ASIABASE") {
		t.Errorf("the function can see its own credentials: %s", out)
	}
	var r childReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(r.Args) != 2 || r.Args[1] != "an argument" {
		t.Errorf("the arguments are %q", r.Args)
	}
	if b, err := os.ReadFile(starts); err != nil || string(b) != "start \n" {
		t.Errorf("the program has to start once, without the secret: %q, %v", b, err)
	}
	if r.Variable != "" || r.ConfigAtStart == "" || !strings.HasPrefix(r.ConfigAtStart, " ") || strings.HasSuffix(r.ConfigAtStart, "<nil>") {
		t.Errorf("package variables have %q and %q", r.Variable, r.ConfigAtStart)
	}
	environ := strings.Join(r.Environ, "\n") + "\n"
	for _, v := range keep {
		if !strings.Contains(environ, v+"\n") || !strings.Contains(r.AtStart, v+"\x00") {
			t.Errorf("%s was lost", v)
		}
	}
	for _, v := range drop {
		name, _, _ := strings.Cut(v, "=")
		if name == "AWS_EC2_METADATA_SERVICE_ENDPOINT" {
			continue // of no use when the service is off
		}
		if strings.Contains(environ, v+"\n") || strings.Contains(strings.Join(r.Init, "\n")+"\n", v+"\n") || strings.Contains(r.Proc+r.AtStart, v) || name != "AWS_EC2_METADATA_DISABLED" && strings.Contains(r.Proc, name+"=") {
			t.Errorf("%s is still there", name)
		}
	}
	if strings.Count(environ, "AWS_EC2_METADATA_DISABLED=true\n") != 1 {
		t.Errorf("the metadata service is not off: %s", environ)
	}
	if r.Marker != "" || strings.Contains(environ, pipeVariable) || strings.Contains(r.Descriptors, "pipe:") {
		t.Errorf("the pipe is still there: %q, %q", r.Marker, r.Descriptors)
	}
	if r.ConfigError == "<nil>" || r.BucketsError == "<nil>" || r.ConfigTook > 5*time.Second {
		t.Errorf("the default config gives %s and %s, after %s", r.ConfigError, r.BucketsError, r.ConfigTook)
	}
	if r.Key != "ASIALIMITED1" || !strings.Contains(strings.Join(f.auth, ""), "Credential=ASIABASE/") {
		t.Errorf("the limiter gives %s, with %v", r.Key, f.auth)
	}
	if strings.TrimSpace(r.Printed) == "" {
		t.Error("nothing was printed")
	}
}

// stops checks that a program stopped with an error in the log that says want.
func stops(t *testing.T, out string, err error, want string) {
	t.Helper()
	var line map[string]any
	if err == nil || json.Unmarshal([]byte(out), &line) != nil || line["level"] != "ERROR" || !strings.Contains(fmt.Sprint(line["error"]), want) {
		t.Errorf("it stopped with %v, and said %s, want %s", err, out, want)
	}
	if strings.Contains(out, "nobody-may-see") || strings.Contains(out, "ASIABASE") {
		t.Errorf("the log has the credentials: %s", out)
	}
}

const (
	idSet     = "AWS_ACCESS_KEY_ID=ASIABASE"
	secretSet = "AWS_SECRET_ACCESS_KEY=" + baseSecret
	tokenSet  = "AWS_SESSION_TOKEN=" + baseToken
)

func TestTheLauncherWithoutWhatIsNeeded(t *testing.T) {
	for name, c := range map[string]struct {
		environ []string
		want    string
	}{
		"nothing":                     {nil, "AWS_ACCESS_KEY_ID"},
		"no key":                      {[]string{secretSet, tokenSet}, "AWS_ACCESS_KEY_ID"},
		"no secret":                   {[]string{idSet, tokenSet}, "AWS_SECRET_ACCESS_KEY"},
		"no token":                    {[]string{idSet, secretSet}, "AWS_SESSION_TOKEN"},
		"an empty token":              {[]string{idSet, secretSet, "AWS_SESSION_TOKEN="}, "AWS_SESSION_TOKEN"},
		"only a container's":          {[]string{"AWS_CONTAINER_CREDENTIALS_FULL_URI=http://169.254.170.23/x"}, "AWS_ACCESS_KEY_ID"},
		"more than fits in one write": {[]string{idSet, secretSet, "AWS_SESSION_TOKEN=" + strings.Repeat("nobody-may-see", 5000)}, "pipe"},
	} {
		t.Run(name, func(t *testing.T) {
			starts := t.TempDir() + "/starts"
			out, err := launched(t, append(c.environ, "STARTS_FILE="+starts)...)
			stops(t, out, err, c.want)
			if _, err := os.Stat(starts); err == nil {
				t.Error("the function was started")
			}
		})
	}
}

func TestTheLauncherWithoutItsFunction(t *testing.T) {
	path, err := launcher()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	alone := t.TempDir() + "/bootstrap"
	if err := os.WriteFile(alone, b, 0o700); err != nil {
		t.Fatal(err)
	}
	// There is one in the working directory, which does not count.
	out, err := runChild(t, alone, idSet, secretSet, tokenSet)
	stops(t, out, err, "function")
}

func TestTheFunctionWithoutTheLauncher(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		environ []string
		want    string
	}{
		"nothing":                    {nil, "launcher"},
		"as Lambda would start it":   {[]string{idSet, secretSet, tokenSet}, "launcher"},
		"a marker that is no number": {[]string{pipeVariable + "=x"}, "pipe"},
		"a marker without a pipe":    {[]string{pipeVariable + "=99"}, "pipe"},
		"a marker of another file":   {[]string{pipeVariable + "=0"}, "not a pipe"},
		"an empty marker":            {[]string{pipeVariable + "="}, "pipe"},
	} {
		t.Run(name, func(t *testing.T) {
			out, err := runChild(t, self, c.environ...)
			stops(t, out, err, c.want)
		})
	}
}

// The two packages cannot import each other in a project, so the name is there twice.
func TestTheLauncherHasTheSameName(t *testing.T) {
	b, err := os.ReadFile("launch/launch.go")
	if err != nil || !strings.Contains(string(b), "const pipeVariable = "+strconv.Quote(pipeVariable)+"\n") {
		t.Errorf("launch has another name for the pipe than %s, %v", pipeVariable, err)
	}
}

// Each variable that the launcher takes out must not be there.
func TestCredentialsBesideThePipe(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range strings.Fields(credentialVariables) {
		out, err := inPipe(t, self, `["a","b","c"]`, name+"=nobody-may-see")
		stops(t, out, err, name)
	}
}

func inPipe(t *testing.T, program, text string, environ ...string) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	_, _ = w.WriteString(text)
	_ = w.Close()
	cmd := exec.Command(program)
	cmd.Env = append([]string{childVariable + "=1", pipeVariable + "=3"}, environ...)
	cmd.ExtraFiles = []*os.File{r}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// A pipe that holds something else is not taken for credentials.
func TestWhatIsInThePipeIsChecked(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"", "nobody-may-see", `["a","b"]`, `["a","","c"]`, `["a","b","c","d"]`} {
		out, err := inPipe(t, self, text)
		stops(t, out, err, "pipe")
	}
}
