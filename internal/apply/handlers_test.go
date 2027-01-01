package apply

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// again changes files of a project, applies, and returns what is said about its handlers. It
// fails if a file under handlers/ that was there is not as it was.
func again(t *testing.T, m *repofs.Mem, change map[string]string) []diag.Diagnostic {
	t.Helper()
	for name, text := range change {
		m.Files()[name] = []byte(text)
	}
	before := map[string]string{}
	for _, dir := range []string{"mail", "other"} {
		entries, _ := m.ReadDir("handlers/" + dir)
		for _, e := range entries {
			b, _ := m.ReadFile("handlers/" + dir + "/" + e.Name)
			before["handlers/"+dir+"/"+e.Name] = string(b)
		}
	}
	examined, err := Examine(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(examined.Warnings, res.Warnings) {
		t.Errorf("Examine warns of %+v, and apply of %+v", examined.Warnings, res.Warnings)
	}
	for name, text := range before {
		if b, err := m.ReadFile(name); err != nil || string(b) != text {
			t.Errorf("%s was changed: %v", name, err)
		}
	}
	return slices.DeleteFunc(res.Warnings, func(d diag.Diagnostic) bool { return d.Code != diag.CodeHandlerOutdated })
}

func wantOutdated(t *testing.T, ds []diag.Diagnostic, file, summary, hint string) {
	t.Helper()
	if !slices.ContainsFunc(ds, func(d diag.Diagnostic) bool {
		return d.File == file && strings.Contains(d.Summary, summary) && strings.Contains(d.Hint, hint)
	}) {
		t.Errorf("nothing says %q and %q of %s: %+v", summary, hint, file, ds)
	}
}

func has(m *repofs.Mem, name string) bool { _, err := m.ReadFile(name); return err == nil }

// What happens to the user's files as an API's document changes.
func TestCallsComeAndGo(t *testing.T) {
	m := repoOf(t, apiFiles(nil))
	if ds := again(t, m, nil); len(ds) > 0 {
		t.Errorf("what rdk has just made does not fit: %+v", ds)
	}
	if ds := again(t, m, nil); len(ds) > 0 { // now with the seeds there
		t.Errorf("what rdk seeds does not fit: %+v", ds)
	}

	// A new call has a file, and one with another name has that and its old one.
	ds := again(t, m, map[string]string{"api/openapi.yaml": strings.Replace(apiText, "addThread", "makeThread", 1) +
		"  /count:\n    get: { operationId: count, responses: { \"200\": { description: d } } }\n"})
	if len(ds) != 1 || !has(m, "handlers/mail/count_call.go") || !has(m, "handlers/mail/make_thread_call.go") {
		t.Errorf("%+v", ds)
	}
	wantOutdated(t, ds, "handlers/mail/add_thread_call.go", "api.AddThreadReply, api.AddThreadRequest", "the call's new file")

	// The user may keep all methods in one file, and another variable with the package's name.
	all := `package mail

import "context"
import api "github.com/acme/svc/rdk-managed/api/mail"

type Handler struct{}

func New(context.Context) (*Handler, error) { api := struct{ Own int }{}; _ = api.Own; return &Handler{}, nil }
func (h *Handler) Count(context.Context, api.CountRequest) (api.CountReply, error) { return api.Count200{}, nil }
`
	m = repoOf(t, apiFiles(map[string]string{"handlers/mail/all.go": all, "handlers/mail/broken.go": "package", "handlers/mail/x_test.go": "package mail\ntype Problem int",
		"api/openapi.yaml": apiText + "  /count:\n    get: { operationId: count, responses: { \"200\": { description: d } } }\n"}))
	if ds := again(t, m, nil); len(ds) > 0 {
		t.Errorf("%+v", ds)
	}
	if has(m, "handlers/mail/count_call.go") || has(m, "handlers/mail/handler.go") || !has(m, "handlers/mail/list_threads_call.go") || !has(m, "handlers/mail/problem.go") {
		t.Error("the seeds do not go by what is in the user's files")
	}
}

func TestAFunctionGetsAnAPIAndLosesIt(t *testing.T) {
	alone := behindAnAPI("mail") + "input: { type: Question }\noutput: { type: Answer }\n"
	other := strings.ReplaceAll(apiText, "function: mail", "function: other")
	m := repoOf(t, apiFiles(map[string]string{"rdk/mail.yaml": alone, "rdk/other.yaml": behindAnAPI("other"), "api/openapi.yaml": other}))
	if ds := again(t, m, nil); len(ds) > 0 {
		t.Errorf("%+v", ds)
	}

	ds := again(t, m, map[string]string{"rdk/mail.yaml": behindAnAPI("mail"), "rdk/other.yaml": strings.Replace(alone, "mail", "other", 1), "api/openapi.yaml": apiText})
	wantOutdated(t, ds, "handlers/mail/handler.go", "rdk never calls the method Handle", "*_call.go")
	if !has(m, "handlers/mail/list_threads_call.go") || !has(m, "handlers/mail/problem.go") {
		t.Error("the function has no files for its calls")
	}
	wantOutdated(t, ds, "handlers/other/list_threads_call.go", "rdk-managed/api/other", "needs the method Handle")
	wantOutdated(t, ds, "handlers/other/problem.go", "rdk-managed/api/other", "needs the method Handle")

	// A method that takes what a call for the rest of a path takes, and a helper.
	ds = again(t, m, map[string]string{"handlers/mail/files_call.go": `package mail

import "github.com/aws/aws-lambda-go/events"

func (h Handler) Files(in events.APIGatewayV2HTTPRequest) {}
func (h Handler) help(in events.APIGatewayV2HTTPRequest)  {}
`})
	wantOutdated(t, ds, "handlers/mail/files_call.go", "rdk never calls the method Files", "delete it")
}
