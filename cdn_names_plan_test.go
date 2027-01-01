package main

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
)

// fakeSites is a CDN, a pool and a zone together: the two stand-ins for AWS, and what AWS refuses
// where one of them needs the other (DD-66).
type fakeSites struct {
	domains *fakeDomains
	cdns    *fakeCDNs
	mu      sync.Mutex
	calls   []string // each change of either, in order
	wrong   []string
}

func newFakeSites() *fakeSites {
	return &fakeSites{domains: newFakeDomains(domainEnvAccount),
		cdns: &fakeCDNs{parts: map[string]string{}, walls: map[string]jsonMap{}, alarms: fakeAlarms{}, tags: map[string]map[string]string{}, used: map[string]bool{}, refuse: map[string]int{}}}
}

var (
	xmlAlias = regexp.MustCompile(`<CNAME>([^<]*)</CNAME>`)
	xmlCert  = regexp.MustCompile(`<ACMCertificateArn>([^<]*)</ACMCertificateArn>`)
)

// firstOf is what the pattern has in its brackets, or "".
func firstOf(pattern *regexp.Regexp, text string) string {
	if m := pattern.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// distribution is the settings of the CDN now.
func (f *fakeSites) distribution() string {
	f.cdns.mu.Lock()
	defer f.cdns.mu.Unlock()
	return f.cdns.parts["distribution E1"]
}

func (f *fakeSites) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(raw)))
	problems := f.check(r, string(raw))
	target := r.Header.Get("X-Amz-Target")
	switch {
	case cloudWatchAction(r) != "", strings.HasPrefix(target, "AWSWAF_"), strings.HasPrefix(r.URL.Path, "/2020-05-31/"), strings.HasPrefix(r.URL.Path, "/v1/"), r.URL.Query().Has("policy"):
		r.Body = io.NopCloser(strings.NewReader(string(raw)))
		f.cdns.ServeHTTP(w, r)
	default:
		f.domains.ServeHTTP(w, r)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	names, wrongNames := f.domains.seen()
	parts, wrongParts := f.cdns.seen()
	f.calls = append(append(f.calls, names...), parts...)
	f.wrong = append(f.wrong, problems...)
	for _, p := range append(wrongNames, wrongParts...) {
		if !slices.Contains(f.wrong, p) {
			f.wrong = append(f.wrong, p)
		}
	}
}

// check is what AWS would refuse of a request, by what the other stand-in has.
func (f *fakeSites) check(r *http.Request, body string) (problems []string) {
	say := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	var in jsonMap
	_ = json.Unmarshal([]byte(body), &in)
	target := r.Header.Get("X-Amz-Target")
	switch {
	case strings.HasPrefix(r.URL.Path, "/2020-05-31/distribution") && (r.Method == http.MethodPost || r.Method == http.MethodPut):
		was, name, arn := firstOf(xmlAlias, f.distribution()), firstOf(xmlAlias, body), firstOf(xmlCert, body)
		f.domains.mu.Lock()
		defer f.domains.mu.Unlock()
		if name != "" && (f.domains.certificates[arn] != name || !f.domains.proved(arn) || !strings.Contains(body, "<SSLSupportMethod>sni-only<") || !strings.Contains(body, "<MinimumProtocolVersion>TLSv1.2_2025<")) {
			say("the CDN gets the name %s without a certificate for it, or with other settings: %s", name, body)
		}
		if name == "" && (arn != "" || !strings.Contains(body, "<CloudFrontDefaultCertificate>true<")) {
			say("a CDN without a name has not CloudFront's own certificate: %s", body)
		}
		for _, typ := range []string{" A", " AAAA"} {
			if _, there := f.domains.records[was+typ]; there && was != name {
				say("the CDN loses the name %s while a record leads to it", was)
			}
		}
	case target == "CertificateManager.DeleteCertificate":
		if arn := text(in["CertificateArn"]); strings.Contains(f.distribution(), arn) {
			say("the CDN has the certificate that goes")
		}
	case strings.HasSuffix(target, ".CreateUserPoolDomain") && in["CustomDomainConfig"] != nil:
		_, above, _ := strings.Cut(text(in["Domain"]), ".")
		if _, there := f.domains.entries()[above+" A"]; !there {
			say("Cognito refuses %s, as %s has no A record", in["Domain"], above)
		}
	case strings.HasSuffix(r.URL.Path, "/rrset") || strings.HasSuffix(r.URL.Path, "/rrset/"):
		var change struct {
			Changes []struct {
				Action            string
				ResourceRecordSet fakeEntry
			} `xml:"ChangeBatch>Changes>Change"`
		}
		_ = xml.Unmarshal([]byte(body), &change)
		for _, c := range change.Changes {
			e := c.ResourceRecordSet
			if a := e.AliasTarget; c.Action != "DELETE" && a != nil && strings.HasPrefix(a.DNSName, "d1.") && firstOf(xmlAlias, f.distribution()) != strings.TrimSuffix(e.Name, ".") {
				say("%s leads to a CDN that does not have the name", e.Name)
			}
		}
	}
	return problems
}

// changes is what AWS was asked to change since the last time, without the details, and what is wrong.
// A record for IPv6 is another word, as inOrder looks at how a call starts.
func (f *fakeSites) changes() (calls, wrong []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		c, _, _ = strings.Cut(c, " by DNS")
		if name, six := strings.CutSuffix(c, " AAAA"); six {
			c = strings.Replace(name, " ", "6 ", 1)
		}
		calls = append(calls, c)
	}
	f.calls = nil
	return calls, slices.Clone(f.wrong)
}

// sitesProject is a whole project with a CDN and its bucket, and what runs terraform on what rdk generates.
// Terraform calls the modules just as in a real one. In place of two of them, which are for S3 and Lambda,
// it finds small ones with the same inputs: a bucket that is only its policy, and a function that is only its name.
type sitesProject struct {
	fake              *fakeSites
	tf, work, dir     string
	url, states, plan string
}

const (
	siteYAML  = "kind: cdn\nname: site\ndescription: The web app\nconnections:\n  files: [{}]\n"
	siteName  = "  main: [{ name: app }]\n" // after siteYAML, which ends with its connections
	loginName = "connections: { main: [{ name: login }] }\n"
	loginYAML = "kind: user-pool\nname: people\ndescription: Everyone\nscopes: { api: Read }\nclients: { web: { description: d, return_to: [https://example.com/callback], log_out_to: [https://example.com/] } }\n"
)

func newSitesProject(t *testing.T) *sitesProject {
	t.Helper()
	fake := newFakeSites()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	p := &sitesProject{fake: fake, tf: terraformBinary(t), work: t.TempDir(), url: server.URL, states: t.TempDir(), plan: filepath.Join(t.TempDir(), "plan")}
	p.dir = filepath.Join(p.work, apply.ManagedDir, "terraform")
	writeFiles(t, p.work, map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\n",
		"rdk/dev.yaml":    "kind: environment\nname: dev\ndescription: d\ntype: dev\naccount: dev\n",
		"rdk/files.yaml":  "kind: s3-bucket\nname: files\ndescription: d\nserved_by: site\n",
	})
	return p
}

func (p *sitesProject) run(args ...string) (string, error) {
	cmd := terraformCommand(p.tf, p.dir, args...)
	cmd.Env = append(cmd.Env, "AWS_ENDPOINT_URL="+p.url, "AWS_ACCESS_KEY_ID=none", "AWS_SECRET_ACCESS_KEY=none")
	return terraformOutput(cmd)
}

// siteZones is the deployment's entry for the zones, and what the pipeline gives Terraform for it.
func siteZones(full map[string]string) (yaml, vars string) {
	if full == nil {
		return `{ main: { type: none } }`, noZoneVars
	}
	b, _ := json.Marshal(full)
	return `{ main: { type: route53, domain: example.com, names: ` + string(b) + ` } }`,
		`{"main": {"type": "route53", "zone_id": "` + domainZoneID + `", "role": "", "names": ` + string(b) + `, "leaving": []}}`
}

// generate is rdk apply and init, with these definitions in rdk/. Names are the full ones by the names
// asked for, and nil is a zone of the type none.
func (p *sitesProject) generate(t *testing.T, names map[string]string, definitions map[string]string) {
	t.Helper()
	yaml, vars := siteZones(names)
	files := map[string]string{"rdk/main.yaml": "kind: dns-zone\nname: main\ndescription: d\n",
		"rdk/deployments/github.com/acme/app.yaml": "github: { repository_id: \"2\", owner_id: \"1\" }\naws: { accounts: { dev: \"" + domainEnvAccount + "\" } }\n" +
			"environments: { dev: { region: ap-southeast-2, alarm_topic: \"arn:aws:sns:ap-southeast-2:" + domainEnvAccount + ":on-call\", dns_zones: " + yaml + " } }\n"}
	for name, text := range definitions {
		files["rdk/"+name] = text
	}
	writeFiles(t, p.work, files)
	applyNew(t, p.work)
	modules := filepath.Join(p.dir, "modules")
	for _, m := range []string{"s3-bucket/main.tf", "s3-bucket/outputs.tf", "cdn-numbers/main.tf", "cdn-numbers/outputs.tf"} {
		if err := os.Remove(filepath.Join(modules, m)); err != nil {
			t.Fatal(err)
		}
	}
	cdnMain, err := os.ReadFile(filepath.Join(modules, "cdn", "main.tf"))
	if err != nil || strings.Count(string(cdnMain), `"sleep 60"`) != 1 {
		t.Fatalf("the CDN's module: %v", err)
	}
	writeFiles(t, p.dir, map[string]string{
		"backend_override.tf.json": `{"terraform": {"backend": {"local": {"workspace_dir": "` + p.states + `"}}}}`,
		"deployment.tfvars.json":   `{"deployment": {"account": "` + domainEnvAccount + `", "region": "ap-southeast-2", "alarm_topic": "arn:aws:sns:ap-southeast-2:` + domainEnvAccount + `:on-call", "dns_zones": ` + vars + `}}`,
		"modules/s3-bucket/main.tf": `resource "aws_s3_bucket_policy" "this" {
  bucket = var.name
  policy = jsonencode({ Version = "2012-10-17", Statement = [{ Effect = "Allow", Principal = { Service = "cloudfront.amazonaws.com" }, Action = "s3:GetObject", Resource = "arn:aws:s3:::${var.name}/*", Condition = { StringEquals = { "AWS:SourceArn" = var.cdn_arn } } }] })
}

output "regional_domain_name" {
  value = "${var.name}.s3.ap-southeast-2.amazonaws.com"
}

output "name" {
  value = var.name
}
`,
		"modules/cdn-numbers/main.tf": "output \"function_name\" {\n  value = var.name\n}\n",
		// Terraform waits for half a minute for each change that CloudFront puts into effect.
		"modules/cdn/quick_override.tf.json": `{"resource": {"aws_cloudfront_distribution": {"this": {"wait_for_deployment": false}}}}`,
		"modules/cdn/main.tf":                strings.Replace(string(cdnMain), `"sleep 60"`, `"sleep 5"`, 1),
	})
	initTerraform(t, p.tf, p.dir)
	if out, err := p.run("workspace", "select", "-or-create", "dev"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

var siteVars = []string{"-input=false", "-no-color", "-var-file=environments/dev.tfvars.json", "-var-file=deployment.tfvars.json"}

// planned makes a plan, and gives what the pipeline says of it: the summary, and check-deletions.sh.
func (p *sitesProject) planned(t *testing.T, more ...string) (summary, check string, passes bool) {
	t.Helper()
	if out, err := p.run(append(append([]string{"plan", "-out=" + p.plan}, siteVars...), more...)...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	shown, err := p.run("show", "-json", p.plan)
	if err != nil {
		t.Fatalf("%v\n%s", err, shown)
	}
	file := p.plan + ".json"
	if err := os.WriteFile(file, []byte(shown), 0o600); err != nil {
		t.Fatal(err)
	}
	pipeline := filepath.Join(p.work, apply.ManagedDir, "pipeline")
	said, err := exec.Command("bash", filepath.Join(pipeline, "plan-summary.sh"), "dev", "false", file).CombinedOutput()
	if err != nil {
		t.Fatalf("the summary: %v\n%s", err, said)
	}
	checked, err := exec.Command("bash", filepath.Join(pipeline, "check-deletions.sh"), "dev", file).CombinedOutput()
	return string(said), string(checked), err == nil
}

// apply applies the last plan, and gives the changes that AWS got.
func (p *sitesProject) apply(t *testing.T) (calls []string, out string) {
	t.Helper()
	out, err := p.run("apply", "-input=false", "-no-color", p.plan)
	calls, wrong := p.fake.changes()
	if err != nil || len(wrong) > 0 {
		t.Fatalf("%v\n%s\n%s\nwrong: %s", err, out, strings.Join(calls, "\n"), strings.Join(wrong, "\n"))
	}
	return calls, out
}

func (p *sitesProject) noChangeLeft(t *testing.T) {
	t.Helper()
	if out, err := p.run(append([]string{"plan", "-detailed-exitcode"}, siteVars...)...); err != nil {
		t.Errorf("there is still something to change: %v\n%s", err, out)
	}
}

const (
	addsAName  = "gives a CDN that exists a domain name that it did not have"
	losesAName = "changes or removes a domain name of a CDN"
)

// A site at example.com and the logins of its app at login.example.com, in one deployment. Cognito
// refuses the second until the first has its address. Then both go, in the other order.
func TestASiteAndItsLoginNameStartTogether(t *testing.T) {
	t.Parallel()
	p := newSitesProject(t)
	names := map[string]string{"app": "example.com", "login": "login.example.com"}
	// A module of the project's own may take what it likes of both, and puts nothing in the way.
	both := "kind: terraform\nname: both\ndescription: d\ninputs:\n  site: { ref: site.url }\n  cloudfront: { ref: site.domain_name }\n  login: { ref: people.login_url }\n"
	writeFiles(t, p.work, map[string]string{"terraform/both/main.tf": "variable \"rdk\" {\n  type = any\n}\nvariable \"site\" {\n  type = string\n}\nvariable \"cloudfront\" {\n  type = string\n}\nvariable \"login\" {\n  type = string\n}\n\nresource \"terraform_data\" \"this\" {\n  input = [var.site, var.cloudfront, var.login]\n}\n\nresource \"terraform_data\" \"site\" {\n  input = var.site\n}\n"})
	p.generate(t, names, map[string]string{"site.yaml": siteYAML + siteName + open, "people.yaml": loginYAML + loginName + open, "both.yaml": both})
	summary, check, passes := p.planned(t)
	if !passes || strings.Contains(summary, addsAName) {
		t.Errorf("a new site is no change of one: %s\n%s", check, summary)
	}
	calls, out := p.apply(t)
	// What gets the site's address, such as tests that start at once, comes after the name has its record (DD-82).
	record, after := strings.Index(out, `module.main.aws_route53_record.site["app"]: Creation complete`), strings.Index(out, "module.both.terraform_data.site: Creating")
	if record < 0 || after < record {
		t.Errorf("something gets the address of the site before its name has a record:\n%s", out)
	}
	for _, order := range [][]string{
		{"RequestCertificate example.com", "CREATE " + aProof + "example.com CNAME", "CreateFunction", "CreateDistribution", "CREATE example.com A", "CreateUserPoolDomain login.example.com", "CREATE login.example.com A"},
		{"CreateDistribution", "CREATE6 example.com"},
		{"CreateDistribution", "CreateSubscription", "PutBucketPolicy"},
		{"RequestCertificate login.example.com", "CREATE " + aProof + "login.example.com CNAME", "CreateUserPoolDomain login.example.com"},
	} {
		if !inOrder(calls, order...) {
			t.Errorf("want %q in this order in\n%s", order, strings.Join(calls, "\n"))
		}
	}
	records := p.fake.domains.entries()
	for _, key := range []string{"example.com A", "example.com AAAA"} {
		if a := records[key].AliasTarget; a == nil || strings.TrimSuffix(a.DNSName, ".") != "d1.cloudfront.net" || a.HostedZoneID != "Z2FDTNDATAQYW2" || a.Evaluate {
			t.Errorf("%s leads to %+v", key, a)
		}
	}
	if _, there := records["login.example.com AAAA"]; there || len(records) != 5 {
		t.Errorf("the records are %v", records)
	}
	p.noChangeLeft(t)

	// AWS deletes a CDN that is off. The provider would turn it off first, and wait.
	p.fake.cdns.mu.Lock()
	p.fake.cdns.parts["distribution E1"] = strings.Replace(p.fake.cdns.parts["distribution E1"], "<Enabled>true</Enabled>", "<Enabled>false</Enabled>", 1)
	p.fake.cdns.mu.Unlock()
	if _, check, passes := p.planned(t, "-destroy"); !passes {
		t.Fatalf("neither is protected: %s", check)
	}
	calls, _ = p.apply(t)
	for _, order := range [][]string{
		{"DELETE login.example.com A", "DeleteUserPoolDomain login.example.com", "DELETE example.com A", "DeleteDistribution", "DeleteCertificate example.com"},
		{"DELETE6 example.com", "DeleteDistribution"},
	} {
		if !inOrder(calls, order...) {
			t.Errorf("want %q in this order in\n%s", order, strings.Join(calls, "\n"))
		}
	}
	if len(p.fake.domains.records)+len(p.fake.domains.certificates)+len(p.fake.cdns.parts) != 0 {
		t.Errorf("left: %v, %v, %v", p.fake.domains.records, p.fake.domains.certificates, p.fake.cdns.parts)
	}
}

// siteStep is one change of a project with a CDN, and what is to come of it.
type siteStep struct {
	name    string
	full    map[string]string // by the name asked for, and nil is a zone of the type none
	site    string            // what the definition has besides
	refused bool              // by check-deletions.sh, and then nothing is deployed
	says    []string          // the warnings about names
	order   []string
	never   []string
	summary string
}

const (
	cancels, creates, deletes = "CancelSubscription", "CreateDistribution", "DeleteDistribution"
	open, chargedByUse        = "deletion_protection: false\n", "plan: pay-as-you-go\n"
)

// siteSteps makes each change in turn, with a look at the pipeline's checks before it, and at a second
// plan after it.
func siteSteps(t *testing.T, steps []siteStep) {
	t.Helper()
	p := newSitesProject(t)
	for _, s := range steps {
		p.generate(t, s.full, map[string]string{"site.yaml": siteYAML + s.site})
		summary, check, passes := p.planned(t)
		if passes == s.refused || strings.Contains(check, losesAName) != s.refused {
			t.Fatalf("%s: the check passes: %v\n%s", s.name, passes, check)
		}
		for _, says := range []string{addsAName, losesAName} {
			if strings.Contains(summary, says) != slices.Contains(s.says, says) {
				t.Errorf("%s: the summary should say %q, and only that:\n%s", s.name, s.says, summary)
			}
		}
		// Only a CDN that keeps no name has a certificate that AWS holds for longer than Terraform waits.
		if got := strings.Contains(summary, "will probably fail at its end"); got != slices.Equal(s.says, []string{losesAName}) {
			t.Errorf("%s: the summary says that the deployment will fail: %v\n%s", s.name, got, summary)
		}
		if s.refused {
			continue
		}
		calls, out := p.apply(t)
		if !inOrder(calls, s.order...) {
			t.Errorf("%s: want %q in this order in\n%s", s.name, s.order, strings.Join(calls, "\n"))
		}
		for _, c := range calls {
			if slices.ContainsFunc(s.never, func(n string) bool { return strings.HasPrefix(c, n) }) {
				t.Errorf("%s: %s is not wanted in\n%s", s.name, c, strings.Join(calls, "\n"))
			}
		}
		if !strings.Contains(out, s.summary) {
			t.Errorf("%s: want %s:\n%s", s.name, s.summary, out)
		}
		name := s.full["app"]
		want := map[string]int{"certificates": 0, "records": 0}
		if name != "" {
			want = map[string]int{"certificates": 1, "records": 3}
		}
		if got := firstOf(xmlAlias, p.fake.distribution()); got != name || len(p.fake.domains.entries()) != want["records"] || len(p.fake.domains.certificates) != want["certificates"] {
			t.Errorf("%s: the CDN has the name %q, the records are %v, and the certificates %v", s.name, got, p.fake.domains.entries(), p.fake.domains.certificates)
		}
		if code := string(fromBase64(between(p.fake.cdns.parts["function demo-dev-site"], "FunctionCode"))); !strings.Contains(code, "\nconst ownName = \""+name+"\";\n") {
			t.Errorf("%s: the function has\n%s", s.name, code)
		}
		p.noChangeLeft(t)
	}
}

func named(full string) map[string]string { return map[string]string{"app": full} }

// A CDN on the Free plan gets a name, another one, and none again. It stays the same CDN, on the same
// plan, and each part is there while another needs it. With its protection only the first is allowed.
func TestANameForACDNComesAndGoes(t *testing.T) {
	t.Parallel()
	both, loses := []string{addsAName, losesAName}, []string{losesAName}
	// What stays as it is, whatever happens to the name.
	stays := func(more ...string) []string {
		return append([]string{cancels, creates, deletes, "CreateSubscription", "DeleteBucketPolicy", "PutBucketPolicy", "CreateWebACL", "DeleteWebACL"}, more...)
	}
	siteSteps(t, []siteStep{
		{"no domain", nil, siteName, false, nil, []string{creates, "CreateSubscription", "PutBucketPolicy"}, []string{"RequestCertificate", "CREATE"}, "0 changed, 0 destroyed"},
		{"a name", named("app.example.com"), siteName, false, []string{addsAName},
			[]string{"RequestCertificate app.example.com", "CREATE " + aProof + "app.example.com CNAME", "UpdateFunction", "PublishFunction", "UpdateDistribution with a firewall", "CREATE app.example.com A"},
			stays("DELETE"), "5 added, 3 changed, 0 destroyed"},
		{"another name, protected", named("www.example.com"), siteName, true, both, nil, nil, ""},
		{"no domain, protected", nil, siteName, true, loses, nil, nil, ""},
		{"no connection, protected", map[string]string{}, "", true, loses, nil, nil, ""},
		{"no protection", named("app.example.com"), siteName + open, false, nil, []string{"TagResource"}, stays("Update", "DELETE", "CREATE"), "0 added, 1 changed, 0 destroyed"},
		{"another name", named("www.example.com"), siteName + open, false, both,
			[]string{"DELETE app.example.com A", "UpdateDistribution with a firewall", "CREATE www.example.com A", "DeleteCertificate app.example.com"}, stays(), "5 added, 3 changed, 5 destroyed"},
		{"no connection", map[string]string{}, open, false, loses,
			[]string{"DELETE www.example.com A", "UpdateDistribution with a firewall", "DeleteCertificate www.example.com"}, stays("RequestCertificate", "CREATE"), "0 added, 3 changed, 5 destroyed"},
		{"no domain", nil, open, false, nil, nil, []string{""}, "0 added, 0 changed, 0 destroyed"},
	})
}

// The name and the plan of a CDN change together. A plan that ends does so before the CDN changes, and a
// new one starts after that.
func TestANameAndThePlanOfACDNChangeTogether(t *testing.T) {
	t.Parallel()
	siteSteps(t, []siteStep{
		{"a new site with a name, charged by use", named("app.example.com"), siteName + open + chargedByUse, false, nil,
			[]string{"RequestCertificate app.example.com", "CreateDistribution", "CREATE app.example.com A"}, []string{"CreateSubscription", "CreateWebACL"}, "0 changed, 0 destroyed"},
		{"the Free plan and another name", named("www.example.com"), siteName + open, false, []string{addsAName, losesAName},
			[]string{"DELETE app.example.com A", "UpdateDistribution with a firewall", "CREATE www.example.com A"}, []string{cancels, creates, deletes}, ""},
		{"charged by use again, and no domain", nil, siteName + open + chargedByUse, false, []string{losesAName},
			[]string{cancels, "UpdateDistribution without", "DeleteCertificate www.example.com"}, []string{creates, deletes, "RequestCertificate", "CREATE"}, ""},
	})
}
