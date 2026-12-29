package parse

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// AWS refuses a parameter whose path begins with aws or ssm, /awsome/ too (measured), and a
// project's path begins with its name. The author hears it once, about the name, with or without environments.
func TestAProjectCannotHaveANameThatAWSKeeps(t *testing.T) {
	const environment = "kind: environment\nname: dev\ndescription: d\ntype: dev\naccount: workloads-dev\n"
	config := func(name string) string { return "kind: config\nname: " + name + "\n" }
	for _, name := range []string{"aws", "ssm", "aws-tools", "awsome", "ssmx"} {
		for _, files := range []map[string]string{
			{"config.yaml": config(name)},
			{"config.yaml": config(name), "dev.yaml": environment},
		} {
			_, _, err := Dir(memWith(t, files), "rdk")
			d := diagOf(t, err)
			if d.Code != diag.CodeReservedName || d.Field != "name" || !strings.HasSuffix(d.File, "config.yaml") ||
				!strings.Contains(d.Summary, `project name "`+name+`" begins with "`+name[:3]+`"`) || d.Hint == "" {
				t.Errorf("%s: diagnostic = %+v, want reserved-name on the config's name", name, d)
			}
		}
	}
	for _, name := range []string{"my-ssm", "project-aws", "aw", "ss-m", "published-notes", "unpublished"} {
		if _, _, err := Dir(memWith(t, map[string]string{"config.yaml": config(name)}), "rdk"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Its own parameters would be where every project's published addresses are (DD-43).
func TestAProjectCannotBeCalledPublished(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": "kind: config\nname: published\n"}), "rdk")
	if d := diagOf(t, err); d.Code != diag.CodeReservedName || d.Field != "name" || !strings.Contains(d.Summary, `project name "published" is reserved`) || !strings.Contains(d.Summary, "/published/") || d.Hint == "" {
		t.Errorf("diagnostic = %+v", d)
	}
}
