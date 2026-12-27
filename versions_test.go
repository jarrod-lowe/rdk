package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/manifest"
)

// Dependabot raises the versions of the actions in internal/pipeline/static, and of the
// modules in go.mod, and both go into what rdk generates (DD-33). It cannot run
// -update, so TestGolden leaves those versions out, and only those: the golden files have
// the ones of the last -update. The tests below are for the versions themselves.

// remoteAction is a line that uses an action of another repository in the only way that
// rdk allows: by a full hash, with the exact version in a comment. Its groups are what is
// before the hash, the action's repository, the hash and the version.
var remoteAction = regexp.MustCompile(`(?m)^( *(?:- )?uses: ([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)(?:/[A-Za-z0-9_./-]+)?@)([0-9a-f]{40}) # (v\d+\.\d+\.\d+)$`)

// pinnedModule is a line of the build program's versions.go.
var pinnedModule = regexp.MustCompile(`(?m)^(\t\{"[^"\n]+", ")v\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?("\},)$`)

func withoutActionVersion(content string) string {
	return remoteAction.ReplaceAllString(content, "${1}HASH # VERSION")
}

func withoutActionVersions(tree map[string]string) map[string]string {
	out := map[string]string{}
	for p, content := range tree {
		out[p] = withoutActionVersion(content)
	}
	return out
}

// withoutVersions is a tree of generated files with those versions left out. The manifest
// has the hash of each file outside the managed directory, so there it gets the hash of
// that file without versions, once the one that it has is seen to be right.
func withoutVersions(tree, outside map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for p, content := range tree {
		switch {
		case strings.HasSuffix(p, ".yml"):
			content = withoutActionVersion(content)
		case p == "build/versions.go":
			content = pinnedModule.ReplaceAllString(content, "${1}VERSION${2}")
		case p == "manifest.json":
			m, err := manifest.Parse([]byte(content))
			if err != nil {
				return nil, err
			}
			for file, hash := range m.OutsideFiles {
				line := fmt.Sprintf("%q: %q", file, hash)
				if want := manifest.Hash([]byte(outside[file])); hash != want {
					return nil, fmt.Errorf("the manifest has the hash %s for %s, whose hash is %s", hash, file, want)
				}
				if strings.Count(content, line) != 1 {
					return nil, fmt.Errorf("the manifest does not have the line %s once", line)
				}
				content = strings.Replace(content, line, fmt.Sprintf("%q: %q", file, manifest.Hash([]byte(withoutActionVersion(outside[file])))), 1)
			}
		}
		out[p] = content
	}
	return out, nil
}

func TestOnlyVersionsAreLeftOutOfTheGoldenComparison(t *testing.T) {
	t.Parallel()
	const (
		wf     = ".github/workflows/rdk.yml"
		action = "      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1\n"
		module = "var pinned = []pin{\n\t{\"golang.org/x/net\", \"v0.64.0\"},\n}\n"
	)
	compared := func(action, module, manifestOf string) string {
		t.Helper()
		outside := map[string]string{wf: "jobs:\n" + action}
		if manifestOf == "" {
			manifestOf = outside[wf]
		}
		tree := map[string]string{
			"pipeline/actions/a/action.yml": action,
			"build/versions.go":             module,
			"manifest.json":                 fmt.Sprintf("{\n  \"rdk_version\": \"golden\",\n  \"outside_files\": {\n    %q: %q\n  }\n}\n", wf, manifest.Hash([]byte(manifestOf))),
		}
		got, err := withoutVersions(tree, outside)
		if err != nil {
			return "error: " + err.Error()
		}
		return fmt.Sprint(got)
	}
	want := compared(action, module, "")
	other := strings.Repeat("ab", 20)
	for name, tt := range map[string]struct {
		action, module string
		same           bool
	}{
		"an action's new version": {strings.NewReplacer("3d3c42e5aac5ba805825da76410c181273ba90b1", other, "v7.0.1", "v8.0.0").Replace(action), module, true},
		"a module's new version":  {action, strings.Replace(module, "v0.64.0", "v0.65.0", 1), true},
		"a tag, and no hash":      {strings.Replace(action, "3d3c42e5aac5ba805825da76410c181273ba90b1", "v7.0.1", 1), module, false},
		"a short hash":            {strings.Replace(action, "3d3c42e5aac5ba805825da76410c181273ba90b1", "3d3c42e", 1), module, false},
		"no comment":              {strings.Replace(action, " # v7.0.1", "", 1), module, false},
		"a comment that is short": {strings.Replace(action, "v7.0.1", "v7", 1), module, false},
		"more in the comment":     {strings.Replace(action, "v7.0.1", "v7.0.1 x", 1), module, false},
		"another action":          {strings.Replace(action, "actions/checkout", "actions/cache", 1), module, false},
		"a part of the action":    {strings.Replace(action, "actions/checkout", "actions/checkout/x", 1), module, false},
		"another line":            {action + "        with:\n", module, false},
		"another module":          {action, strings.Replace(module, "x/net", "x/sys", 1), false},
		"no version of a module":  {action, strings.Replace(module, "v0.64.0", "", 1), false},
	} {
		if got := compared(tt.action, tt.module, ""); (got == want) != tt.same {
			t.Errorf("%s: compares equal: %v, want %v", name, got == want, tt.same)
		}
	}
	if got := compared(action, module, "something else"); !strings.HasPrefix(got, "error: the manifest has the hash") {
		t.Errorf("a wrong hash in the manifest gives %s", got)
	}
}

// Every action of another repository, in what rdk generates for each golden project and in
// rdk's own workflows, has a full hash with the exact version, and each action has one
// version in all of them. What the hash is the hash of is for zizmor to say, online
// (ref-version-mismatch, in the weekly check).
func TestEveryActionIsPinnedAndHasOneVersion(t *testing.T) {
	t.Parallel()
	texts := map[string]string{}
	for p, content := range readTree(t, ".github") {
		texts[".github/"+p] = content
	}
	cases, err := os.ReadDir(filepath.Join("testdata", "golden"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		work := goldenProject(t, c.Name())
		applyNew(t, work)
		for p, content := range readTree(t, work) {
			if strings.HasPrefix(p, apply.ManagedDir+"/") || strings.HasPrefix(p, ".github/") {
				texts[c.Name()+": "+p] = content
			}
		}
	}

	type version struct{ hash, tag string }
	versions, first, found := map[string]version{}, map[string]string{}, map[string]int{}
	uses := regexp.MustCompile(`(^|[^-\w])uses["']?\s*:`)
	for p, content := range texts {
		if !strings.HasSuffix(p, ".yml") && !strings.HasSuffix(p, ".yaml") {
			continue
		}
		for i, line := range strings.Split(content, "\n") {
			trimmed := strings.TrimPrefix(strings.TrimSpace(line), "- ")
			if strings.HasPrefix(trimmed, "#") || !uses.MatchString(line) || strings.HasPrefix(trimmed, "uses: ./") {
				continue
			}
			m := remoteAction.FindStringSubmatch(line)
			if m == nil {
				t.Errorf("%s:%d: want the full hash of a commit, and its exact version as the comment, such as # v1.2.3: %s", p, i+1, trimmed)
				continue
			}
			repository, v := strings.ToLower(m[2]), version{m[3], m[4]}
			found[strings.Split(p, ":")[0]]++
			if other, ok := versions[repository]; ok && other != v {
				t.Errorf("%s has %s of %s, and %s has %s", p, v, repository, first[repository], other)
			}
			if _, ok := versions[repository]; !ok {
				versions[repository], first[repository] = v, p
			}
		}
	}
	if found["pipeline"] < 8 || found[".github/workflows/ci.yml"] < 5 {
		t.Errorf("found %v; the test is not looking", found)
	}
}
