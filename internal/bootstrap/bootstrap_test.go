package bootstrap

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// sample is two environments in one account and region, one in another
// account and region: the shapes a README and a script must tell apart.
func sample() Spec {
	return Spec{
		Project:    "acme",
		Repository: "Acme-Org/acme",
		// Distinct from each other, so a swap shows.
		RepositoryID: "1508062318", RepositoryOwnerID: "41766555",
		StatePrefix: "rdk-terraform-state",
		Profile:     "standard",
		Environments: []Environment{
			{AccountName: "workloads-dev", Environment: naming.Environment{Name: "stage", Type: "stage", Account: "111111111111", Region: "ap-southeast-2"}, PlanRole: "acme-stage-rdk-plan", ApplyRole: "acme-stage-rdk-apply", Stack: "acme-stage-rdk-bootstrap", RolePath: "/rdk/acme/stage/", Boundary: "acme-stage-rdk-boundary", ReadPolicy: "acme-stage-rdk-read", DeployPolicy: "acme-stage-rdk-deploy", WebPolicy: "acme-stage-rdk-web", EventsPolicy: "acme-stage-rdk-events", SettingsPolicy: "acme-stage-rdk-settings", ServicesPolicy: "acme-stage-rdk-services", ParameterPath: "/acme/stage/", PublishedPath: "/published/stage/", ProjectPublishedPath: "/published/stage/acme/"},
			{AccountName: "workloads-dev", Environment: naming.Environment{Name: "dev", Type: "dev", Account: "111111111111", Region: "ap-southeast-2"}, PlanRole: "acme-dev-rdk-plan", ApplyRole: "acme-dev-rdk-apply", Stack: "acme-dev-rdk-bootstrap", RolePath: "/rdk/acme/dev/", Boundary: "acme-dev-rdk-boundary", ReadPolicy: "acme-dev-rdk-read", DeployPolicy: "acme-dev-rdk-deploy", WebPolicy: "acme-dev-rdk-web", EventsPolicy: "acme-dev-rdk-events", SettingsPolicy: "acme-dev-rdk-settings", ServicesPolicy: "acme-dev-rdk-services", ParameterPath: "/acme/dev/", PublishedPath: "/published/dev/", ProjectPublishedPath: "/published/dev/acme/", AlarmTopic: "arn:aws:sns:ap-southeast-2:333333333333:on-call"},
			{AccountName: "workloads-prod", Environment: naming.Environment{Name: "prod", Type: "prod", Account: "222222222222", Region: "us-east-1"}, PlanRole: "acme-prod-rdk-plan", ApplyRole: "acme-prod-rdk-apply", Stack: "acme-prod-rdk-bootstrap", RolePath: "/rdk/acme/prod/", Boundary: "acme-prod-rdk-boundary", ReadPolicy: "acme-prod-rdk-read", DeployPolicy: "acme-prod-rdk-deploy", WebPolicy: "acme-prod-rdk-web", EventsPolicy: "acme-prod-rdk-events", SettingsPolicy: "acme-prod-rdk-settings", ServicesPolicy: "acme-prod-rdk-services", ParameterPath: "/acme/prod/", PublishedPath: "/published/prod/", ProjectPublishedPath: "/published/prod/acme/"},
		},
	}
}

// render materialises the spec into a Mem store, so modes are visible too.
func render(t *testing.T, spec Spec) *repofs.Mem {
	t.Helper()
	set := repofs.NewFileSet()
	if err := Add(set, spec); err != nil {
		t.Fatalf("Add: %v", err)
	}
	mem := repofs.NewMem()
	if err := mem.Materialize("rdk-managed", set); err != nil {
		t.Fatal(err)
	}
	return mem
}

func file(t *testing.T, mem *repofs.Mem, name string) string {
	t.Helper()
	b, ok := mem.Files()["rdk-managed/bootstrap/"+name]
	if !ok {
		t.Fatalf("no file %s; have %v", name, slices.Sorted(fsKeys(mem)))
	}
	return string(b)
}

func fsKeys(mem *repofs.Mem) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range mem.Files() {
			if !yield(k) {
				return
			}
		}
	}
}

func TestNeedsAskForTheRolesAndTheStack(t *testing.T) {
	t.Parallel()
	env := naming.Environment{Name: "prod", Account: "222222222222", Region: "us-east-1"}
	needs, err := Needs(env)
	if err != nil {
		t.Fatal(err)
	}
	type want struct {
		input, label, qualifier, namespace string
		max                                int
	}
	wants := []want{
		{InputPlanRole, "plan role", "plan", "aws/iam-role/222222222222", 64},
		{InputApplyRole, "apply role", "apply", "aws/iam-role/222222222222", 64},
		{InputBoundary, "permissions boundary", "boundary", "aws/iam-policy/222222222222", 128},
		{InputRead, "read policy", "read", "aws/iam-policy/222222222222", 128},
		{InputDeploy, "deploy policy", "deploy", "aws/iam-policy/222222222222", 128},
		{InputWeb, "web policy", "web", "aws/iam-policy/222222222222", 128},
		{InputEvents, "events policy", "events", "aws/iam-policy/222222222222", 128},
		{InputSettings, "settings policy", "settings", "aws/iam-policy/222222222222", 128},
		{InputServices, "services policy", "services", "aws/iam-policy/222222222222", 128},
		{InputStack, "bootstrap stack", "bootstrap", "aws/cloudformation-stack/222222222222/us-east-1", 128},
	}
	if len(needs) != len(wants) {
		t.Fatalf("%d needs, want %d", len(needs), len(wants))
	}
	for i, w := range wants {
		n := needs[i]
		if n.Input != w.input || n.Label != w.label || n.Qualifier != w.qualifier || n.Namespace != w.namespace {
			t.Errorf("need %d = %+v, want %+v", i, n, w)
		}
		if n.Shape.Style != naming.Flat || n.Shape.MinLength != 1 || n.Shape.MaxLength != w.max || n.Shape.Global {
			t.Errorf("need %d shape = %+v", i, n.Shape)
		}
	}
}

func TestAddWritesOneDirectoryPerAccountName(t *testing.T) {
	t.Parallel()
	mem := render(t, sample())
	var got []string
	for p := range mem.Files() {
		if rel, ok := strings.CutPrefix(p, "rdk-managed/bootstrap/"); ok {
			got = append(got, rel)
		}
	}
	slices.Sort(got)
	// Named by account name, with no parameter files: their content is in the
	// deployment's JSON, and bootstrap.sh writes what it deploys with.
	want := []string{"github.sh", "protect.sh", "security.sh"} // one per repository, not per account
	for _, acct := range []string{"workloads-dev", "workloads-prod"} {
		for _, f := range []string{"README.md", "account.yaml", "bootstrap.sh", "roles.yaml"} {
			want = append(want, acct+"/"+f)
		}
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("files:\n got %v\nwant %v", got, want)
	}
	if mode, _ := mem.Mode("rdk-managed/bootstrap/github.sh"); mode&0o111 == 0 {
		t.Errorf("github.sh is not executable (%v)", mode)
	}
	for _, acct := range []string{"workloads-dev", "workloads-prod"} {
		mode, _ := mem.Mode("rdk-managed/bootstrap/" + acct + "/bootstrap.sh")
		if mode&0o111 == 0 {
			t.Errorf("bootstrap.sh for %s is not executable (%v)", acct, mode)
		}
		mode, _ = mem.Mode("rdk-managed/bootstrap/" + acct + "/account.yaml")
		if mode&0o111 != 0 {
			t.Errorf("account.yaml for %s is executable", acct)
		}
	}
}

// Two account names that share a number get a directory each: the directory is
// the name's, and what the number is belongs to the deployment.
func TestAccountNamesSharingANumberGetOwnDirectories(t *testing.T) {
	t.Parallel()
	spec := sample()
	spec.Environments[2].Account = "111111111111"
	spec.Environments[2].Region = "ap-southeast-2"
	mem := render(t, spec)
	for _, f := range []string{"workloads-dev/bootstrap.sh", "workloads-prod/bootstrap.sh"} {
		file(t, mem, f)
	}
}

func TestNoEnvironmentsWritesNothing(t *testing.T) {
	t.Parallel()
	spec := sample()
	spec.Environments = nil
	set := repofs.NewFileSet()
	if err := Add(set, spec); err != nil {
		t.Fatal(err)
	}
	if set.Len() != 0 {
		t.Fatalf("%d files for no environments", set.Len())
	}
}

func TestAddRefusesWhatCannotBeRendered(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(*Spec){
		"unknown profile":    func(s *Spec) { s.Profile = "paranoid" },
		"no role name":       func(s *Spec) { s.Environments[0].PlanRole = "" },
		"no role path":       func(s *Spec) { s.Environments[0].RolePath = "" },
		"every role":         func(s *Spec) { s.Environments[0].RolePath = "/" },
		"no boundary":        func(s *Spec) { s.Environments[0].Boundary = "" },
		"no read policy":     func(s *Spec) { s.Environments[0].ReadPolicy = "" },
		"no deploy policy":   func(s *Spec) { s.Environments[0].DeployPolicy = "" },
		"no web policy":      func(s *Spec) { s.Environments[0].WebPolicy = "" },
		"no events policy":   func(s *Spec) { s.Environments[0].EventsPolicy = "" },
		"no settings policy": func(s *Spec) { s.Environments[0].SettingsPolicy = "" },
		"no services policy": func(s *Spec) { s.Environments[0].ServicesPolicy = "" },
		"no parameters":      func(s *Spec) { s.Environments[0].ParameterPath = "" },
		"all parameters":     func(s *Spec) { s.Environments[0].ParameterPath = "/" },
		"no addresses":       func(s *Spec) { s.Environments[0].PublishedPath = "" },
		"all are its own":    func(s *Spec) { s.Environments[0].ProjectPublishedPath = "/" },
		"no stack name":      func(s *Spec) { s.Environments[0].Stack = "" },
		"no project":         func(s *Spec) { s.Project = "" },
		"no account name":    func(s *Spec) { s.Environments[0].AccountName = "" },
	} {
		t.Run(name, func(t *testing.T) {
			spec := sample()
			spec.Environments = slices.Clone(spec.Environments)
			edit(&spec)
			if err := Add(repofs.NewFileSet(), spec); err == nil {
				t.Fatal("Add succeeded")
			}
		})
	}
}

// The files Add writes hold nothing of a deployment, so they are written for
// a spec that has none; what a deployment's parameters need is checked apart.
func TestAddWritesTheSameFilesWhateverTheDeploymentIs(t *testing.T) {
	t.Parallel()
	want := render(t, sample()).Files()
	spec := sample()
	spec.Repository, spec.RepositoryID, spec.RepositoryOwnerID, spec.StatePrefix = "", "", "", ""
	got := render(t, spec).Files()
	if len(got) != len(want) {
		t.Fatalf("%d files, want %d", len(got), len(want))
	}
	for p, b := range want {
		if string(got[p]) != string(b) {
			t.Errorf("%s depends on the deployment", p)
		}
	}
}

func TestCheckDeploymentRefusesWhatCannotNameTheTrust(t *testing.T) {
	t.Parallel()
	if err := CheckDeployment(sample()); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*Spec){
		"no repository":    func(s *Spec) { s.Repository = "" },
		"no repository id": func(s *Spec) { s.RepositoryID = "" },
		"no owner id":      func(s *Spec) { s.RepositoryOwnerID = "" },
		"no state prefix":  func(s *Spec) { s.StatePrefix = "" },
	} {
		spec := sample()
		edit(&spec)
		if err := CheckDeployment(spec); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestOutputDoesNotDependOnEnvironmentOrder(t *testing.T) {
	t.Parallel()
	want := render(t, sample()).Files()
	spec := sample()
	slices.Reverse(spec.Environments)
	got := render(t, spec).Files()
	if len(got) != len(want) {
		t.Fatalf("%d files, want %d", len(got), len(want))
	}
	for p, b := range want {
		if string(got[p]) != string(b) {
			t.Errorf("%s differs when the environments are reordered", p)
		}
	}
}

// pinned records, per profile version, a hash of the rendered fragment. A
// A profile version is a promise about every bucket created with it, and the
// account template is what keeps that promise: a repo whose rdk is older must
// be able to tell by the version number alone what a bucket holds. So the hash
// is of the whole rendered account.yaml, and any change to the template,
// however small, fails here until the version is raised: add a profile entry
// for the new version and pin its hash. Never edit a pinned entry. Only the
// newest version of a profile is rendered, so only it can be checked; the
// older entries stay as a record that those versions existed.
var pinned = map[string]string{
	"standard@1": "2f52b8f281d19983150238eb58df037bfadb9f35d796c7f499736f72ceeda442",
}

func TestProfilesArePinned(t *testing.T) {
	t.Parallel()
	newest := map[string]profile{}
	for _, p := range profiles {
		newest[p.Name] = p
		if !strings.Contains(p.Properties, p.Name+"@"+p.Version) {
			t.Errorf("profile %s@%s: the fragment does not carry its own tag value", p.Name, p.Version)
		}
	}
	for _, p := range newest {
		key := p.Name + "@" + p.Version
		text, err := renderAccount(p)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(text))
		got := hex.EncodeToString(sum[:])
		want, ok := pinned[key]
		if !ok {
			t.Errorf("profile %s has no pinned hash; add %q", key, got)
			continue
		}
		if got != want {
			t.Errorf("the account template changed without a new profile version: bump the profile version (a new entry in profiles, and its hash here); %s renders to %s, pinned %s", key, got, want)
		}
	}
	for key := range pinned {
		found := false
		for _, p := range profiles {
			found = found || p.Name+"@"+p.Version == key
		}
		if !found {
			t.Errorf("a hash is pinned for %s, which is no longer a profile; versions are kept for ever", key)
		}
	}
}

func parseYAML(t *testing.T, text string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatalf("not YAML: %v\n%s", err, text)
	}
	return doc
}

// at walks nested maps and lists ("a.b.0.c") so a test reads as the policy
// it checks. CloudFormation's short-form tags are dropped by the parser and
// leave their text, which is what the assertions compare.
func at(t *testing.T, doc any, p string) any {
	t.Helper()
	cur := doc
	for _, part := range strings.Split(p, ".") {
		switch v := cur.(type) {
		case map[string]any:
			cur = v[part]
		case []any:
			var i int
			for _, c := range part {
				i = i*10 + int(c-'0')
			}
			if i >= len(v) {
				t.Fatalf("%s: index %d out of range", p, i)
			}
			cur = v[i]
		default:
			t.Fatalf("%s: cannot step into %T at %q", p, cur, part)
		}
	}
	return cur
}

func TestAccountTemplate(t *testing.T) {
	t.Parallel()
	text := file(t, render(t, sample()), "workloads-dev/account.yaml")
	doc := parseYAML(t, text)
	b := func(p string) any { return at(t, doc, "Resources.StateBucket."+p) }

	for p, want := range map[string]any{
		"Type":                       "AWS::S3::Bucket",
		"DeletionPolicy":             "Retain",
		"UpdateReplacePolicy":        "Retain",
		"Properties.BucketNamespace": "account-regional",
		"Properties.BucketName":      "${StatePrefix}-${AWS::AccountId}-${AWS::Region}-an",
		"Properties.VersioningConfiguration.Status": "Enabled",
		"Properties.BucketEncryption.ServerSideEncryptionConfiguration.0.ServerSideEncryptionByDefault.SSEAlgorithm": "AES256",
		"Properties.PublicAccessBlockConfiguration.BlockPublicAcls":                                                  true,
		"Properties.PublicAccessBlockConfiguration.BlockPublicPolicy":                                                true,
		"Properties.PublicAccessBlockConfiguration.IgnorePublicAcls":                                                 true,
		"Properties.PublicAccessBlockConfiguration.RestrictPublicBuckets":                                            true,
		"Properties.LifecycleConfiguration.Rules.0.NoncurrentVersionExpiration.NoncurrentDays":                       uint64(90),
		"Properties.Tags.0.Key":   "rdk:state-profile",
		"Properties.Tags.0.Value": "standard@1",
	} {
		if got := b(p); got != want {
			t.Errorf("StateBucket.%s = %#v, want %#v", p, got, want)
		}
	}

	prov := func(p string) any { return at(t, doc, "Resources.GitHubOIDCProvider."+p) }
	for p, want := range map[string]any{
		"Condition":                 "CreateOIDCProvider",
		"DeletionPolicy":            "Retain",
		"UpdateReplacePolicy":       "Retain",
		"Properties.Url":            "https://token.actions.githubusercontent.com",
		"Properties.ClientIdList.0": "sts.amazonaws.com",
	} {
		if got := prov(p); got != want {
			t.Errorf("GitHubOIDCProvider.%s = %#v, want %#v", p, got, want)
		}
	}
	if props := prov("Properties").(map[string]any); props["ThumbprintList"] != nil {
		t.Error("the provider sets a thumbprint list; AWS verifies GitHub through its trusted CAs and the property is optional")
	}

	// TLS only, and no project's role may write another project's state.
	if got := at(t, doc, "Resources.StateBucketPolicy.Properties.PolicyDocument.Statement.0.Condition.Bool.aws:SecureTransport"); got != "false" {
		t.Errorf("TLS statement condition = %#v", got)
	}
	st := at(t, doc, "Resources.StateBucketPolicy.Properties.PolicyDocument.Statement.1").(map[string]any)
	if st["Effect"] != "Deny" || st["Principal"] != "*" || st["Resource"] != nil {
		t.Errorf("isolation statement = %#v", st)
	}
	if got := actions(st); !slices.Equal(got, []string{"s3:DeleteObject", "s3:DeleteObjectVersion", "s3:PutObject"}) {
		t.Errorf("isolation statement denies %v", got)
	}
	if got, want := st["NotResource"], "arn:${AWS::Partition}:s3:::${StateBucket}/${!aws:PrincipalTag/rdk:project}/${!aws:PrincipalTag/rdk:environment}/*"; got != want {
		t.Errorf("isolation statement allows %v, want %v", got, want)
	}
	// Applies to a principal with a project tag; one with a project but no
	// environment tag matches no allowed path, so is denied everything.
	null := at(t, st, "Condition.Null").(map[string]any)
	if len(null) != 1 || null["aws:PrincipalTag/rdk:project"] != "false" {
		t.Errorf("isolation statement condition = %v", null)
	}

	for _, out := range []string{"BucketName", "Profile", "ProfileVersion", "OIDCProviderArn"} {
		if at(t, doc, "Outputs."+out+".Value") == nil {
			t.Errorf("no output %s", out)
		}
	}
	if at(t, doc, "Outputs.OIDCProviderArn.Condition") != "CreateOIDCProvider" {
		t.Error("the provider ARN output is not conditional")
	}
}

func rolesDoc(t *testing.T) map[string]any {
	t.Helper()
	return parseYAML(t, file(t, render(t, sample()), "workloads-dev/roles.yaml"))
}

// statements returns the named inline policy's statements of a role.
func statements(t *testing.T, doc map[string]any, role, policy string) []map[string]any {
	t.Helper()
	policies := at(t, doc, "Resources."+role+".Properties.Policies").([]any)
	for _, p := range policies {
		m := p.(map[string]any)
		if m["PolicyName"] == policy {
			var out []map[string]any
			for _, s := range at(t, m, "PolicyDocument.Statement").([]any) {
				out = append(out, s.(map[string]any))
			}
			return out
		}
	}
	t.Fatalf("role %s has no policy %s", role, policy)
	return nil
}

func actions(s map[string]any) []string {
	switch a := s["Action"].(type) {
	case string:
		return []string{a}
	case []any:
		var out []string
		for _, x := range a {
			out = append(out, x.(string))
		}
		slices.Sort(out)
		return out
	}
	return nil
}

func TestRolesTrust(t *testing.T) {
	t.Parallel()
	doc := rolesDoc(t)
	for role, sub := range map[string]string{
		"PlanRole":  "repo:${RepositoryOwner}@${RepositoryOwnerId}/${RepositoryName}@${RepositoryId}:pull_request",
		"ApplyRole": "repo:${RepositoryOwner}@${RepositoryOwnerId}/${RepositoryName}@${RepositoryId}:environment:${Environment}",
	} {
		base := "Resources." + role + ".Properties.AssumeRolePolicyDocument.Statement."
		if got := at(t, doc, base+"0.Action"); got != "sts:AssumeRoleWithWebIdentity" {
			t.Errorf("%s action = %v", role, got)
		}
		if got := at(t, doc, base+"0.Principal.Federated"); got != "arn:${AWS::Partition}:iam::${AWS::AccountId}:oidc-provider/token.actions.githubusercontent.com" {
			t.Errorf("%s principal = %v", role, got)
		}
		cond := at(t, doc, base+"0.Condition").(map[string]any)
		if len(cond) != 1 {
			t.Errorf("%s: trust conditions %v; only StringEquals is acceptable (a wildcard operator would widen the trust)", role, cond)
		}
		eq := cond["StringEquals"].(map[string]any)
		if eq["token.actions.githubusercontent.com:aud"] != "sts.amazonaws.com" || eq["token.actions.githubusercontent.com:sub"] != sub || len(eq) != 2 {
			t.Errorf("%s: StringEquals = %v, want aud and sub %q", role, eq, sub)
		}
		if n := len(at(t, doc, "Resources."+role+".Properties.AssumeRolePolicyDocument.Statement").([]any)); n != 1 {
			t.Errorf("%s trusts %d statements, want 1", role, n)
		}
	}
	// Neither has a policy of AWS's, which AWS changes: what both may read is in two of
	// this stack's, and what the apply role may change in its inline policies and four others.
	// Any branch can use the plan role, so it never has those.
	for role, want := range map[string][]string{"PlanRole": {"ReadPolicy", "SettingsPolicy"}, "ApplyRole": {"ReadPolicy", "SettingsPolicy", "DeployPolicy", "WebPolicy", "EventsPolicy", "ServicesPolicy"}} {
		if got := list(at(t, doc, "Resources."+role+".Properties.ManagedPolicyArns")); !slices.Equal(got, want) {
			t.Errorf("%s managed policies = %v", role, got)
		}
	}
}

// Plans run with -lock=false, so the plan role writes nothing, not even a lock.
func TestPlanRoleCannotWrite(t *testing.T) {
	t.Parallel()
	const bucket = "arn:${AWS::Partition}:s3:::${StateBucket}"
	sts := statements(t, rolesDoc(t), "PlanRole", "terraform-state")
	if len(sts) != 2 {
		t.Fatalf("%d statements, want reading the state and listing it", len(sts))
	}
	read, ls := sts[0], sts[1]
	if read["Effect"] != "Allow" || !slices.Equal(actions(read), []string{"s3:GetObject"}) || read["Resource"] != bucket+"/${Project}/${Environment}/terraform.tfstate" {
		t.Errorf("read statement = %v", read)
	}
	if ls["Effect"] != "Allow" || !slices.Equal(actions(ls), []string{"s3:ListBucket"}) || ls["Resource"] != bucket {
		t.Errorf("list statement = %v", ls)
	}
	if got := list(at(t, ls, "Condition.StringLike.s3:prefix")); !slices.Equal(got, []string{"${Project}/", "${Project}/${Environment}/*"}) {
		t.Errorf("list prefixes = %v", got)
	}
}

// The parameters are values rdk writes, but a roles stack run by hand with
// others must not be able to build a trust policy or a state path from them.
func TestRolesParametersAreConstrained(t *testing.T) {
	t.Parallel()
	doc := rolesDoc(t)
	for param, pattern := range map[string]string{
		"Environment": `^[a-z]([a-z0-9-]{0,6}[a-z0-9])?$`,
		"Project":     `^[a-z]([a-z0-9-]{0,18}[a-z0-9])?$`,
	} {
		if got := at(t, doc, "Parameters."+param+".AllowedPattern"); got != pattern {
			t.Errorf("%s AllowedPattern = %v, want %s", param, got, pattern)
		}
	}
}

func TestRolesAreTaggedWithTheProject(t *testing.T) {
	t.Parallel()
	doc := rolesDoc(t)
	for _, role := range []string{"PlanRole", "ApplyRole"} {
		tags := at(t, doc, "Resources."+role+".Properties.Tags").([]any)
		found := false
		for _, tag := range tags {
			m := tag.(map[string]any)
			if m["Key"] == "rdk:project" && m["Value"] == "Project" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s has no rdk:project tag naming the project: %v", role, tags)
		}
	}
}

// The parameters are not files any more (the deployment's JSON holds them),
// but the functions that give them still say what the roles template and the
// account template are deployed with.
func TestParametersAreWhatTheTemplatesTake(t *testing.T) {
	t.Parallel()
	spec := sample()
	roles := parametersMap(rolesParameters(spec, spec.Environments[2]))
	want := map[string]string{
		"RepositoryOwner": "Acme-Org", "RepositoryName": "acme", "RepositoryOwnerId": "41766555", "RepositoryId": "1508062318",
		"Environment": "prod", "Project": "acme",
		"StateBucket":  "rdk-terraform-state-222222222222-us-east-1-an",
		"PlanRoleName": "acme-prod-rdk-plan", "ApplyRoleName": "acme-prod-rdk-apply",
		"RolePath": "/rdk/acme/prod/", "BoundaryPolicyName": "acme-prod-rdk-boundary", "ReadPolicyName": "acme-prod-rdk-read", "DeployPolicyName": "acme-prod-rdk-deploy", "WebPolicyName": "acme-prod-rdk-web", "EventsPolicyName": "acme-prod-rdk-events", "SettingsPolicyName": "acme-prod-rdk-settings", "ServicesPolicyName": "acme-prod-rdk-services", "ParameterPath": "/acme/prod/",
		"PublishedPath": "/published/prod/", "ProjectPublishedPath": "/published/prod/acme/", "AlarmTopic": "",
		// Without domain names, what matches nothing.
		"CertificateNames": "none.invalid", "DnsNames": "none.invalid", "DnsProofNames": "_none.none.invalid", "DnsZoneIds": "none",
		"DnsZoneArns":  "arn:aws:route53:::hostedzone/NONE",
		"DnsReadRoles": "arn:aws:iam::000000000000:role/none", "DnsWriteRoles": "arn:aws:iam::000000000000:role/none",
	}
	if got := RolesParametersMap(spec, spec.Environments[1])["AlarmTopic"]; got != ownTopic {
		t.Errorf("the topic that the roles of dev may read is %q", got)
	}
	if len(roles) != len(want) {
		t.Errorf("roles parameters = %v", roles)
	}
	for k, v := range want {
		if roles[k] != v {
			t.Errorf("roles parameter %s = %q, want %q", k, roles[k], v)
		}
	}
	acct := AccountParametersMap(spec, false)
	if len(acct) != 2 || acct["StatePrefix"] != "rdk-terraform-state" || acct["CreateOIDCProvider"] != "false" {
		t.Errorf("account parameters = %v", acct)
	}
	if oidc := AccountParametersMap(spec, true); oidc["CreateOIDCProvider"] != "true" || oidc["StatePrefix"] != acct["StatePrefix"] {
		t.Errorf("account parameters with the provider = %v", oidc)
	}
	if got := StateBucketName("p", "1", "r"); got != "p-1-r-an" {
		t.Errorf("StateBucketName = %q", got)
	}
	if !strings.Contains(file(t, render(t, spec), "workloads-dev/account.yaml"), "BucketName: !Sub ${StatePrefix}-${AWS::AccountId}-${AWS::Region}-an") {
		t.Error("the template builds the bucket name differently from StateBucketName")
	}
}

// The account template is what a state profile's version promises, so it does
// not change without one. (The roles template's pin is in
// roles_policy_test.go.)
func TestAccountTemplateIsUnchanged(t *testing.T) {
	t.Parallel()
	prof, _ := latest("standard")
	text, err := renderAccount(prof)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := hashOf([]byte(text)), pinned["standard@1"]; got != want {
		t.Errorf("the account template's hash is %s, want %s", got, want)
	}
}

func TestScriptShape(t *testing.T) {
	t.Parallel()
	text := file(t, render(t, sample()), "workloads-dev/bootstrap.sh")
	for _, want := range []string{
		"#!/usr/bin/env bash\n", "set -euo pipefail", "ACCOUNT_NAME=workloads-dev", "PROJECT=acme",
		"'dev acme-dev-rdk-bootstrap'", "'stage acme-stage-rdk-bootstrap'",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("script lacks %q", want)
		}
	}
	// No data at all: the account's number, regions and the repository come
	// from the deployment's JSON when the script runs.
	text = strings.Replace(text, "local region=us-east-1 ", "", 1) // where AWS keeps the tags of Route 53
	for _, data := range []string{"111111111111", "222222222222", "ap-southeast-2", "us-east-1", "Acme-Org", "1508062318", "41766555", "rdk-terraform-state"} {
		if strings.Contains(text, data) {
			t.Errorf("the script holds %q, which is deployment data", data)
		}
	}
	if strings.Contains(text, "prod") || strings.Contains(text, "workloads-prod") {
		t.Error("the script for one account mentions another")
	}
	// The error telling a person to delete a failed stack is theirs to run.
	var code []string
	for _, line := range strings.Split(text, "\n") {
		if !strings.Contains(line, "die ") && !strings.Contains(line, "stopped_at ") {
			code = append(code, line)
		}
	}
	// What it may delete is the old topic for alarms and its stack, by their own names, once each (DD-58).
	for _, line := range []string{`aws cloudformation delete-stack --region "$1" --stack-name "$OLD_TOPIC"`, `aws sns delete-topic --region "$1" --topic-arn "$OLD_ARN"`} {
		if strings.Count(text, line) != 1 {
			t.Errorf("the script does not have this once: %s", line)
		}
		for i := range code {
			code[i] = strings.Replace(code[i], line, "", 1)
		}
	}
	for _, banned := range []string{"delete-stack", "delete-topic", "delete-bucket", "delete-open-id", "eval ", "origin"} {
		if strings.Contains(strings.Join(code, "\n"), banned) {
			t.Errorf("the script contains %q", banned)
		}
	}
	// The only thing it removes is the directory it made for the parameters.
	for _, m := range regexp.MustCompile(`(^|\s)rm\s.*`).FindAllString(text, -1) {
		if strings.TrimSpace(m) != `rm -rf -- "$PARAMS_DIR"` {
			t.Errorf("the script removes something other than its own temporary directory: %q", m)
		}
	}
	if !strings.Contains(text, `trap cleanup EXIT`) {
		t.Error("the temporary directory is not removed on exit")
	}
}

func TestShellQuote(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"abc-1.2/x": "abc-1.2/x",
		"":          "''",
		"a b":       "'a b'",
		"it's":      `'it'\''s'`,
		"$(x)":      "'$(x)'",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReadmeNamesWhatItCovers(t *testing.T) {
	t.Parallel()
	text := file(t, render(t, sample()), "workloads-dev/README.md")
	for _, want := range []string{
		"workloads-dev", "`dev`", "`stage`", "capitalisation", "renamed",
		"acme-dev-rdk-plan", "acme-stage-rdk-bootstrap", "bootstrap.sh",
		"rdk-managed/deployments/", "<host>/<owner>/<repo>",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("README lacks %q", want)
		}
	}
	if strings.Contains(text, "workloads-prod") || strings.Contains(text, "acme-prod") {
		t.Error("a README mentions another account")
	}
}

// The person who deploys the roles is told what they can do, and what the limits
// do not stop.
func TestReadmeSaysWhatTheApplyRoleCanDo(t *testing.T) {
	t.Parallel()
	text := file(t, render(t, sample()), "workloads-dev/README.md")
	for _, want := range []string{
		"path `/rdk/acme/dev/`, boundary `acme-dev-rdk-boundary`", "do no more than the boundary allows",
		"Neither role can read what is stored in the account", "call a function", "Any branch can read this environment's state",
		"not a complete wall", "`DELETE_FAILED`", "`terraform destroy`", "`go run ./rdk-managed/build`", "To recover, build the Lambdas",
		"`rdk:project` = `acme`", "`acme-<environment>-*`", "`/acme/<environment>/*`", "`RolesVersion`",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("README lacks %q", want)
		}
	}
	for _, old := range []string{"stop mistakes", "more than it has itself"} {
		if strings.Contains(text, old) {
			t.Errorf("README still says %q, which the boundary changed", old)
		}
	}
	for _, managed := range []string{"AdministratorAccess", "ReadOnlyAccess"} {
		if strings.Contains(text, managed) {
			t.Errorf("README mentions %s, which no role has", managed)
		}
	}
}

// The README is for the account name: every number, region, id, owner and the
// state prefix is a placeholder, read from the deployment's JSON, so the
// committed README is the same for every copy of the repository.
func TestReadmeHoldsNoDeploymentData(t *testing.T) {
	t.Parallel()
	for _, acct := range []string{"workloads-dev", "workloads-prod"} {
		text := file(t, render(t, sample()), acct+"/README.md")
		for _, data := range []string{"111111111111", "222222222222", "ap-southeast-2", "us-east-1", "Acme-Org", "1508062318", "41766555", "rdk-terraform-state"} {
			if strings.Contains(text, data) {
				t.Errorf("%s README holds %q", acct, data)
			}
		}
		if strings.Contains(text, "rdk/config.yaml") {
			t.Errorf("%s README sends the reader to rdk/config.yaml, which no longer holds this data", acct)
		}
	}
}

// writeAccount materialises one account name's directory on disk for the
// linters and the script tests, in a tree shaped like the repository's managed
// directory (so ../../deployments is where the script looks), and returns the
// directory. deployments are written under rdk-managed/deployments/<rel>.json.
func writeAccount(t *testing.T, account string, deployments ...fakeDeployment) string {
	t.Helper()
	return writeAccountOf(t, sample(), account, deployments...)
}

func writeAccountOf(t *testing.T, spec Spec, account string, deployments ...fakeDeployment) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "rdk-managed", "bootstrap", account)
	prefix := "rdk-managed/bootstrap/" + account + "/"
	for p, b := range render(t, spec).Files() {
		if p == "rdk-managed/"+PermissionsFile {
			p = prefix + "../permissions.json"
		}
		if rel, ok := strings.CutPrefix(p, prefix); ok {
			dst := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dst, b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, d := range deployments {
		dst := filepath.Join(root, "rdk-managed", "deployments", filepath.FromSlash(d.rel)+".json")
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte(d.json), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestShellcheck(t *testing.T) {
	t.Parallel()
	sc, err := exec.LookPath("shellcheck")
	if err != nil {
		t.Skip("shellcheck is not installed")
	}
	for _, acct := range []string{"workloads-dev", "workloads-prod"} {
		dir := writeAccount(t, acct)
		out, err := exec.Command(sc, "--shell=bash", "--severity=style", filepath.Join(dir, "bootstrap.sh")).CombinedOutput()
		if err != nil {
			t.Errorf("shellcheck %s: %v\n%s", acct, err, out)
		}
	}
}

func TestCfnLint(t *testing.T) {
	t.Parallel()
	lint, err := exec.LookPath("cfn-lint")
	if err != nil {
		t.Skip("cfn-lint is not installed")
	}
	dir := writeAccount(t, "workloads-dev")
	for _, tmpl := range []string{"account.yaml", "roles.yaml"} {
		out, err := exec.Command(lint, filepath.Join(dir, tmpl), "--include-checks", "I").CombinedOutput()
		if err != nil {
			t.Errorf("cfn-lint %s: %v\n%s", tmpl, err, out)
		}
	}
	// The read policy leaves out the check of its actions' names. So they are checked
	// here, but for the ones that cfn-lint is known to lack.
	const ignored = "            - W3037\n"
	text := string(rolesTemplate)
	if strings.Count(text, ignored) != 1 {
		t.Fatal("the read policy's exception is not there once")
	}
	bare := filepath.Join(t.TempDir(), "roles.yaml")
	if err := os.WriteFile(bare, []byte(strings.Replace(text, ignored, "            - W0000\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _ := exec.Command(lint, bare, "--format", "json").Output()
	var findings []struct{ Message string }
	if err := json.Unmarshal(out, &findings); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	for _, f := range findings {
		if !strings.HasPrefix(f.Message, "'getlogobject' is not one of") {
			t.Errorf("cfn-lint: %.200s", f.Message)
		}
	}
}

var _ fs.FS

// tableRows are the README table rows of a parameter, "| `Key` | cell |": one
// for each stack that has the parameter.
func tableRows(text, key string) []string {
	var rows []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "| `"+key+"` |") {
			rows = append(rows, line)
		}
	}
	return rows
}

// The steps that remove a repository delete the state of its own environments and nothing
// beside it: another repository with the same project name can have live state there.
func TestReadmeRemovesOnlyThisReadmesState(t *testing.T) {
	r := file(t, render(t, sample()), "workloads-dev/README.md")
	removal := r[strings.Index(r, "## Removing this repository"):]
	var got []string
	for _, line := range strings.Split(removal, "\n") {
		if strings.Contains(line, "s3://") && !strings.Contains(line, "<bucket>") || strings.Contains(line, "region=$(") {
			got = append(got, strings.TrimSpace(line))
		}
	}
	want := []string{
		// The roles stacks.
		`region=$(jq -r '.environments["dev"].region' "${deployment:?}")`,
		`region=$(jq -r '.environments["stage"].region' "${deployment:?}")`,
		// The state.
		`region=$(jq -r '.environments["dev"].region' "${deployment:?}")`,
		`aws s3 rm --recursive --region "${region:?}" "s3://${prefix:?}-${account:?}-${region:?}-an/acme/dev/"`,
		`aws s3 rm --region "${region:?}" "s3://${prefix:?}-${account:?}-${region:?}-an/_rdk/templates/acme/acme-dev-rdk-bootstrap.yaml"`,
		`region=$(jq -r '.environments["stage"].region' "${deployment:?}")`,
		`aws s3 rm --recursive --region "${region:?}" "s3://${prefix:?}-${account:?}-${region:?}-an/acme/stage/"`,
		`aws s3 rm --region "${region:?}" "s3://${prefix:?}-${account:?}-${region:?}-an/_rdk/templates/acme/acme-stage-rdk-bootstrap.yaml"`,
		// The search for the state of other projects.
		`aws s3 ls --recursive --region "$r" "s3://${prefix:?}-${account:?}-$r-an/"`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("the commands are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A person can open a new terminal at any step. The section sets every variable that it uses,
// and a command that deletes stops if one is empty, in place of deleting something else.
func TestReadmeRemovalStandsOnItsOwn(t *testing.T) {
	r := file(t, render(t, sample()), "workloads-dev/README.md")
	removal := r[strings.Index(r, "## Removing this repository"):]
	blocks := regexp.MustCompile("(?s) *```sh\n(.*?) *```").FindAllStringSubmatch(removal, -1)
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	fake := "#!/bin/sh\necho \"pager=${AWS_PAGER-unset} $*\" >>'" + calls + `'
case "$*" in
"iam list-roles"*) cat <<'END'
{"Roles": [
  {"RoleName": "other-dev-rdk-plan", "Description": "rdk plan role for a/other (dev)", "AssumeRolePolicyDocument": {"Statement": [{"Principal": {"Federated": "arn:aws:iam::111111111111:oidc-provider/token.actions.githubusercontent.com"}}]}},
  {"RoleName": "ours", "AssumeRolePolicyDocument": {"Statement": {"Principal": {"Federated": ["arn:aws:iam::111111111111:oidc-provider/token.actions.githubusercontent.com"]}}}},
  {"RoleName": "lambda", "AssumeRolePolicyDocument": {"Statement": [{"Principal": {"Service": "lambda.amazonaws.com"}}]}}]}
END
  ;;
"s3api list-object-versions"*) echo '{"Versions": [{"Key": "acme/dev/terraform.tfstate"}, {"Key": "acme/dev/terraform.tfstate"}], "DeleteMarkers": [{"Key": "other/dev/terraform.tfstate"}, {"Key": "_rdk/templates/acme/acme-dev-rdk-bootstrap.yaml"}]}' ;;
"sts get-caller-identity"*) echo "$CALLER" ;;
"cloudformation describe-stacks --region eu-west-2"*) echo arn-of-the-provider ;;
"cloudformation delete-stack"* | "cloudformation update-termination-protection"*) [ -z "$REFUSES" ] || exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "aws"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\necho \"gh $*\" >>'"+calls+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var env []string
	var printed, failed string
	// As in a terminal, where a command that stops does not stop the ones after it.
	run := func(script string) string {
		_ = os.Remove(calls)
		script = strings.NewReplacer("<bucket>", "b", "<the region>", "eu-west-1", "<the stack>", "s", "<the ARN>", "arn-of-the-provider", "<host>/<owner>/<repo>", "github.com/a/b",
			"$(git rev-parse --show-toplevel)", dir).Replace(script)
		cmd := exec.Command("bash", "--norc", "--noprofile", "-i")
		cmd.Stdin = strings.NewReader(script + "\nexit\n")
		cmd.Env = []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "HOME=" + dir}
		cmd.Env = append(cmd.Env, env...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		_ = cmd.Run()
		printed, failed = stdout.String(), stderr.String()
		b, err := os.ReadFile(calls)
		if err != nil && !os.IsNotExist(err) {
			t.Fatalf("%v\n%s", err, stderr.String())
		}
		return string(b)
	}
	if len(blocks) < 6 {
		t.Fatalf("%d blocks of commands", len(blocks))
	}
	doesNothing := func(when, before string) {
		t.Helper()
		for _, b := range blocks[1:] {
			if strings.Contains(b[1], "<bucket>") || strings.Contains(b[1], "<the ARN>") {
				continue // it has a name that only the right account has
			}
			for _, call := range strings.Split(strings.TrimSpace(run(before+b[1])), "\n") {
				// These only look.
				if call != "" && !strings.Contains(call, " iam list-roles") && !strings.Contains(call, " sts get-caller-identity") && !strings.Contains(call, "describe-stack-events") {
					t.Errorf("%s\n%s\ncalls\n%s", when, b[1], call)
				}
			}
			if strings.Contains(printed, "roles in the account") {
				t.Errorf("%s it says which roles there are:\n%s", when, printed)
			}
			// Only the message that the text explains.
			if strings.Contains(failed, "jq: error") {
				t.Errorf("%s\n%s\nsays\n%s", when, b[1], failed)
			}
		}
	}
	doesNothing("without its variables", "")

	path := filepath.Join(dir, "rdk-managed/deployments/github.com/a")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	data := `{"repository": "a/b", "accounts": {"workloads-dev": "111111111111"}, "state_prefix": "state", "environments": {"dev": {"account_name": "workloads-dev", "region": "eu-west-1"}, "stage": {"account_name": "workloads-dev", "region": "eu-west-2"}, "prod": {"account_name": "workloads-prod", "region": "us-east-1"}}}`
	if err := os.WriteFile(filepath.Join(path, "b.json"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	// Other credentials, or none.
	for _, caller := range []string{"222222222222", ""} {
		env = []string{"CALLER=" + caller}
		doesNothing("with the caller "+caller, blocks[0][1])
		if !strings.Contains(printed, "STOP: these credentials are not for the account 111111111111") {
			t.Errorf("it does not say that the account is wrong:\n%s", printed)
		}
	}

	env = []string{"CALLER=111111111111"}
	var got, out string
	for _, b := range blocks[1:] {
		got += run(blocks[0][1] + b[1])
		out += printed
	}
	const waits = "pager= cloudformation wait stack-delete-complete"
	for _, want := range []string{
		"cloudformation delete-stack --region eu-west-1 --stack-name acme-dev-rdk-bootstrap\n" + waits + " --region eu-west-1 --stack-name acme-dev-rdk-bootstrap\n",
		"cloudformation delete-stack --region eu-west-2 --stack-name acme-stage-rdk-bootstrap\n" + waits + " --region eu-west-2 --stack-name acme-stage-rdk-bootstrap\n",
		"s3 rm --recursive --region eu-west-1 s3://state-111111111111-eu-west-1-an/acme/dev/\n",
		"s3 rm --recursive --region eu-west-2 s3://state-111111111111-eu-west-2-an/acme/stage/\n",
		"s3 rm --region eu-west-2 s3://state-111111111111-eu-west-2-an/_rdk/templates/acme/acme-stage-rdk-bootstrap.yaml\n",
		"cloudformation delete-stack --region eu-west-1 --stack-name state\n" + waits + " --region eu-west-1 --stack-name state\n",
		"s3 ls --recursive --region eu-west-1 s3://state-111111111111-eu-west-1-an/\npager= s3 ls --recursive --region eu-west-2 s3://state-111111111111-eu-west-2-an/\n",
		"s3api list-object-versions --region eu-west-1 --bucket state-111111111111-eu-west-1-an --output json\n",
		"cloudformation delete-stack --region eu-west-1 --stack-name rdk-alarms\n" + waits + " --region eu-west-1 --stack-name rdk-alarms\npager= sns delete-topic --region eu-west-1 --topic-arn arn:aws:sns:eu-west-1:111111111111:rdk-alarms\n",
		"iam delete-open-id-connect-provider --open-id-connect-provider-arn arn-of-the-provider\n",
	} {
		if !strings.Contains(got, "pager= "+want) {
			t.Errorf("no call without a pager of %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "pager=unset") {
		t.Errorf("a command can wait in a pager:\n%s", got)
	}
	if !strings.Contains(got, "gh workflow disable rdk.yml --repo a/b\ngh workflow disable rdk-security.yml --repo a/b\n") {
		t.Errorf("a workflow is still on:\n%s", got)
	}
	// The roles of other projects, and whose files there are, old versions too.
	for _, want := range []string{
		"3 roles in the account 111111111111. These trust GitHub:\nother-dev-rdk-plan: rdk plan role for a/other (dev)\nours: \n",
		"2 acme/dev\n", "1 other/dev\n", "1 _rdk/templates/acme\n",
		// Only an account stack can say whether rdk made the provider.
		"\neu-west-1\neu-west-2\narn-of-the-provider\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("it does not show %q:\n%s", want, out)
		}
	}

	if look, del := strings.Index(removal, "OIDCProviderArn"), strings.Index(removal, "update-termination-protection"); look < 0 || look > del {
		t.Error("the account stack is deleted before it says whether it made the provider")
	}

	// A deletion that AWS refuses would make the wait last an hour. AWS deletes a stack
	// that is not there without an error, but does not change its protection.
	env = []string{"CALLER=111111111111", "REFUSES=yes"}
	got = ""
	for _, b := range blocks[1:] {
		got += run(blocks[0][1] + b[1])
	}
	for _, not := range []string{"cloudformation wait", "delete-stack --region eu-west-1 --stack-name state"} {
		if strings.Contains(got, not) {
			t.Errorf("it still calls %q:\n%s", not, got)
		}
	}
}

// zsh, the shell of a Mac, takes a typed comment for a command, and quotes in it for the
// start of a string.
func TestReadmeCommandsHaveNoComments(t *testing.T) {
	inBlock := false
	for i, line := range strings.Split(file(t, render(t, sample()), "workloads-dev/README.md"), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") {
			inBlock = line == "```sh"
		}
		if inBlock && strings.HasPrefix(line, "#") {
			t.Errorf("line %d: %s", i+1, line)
		}
	}
}

// The README's parameter tables come from the same functions as the
// deployment's JSON: every parameter of a stack of the account has a row, and
// a parameter that is deployment data says where it is read from instead of
// showing a value, so the table cannot show a value the JSON does not hold.
func TestReadmeTablesListEveryParameter(t *testing.T) {
	t.Parallel()
	spec := sample()
	text := file(t, render(t, spec), "workloads-dev/README.md")
	data := map[string]bool{"StatePrefix": true}
	for _, k := range deploymentParameters {
		data[k] = true
	}
	for _, p := range append(rolesParameters(spec, spec.Environments[1]), accountParameters(spec, false)...) {
		rows := tableRows(text, p.ParameterKey)
		if len(rows) == 0 {
			t.Errorf("README has no row for %s", p.ParameterKey)
		}
		switch {
		case data[p.ParameterKey]:
			for _, row := range rows {
				if strings.Contains(row, "`"+p.ParameterValue+"`") || !strings.Contains(row, "the deployment") {
					t.Errorf("the row for %s should point at the deployment, not hold its value: %q", p.ParameterKey, row)
				}
			}
		case p.ParameterKey != "CreateOIDCProvider":
			if !slices.ContainsFunc(rows, func(r string) bool { return strings.Contains(r, "`"+p.ParameterValue+"`") }) {
				t.Errorf("no row for %s has the value %q: %q", p.ParameterKey, p.ParameterValue, rows)
			}
		}
	}
	// A roles table for each of the account's two environments.
	if got := strings.Count(text, "| `StateBucket` |"); got != 2 {
		t.Errorf("StateBucket rows = %d, want one for each of the account's 2 roles stacks", got)
	}
}

func TestReadmeGivesEveryWayToDeploy(t *testing.T) {
	t.Parallel()
	text := file(t, render(t, sample()), "workloads-dev/README.md")
	for _, want := range []string{
		"## With the script", "## With the CloudFormation console", "## With the AWS CLI",
		"## From your own stacks or pipelines", "## Before you deploy, whichever way",
		"aws iam list-open-id-connect-providers",
		"aws s3api get-bucket-tagging --region \"$region\" --bucket \"$prefix-$account-$region-an\"",
		"--region \"$region\" --stack-name \"$prefix\"",
		"aws cloudformation deploy \\\n",
		"--parameter-overrides file://\"$params/account-$region.json\"",
		"--parameter-overrides file://\"$params/account-$region-oidc.json\"",
		"--capabilities CAPABILITY_IAM --no-fail-on-empty-changeset",
		"--stack-name acme-dev-rdk-bootstrap", "deploy_roles acme-dev-rdk-bootstrap dev UPDATE\n", "deploy_roles acme-stage-rdk-bootstrap stage UPDATE\n",
		"--parameters \"file://$params/roles-$2.json\"", "--capabilities CAPABILITY_NAMED_IAM",
		"update-termination-protection \\\n  --region \"$region\" --stack-name \"$prefix\"",
		"rdk:state-profile", "standard@1", "`rdk:project`", "`rdk:environment`",
		"repo:<owner>@<owner id>/<name>@<repository id>:pull_request", "repo:<owner>@<owner id>/<name>@<repository id>:environment:<environment>",
		"## Immutable subjects", "immutable subject claims", "OIDC settings", "ParameterKey=='RepositoryId'",
		"or updates these stacks, in this repository or any other", "Never deploy an older",
		"jq -r --arg a workloads-dev '.accounts[$a]'",
		"./bootstrap.sh <host>/<owner>/<repo>",
		"## Who gets the alarms", "### The topic that rdk made before",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("README lacks %q", want)
		}
	}
}

// TestStatePrefixPatternMatchesTheParser: CloudFormation checks the
// StatePrefix parameter itself, so its pattern must accept every prefix
// rdk accepts (state.prefix is a resource name, as short as one letter),
// or a valid config generates an account stack that refuses its own
// parameter file.
func TestStatePrefixPatternMatchesTheParser(t *testing.T) {
	t.Parallel()
	doc := parseYAML(t, file(t, render(t, sample()), "workloads-dev/account.yaml"))
	pattern, ok := at(t, doc, "Parameters.StatePrefix.AllowedPattern").(string)
	if !ok {
		t.Fatal("StatePrefix has no AllowedPattern")
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatalf("AllowedPattern %q: %v", pattern, err)
	}
	for _, ok := range []string{"a", "ab", "a1", "rdk-terraform-state", "a-b"} {
		if !re.MatchString(ok) {
			t.Errorf("AllowedPattern %q rejects %q, which rdk accepts", pattern, ok)
		}
	}
	for _, bad := range []string{"", "-a", "a-", "1a", "A", "a_b"} {
		if re.MatchString(bad) {
			t.Errorf("AllowedPattern %q accepts %q, which rdk rejects", pattern, bad)
		}
	}
}

// The pipeline's bootstrap check compares a hash the deployed roles stack
// carries with the one it was generated with, since CloudFormation does not
// hand a template back byte for byte. The hash is of the template source, with
// its placeholder where the hash goes.
func TestRolesTemplateCarriesItsHash(t *testing.T) {
	t.Parallel()
	got := file(t, render(t, sample()), "workloads-dev/roles.yaml")
	hash, err := RolesTemplateSHA256(perm.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(hash) {
		t.Fatalf("hash %q is not a SHA-256", hash)
	}
	if !strings.Contains(got, "TemplateSha256:") || !strings.Contains(got, `Value: "`+hash+`"`) {
		t.Errorf("roles.yaml does not carry its hash %s as the TemplateSha256 output", hash)
	}
	if strings.Contains(got, templateHashPlaceholder) {
		t.Error("the placeholder is still in the generated roles.yaml")
	}
	// Putting the placeholder back gives the source the hash is of.
	back := strings.Replace(got, hash, templateHashPlaceholder, 1)
	sum := sha256.Sum256([]byte(back))
	if hex.EncodeToString(sum[:]) != hash {
		t.Error("the hash is not that of the generated template with the placeholder restored")
	}
}

func TestChangingRolesTemplateChangesItsHash(t *testing.T) {
	t.Parallel()
	was := BaseTemplateSHA256()
	changed := append(slices.Clone(rolesTemplate), []byte("# changed\n")...)
	if hashOf(indentLess(changed)) == was {
		t.Error("changing the template did not change its hash")
	}
	if got, err := RolesTemplateSHA256(perm.Policy{}); err != nil || got != was {
		t.Error("RolesTemplateSHA256 is not the hash of the embedded template")
	}
}

func TestProfileTag(t *testing.T) {
	t.Parallel()
	if tag, ok := ProfileTag("standard"); !ok || tag != "standard@1" {
		t.Errorf("ProfileTag(standard) = %q, %v", tag, ok)
	}
	if _, ok := ProfileTag("nope"); ok {
		t.Error("an unknown profile has a tag")
	}
}

// The trust is GitHub's immutable subject form only: the old owner/name form
// would let a recycled name be trusted. Every parameter the subject uses must
// exist and be digits-only where it is an id, or the subject could be bent.
func TestRolesTrustOnlyTheImmutableSubject(t *testing.T) {
	t.Parallel()
	doc := rolesDoc(t)
	params := at(t, doc, "Parameters").(map[string]any)
	for _, name := range []string{"RepositoryOwnerId", "RepositoryId"} {
		p, ok := params[name].(map[string]any)
		if !ok {
			t.Fatalf("no %s parameter", name)
		}
		re := regexp.MustCompile(p["AllowedPattern"].(string))
		for _, ok := range []string{"1", "1508062318"} {
			if !re.MatchString(ok) {
				t.Errorf("%s pattern rejects %q", name, ok)
			}
		}
		for _, bad := range []string{"", "0", "01", "12a", "1 2", "1*", "*", "1\n2", "-1"} {
			if re.MatchString(bad) {
				t.Errorf("%s pattern accepts %q", name, bad)
			}
		}
	}
	for _, name := range []string{"RepositoryOwner", "RepositoryName"} {
		re := regexp.MustCompile(params[name].(map[string]any)["AllowedPattern"].(string))
		for _, bad := range []string{"", "a@b", "a/b", "a:b", "*", "a*", "a b"} {
			if re.MatchString(bad) {
				t.Errorf("%s pattern accepts %q, which could change the subject's shape", name, bad)
			}
		}
	}
	if _, ok := params["Repository"]; ok {
		t.Error("the old Repository parameter is still there; the old subject form must not be trusted")
	}
	for _, role := range []string{"PlanRole", "ApplyRole"} {
		eq := at(t, doc, "Resources."+role+".Properties.AssumeRolePolicyDocument.Statement.0.Condition.StringEquals").(map[string]any)
		sub, _ := eq["token.actions.githubusercontent.com:sub"].(string)
		if !regexp.MustCompile(`^repo:\$\{RepositoryOwner\}@\$\{RepositoryOwnerId\}/\$\{RepositoryName\}@\$\{RepositoryId\}:`).MatchString(sub) {
			t.Errorf("%s subject %q is not the immutable form", role, sub)
		}
	}
}

// The script accepts only the parameters its templates take, so its list is
// the templates' own.
func TestTemplatesTakeTheParametersTheScriptAllows(t *testing.T) {
	t.Parallel()
	names := func(file string) []string {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(b)
		_, rest, _ := strings.Cut(text, "\nParameters:\n")
		block, _, _ := strings.Cut(rest, "\n\n")
		var out []string
		for _, m := range regexp.MustCompile(`(?m)^  ([A-Za-z0-9]+):$`).FindAllStringSubmatch(block, -1) {
			out = append(out, m[1])
		}
		slices.Sort(out)
		return out
	}
	spec := sample()
	if got, want := names("static/roles.yaml"), slices.Sorted(maps.Keys(RolesParametersMap(spec, spec.Environments[0]))); !slices.Equal(got, want) {
		t.Errorf("roles.yaml takes %v, the deployment gives %v", got, want)
	}
	if got, want := names("static/account.yaml.tmpl"), slices.Sorted(maps.Keys(AccountParametersMap(spec, true))); !slices.Equal(got, want) {
		t.Errorf("account.yaml takes %v, the deployment gives %v", got, want)
	}
}
