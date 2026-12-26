package apply

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
)

const (
	commitOld = "v0.0.0-20261226081711-c0b70b812fec"
	commitNew = "v0.0.0-20261226103424-0c89a2035333"
)

func applyAs(r outsideRepo, version string, allowOlder bool) (Result, error) {
	return run(r.store, Options{Version: version, AllowOlder: allowOlder}, connect.Resolve, naming.Default{}, outsideSet{}.spec())
}

func TestTheVersionThatMadeTheFiles(t *testing.T) {
	const unknown = "an unknown version"
	tests := []struct {
		name     string
		manifest string // the previous manifest's rdk_version
		running  string
		refused  bool   // without --allow-older
		from     string // in the line that says what changed; empty is no line
	}{
		{"the same release", "v0.1.0", "v0.1.0", false, ""},
		{"a newer release", "v0.1.0", "v0.2.0", false, "v0.1.0"},
		{"an older release", "v0.2.0", "v0.1.0", true, "v0.2.0"},
		{"numbers, not text", "v0.9.0", "v0.10.0", false, "v0.9.0"},
		{"the same commit", commitNew, commitNew, false, ""},
		{"a later commit", commitOld, commitNew, false, commitOld},
		{"an earlier commit", commitNew, commitOld, true, commitNew},
		{"a commit, then the first release", commitNew, "v0.1.0", false, commitNew},
		{"the first release, then a commit from before it", "v0.1.0", commitNew, true, "v0.1.0"},
		{"a commit after the release", "v0.1.0", "v0.1.1-0.20261227000000-abcdef123456", false, "v0.1.0"},
		{"a prerelease, then its release", "v0.2.0-rc.1", "v0.2.0", false, "v0.2.0-rc.1"},
		{"a release, then its prerelease", "v0.2.0", "v0.2.0-rc.1", true, "v0.2.0"},
		{"a development build twice", "dev", "dev", false, ""},
		{"a release, then a development build", "v0.1.0", "dev", false, "v0.1.0"},
		{"a development build, then a release", "dev", "v0.1.0", false, "dev"},
		{"no version", "", "v0.1.0", false, unknown},
		{"no version, and a development build", "", "dev", false, unknown},
		{"not a version", "latest\n", "v0.1.0", false, unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			eachStore(t, func(t *testing.T, r outsideRepo) {
				b, err := json.Marshal(map[string]any{"rdk_version": tt.manifest, "outside_files": map[string]string{}})
				if err != nil {
					t.Fatal(err)
				}
				r.put(manifestPath, string(b))
				r.put(ManagedDir+"/README.md", "before")

				res, err := applyAs(r, tt.running, false)
				if tt.refused {
					wantCodes(t, err, diag.CodeOlderRdk)
					for _, want := range []string{tt.manifest, tt.running, "rdk@" + tt.manifest, "--allow-older"} {
						if !strings.Contains(diagText(err), want) {
							t.Errorf("the refusal lacks %q:\n%s", want, diagText(err))
						}
					}
					if got, _ := r.read(manifestPath); got != string(b) {
						t.Errorf("the manifest was written: %s", got)
					}
					if got, _ := r.read(ManagedDir + "/README.md"); got != "before" {
						t.Error("a file was written")
					}
					res, err = applyAs(r, tt.running, true)
				}
				if err != nil {
					t.Fatal(err)
				}
				if got := prevManifest(t, r).RdkVersion; got != tt.running {
					t.Errorf("the manifest names %q", got)
				}
				switch d := res.VersionChanged; {
				case tt.from == "" && d != nil:
					t.Errorf("nothing changed, and it says %q", d.Summary)
				case tt.from != "" && d == nil:
					t.Error("it does not say that the version changed")
				case d != nil:
					if d.Code != diag.CodeRdkVersionChanged || !strings.Contains(d.Summary, "from "+tt.from+" to "+tt.running+":") || strings.Contains(d.Summary, "\n") {
						t.Errorf("%+v", d)
					}
					if got := strings.Contains(d.Summary, "development build"); got != (tt.running == "dev") {
						t.Errorf("about a development build: %q", d.Summary)
					}
				}
				// The next apply has nothing to say.
				if res, err = applyAs(r, tt.running, false); err != nil || res.VersionChanged != nil {
					t.Errorf("the next apply: %v, %+v", err, res.VersionChanged)
				}
			})
		})
	}
}

func diagText(err error) string {
	var d *diag.Error
	if !errors.As(err, &d) {
		return ""
	}
	return d.Summary + "\n" + d.Hint
}

func TestAFirstApplySaysNothingOfVersions(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		res, err := applyAs(r, "v0.1.0", false)
		if err != nil || res.VersionChanged != nil {
			t.Errorf("%v, %+v", err, res.VersionChanged)
		}
	})
}

// A definition, an outside file or a form of the manifest that only the newer rdk knows would otherwise be
// blamed, and the user sent to edit it.
func TestTheOlderRdkIsRefusedBeforeWhatItDoesNotKnow(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		r.put("rdk/new.yaml", "kind: something-new\nname: x\n")
		for _, files := range []string{`{"a/new/file": "x"}`, `[{"path": "a/new/file"}]`} {
			r.put(manifestPath, `{"rdk_version": "v0.2.0", "outside_files": `+files+`}`)
			_, err := applyAs(r, "v0.1.0", false)
			wantCodes(t, err, diag.CodeOlderRdk)
		}
	})
}

// A manifest that is not JSON has no version. What is wrong with it is still said
// after the definitions' own errors, as before.
func TestAnUnreadableManifestIsNotAnOlderRdk(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		r.put(manifestPath, "<<<<<<< HEAD\n")
		_, err := applyAs(r, "v0.1.0", false)
		wantCodes(t, err, diag.CodeManifestUnreadable)
		_, err = applyAs(r, "v0.1.0", true)
		wantCodes(t, err, diag.CodeManifestUnreadable)
	})
}
