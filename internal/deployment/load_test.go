package deployment

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

const goodFile = `github:
  repository_id: "1508062318"
  owner_id: "41766555"
aws:
  state_prefix: my-state
  accounts:
    workloads-dev: "111111111111"
    workloads-prod: "111111111112"
environments:
  dev: {region: ap-southeast-2}
  prod: {region: us-east-1, reviewers: [alice, acme-org/platform]}
`

const minimalFile = `github:
  repository_id: "1"
  owner_id: "2"
`

func memWith(t *testing.T, files map[string]string) repofs.Store {
	t.Helper()
	m := repofs.NewMem()
	for name, body := range files {
		if err := m.Seed("rdk/deployments/"+name, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

const dir = "rdk/deployments"

func TestLoadParsesAFile(t *testing.T) {
	files, _, err := Load(memWith(t, map[string]string{"github.com/acme/app.yaml": goodFile}), dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []File{{
		Path:         Path{"github.com", "acme", "app"},
		File:         "rdk/deployments/github.com/acme/app.yaml",
		RepositoryID: "1508062318",
		OwnerID:      "41766555",
		StatePrefix:  "my-state",
		StateProfile: "standard",
		Accounts:     map[string]string{"workloads-dev": "111111111111", "workloads-prod": "111111111112"},
		Environments: map[string]Environment{
			"dev":  {Region: "ap-southeast-2", Reviewers: []string{}, DNSZones: map[string]DNSZone{}},
			"prod": {Region: "us-east-1", Reviewers: []string{"alice", "acme-org/platform"}, DNSZones: map[string]DNSZone{}},
		},
	}}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("files = %#v\nwant    %#v", files, want)
	}
}

func TestLoadAppliesDefaultsAndAllowsEmptyMaps(t *testing.T) {
	files, _, err := Load(memWith(t, map[string]string{"github.com/acme/app.yaml": minimalFile}), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("files = %v, want one", files)
	}
	f := files[0]
	if f.StatePrefix != "rdk-terraform-state" || f.StateProfile != "standard" {
		t.Errorf("defaults = %q / %q", f.StatePrefix, f.StateProfile)
	}
	if f.Accounts == nil || len(f.Accounts) != 0 || f.Environments == nil || len(f.Environments) != 0 {
		t.Errorf("maps must be empty and non-nil: %#v / %#v", f.Accounts, f.Environments)
	}
}

func TestLoadWithNoDirectoryOrNoFilesIsEmpty(t *testing.T) {
	for name, store := range map[string]repofs.Store{
		"no directory": repofs.NewMem(),
		"other files":  memWith(t, nil),
	} {
		files, _, err := Load(store, dir)
		if err != nil || len(files) != 0 {
			t.Errorf("%s: files = %v, err = %v", name, files, err)
		}
	}
}

func TestLoadRejectsBadPathsNamingTheFile(t *testing.T) {
	cases := map[string]string{
		"github.com/acme/app.yml":      diag.CodeDeploymentPathBad,
		"stray.yaml":                   diag.CodeDeploymentPathBad,
		"github.com/acme/sub/app.yaml": diag.CodeDeploymentPathBad,
		"gitlab.com/acme/app.yaml":     diag.CodeDeploymentHostUnsupported,
	}
	for rel, code := range cases {
		_, _, err := Load(memWith(t, map[string]string{rel: minimalFile}), dir)
		if err == nil {
			t.Errorf("%s accepted", rel)
			continue
		}
		d := diagOf(t, err)
		if d.Code != code || d.File != dir+"/"+rel {
			t.Errorf("%s: code/file = %q/%q, want %q/%q", rel, d.Code, d.File, code, dir+"/"+rel)
		}
	}
}

func TestLoadFieldRules(t *testing.T) {
	cases := []struct{ name, body, code, field string }{
		{"missing repository_id", "github: {owner_id: \"2\"}\n", diag.CodeMissingField, "github.repository_id"},
		{"missing owner_id", "github: {repository_id: \"2\"}\n", diag.CodeMissingField, "github.owner_id"},
		{"unquoted id", "github: {repository_id: 15, owner_id: \"2\"}\n", diag.CodeNumberNotString, "github.repository_id"},
		{"leading zero id", "github: {repository_id: \"015\", owner_id: \"2\"}\n", diag.CodeFieldBadFormat, "github.repository_id"},
		{"non-digit id", "github: {repository_id: \"1\", owner_id: \"x\"}\n", diag.CodeFieldBadFormat, "github.owner_id"},
		{"unknown top-level key", minimalFile + "gihub: {}\n", diag.CodeUnknownField, "gihub"},
		{"unknown github key", "github: {repository_id: \"1\", owner_id: \"2\", repo: x}\n", diag.CodeUnknownField, "github.repo"},
		{"bad state prefix", minimalFile + "aws: {state_prefix: Bad_Prefix}\n", diag.CodeFieldNotIdentifier, "aws.state_prefix"},
		{"bad state profile", minimalFile + "aws: {state_profile: premium}\n", diag.CodeFieldNotInChoices, "aws.state_profile"},
		{"unquoted account", minimalFile + "aws: {accounts: {dev: 111111111111}}\n", diag.CodeNumberNotString, "aws.accounts.dev"},
		{"short account", minimalFile + "aws: {accounts: {dev: \"1111\"}}\n", diag.CodeFieldBadFormat, "aws.accounts.dev"},
		{"bad account name", minimalFile + "aws: {accounts: {Dev: \"111111111111\"}}\n", diag.CodeFieldNotIdentifier, "aws.accounts.Dev"},
		{"missing region", minimalFile + "environments: {dev: {}}\n", diag.CodeMissingField, "environments.dev.region"},
		{"bad region", minimalFile + "environments: {dev: {region: Sydney}}\n", diag.CodeFieldBadFormat, "environments.dev.region"},
		{"region longer than names allow for", minimalFile + "environments: {dev: {region: xx-aaaaaaaaaa-1}}\n", diag.CodeStringTooLong, "environments.dev.region"},
		{"bad environment name", minimalFile + "environments: {Dev: {region: ap-southeast-2}}\n", diag.CodeFieldNotIdentifier, "environments.Dev"},
		{"unknown environment key", minimalFile + "environments: {dev: {region: ap-southeast-2, account: x}}\n", diag.CodeUnknownField, "environments.dev.account"},
		{"bad reviewer", minimalFile + "environments: {dev: {region: ap-southeast-2, reviewers: [\"bad name\"]}}\n", diag.CodeFieldBadFormat, "environments.dev.reviewers[0]"},
		{"repeated reviewer", minimalFile + "environments: {dev: {region: ap-southeast-2, reviewers: [a, A]}}\n", diag.CodeListDuplicate, "environments.dev.reviewers[1]"},
		{"too many reviewers", minimalFile + "environments: {dev: {region: ap-southeast-2, reviewers: [a, b, c, d, e, f, g]}}\n", diag.CodeListTooLong, "environments.dev.reviewers"},
		{"empty file", "", diag.CodeEmptyFile, ""},
		{"two documents", minimalFile + "---\n" + minimalFile, diag.CodeMultiDocument, ""},
		{"invalid yaml", "github: [\n", diag.CodeInvalidYAML, ""},
	}
	const rel = "github.com/acme/app.yaml"
	for _, c := range cases {
		_, _, err := Load(memWith(t, map[string]string{rel: c.body}), dir)
		if err == nil {
			t.Errorf("%s: accepted", c.name)
			continue
		}
		d := diagOf(t, err)
		if d.Code != c.code || d.Field != c.field || d.File != dir+"/"+rel {
			t.Errorf("%s: code/field/file = %q/%q/%q, want %q/%q/%q (%s)", c.name, d.Code, d.Field, d.File, c.code, c.field, dir+"/"+rel, d.Summary)
		}
	}
}

func TestLoadSortsByPathAndIgnoresMapOrder(t *testing.T) {
	files, _, err := Load(memWith(t, map[string]string{
		"github.com/zed/z.yaml":  minimalFile,
		"github.com/acme/b.yaml": minimalFile,
		"github.com/acme/a.yaml": minimalFile,
		"github.com/Zeta/q.yaml": minimalFile,
	}), dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range files {
		got = append(got, f.Path.String())
	}
	want := []string{"github.com/Zeta/q", "github.com/acme/a", "github.com/acme/b", "github.com/zed/z"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

// A case-insensitive file system cannot hold both, and only one can match
// GitHub's capitalisation; the file named is the later one in path order.
func TestLoadRefusesPathsThatDifferOnlyByCase(t *testing.T) {
	_, _, err := Load(memWith(t, map[string]string{
		"github.com/Acme/App.yaml": minimalFile,
		"github.com/acme/app.yaml": minimalFile,
	}), dir)
	d := diagOf(t, err)
	if d.Code != diag.CodeDeploymentPathCase {
		t.Fatalf("code = %q", d.Code)
	}
	if d.File != dir+"/github.com/acme/app.yaml" || !strings.Contains(d.Summary, dir+"/github.com/Acme/App.yaml") {
		t.Errorf("file/summary = %q / %q: want the later path named, and the earlier in the summary", d.File, d.Summary)
	}
}

func TestLoadIsIndependentOfInsertionOrder(t *testing.T) {
	a := map[string]string{"github.com/b/x.yaml": goodFile, "github.com/a/x.yaml": minimalFile}
	one, _, err1 := Load(memWith(t, a), dir)
	m := repofs.NewMem()
	for _, rel := range []string{"github.com/a/x.yaml", "github.com/b/x.yaml"} {
		if err := m.Seed(dir+"/"+rel, []byte(a[rel])); err != nil {
			t.Fatal(err)
		}
	}
	two, _, err2 := Load(m, dir)
	if err1 != nil || err2 != nil || !reflect.DeepEqual(one, two) {
		t.Errorf("order dependent: %v %v", err1, err2)
	}
}

// A file nobody chose to put there is mentioned, as it is in rdk/, and is
// neither a deployment nor an error: at the root, under a host and under an
// owner.
func TestLoadWarnsOfMachineAndEditorFilesInsteadOfRefusingThem(t *testing.T) {
	names := map[string]string{
		".DS_Store":                           diag.CodeMachineFile,
		"github.com/.DS_Store":                diag.CodeMachineFile,
		"github.com/acme/.DS_Store":           diag.CodeMachineFile,
		"github.com/acme/Thumbs.db":           diag.CodeMachineFile,
		"github.com/acme/.app.yaml.swp":       diag.CodeMachineFile,
		"github.com/acme/.#app.yaml":          diag.CodeMachineFile,
		"github.com/acme/app.yaml~":           diag.CodeEditorArtifact,
		"github.com/acme/app.yaml.orig":       diag.CodeEditorArtifact,
		"github.com/acme/other.yaml.disabled": diag.CodeSetAside,
	}
	files := map[string]string{"github.com/acme/app.yaml": minimalFile}
	for rel := range names {
		files[rel] = "not a deployment"
	}
	got, warns, err := Load(memWith(t, files), dir)
	if err != nil {
		t.Fatalf("a machine or editor file was refused: %v", err)
	}
	if len(got) != 1 || got[0].File != dir+"/github.com/acme/app.yaml" {
		t.Errorf("files = %+v", got)
	}
	if len(warns) != len(names) {
		t.Fatalf("warnings = %+v, want %d", warns, len(names))
	}
	for _, w := range warns {
		rel, ok := strings.CutPrefix(w.File, dir+"/")
		if !ok || names[rel] != w.Code || !diag.IsWarning(w.Code) {
			t.Errorf("warning %+v, want code %q and the repository-relative path", w, names[rel])
		}
	}
	for i := 1; i < len(warns); i++ {
		if warns[i-1].File > warns[i].File {
			t.Errorf("warnings are not in path order: %v before %v", warns[i-1].File, warns[i].File)
		}
	}
	// Anything else that is not a .yaml is still a bad path.
	_, _, err = Load(memWith(t, map[string]string{"github.com/acme/notes.txt": "x"}), dir)
	if d := diagOf(t, err); d.Code != diag.CodeDeploymentPathBad {
		t.Errorf("notes.txt: %v", err)
	}
}

// The github block is optional: a file that lists no account or environment
// needs no ids (Check asks for them once it does). A block that is there is
// complete.
func TestLoadAcceptsAFileWithoutTheGitHubBlock(t *testing.T) {
	files, _, err := Load(memWith(t, map[string]string{"github.com/acme/app.yaml": "aws:\n  accounts: {}\nenvironments: {}\n"}), dir)
	if err != nil {
		t.Fatal(err)
	}
	if f := files[0]; f.RepositoryID != "" || f.OwnerID != "" {
		t.Errorf("ids = %q / %q, want none", f.RepositoryID, f.OwnerID)
	}
}

func TestLoadAlarmTopic(t *testing.T) {
	load := func(topic string) ([]File, error) {
		files, _, err := Load(memWith(t, map[string]string{"github.com/acme/a.yaml": "environments:\n  dev: {region: ap-southeast-2, alarm_topic: \"" + topic + "\"}\n"}), dir)
		return files, err
	}
	const topic = "arn:aws:sns:ap-southeast-2:111111111111:on-call"
	files, err := load(topic)
	if err != nil || files[0].Environments["dev"].AlarmTopic != topic {
		t.Errorf("files = %v, %v", files, err)
	}
	for _, bad := range []string{
		topic + ".fifo", topic + ":0a1b2c3d", "on-call", "arn:aws:sqs:ap-southeast-2:111111111111:on-call",
		"arn:aws:sns:ap-southeast-2:1111:on-call", "arn:aws:sns:ap-southeast-2:111111111111:${x}",
	} {
		if _, err := load(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

func TestLoadZones(t *testing.T) {
	load := func(zone string) ([]File, error) {
		files, _, err := Load(memWith(t, map[string]string{"github.com/acme/a.yaml": "environments:\n  dev: {region: ap-southeast-2, dns_zones: { main: " + zone + " }}\n"}), dir)
		return files, err
	}
	files, err := load("{ type: by-role, domain: test.example.com, zone_id: " + aZoneID + ", read_role: \"" + readRole + "\", write_role: \"" + writeRole + "\", names: { login: signin.example.com } }")
	want := DNSZone{ZoneByRole, "test.example.com", aZoneID, readRole, writeRole, map[string]string{"login": "signin.example.com"}, nil}
	if err != nil || !reflect.DeepEqual(files[0].Environments["dev"].DNSZones, map[string]DNSZone{"main": want}) {
		t.Errorf("files = %+v, %v", files, err)
	}
	for bad, code := range map[string]string{
		"{ domain: example.com }":                                 diag.CodeMissingField,
		"{ type: by-hand, domain: example.com }":                  diag.CodeFieldNotInChoices,
		"{ type: route53, domain: Example.com }":                  diag.CodeFieldBadFormat,
		"{ type: route53, domain: example.com. }":                 diag.CodeFieldBadFormat,
		"{ type: route53, domain: com }":                          diag.CodeFieldBadFormat,
		"{ type: route53, domain: '*.example.com' }":              diag.CodeFieldBadFormat,
		"{ type: route53, domain: https://example.com }":          diag.CodeFieldBadFormat,
		"{ type: route53, zone_id: /hostedzone/Z01 }":             diag.CodeFieldBadFormat,
		"{ type: by-role, read_role: dns-read }":                  diag.CodeFieldBadFormat,
		"{ type: by-role, write_role: 'arn:aws:iam::1:role/x' }":  diag.CodeFieldBadFormat,
		"{ type: route53, names: { login: signin } }":             diag.CodeFieldBadFormat,
		"{ type: route53, names: { Login: signin.example.com } }": diag.CodeFieldNotIdentifier,
		"{ type: route53, ttl: 5 }":                               diag.CodeUnknownField,
	} {
		_, err := load(bad)
		if err == nil {
			t.Errorf("%s was taken", bad)
		} else if d := diagOf(t, err); d.Code != code {
			t.Errorf("%s: %s, want %s (%s)", bad, d.Code, code, d.Summary)
		}
	}
}
