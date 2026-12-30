package bootstrap

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// The version keeps an older rdk from undoing what a newer one deployed. When the hash changes,
// raise DNSRolesVersion, here and in dns-roles.yaml. The comments do not count.
func TestDNSRolesVersionIsPinnedToTheTemplate(t *testing.T) {
	t.Parallel()
	const version, hash = 2, "1e1ddd470e37a27e8553df5b8bb69e11142f60c88006692b0bc74991747d2fc7"
	if got := hashOf(withoutComments(dnsRolesTemplate)); DNSRolesVersion != version || got != hash {
		t.Errorf("version %d with the hash %s, want %d with %s", DNSRolesVersion, got, version, hash)
	}
	if got := at(t, parseYAML(t, string(dnsRolesTemplate)), "Outputs.ZoneId.Value"); got != "ZoneId" {
		t.Errorf("the output ZoneId is %v: rdk's README says that the id is there", got)
	}
	if got := at(t, parseYAML(t, string(dnsRolesTemplate)), "Outputs.DnsRolesVersion.Value"); got != fmt.Sprint(version) {
		t.Errorf("the output is %v, want %d", got, version)
	}
}

// The files are there only for a project with a dns-zone.
func TestDNSRolesFiles(t *testing.T) {
	t.Parallel()
	spec := sample()
	for _, want := range []bool{false, true} {
		spec.DNSZones = want
		files := render(t, spec).Files()
		for _, name := range []string{"dns-roles.yaml", "dns-roles.sh"} {
			found := false
			for p := range files {
				found = found || strings.HasSuffix(p, Dir+"/"+name)
			}
			if found != want {
				t.Errorf("%s: %v, want %v", name, found, want)
			}
		}
	}
	if s := dnsRolesScript(); strings.Contains(s, "@ZONES") || strings.Contains(s, "@DNS") {
		t.Error("a placeholder is left")
	}
}

func TestDNSRolesLint(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, text := range map[string]string{"dns-roles.sh": dnsRolesScript(), "dns-roles.yaml": string(dnsRolesTemplate)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for tool, args := range map[string][]string{
		"shellcheck": {"--shell=bash", "--severity=style", filepath.Join(dir, "dns-roles.sh")},
		"cfn-lint":   {filepath.Join(dir, "dns-roles.yaml"), "--include-checks", "I"},
	} {
		path, err := exec.LookPath(tool)
		if err != nil {
			continue
		}
		if out, err := exec.Command(path, args...).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", tool, err, out)
		}
	}
}

// fillDNS puts values in the place of the template's references, in what is under it.
func fillDNS(v any) any {
	lists := map[string][]any{
		"Names":      {"login.example.com", "login.test.example.com"},
		"ProofNames": {anyProof + "login.example.com", anyProof + "login.test.example.com"},
		"Accounts":   {"111111111111", "222222222222"},
		"PlanRoles":  {"arn:aws:iam::111111111111:role/acme-dev-rdk-plan", "arn:aws:iam::222222222222:role/acme-prod-rdk-plan"},
		"ApplyRoles": {"arn:aws:iam::111111111111:role/acme-dev-rdk-apply", "arn:aws:iam::222222222222:role/acme-prod-rdk-apply"},
	}
	switch v := v.(type) {
	case string:
		if l, ok := lists[v]; ok {
			return l
		}
		return strings.NewReplacer("${AWS::Partition}", "aws", "${ZoneId}", "Z0123", "${AWS::Region}", "us-east-1", "${AWS::AccountId}", "333333333333", "${AWS::StackName}", "rdk-dns-dns-read").Replace(v)
	case []any:
		var out []any
		for _, e := range v {
			out = append(out, fillDNS(e))
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for k, e := range v {
			out[k] = fillDNS(e)
		}
		return out
	}
	return v
}

func dnsStatements(t *testing.T, role string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, s := range fillDNS(at(t, parseYAML(t, string(dnsRolesTemplate)), "Resources."+role+".Properties.Policies.0.PolicyDocument.Statement")).([]any) {
		out = append(out, s.(map[string]any))
	}
	return out
}

func TestWhatTheDNSRolesMayDo(t *testing.T) {
	t.Parallel()
	const zone, other = "arn:aws:route53:::hostedzone/Z0123", "arn:aws:route53:::hostedzone/Z9999"
	change := func(kind string, on ...string) keys { return keys{recordNames: on, recordTypes: {kind}} }
	type c struct {
		name        string
		read, write bool
		policyCase
	}
	const rrset = "route53:ChangeResourceRecordSets"
	for _, c := range []c{
		{"read the zone", true, true, policyCase{actions: "route53:GetHostedZone route53:ListResourceRecordSets", on: zone}},
		{"read another zone", false, false, policyCase{actions: "route53:GetHostedZone route53:ListResourceRecordSets", on: other}},
		{"see whether a change is done", true, true, policyCase{actions: "route53:GetChange", on: "arn:aws:route53:::change/C1"}},
		{"read its own stack", true, true, policyCase{actions: "cloudformation:DescribeStacks", on: "arn:aws:cloudformation:us-east-1:333333333333:stack/rdk-dns-dns-read/x"}},
		{"read another stack", false, false, policyCase{actions: "cloudformation:DescribeStacks", on: "arn:aws:cloudformation:us-east-1:333333333333:stack/rdk-dns-dns-read-2/x"}},
		{"change its stack", false, false, policyCase{actions: "cloudformation:UpdateStack cloudformation:DeleteStack", on: "arn:aws:cloudformation:us-east-1:333333333333:stack/rdk-dns-dns-read/x"}},
		{"make an address record", false, true, policyCase{actions: rrset, on: zone, keys: change("A", "login.example.com")}},
		{"make an IPv6 one", false, true, policyCase{actions: rrset, on: zone, keys: change("AAAA", "login.test.example.com")}},
		{"prove a name", false, true, policyCase{actions: rrset, on: zone, keys: change("CNAME", aProof+"login.example.com")}},
		{"point a name elsewhere", false, false, policyCase{actions: rrset, on: zone, keys: change("CNAME", "login.example.com")}},
		{"take another name", false, false, policyCase{actions: rrset, on: zone, keys: change("A", "www.example.com")}},
		{"take another name beside its own", false, false, policyCase{actions: rrset, on: zone, keys: change("A", "login.example.com", "www.example.com")}},
		{"take the domain", false, false, policyCase{actions: rrset, on: zone, keys: change("A", "example.com")}},
		{"prove another name", false, false, policyCase{actions: rrset, on: zone, keys: change("CNAME", aProof+"www.example.com")}},
		{"prove a name inside its own", false, false, policyCase{actions: rrset, on: zone, keys: change("CNAME", aProof+"dev.login.example.com")}},
		{"a proof with fewer characters than AWS's", false, false, policyCase{actions: rrset, on: zone, keys: change("CNAME", "_0f.login.example.com")}},
		{"change email", false, false, policyCase{actions: rrset, on: zone, keys: change("MX", "login.example.com")}},
		{"write text", false, false, policyCase{actions: rrset, on: zone, keys: change("TXT", aProof+"login.example.com")}},
		{"hand a name to other servers", false, false, policyCase{actions: rrset, on: zone, keys: change("NS", "login.example.com")}},
		{"change another zone", false, false, policyCase{actions: rrset, on: other, keys: change("A", "login.example.com")}},
		{"change without saying what", false, false, policyCase{actions: rrset, on: zone}},
		{"change without saying the type", false, false, policyCase{actions: rrset, on: zone, keys: keys{recordNames: {"login.example.com"}}}},
		{"change without saying the name", false, false, policyCase{actions: rrset, on: zone, keys: keys{recordTypes: {"A"}}}},
		{"make, change or delete a zone", false, false, policyCase{actions: "route53:CreateHostedZone route53:DeleteHostedZone route53:UpdateHostedZoneComment route53:ChangeTagsForResource route53:EnableHostedZoneDNSSEC route53:AssociateVPCWithHostedZone", on: zone}},
		{"take on a role", false, false, policyCase{actions: "sts:AssumeRole", on: "arn:aws:iam::333333333333:role/dns-write"}},
	} {
		for role, want := range map[string]bool{"ReadRole": c.read, "WriteRole": c.write} {
			for _, r := range c.requests() {
				if allow, deny := verdict(t, dnsStatements(t, role), r); (allow && !deny) != want {
					t.Errorf("%s: %s: %s is allowed %v, want %v", role, c.name, r.action, !want, want)
				}
			}
		}
	}
}

// Each role trusts one kind of role of the pipeline, by its exact ARN.
func TestWhomTheDNSRolesTrust(t *testing.T) {
	t.Parallel()
	for role, roles := range map[string]string{"ReadRole": "PlanRoles", "WriteRole": "ApplyRoles"} {
		got := at(t, parseYAML(t, string(dnsRolesTemplate)), "Resources."+role+".Properties.AssumeRolePolicyDocument.Statement")
		want := []any{map[string]any{"Effect": "Allow", "Principal": map[string]any{"AWS": "Accounts"}, "Action": "sts:AssumeRole",
			"Condition": map[string]any{"StringEquals": map[string]any{"aws:PrincipalArn": roles}}}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v", role, got)
		}
	}
}

const (
	dnsRead  = "arn:aws:iam::333333333333:role/dns-read"
	dnsWrite = "arn:aws:iam::333333333333:role/dns/dns-write"
	dnsStack = "rdk-dns-dns-read"
)

// runDNSRoles runs dns-roles.sh with a fake aws, for a deployment in which dev and prod reach
// zones by role.
func runDNSRoles(t *testing.T, mutate func(map[string]any), dns map[string]string, args []string, rules ...rule) result {
	t.Helper()
	root, bin := t.TempDir(), t.TempDir()
	doc := docFor(sample())
	zone := func(domain, name string) map[string]any {
		return map[string]any{"main": map[string]any{"type": ZoneByRole, "domain": domain, "zone_id": "", "read_role": dnsRead, "write_role": dnsWrite, "names": map[string]any{"login": name}, "need_address_above": []string{name}}}
	}
	sub(doc, "environments", "dev")["dns_zones"] = zone("test.example.com", "login.test.example.com")
	sub(doc, "environments", "prod")["dns_zones"] = zone("example.com", "login.example.com")
	if mutate != nil {
		mutate(doc)
	}
	rules = append(rules,
		rule{match: "sts get-caller-identity", out: "333333333333\tarn:aws:sts::333333333333:assumed-role/admin/someone"},
		rule{match: "describe-stacks", err: missing, rc: 254},
		rule{match: "iam get-role", err: "An error occurred (NoSuchEntity) when calling the GetRole operation", rc: 254},
		rule{match: "--dns-name example.com ", out: `{"HostedZones":[{"Id":"/hostedzone/Z0123","Name":"example.com.","Config":{"PrivateZone":false}}]}`},
		rule{match: "list-hosted-zones-by-name", out: `{"HostedZones":[]}`},
		rule{match: "get-hosted-zone ", out: `{"HostedZone":{"Name":"example.com.","Config":{"PrivateZone":false}},"DelegationSet":{"NameServers":["ns-1.example.org","ns-2.example.org"]}}`},
		rule{match: "list-resource-record-sets", out: `{"ResourceRecordSets":[]}`})
	kept := filepath.Join(root, "params")
	fake := "#!/bin/sh\necho \"$*\" >> \"$AWS_CALLS\"\nfor a in \"$@\"; do case $a in file://*) cp \"${a#file://}\" '" + kept + "' ;; esac; done\ncase \"$*\" in\n" + arms(rules) + "esac\nexit 0\n"
	dir := filepath.Join(root, "rdk-managed", "bootstrap")
	for name, text := range map[string]string{
		filepath.Join(dir, "dns-roles.sh"):                                           dnsRolesScript(),
		filepath.Join(dir, "dns-roles.yaml"):                                         string(dnsRolesTemplate),
		filepath.Join(bin, "aws"):                                                    fake,
		filepath.Join(root, "rdk-managed/deployments/github.com/Acme-Org/acme.json"): jsonOf(t, doc),
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := testfile.Write(name, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeDig(t, bin, dns)
	cmd := exec.Command("bash", append([]string{filepath.Join(dir, "dns-roles.sh")}, args...)...)
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "AWS_CALLS="+filepath.Join(root, "calls"))
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	r := result{params: map[string]string{}}
	if err := cmd.Run(); err != nil {
		r.code = cmd.ProcessState.ExitCode()
	}
	r.stdout, r.stderr = stdout.String(), stderr.String()
	calls, _ := os.ReadFile(filepath.Join(root, "calls"))
	params, _ := os.ReadFile(kept)
	r.calls, r.params["all"] = string(calls), string(params)
	return r
}

func dnsDeployed(t *testing.T, change map[string]string) rule {
	t.Helper()
	params := map[string]string{
		"ReadRoleName": "dns-read", "ReadRolePath": "/", "WriteRoleName": "dns-write", "WriteRolePath": "/dns/", "ZoneId": "Z0123",
		"Names": "login.example.com,login.test.example.com", "ProofNames": anyProof + "login.example.com," + anyProof + "login.test.example.com",
		"Accounts": "111111111111,222222222222", "RepositoryId": "1508062318",
		"PlanRoles":  "arn:aws:iam::111111111111:role/acme-dev-rdk-plan,arn:aws:iam::222222222222:role/acme-prod-rdk-plan",
		"ApplyRoles": "arn:aws:iam::111111111111:role/acme-dev-rdk-apply,arn:aws:iam::222222222222:role/acme-prod-rdk-apply",
	}
	version := "2"
	var list []map[string]string
	for k, v := range change {
		if k == "version" {
			version = v
			continue
		}
		params[k] = v
	}
	for k, v := range params {
		list = append(list, map[string]string{"ParameterKey": k, "ParameterValue": v})
	}
	b, _ := json.Marshal(map[string]any{"StackStatus": "CREATE_COMPLETE", "Parameters": list, "Outputs": []map[string]string{{"OutputKey": "DnsRolesVersion", "OutputValue": version}}})
	return rule{match: "describe-stacks --region us-east-1 --stack-name " + dnsStack, out: string(b)}
}

// A site needs nothing above it, and a login name right under a site of the same zone gets it from that.
func TestDNSRolesLookAboveLoginNames(t *testing.T) {
	t.Parallel()
	r := runDNSRoles(t, func(d map[string]any) {
		sub(d, "environments", "prod", "dns_zones", "main")["need_address_above"] = []string{}
	}, map[string]string{"example.com NS": servers}, []string{"--allow-new"})
	all := r.stdout + r.stderr
	if r.code != 0 || strings.Count(all, "has no A record") != 1 || !strings.Contains(all, "warning: test.example.com has no A record") {
		t.Errorf("exit %d:\n%s", r.code, all)
	}
}

// Prod's name is around dev's, and one pair of roles is for both. An old name is kept beside them.
func TestDNSRolesTakeNamesInsideEachOther(t *testing.T) {
	t.Parallel()
	r := runDNSRoles(t, func(d map[string]any) {
		sub(d, "environments", "prod", "dns_zones", "main")["names"] = map[string]any{"site": "example.com"}
		sub(d, "environments", "dev", "dns_zones", "main")["names"] = map[string]any{"site": "dev.example.com"}
	}, map[string]string{"example.com NS": servers}, []string{"--allow-new"},
		dnsDeployed(t, map[string]string{"Names": "dev.example.com,login.dev.example.com"}),
		rule{match: "--start-record-name login.dev.example.com ", out: `{"ResourceRecordSets":[{"Name":"login.dev.example.com.","Type":"A","ResourceRecords":[{"Value":"192.0.2.1"}]}]}`})
	if r.code != 0 {
		t.Fatalf("exit %d:\n%s%s", r.code, r.stdout, r.stderr)
	}
	got := parameterValues(t, r.params["all"])
	if got["Names"] != "dev.example.com,example.com,login.dev.example.com" || got["ProofNames"] != anyProof+"dev.example.com,"+anyProof+"example.com,"+anyProof+"login.dev.example.com" {
		t.Errorf("Names is %q, and ProofNames %q", got["Names"], got["ProofNames"])
	}
	re := regexp.MustCompile(at(t, parseYAML(t, string(dnsRolesTemplate)), "Parameters.ProofNames.AllowedPattern").(string))
	for _, v := range append(strings.Split(got["ProofNames"], ","), noProofName) {
		if !re.MatchString(v) {
			t.Errorf("the template does not take %q", v)
		}
	}
	for _, v := range []string{"_*.example.com", anyProof + "com", anyProof + "*.example.com", "_?" + anyProof[1:] + "example.com", ""} {
		if re.MatchString(v) {
			t.Errorf("the template takes %q", v)
		}
	}
}

func TestDNSRolesScript(t *testing.T) {
	t.Parallel()
	good := map[string]string{"example.com NS": servers, "example.com A": "198.51.100.1", "test.example.com A": "198.51.100.1"}
	allow := []string{"--allow-new"}
	deny := "An error occurred (AccessDenied)"
	zone := func(d map[string]any, env string) map[string]any {
		return sub(d, "environments", env, "dns_zones", "main")
	}
	proofOf := func(name string) rule {
		return rule{match: "--start-record-name", out: `{"ResourceRecordSets":[{"Name":"_0f.` + name + `.","Type":"CNAME","ResourceRecords":[{"Value":"_1a.acm-validations.aws."}]}]}`}
	}
	oldToo := map[string]string{"Names": "login.example.com,login.test.example.com,old.example.com", "ProofNames": anyProof + "login.example.com," + anyProof + "login.test.example.com," + anyProof + "old.example.com"}
	for n, tc := range map[string]struct {
		mutate func(map[string]any)
		dns    map[string]string
		args   []string
		rules  []rule
		code   int
		want   []string
		not    []string
	}{
		"new": {nil, good, allow, nil, 0, []string{"zone:     example.com (Z0123)", "to read:  " + dnsRead, "to write: " + dnsWrite, "used by:  dev, prod of github.com/Acme-Org/acme",
			"+ the name login.example.com", "+ the name login.test.example.com", "+ to write, by arn:aws:iam::222222222222:role/acme-prod-rdk-apply", "Allowed by --allow-new", "deploying the roles in us-east-1"}, []string{"warning"}},
		"nobody to ask":         {nil, good, nil, nil, 1, []string{"There is no terminal", "--allow-new"}, nil},
		"the deployment's name": {nil, good, []string{"--allow-new", "github.com/Acme-Org/acme"}, nil, 0, nil, nil},
		"another deployment's":  {nil, good, []string{"github.com/x/y"}, nil, 1, []string{"no such deployment"}, nil},
		"as deployed":           {nil, good, nil, []rule{dnsDeployed(t, nil)}, 0, []string{"These are as deployed"}, []string{"Allow"}},
		"a name more":           {nil, good, nil, []rule{dnsDeployed(t, map[string]string{"Names": "login.example.com"})}, 1, []string{"+ the name login.test.example.com"}, []string{"+ the name login.example.com", "- "}},
		"a name less":           {nil, good, allow, []rule{dnsDeployed(t, map[string]string{"Names": "login.example.com,login.test.example.com,x.example.com"})}, 1, []string{"- the name x.example.com", "--allow-removal", "destroyed first"}, []string{"+ "}},
		"a name less, allowed":  {nil, good, []string{"--allow-removal"}, []rule{dnsDeployed(t, map[string]string{"Names": "login.example.com,login.test.example.com,x.example.com"})}, 0, nil, nil},
		"a name less, with a record": {nil, good, nil, []rule{dnsDeployed(t, oldToo), {match: "--start-record-name", out: `{"ResourceRecordSets":[{"Name":"old.example.com.","Type":"A","AliasTarget":{"DNSName":"d1.example.org."}}]}`}}, 0,
			[]string{"old.example.com: kept until its records are gone (A in the zone Z0123)", "These are as deployed"}, []string{"- ", "+ "}},
		"a name less, with a proof": {nil, good, nil, []rule{dnsDeployed(t, oldToo), {match: "--start-record-name _.old.example.com ", out: `{"ResourceRecordSets":[{"Name":"_0f.old.example.com.","Type":"CNAME","ResourceRecords":[{"Value":"_1a.acm-validations.aws."}]}]}`}}, 0,
			[]string{"old.example.com: kept until its records are gone (CNAME in"}, []string{"- "}},
		"the outer name goes, and the proof of one inside it stays": {nil, good, nil, []rule{dnsDeployed(t, map[string]string{"Names": "example.com,login.example.com,login.test.example.com"}), proofOf("login.example.com")}, 1,
			[]string{"- the name example.com"}, []string{"kept until"}},
		"the outer name goes, with its own proof": {nil, good, nil, []rule{dnsDeployed(t, map[string]string{"Names": "example.com,login.example.com,login.test.example.com"}), proofOf("example.com")}, 0,
			[]string{"  example.com: kept until its records are gone (CNAME in"}, []string{"- the"}},
		"the inner name goes, and the proof of the one around it stays": {nil, good, nil, []rule{dnsDeployed(t, map[string]string{"Names": "login.example.com,login.test.example.com,old.login.example.com"}), proofOf("login.example.com")}, 1,
			[]string{"- the name old.login.example.com"}, []string{"kept until"}},
		"another repository's":      {nil, good, allow, []rule{dnsDeployed(t, map[string]string{"RepositoryId": "9"})}, 1, []string{"another repository or another pair"}, nil},
		"another pair's":            {nil, good, allow, []rule{dnsDeployed(t, map[string]string{"WriteRoleName": "x"})}, 1, []string{"another repository or another pair"}, nil},
		"a newer one":               {nil, good, allow, []rule{dnsDeployed(t, map[string]string{"version": "3"})}, 1, []string{"newer than this repository's 2"}, nil},
		"an older one":              {nil, good, nil, []rule{dnsDeployed(t, map[string]string{"version": "1"})}, 0, []string{"These are as deployed", "deploying the roles"}, nil},
		"an unreadable stack":       {nil, good, allow, []rule{{match: "describe-stacks", err: deny, rc: 254}}, 1, []string{"cannot look up stack", "AccessDenied"}, nil},
		"a role that exists":        {nil, good, allow, []rule{{match: "get-role --region us-east-1 --role-name dns-write", out: dnsWrite}}, 1, []string{"the role dns-write exists", "Find out whose it is", "zone_id (Z0123)"}, nil},
		"roles that cannot be read": {nil, good, allow, []rule{{match: "get-role", err: deny, rc: 254}}, 1, []string{"cannot look up the role dns-read"}, nil},
		"another account":           {nil, good, allow, []rule{{match: "sts get-caller-identity", out: "444444444444\tarn:aws:sts::444444444444:assumed-role/a/b"}}, 1, []string{"are for account 444444444444"}, nil},
		"roles of one's own":        {func(d map[string]any) { zone(d, "dev")["zone_id"] = "Z1"; zone(d, "prod")["zone_id"] = "Z1" }, good, allow, nil, 1, []string{"no roles for this to make"}, nil},
		"one of one's own":          {func(d map[string]any) { zone(d, "dev")["zone_id"] = "Z1" }, good, allow, nil, 0, []string{"used by:  prod of"}, []string{"login.test."}},
		"a role in two pairs":       {func(d map[string]any) { zone(d, "dev")["write_role"] = dnsWrite + "2" }, good, allow, nil, 1, []string{"more than one pair", dnsRead}, nil},
		"two pairs, one stack": {func(d map[string]any) {
			zone(d, "dev")["read_role"], zone(d, "dev")["write_role"] = "arn:aws:iam::333333333333:role/dns.read", dnsWrite+"2"
		}, good, allow, nil, 1, []string{"would have one stack", dnsRead, "role/dns.read"}, nil},
		"a stack that failed": {nil, good, allow, []rule{{match: "describe-stacks", out: `{"StackStatus":"ROLLBACK_COMPLETE"}`}}, 1, []string{"describe-stack-events", "RepositoryId", "If it is this project's"}, nil},
		"a pair in two accounts": {func(d map[string]any) {
			delete(sub(d, "environments", "dev"), "dns_zones")
			zone(d, "prod")["write_role"] = "arn:aws:iam::444444444444:role/w"
		}, good, allow, nil, 1, []string{"in two accounts"}, nil},
		"two zones":            {nil, good, allow, []rule{{match: "--dns-name test.example.com ", out: `{"HostedZones":[{"Id":"/hostedzone/Z7","Name":"test.example.com.","Config":{"PrivateZone":false}}]}`}, {match: "get-hosted-zone --region us-east-1 --id Z7", out: `{"HostedZone":{"Name":"test.example.com.","Config":{"PrivateZone":false}},"DelegationSet":{"NameServers":["ns-1.example.org"]}}`}}, 1, []string{"domains in two zones"}, nil},
		"nothing above a name": {nil, map[string]string{"example.com NS": servers}, allow, nil, 0, []string{"test.example.com has no A record", "example.com has no A record"}, nil},
		"a record already":     {nil, good, allow, []rule{{match: "--start-record-name login.example.com ", out: `{"ResourceRecordSets":[{"Name":"login.example.com.","Type":"CNAME","ResourceRecords":[{"Value":"shop.example.net"}]}]}`}}, 0, []string{"login.example.com already has a record in this zone: CNAME shop.example.net", "Find out whose"}, nil},
		"another zone in use":  {nil, map[string]string{"example.com NS": "ns-7.example.org"}, allow, nil, 1, []string{"uses other name servers"}, nil},
		"malformed":            {func(d map[string]any) { zone(d, "dev")["read_role"] = "x" }, good, allow, nil, 1, []string{"a missing or malformed role"}, nil},
		"an option it lacks":   {nil, good, []string{"--yes"}, nil, 1, []string{"usage"}, nil},
		"the deployment fails": {nil, good, allow, []rule{{match: "cloudformation deploy", err: deny, rc: 255}}, 1, []string{"was not deployed"}, []string{"The roles are ready"}},
	} {
		t.Run(n, func(t *testing.T) {
			t.Parallel()
			r := runDNSRoles(t, tc.mutate, tc.dns, tc.args, tc.rules...)
			all := r.stdout + r.stderr
			if r.code != tc.code {
				t.Fatalf("exit %d, want %d:\n%s", r.code, tc.code, all)
			}
			for _, w := range tc.want {
				if !strings.Contains(all, w) {
					t.Errorf("no %q in:\n%s", w, all)
				}
			}
			for _, w := range tc.not {
				if strings.Contains(all, w) {
					t.Errorf("%q is in:\n%s", w, all)
				}
			}
			if deployed := strings.Contains(r.calls, "cloudformation deploy"); deployed != (tc.code == 0 || n == "the deployment fails") {
				t.Errorf("deployed: %v\n%s", deployed, r.calls)
			}
			if strings.HasPrefix(n, "a name less, with") {
				got := parameterValues(t, r.params["all"])
				if got["Names"] != oldToo["Names"] || got["ProofNames"] != oldToo["ProofNames"] {
					t.Errorf("the parameters are %v", got)
				}
			}
			if n == "new" {
				want := map[string]string{}
				rule := dnsDeployed(t, nil)
				var stack struct {
					Parameters []struct{ ParameterKey, ParameterValue string }
				}
				if err := json.Unmarshal([]byte(rule.out), &stack); err != nil {
					t.Fatal(err)
				}
				for _, p := range stack.Parameters {
					want[p.ParameterKey] = p.ParameterValue
				}
				if got := parameterValues(t, r.params["all"]); !reflect.DeepEqual(got, want) {
					t.Errorf("the parameters are %v, want %v", got, want)
				}
				doc := parseYAML(t, string(dnsRolesTemplate))
				for k := range at(t, doc, "Parameters").(map[string]any) {
					if _, ok := want[k]; !ok {
						t.Errorf("the script gives no %s", k)
					}
				}
			}
		})
	}
}

// The README says how, only where there is a dns-zone.
func TestReadmeOfDomainNames(t *testing.T) {
	t.Parallel()
	spec := sample()
	if text := file(t, render(t, spec), "workloads-dev/README.md"); strings.Contains(text, "## Domain names") {
		t.Error("a project without a dns-zone has the section")
	}
	spec.DNSZones = true
	text := file(t, render(t, spec), "workloads-dev/README.md")
	for _, want := range []string{"## Domain names", "dns-roles.sh", "DnsZoneArns", "DnsZoneIds", "zone_id", "A record", "To remove a name"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q", want)
		}
	}
}
