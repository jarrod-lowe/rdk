package deployment_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// The moved-field messages in the kind packages (which cannot import this
// package) and the directory parse skips both spell out where deployment files
// live. They must agree with the directory that is loaded.
func TestWhereDeploymentFilesLiveIsSpelledTheSameEverywhere(t *testing.T) {
	if got, want := deployment.DefaultDir, "rdk/"+parse.DeploymentsDir; got != want {
		t.Fatalf("DefaultDir = %q, parse skips %q", got, want)
	}
	var msg strings.Builder
	for name, body := range map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\nrepository: acme-org/demo\n",
		"rdk/dev.yaml":    "kind: environment\nname: dev\ndescription: d\ntype: development\naccount: main\nregion: eu-west-1\n",
	} {
		m := repofs.NewMem()
		if err := m.Seed(name, []byte(body)); err != nil {
			t.Fatal(err)
		}
		_, _, err := parse.Dir(m, "rdk")
		if err == nil {
			t.Fatalf("%s: moved fields were accepted", name)
		}
		collect(&msg, err)
	}
	for _, want := range []string{deployment.DefaultDir + "/github.com/acme-org/demo.yaml", deployment.DefaultDir + "/<host>/<owner>/<repo>.yaml"} {
		if !strings.Contains(msg.String(), want) {
			t.Errorf("the moved messages do not name %s:\n%s", want, msg.String())
		}
	}
}

func collect(msg *strings.Builder, err error) {
	var walk func(error)
	walk = func(e error) {
		if j, ok := e.(interface{ Unwrap() []error }); ok {
			for _, x := range j.Unwrap() {
				walk(x)
			}
			return
		}
		var d *diag.Error
		if errors.As(e, &d) {
			msg.WriteString(d.Summary + " | " + d.Hint + "\n")
		}
	}
	walk(err)
}
