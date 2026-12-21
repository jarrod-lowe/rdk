package generate

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/naming"
)

func buildReadme(t *testing.T, withConnections bool) string {
	t.Helper()
	defs := connectedDefs()
	if !withConnections {
		defs = defs[:3] // config and the two buckets: no consumer
	}
	set, err := Build(defs, resolved(t, defs), naming.Table{}, Context{ModulePath: "example.com/m"})
	if err != nil {
		t.Fatal(err)
	}
	return read(t, materialize(t, set), "rdk-managed/README.md")
}

func TestReadmeUnchangedWithoutConnections(t *testing.T) {
	if got := buildReadme(t, false); got != readme {
		t.Errorf("README changed without connections:\n%s", got)
	}
}

func TestReadmeListsConnectionsFromTheGraph(t *testing.T) {
	got := buildReadme(t, true)
	if !strings.HasPrefix(got, readme) {
		t.Fatalf("README does not start with the static text:\n%s", got)
	}
	want := `
## Connections

### archive (s3-bucket)

Connected from:

- thumbnailer (lambda)
  - Settings: ` + "`profile: read-write`" + `

### photos (s3-bucket)

Connected from:

- thumbnailer (lambda)
  - Settings: ` + "`profile: read-only`" + `

### thumbnailer (lambda)

Connects to:

- archive (s3-bucket)
  - Settings: ` + "`profile: read-write`" + `
  - Receives: ` + "`ARCHIVE_BUCKET_ARN`, `ARCHIVE_BUCKET_NAME`" + `
- photos (s3-bucket)
  - Settings: ` + "`profile: read-only`" + `
  - Receives: ` + "`PHOTOS_BUCKET_ARN`, `PHOTOS_BUCKET_NAME`" + `
`
	if rest := strings.TrimPrefix(got, readme); rest != want {
		t.Errorf("connections section:\n got: %q\nwant: %q", rest, want)
	}
}

func TestCodeSpanSurvivesBackticks(t *testing.T) {
	for in, want := range map[string]string{
		"plain":     "`plain`",
		"a`b":       "``a`b``",
		"a``b`c":    "```a``b`c```",
		"`lead":     "`` `lead ``",
		"trail`":    "`` trail` ``",
		"/foo_bar*": "`/foo_bar*`",
	} {
		if got := codeSpan(in); got != want {
			t.Errorf("codeSpan(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSettingTextRendersMapsAndListsDeterministically(t *testing.T) {
	cases := map[string]struct {
		in   any
		want string
	}{
		"string":       {"read-only", "read-only"},
		"int":          {3, "3"},
		"list":         {[]any{"a", "b"}, `["a","b"]`},
		"map":          {map[string]any{"z": 1, "a": []any{true}}, `{"a":[true],"z":1}`},
		"nil":          {nil, "null"},
		"newline":      {"one\ntwo\r\nthree", `one\ntwo\r\nthree`},
		"list newline": {[]any{"a\nb"}, `["a\nb"]`},
	}
	for name, c := range cases {
		if got := settingText(c.in); got != c.want {
			t.Errorf("%s: settingText = %q, want %q", name, got, c.want)
		}
		if strings.ContainsAny(settingText(c.in), "\r\n") {
			t.Errorf("%s: output holds a raw newline", name)
		}
	}
}
