package main

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/deployment"
)

const (
	domainEnvAccount  = "123456789012"
	domainZoneAccount = "111122223333"
	domainZoneID      = "Z0123456789ABCDEFGHIJ"
	// aProof is how the name of the record begins that proves a name: _, and 32 characters.
	aProof = "_0123456789abcdef0123456789abcdef."
)

// fakeDomains keeps certificates, and the records of one zone, in memory, beside the pools. It
// refuses what AWS's documentation says that AWS does where the order of the changes matters. The
// zone is in one account, and only a session there reaches it.
type fakeDomains struct {
	mu           sync.Mutex
	pools        *fakePools
	envAccount   string
	zoneAccount  string
	region       string                // the one Region where a certificate is of use
	usedBy       func(arn string) bool // whether something beside the pools has a certificate
	certificates map[string]string     // by ARN: the name
	certTags     map[string]any        // by ARN
	records      map[string]fakeEntry  // by name and type
	sessions     []url.Values          // each AssumeRole
	made         int
	asked        map[string]bool
	calls        []string // each change
	problems     []string
}

type fakeEntry struct {
	Name        string `xml:"Name"`
	Type        string `xml:"Type"`
	TTL         int    `xml:"TTL"`
	AliasTarget *struct {
		HostedZoneID string `xml:"HostedZoneId"`
		DNSName      string `xml:"DNSName"`
		Evaluate     bool   `xml:"EvaluateTargetHealth"`
	} `xml:"AliasTarget"`
	Values []string `xml:"ResourceRecords>ResourceRecord>Value"`
}

func newFakeDomains(zoneAccount string) *fakeDomains {
	return &fakeDomains{pools: newFakePools(), envAccount: domainEnvAccount, zoneAccount: zoneAccount, region: "us-east-1", certificates: map[string]string{}, certTags: map[string]any{}, records: map[string]fakeEntry{}, asked: map[string]bool{}}
}

// signedFor is the access key, Region and service in a request's signature.
var signedFor = regexp.MustCompile(`Credential=([^/]+)/[0-9]+/([^/]+)/([^/]+)/`)

// aSession starts the access key of a session. Its account, an X and its number are the rest.
const aSession = "SESSION"

func (f *fakeDomains) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(raw)))
	signed := signedFor.FindStringSubmatch(r.Header.Get("Authorization"))
	if signed == nil {
		signed = []string{"", "", "", ""}
	}
	account, session := f.envAccount, ""
	if key, inSession := strings.CutPrefix(signed[1], aSession); inSession {
		account, session, _ = strings.Cut(key, "X")
	}
	target := r.Header.Get("X-Amz-Target")
	f.mu.Lock()
	defer f.mu.Unlock()
	switch form, _ := url.ParseQuery(string(raw)); {
	case form.Get("Action") == "AssumeRole":
		f.sessions = append(f.sessions, form)
		w.Header().Set("Content-Type", "text/xml")
		_, _ = fmt.Fprintf(w, `<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleResult><Credentials><AccessKeyId>%s%sX%d</AccessKeyId><SecretAccessKey>x</SecretAccessKey><SessionToken>x</SessionToken><Expiration>2099-01-01T00:00:00Z</Expiration></Credentials></AssumeRoleResult></AssumeRoleResponse>`,
			aSession, strings.Split(form.Get("RoleArn"), ":")[4], len(f.sessions)-1)
	case form.Get("Action") == "GetCallerIdentity":
		w.Header().Set("Content-Type", "text/xml")
		_, _ = fmt.Fprintf(w, `<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult><Arn>arn:aws:sts::%[1]s:assumed-role/x/y</Arn><UserId>x</UserId><Account>%[1]s</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`, account)
	case strings.HasPrefix(r.URL.Path, "/2013-04-01/"):
		f.route53(w, r, account, session, raw)
	case strings.HasPrefix(target, "CertificateManager."):
		if signed[2] != f.region || account != f.envAccount {
			f.problems = append(f.problems, fmt.Sprintf("a certificate in %s, in the account %s", signed[2], account))
		}
		f.certificate(w, strings.TrimPrefix(target, "CertificateManager."), raw)
	default:
		if account != f.envAccount {
			f.problems = append(f.problems, "the zone's account is asked for "+target)
		}
		var in jsonMap
		_ = json.Unmarshal(raw, &in)
		custom, _ := in["CustomDomainConfig"].(jsonMap)
		if strings.HasSuffix(target, ".CreateUserPoolDomain") && custom != nil {
			f.calls = append(f.calls, "CreateUserPoolDomain "+text(in["Domain"]))
			if !f.proved(text(custom["CertificateArn"])) {
				f.problems = append(f.problems, "a domain before its certificate is proved")
			}
			in["CloudFrontDistribution"] = "d111111abcdef8.cloudfront.net"
			raw, _ = json.Marshal(in)
			r.Body = io.NopCloser(strings.NewReader(string(raw)))
		} else if strings.HasSuffix(target, ".DeleteUserPoolDomain") {
			f.calls = append(f.calls, "DeleteUserPoolDomain "+text(in["Domain"]))
		}
		f.pools.ServeHTTP(w, r)
	}
}

func (f *fakeDomains) proof(name string) string { return aProof + name }

func (f *fakeDomains) proved(arn string) bool {
	name, there := f.certificates[arn]
	_, recorded := f.records[f.proof(name)+" CNAME"]
	return there && recorded
}

func (f *fakeDomains) certificate(w http.ResponseWriter, action string, raw []byte) {
	var in jsonMap
	_ = json.Unmarshal(raw, &in)
	arn := text(in["CertificateArn"])
	refuse := func(code string) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(jsonMap{"__type": code, "message": code})
	}
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	out := jsonMap{}
	f.asked["acm:"+action] = true
	switch action {
	case "RequestCertificate":
		f.made++
		arn = fmt.Sprintf("arn:aws:acm:%s:%s:certificate/%d", f.region, f.envAccount, f.made)
		f.certificates[arn], f.certTags[arn] = text(in["DomainName"]), in["Tags"]
		tags, _ := json.Marshal(in["Tags"])
		f.calls = append(f.calls, fmt.Sprintf("RequestCertificate %s by %s %s", in["DomainName"], in["ValidationMethod"], tags))
		out["CertificateArn"] = arn
	case "DescribeCertificate":
		name, there := f.certificates[arn]
		if !there {
			refuse("ResourceNotFoundException")
			return
		}
		status := "PENDING_VALIDATION"
		if f.proved(arn) {
			status = "ISSUED"
		}
		out["Certificate"] = jsonMap{"CertificateArn": arn, "DomainName": name, "Status": status, "Type": "AMAZON_ISSUED", "KeyAlgorithm": "RSA-2048", "SubjectAlternativeNames": []string{name},
			"Options": jsonMap{"CertificateTransparencyLoggingPreference": "ENABLED", "Export": "DISABLED"},
			"DomainValidationOptions": []any{jsonMap{"DomainName": name, "ValidationDomain": name, "ValidationMethod": "DNS", "ValidationStatus": "PENDING_VALIDATION",
				"ResourceRecord": jsonMap{"Name": f.proof(name) + ".", "Type": "CNAME", "Value": "_def456.acm-validations.aws."}}}}
	case "ListTagsForCertificate":
		out["Tags"] = f.certTags[arn]
	case "DeleteCertificate":
		f.calls = append(f.calls, "DeleteCertificate "+f.certificates[arn])
		f.pools.mu.Lock()
		for _, d := range f.pools.domains {
			if c, _ := d["CustomDomainConfig"].(jsonMap); c != nil && c["CertificateArn"] == arn {
				f.problems = append(f.problems, "a certificate goes that is in use")
			}
		}
		f.pools.mu.Unlock()
		if f.usedBy != nil && f.usedBy(arn) {
			f.problems = append(f.problems, "a certificate goes that is in use")
		}
		delete(f.certificates, arn)
	default:
		f.problems = append(f.problems, "not known here: "+action)
		refuse("InvalidParameterException")
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeDomains) route53(w http.ResponseWriter, r *http.Request, account, session string, raw []byte) {
	const ns = `xmlns="https://route53.amazonaws.com/doc/2013-04-01/"`
	zone := "/2013-04-01/hostedzone/" + domainZoneID
	w.Header().Set("Content-Type", "text/xml")
	refuse := func(status int, code, message string) {
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `<ErrorResponse %s><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>x</RequestId></ErrorResponse>`, ns, code, message)
	}
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch {
	case account != f.zoneAccount:
		f.problems = append(f.problems, "the zone is asked for by the account "+account)
		refuse(http.StatusForbidden, "AccessDenied", "not your zone")
	case path == zone:
		f.asked["route53:GetHostedZone"] = true
		_, _ = fmt.Fprintf(w, `<GetHostedZoneResponse %s><HostedZone><Id>/hostedzone/%s</Id><Name>example.com.</Name><CallerReference>x</CallerReference></HostedZone></GetHostedZoneResponse>`, ns, domainZoneID)
	case strings.HasPrefix(path, "/2013-04-01/change/"):
		f.asked["route53:GetChange"] = true
		_, _ = fmt.Fprintf(w, `<GetChangeResponse %s><ChangeInfo><Id>/change/C1</Id><Status>INSYNC</Status><SubmittedAt>2026-12-30T00:00:00Z</SubmittedAt></ChangeInfo></GetChangeResponse>`, ns)
	case path == zone+"/rrset" && r.Method == http.MethodGet:
		f.asked["route53:ListResourceRecordSets"] = true
		var body strings.Builder
		for _, key := range slices.Sorted(maps.Keys(f.records)) {
			e := f.records[key]
			if name := r.URL.Query().Get("name"); name != "" && strings.TrimSuffix(name, ".") != strings.TrimSuffix(e.Name, ".") {
				continue
			}
			e.Name = strings.TrimSuffix(e.Name, ".") + "."
			_, _ = fmt.Fprintf(&body, "<ResourceRecordSet><Name>%s</Name><Type>%s</Type>", e.Name, e.Type)
			if a := e.AliasTarget; a != nil {
				_, _ = fmt.Fprintf(&body, "<AliasTarget><HostedZoneId>%s</HostedZoneId><DNSName>%s</DNSName><EvaluateTargetHealth>%t</EvaluateTargetHealth></AliasTarget>", a.HostedZoneID, a.DNSName, a.Evaluate)
			} else {
				_, _ = fmt.Fprintf(&body, "<TTL>%d</TTL><ResourceRecords><ResourceRecord><Value>%s</Value></ResourceRecord></ResourceRecords>", e.TTL, strings.Join(e.Values, "</Value></ResourceRecord><ResourceRecord><Value>"))
			}
			body.WriteString("</ResourceRecordSet>")
		}
		_, _ = fmt.Fprintf(w, `<ListResourceRecordSetsResponse %s><ResourceRecordSets>%s</ResourceRecordSets><IsTruncated>false</IsTruncated><MaxItems>100</MaxItems></ListResourceRecordSetsResponse>`, ns, body.String())
	case path == zone+"/rrset" && r.Method == http.MethodPost:
		f.asked["route53:ChangeResourceRecordSets"] = true
		var in struct {
			Changes []struct {
				Action            string
				ResourceRecordSet fakeEntry
			} `xml:"ChangeBatch>Changes>Change"`
		}
		if err := xml.Unmarshal(raw, &in); err != nil {
			f.problems = append(f.problems, err.Error())
		}
		for _, c := range in.Changes {
			e := c.ResourceRecordSet
			key := strings.TrimSuffix(e.Name, ".") + " " + e.Type
			f.calls = append(f.calls, c.Action+" "+key)
			if session != "" && !f.allowed(session, strings.TrimSuffix(e.Name, "."), e.Type) {
				refuse(http.StatusForbidden, "AccessDenied", "the session's policy does not allow "+key)
				return
			}
			if _, there := f.records[key]; there && c.Action == "CREATE" {
				refuse(http.StatusBadRequest, "InvalidChangeBatch", "[Tried to create resource record set [name='"+e.Name+"', type='"+e.Type+"'] but it already exists]")
				return
			}
			if c.Action == "DELETE" {
				delete(f.records, key)
			} else {
				f.records[key] = e
			}
		}
		_, _ = fmt.Fprintf(w, `<ChangeResourceRecordSetsResponse %s><ChangeInfo><Id>/change/C1</Id><Status>PENDING</Status><SubmittedAt>2026-12-30T00:00:00Z</SubmittedAt></ChangeInfo></ChangeResourceRecordSetsResponse>`, ns)
	default:
		f.problems = append(f.problems, "not known here: "+r.Method+" "+r.URL.String())
		refuse(http.StatusBadRequest, "InvalidInput", "not known here")
	}
}

// allowed is whether the policy of a session lets it change a record.
func (f *fakeDomains) allowed(session, name, recordType string) bool {
	number, _ := strconv.Atoi(session)
	const names, types = "route53:ChangeResourceRecordSetsNormalizedRecordNames", "route53:ChangeResourceRecordSetsRecordTypes"
	var policy struct {
		Statement []struct {
			Resource  string
			Condition map[string]map[string]any
		}
	}
	if err := json.Unmarshal([]byte(f.sessions[number].Get("Policy")), &policy); err != nil {
		f.problems = append(f.problems, err.Error())
	}
	has := func(list any, fits func(string) bool) bool {
		values, _ := list.([]any)
		return slices.ContainsFunc(values, func(v any) bool { return fits(text(v)) })
	}
	for _, s := range policy.Statement {
		exact, like := s.Condition["ForAllValues:StringEquals"], s.Condition["ForAllValues:StringLike"]
		if strings.HasSuffix(s.Resource, "/"+domainZoneID) && has(exact[types], func(v string) bool { return v == recordType }) &&
			(has(exact[names], func(v string) bool { return v == name }) || has(like[names], func(v string) bool {
				pattern := strings.NewReplacer(`\*`, ".*", `\?`, ".").Replace(regexp.QuoteMeta(v))
				return regexp.MustCompile("^" + pattern + "$").MatchString(name)
			})) {
			return true
		}
	}
	return false
}

// seen is each change since the last time but the pools' own, and what is wrong.
func (f *fakeDomains) seen() (calls, problems []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls, f.calls = f.calls, nil
	return calls, slices.Clone(f.problems)
}

// settle puts what a test reads by itself in order with the requests before and after it.
func (f *fakeDomains) settle() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pools.mu.Lock()
	defer f.pools.mu.Unlock()
}

func (f *fakeDomains) entries() map[string]fakeEntry {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.records)
}

// relyingParty is the name that passkeys belong to in the one pool.
func (f *fakeDomains) relyingParty() any {
	f.pools.mu.Lock()
	defer f.pools.mu.Unlock()
	for _, p := range f.pools.pools {
		return p["WebAuthnRelyingPartyID"]
	}
	return "no pool"
}

// domainProject is a whole project with one environment, a pool and a zone, and what runs terraform
// on what rdk generates for it. zone is the deployment file's entry, or "" for no zone at all. With unused, nothing asks it for a name.
func domainProject(t *testing.T, fake *fakeDomains) (generate func(zone, vars string, unused ...string), run func(args ...string) (string, error)) {
	t.Helper()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	tf, work, states := terraformBinary(t), t.TempDir(), t.TempDir()
	dir := filepath.Join(work, apply.ManagedDir, "terraform")
	run = func(args ...string) (string, error) {
		if args[0] != "output" {
			args = append(args, "-no-color")
		}
		if slices.Contains([]string{"plan", "apply"}, args[0]) {
			args = append(args, "-input=false", "-var-file=environments/dev.tfvars.json", "-var-file=deployment.tfvars.json")
		}
		cmd := terraformCommand(tf, dir, args...)
		cmd.Env = append(cmd.Env, "AWS_ENDPOINT_URL="+server.URL, "AWS_ACCESS_KEY_ID=none", "AWS_SECRET_ACCESS_KEY=none")
		// Tests read the fake between two runs. The race detector can't see that terraform keeps the
		// two apart, as it is another process, but it sees the lock.
		fake.settle()
		defer fake.settle()
		return terraformOutput(cmd)
	}
	writeFiles(t, work, map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\n",
		"rdk/dev.yaml":    "kind: environment\nname: dev\ndescription: d\ntype: dev\naccount: dev\n",
	})
	generate = func(zone, vars string, unused ...string) {
		t.Helper()
		pool := "kind: user-pool\nname: people\ndescription: Everyone\nscopes: { api: Read }\nclients: { web: { description: d, return_to: [https://app.example.com/callback], log_out_to: [https://app.example.com/] } }\n"
		zones, main := "", "# nothing\nkind: dns-zone\nname: spare\ndescription: d\n"
		if zone != "" {
			if len(unused) == 0 {
				pool += "connections: { main: [{ name: login }] }\n"
			}
			main = "kind: dns-zone\nname: main\ndescription: d\n"
			zones = "main: " + zone
		} else {
			zones = "spare: { type: none }"
		}
		writeFiles(t, work, map[string]string{"rdk/people.yaml": pool, "rdk/zone.yaml": main,
			"rdk/deployments/github.com/acme/app.yaml": "github: { repository_id: \"2\", owner_id: \"1\" }\naws: { accounts: { dev: \"" + domainEnvAccount + "\" } }\nenvironments: { dev: { region: ap-southeast-2, dns_zones: { " + zones + " } } }\n"})
		applyNew(t, work)
		writeFiles(t, dir, map[string]string{
			"backend_override.tf.json": `{"terraform": {"backend": {"local": {"workspace_dir": "` + states + `"}}}}`,
			"deployment.tfvars.json":   `{"deployment": {"account": "` + domainEnvAccount + `", "region": "ap-southeast-2", "alarm_topic": "arn:aws:sns:ap-southeast-2:` + domainEnvAccount + `:rdk-alarms", "dns_zones": ` + vars + `}}`,
		})
		initTerraform(t, tf, dir)
		if out, err := run("workspace", "select", "-or-create", "dev"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	return generate, run
}

const (
	noZone     = `{ type: none }`
	noZoneVars = `{"main": {"type": "none", "zone_id": "", "role": "", "names": {}, "leaving": []}}`
	ownZone    = `{ type: route53, domain: example.com }`
	ownVars    = `{"main": {"type": "route53", "zone_id": "` + domainZoneID + `", "role": "", "names": {"login": "login.example.com"}, "leaving": []}}`
)

// A name in a zone of another account: the certificate and the pool are in the environment's own,
// and only the records are made with the role, in a session that can change nothing else.
func TestALoginNameInAnotherAccountsZone(t *testing.T) {
	t.Parallel()
	fake := newFakeDomains(domainZoneAccount)
	generate, run := domainProject(t, fake)
	generate(`{ type: by-role, domain: example.com, zone_id: `+domainZoneID+`, read_role: "arn:aws:iam::`+domainZoneAccount+`:role/dns-read", write_role: "arn:aws:iam::`+domainZoneAccount+`:role/dns-write" }`,
		`{"main": {"type": "by-role", "zone_id": "`+domainZoneID+`", "role": "arn:aws:iam::`+domainZoneAccount+`:role/dns-write", "names": {"login": "login.example.com"}, "leaving": []}}`)
	out, err := run("apply", "-auto-approve")
	calls, problems := fake.seen()
	if err != nil || len(problems) > 0 {
		t.Fatalf("%v\n%s\n%q\n%q", err, out, calls, problems)
	}
	want := []string{
		`RequestCertificate login.example.com by DNS [{"Key":"Purpose","Value":"Everyone"},{"Key":"rdk:environment","Value":"dev"},{"Key":"rdk:project","Value":"demo"}]`,
		"CREATE " + aProof + "login.example.com CNAME",
		"CreateUserPoolDomain login.example.com",
		"CREATE login.example.com A",
	}
	sortTags(calls)
	if !slices.Equal(calls, want) {
		t.Errorf("the changes are\n%s\nwant\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
	records := fake.entries()
	if a := records["login.example.com A"].AliasTarget; a == nil || strings.TrimSuffix(a.DNSName, ".") != "d111111abcdef8.cloudfront.net" || a.HostedZoneID != "Z2FDTNDATAQYW2" || a.Evaluate {
		t.Errorf("the name leads to %+v", a)
	}
	if p := records[aProof+"login.example.com CNAME"]; !slices.Equal(p.Values, []string{"_def456.acm-validations.aws."}) {
		t.Errorf("the proof is %+v", p)
	}
	if got := fake.relyingParty(); got != "login.example.com" {
		t.Errorf("passkeys belong to %v", got)
	}
	if len(fake.pools.domains) != 2 || fake.pools.domains["demo-dev-people"] == nil {
		t.Errorf("the pool has the addresses %v", fake.pools.domains)
	}
	if len(fake.sessions) == 0 {
		t.Fatal("no session with the role")
	}
	resource := "arn:aws:route53:::hostedzone/" + domainZoneID
	present := `"Null":{"route53:ChangeResourceRecordSetsNormalizedRecordNames":"false","route53:ChangeResourceRecordSetsRecordTypes":"false"}`
	policy := `{"Statement":[{"Action":["route53:GetHostedZone","route53:ListResourceRecordSets"],"Effect":"Allow","Resource":"` + resource + `"},` +
		`{"Action":"route53:GetChange","Effect":"Allow","Resource":"arn:aws:route53:::change/*"},` +
		`{"Action":"route53:ChangeResourceRecordSets","Condition":{"ForAllValues:StringEquals":{"route53:ChangeResourceRecordSetsNormalizedRecordNames":["login.example.com"],"route53:ChangeResourceRecordSetsRecordTypes":["A","AAAA"]},` + present + `},"Effect":"Allow","Resource":"` + resource + `"},` +
		`{"Action":"route53:ChangeResourceRecordSets","Condition":{"ForAllValues:StringEquals":{"route53:ChangeResourceRecordSetsRecordTypes":["CNAME"]},"ForAllValues:StringLike":{"route53:ChangeResourceRecordSetsNormalizedRecordNames":["_????????????????????????????????.login.example.com"]},` + present + `},"Effect":"Allow","Resource":"` + resource + `"}],"Version":"2012-10-17"}`
	for _, s := range fake.sessions {
		if s.Get("RoleArn") != "arn:aws:iam::"+domainZoneAccount+":role/dns-write" || s.Get("RoleSessionName") != "rdk-demo-dev" || s.Get("Policy") != policy {
			t.Fatalf("a session is %v\nwant the policy\n%s", s, policy)
		}
	}
	// Nor may it prove a name inside this one, which can be another environment's (DD-66).
	fake.mu.Lock()
	for name, want := range map[string]bool{aProof + "login.example.com": true, aProof + "dev.login.example.com": false, aProof + "example.com": false} {
		if got := fake.allowed("0", name, "CNAME"); got != want {
			t.Errorf("the session may make %s: %v, want %v", name, got, want)
		}
	}
	fake.mu.Unlock()
	// What rdk apply counts with has to cover the longest ID that a zone can have.
	longest := len(policy) + 3*(32-len(domainZoneID))
	if got := deployment.SessionPolicySize([]string{"login.example.com"}); got < longest || got > longest+100 {
		t.Errorf("rdk apply counts %d characters for a policy of up to %d", got, longest)
	}
	if out, err := run("plan", "-detailed-exitcode"); err != nil {
		t.Errorf("there is still something to change: %v\n%s", err, out)
	}
}

// The last name of a zone in another account goes. The plan of the pull request has no old names, and
// reads the records with the role. The deployment has them, and may delete them.
func TestALoginNameLeavesAnotherAccountsZone(t *testing.T) {
	t.Parallel()
	fake := newFakeDomains(domainZoneAccount)
	generate, run := domainProject(t, fake)
	zone := `{ type: by-role, domain: example.com, zone_id: ` + domainZoneID + `, read_role: "arn:aws:iam::` + domainZoneAccount + `:role/dns-read", write_role: "arn:aws:iam::` + domainZoneAccount + `:role/dns-write"`
	vars := func(id, names, leaving string) string {
		return `{"main": {"type": "by-role", "zone_id": "` + id + `", "role": "arn:aws:iam::` + domainZoneAccount + `:role/dns-write", "names": {` + names + `}, "leaving": [` + leaving + `]}}`
	}
	must := func(what string, args ...string) {
		t.Helper()
		out, err := run(args...)
		if calls, problems := fake.seen(); err != nil || len(problems) > 0 {
			t.Fatalf("%s: %v\n%s\n%q\n%q", what, err, out, calls, problems)
		}
	}
	generate(zone+" }", vars(domainZoneID, `"login": "login.example.com"`, ""))
	must("the first name", "apply", "-auto-approve")
	generate(zone+", names: { login: signin.example.com } }", vars(domainZoneID, `"login": "signin.example.com"`, ""))
	if out, err := run("apply", "-auto-approve"); err == nil || !strings.Contains(out, "AccessDenied") {
		t.Fatalf("the old name is not said to leave, and its records go: %v\n%s", err, out)
	}
	generate(zone+", names: { login: signin.example.com } }", vars(domainZoneID, `"login": "signin.example.com"`, `"login.example.com"`))
	must("another name", "apply", "-auto-approve")
	if got := slices.Sorted(maps.Keys(fake.entries())); !slices.Equal(got, []string{aProof + "signin.example.com CNAME", "signin.example.com A"}) {
		t.Fatalf("the records are %q", got)
	}
	// From a name to the one around it, which has the old one inside it.
	generate(zone+", names: { login: example.com } }", vars(domainZoneID, `"login": "example.com"`, `"signin.example.com"`))
	must("the name around it", "apply", "-auto-approve")
	if got := slices.Sorted(maps.Keys(fake.entries())); !slices.Equal(got, []string{aProof + "example.com CNAME", "example.com A"}) {
		t.Fatalf("the records are %q", got)
	}
	generate(zone+" }", vars("", "", ""), "unused")
	must("a plan without names or an ID", "plan")
	generate(zone+" }", vars(domainZoneID, "", `"example.com"`), "unused")
	must("no name", "apply", "-auto-approve")
	if got := fake.entries(); len(got) != 0 {
		t.Errorf("left: %v", got)
	}
	// More than AWS takes is refused before anything is asked.
	many := make([]string, 12)
	for i := range many {
		many[i] = fmt.Sprintf(`"a-name-that-is-long-%d.example.com"`, i)
	}
	generate(zone+" }", vars(domainZoneID, "", strings.Join(many, ", ")), "unused")
	if out, err := run("plan"); err == nil || !strings.Contains(strings.Join(strings.Fields(out), " "), "Change or remove fewer names") {
		t.Errorf("want too many names refused: %v\n%s", err, out)
	}
	generate(noZone, strings.Replace(noZoneVars, `"leaving": []`, `"leaving": ["login.example.com"]`, 1))
	if out, err := run("plan"); err == nil || !strings.Contains(out, "dns_zones must have") {
		t.Errorf("want old names refused where there is no domain: %v\n%s", err, out)
	}
}

// sortTags puts the tags of a certificate in order, as the provider has none for them.
func sortTags(calls []string) {
	for i, c := range calls {
		if at := strings.Index(c, "[{"); at >= 0 {
			tags := strings.Split(strings.Trim(c[at:], "[]"), "},")
			for j := range tags {
				tags[j] = strings.TrimSuffix(tags[j], "}")
			}
			slices.Sort(tags)
			calls[i] = c[:at] + "[" + strings.Join(tags, "},") + "}]"
		}
	}
}

// An environment without a domain makes none of the parts, and one can be given later, and taken
// away again. The pool stays the same one.
func TestALoginNameComesAndGoes(t *testing.T) {
	t.Parallel()
	fake := newFakeDomains(domainEnvAccount)
	generate, run := domainProject(t, fake)
	step := func(name, zone, vars, summary, rp string, want ...string) {
		t.Helper()
		generate(zone, vars)
		out, err := run("apply", "-auto-approve")
		calls, problems := fake.seen()
		if err != nil || len(problems) > 0 {
			t.Fatalf("%s: %v\n%s\n%q\n%q", name, err, out, calls, problems)
		}
		for i := range calls {
			calls[i], _, _ = strings.Cut(calls[i], " by DNS")
		}
		if !slices.Equal(calls, want) || !strings.Contains(out, summary) {
			t.Errorf("%s: the changes are\n%s\nwant\n%s\nand %s:\n%s", name, strings.Join(calls, "\n"), strings.Join(want, "\n"), summary, out)
		}
		if got := fmt.Sprint(fake.relyingParty()); got != rp {
			t.Errorf("%s: passkeys belong to %v, want %s", name, got, rp)
		}
		if len(fake.pools.pools) != 1 || fake.pools.pools["ap-southeast-2_pool1"] == nil || len(fake.sessions) != 0 {
			t.Errorf("%s: the pools are %v, and the sessions %v", name, fake.pools.pools, fake.sessions)
		}
		if out, err := run("plan", "-detailed-exitcode"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", name, err, out)
		}
	}
	step("no domain", noZone, noZoneVars, "0 changed, 0 destroyed", "<nil>")
	step("a domain", ownZone, ownVars, "5 added, 1 changed, 0 destroyed", "login.example.com",
		"RequestCertificate login.example.com", "CREATE "+aProof+"login.example.com CNAME", "CreateUserPoolDomain login.example.com", "CREATE login.example.com A")
	step("another name", `{ type: route53, domain: example.com, names: { login: signin.example.com } }`, strings.ReplaceAll(ownVars, "login.example.com", "signin.example.com"),
		"5 added, 1 changed, 5 destroyed", "signin.example.com",
		"DELETE login.example.com A", "DeleteUserPoolDomain login.example.com", "DELETE "+aProof+"login.example.com CNAME", "RequestCertificate signin.example.com",
		"CREATE "+aProof+"signin.example.com CNAME", "CreateUserPoolDomain signin.example.com", "CREATE signin.example.com A", "DeleteCertificate login.example.com")
	step("no domain again", noZone, noZoneVars, "0 added, 1 changed, 5 destroyed", "<nil>",
		"DELETE signin.example.com A", "DeleteUserPoolDomain signin.example.com", "DELETE "+aProof+"signin.example.com CNAME", "DeleteCertificate signin.example.com")
	if len(fake.records)+len(fake.certificates) != 0 {
		t.Errorf("left: %v, %v", fake.records, fake.certificates)
	}
	// What the deploy roles have to be allowed, beside what a pool needs without a name.
	want := []string{"acm:DeleteCertificate", "acm:DescribeCertificate", "acm:ListTagsForCertificate", "acm:RequestCertificate",
		"route53:ChangeResourceRecordSets", "route53:GetChange", "route53:GetHostedZone", "route53:ListResourceRecordSets"}
	if got := slices.Sorted(maps.Keys(fake.asked)); !slices.Equal(got, want) {
		t.Errorf("the provider asked for %q,\nwant %q", got, want)
	}
}

// A record that somebody else made stays theirs, even with the right name. The pipeline looks
// before a deployment, and this is what is behind it.
func TestARecordThatIsThereIsNotTakenOver(t *testing.T) {
	t.Parallel()
	fake := newFakeDomains(domainEnvAccount)
	theirs := fakeEntry{Name: "login.example.com.", Type: "A", TTL: 60, Values: []string{"192.0.2.1"}}
	fake.records["login.example.com A"] = theirs
	generate, run := domainProject(t, fake)
	generate(ownZone, ownVars)
	out, err := run("apply", "-auto-approve")
	if err == nil || !strings.Contains(out, "already exists") {
		t.Errorf("want it refused: %v\n%s", err, out)
	}
	if got := fake.entries()["login.example.com A"]; got.AliasTarget != nil || !slices.Equal(got.Values, theirs.Values) {
		t.Errorf("the record is now %+v", got)
	}
}

// Both halves of DD-55 together, with nothing written by hand between them: rdk apply writes the
// deployment's JSON of the golden project, plan.sh makes the variables file from that, and Terraform
// plans with it. Only aws and dig are stand-ins, and the servers. dev has no domain, test has zones
// of its own, one with an ID and one that bootstrap.sh found, and prod reaches both by role.
func TestThePipelinePlansTheGoldenDomainNames(t *testing.T) {
	// plan.sh holds the provider to the lock file, which doesn't cover OpenTofu's registry.
	tf, err := exec.LookPath("terraform")
	if err != nil {
		t.Skip("terraform is not installed; CI installs it")
	}
	t.Parallel()
	const found, here = "Z0FOUND", "Z0123456789ABCDEFGHIJ"
	const far, farther = "arn:aws:iam::111122223333:role/dns-", "arn:aws:iam::444455556666:role/dns-"
	type zone struct {
		Type    string            `json:"type"`
		ZoneID  string            `json:"zone_id"`
		Role    string            `json:"role"`
		Names   map[string]string `json:"names"`
		Leaving []string          `json:"leaving"`
	}
	no := zone{Type: "none", Names: map[string]string{}, Leaving: []string{}}
	none := func(z zone) zone { z.Names, z.Leaving = map[string]string{}, []string{}; return z }
	login := func(z zone, asked, name string) zone {
		z = none(z)
		z.Names[asked] = name
		return z
	}
	and := func(z zone, asked, name string) zone { z.Names[asked] = name; return z }
	for env, c := range map[string]struct {
		account string
		ids     string // what bootstrap.sh found
		zones   map[string]zone
		records []string // each address
		roles   []string // the roles of the sessions, in order
	}{
		"dev": {"123456789012", "none", map[string]zone{"main": no, "internal": no, "spare": no}, nil, nil},
		"test": {"123456789012", "internal=" + here + ",main=" + found, map[string]zone{"main": and(login(zone{Type: "route53", ZoneID: found}, "login", "login.test.example.com"), "notes", "notes.test.example.com"),
			"internal": login(zone{Type: "route53", ZoneID: here}, "staff-login", "staff-login.test.example.net"), "spare": no}, []string{"login.test.example.com", "notes.test.example.com", "staff-login.test.example.net"}, nil},
		"prod": {"210987654321", "none", map[string]zone{"main": and(login(zone{Type: "by-role", ZoneID: "Z0FAR", Role: far + "read"}, "login", "login.example.com"), "notes", "example.com"),
			"internal": login(zone{Type: "by-role", ZoneID: "Z9876543210ZYXWVUTSRQ", Role: farther + "read"}, "staff-login", "signin.example.net"), "spare": none(zone{Type: "route53"})},
			[]string{"example.com", "login.example.com", "signin.example.net"}, []string{far + "read", farther + "read"}},
	} {
		t.Run(env, func(t *testing.T) {
			t.Parallel()
			fake := newFakeDomains(domainEnvAccount)
			fake.envAccount = c.account
			server := httptest.NewServer(fake)
			t.Cleanup(server.Close)
			work, bin, tmp := t.TempDir(), t.TempDir(), t.TempDir()
			copyDir(t, filepath.Join("testdata", "golden", "domain-names", "rdk"), filepath.Join(work, "rdk"))
			applyNew(t, work)
			var doc struct {
				Environments map[string]struct {
					Parameters map[string]string `json:"stack_parameters"`
				}
			}
			raw, err := os.ReadFile(filepath.Join(work, apply.ManagedDir, "deployments/github.com/acme-org/domain-names.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			stack := func(params map[string]string) string {
				var list []jsonMap
				for k, v := range params {
					list = append(list, jsonMap{"ParameterKey": k, "ParameterValue": v})
				}
				b, _ := json.Marshal(jsonMap{"Stacks": []any{jsonMap{"StackStatus": "CREATE_COMPLETE", "Parameters": list}}})
				return string(b)
			}
			params := doc.Environments[env].Parameters
			params["DnsZoneIds"] = c.ids
			writeFiles(t, bin, map[string]string{
				"roles.json": stack(params), "far.json": stack(map[string]string{"ZoneId": "Z0FAR"}),
				"aws": `#!/bin/sh
case "$*" in
  *assume-role*) echo '{"AccessKeyId": "x", "SecretAccessKey": "x", "SessionToken": "x"}' ;;
  *"--stack-name rdk-dns-dns-read "*) cat "$(dirname "$0")/far.json" ;;
  *describe-stacks*) cat "$(dirname "$0")/roles.json" ;;
  *list-resource-record-sets*) echo '{"ResourceRecordSets": []}' ;;
  *list-objects-v2*) echo '{}' ;;
  *) echo "not known here: $*" >&2; exit 1 ;;
esac
`,
				"dig": "#!/bin/sh\nexit 9\n",
			})
			for _, name := range []string{"aws", "dig"} {
				if err := os.Chmod(filepath.Join(bin, name), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(tf, filepath.Join(bin, "terraform")); err != nil {
				t.Fatal(err)
			}
			cmd := terraformCommand("bash", work, filepath.Join(work, apply.ManagedDir, "pipeline", "plan.sh"), env)
			cmd.Env = append(cmd.Env, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "RUNNER_TEMP="+tmp, "TF_PLUGIN_CACHE_DIR="+providerMirror(t, tf),
				"GITHUB_SERVER_URL=https://github.com", "GITHUB_REPOSITORY=acme-org/domain-names", "GITHUB_REPOSITORY_ID=1508062318", "GITHUB_REPOSITORY_OWNER_ID=41766555", "GITHUB_ACTIONS=true",
				"AWS_ENDPOINT_URL="+server.URL, "AWS_ACCESS_KEY_ID=none", "AWS_SECRET_ACCESS_KEY=none")
			out, err := terraformOutput(cmd)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			var vars struct {
				Deployment struct {
					Zones map[string]jsonMap `json:"dns_zones"`
				}
			}
			raw, err = os.ReadFile(filepath.Join(tmp, "rdk-deployment-"+env+".tfvars.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &vars); err != nil {
				t.Fatal(err)
			}
			var want map[string]jsonMap
			b, _ := json.Marshal(c.zones)
			_ = json.Unmarshal(b, &want)
			if !reflect.DeepEqual(vars.Deployment.Zones, want) {
				t.Errorf("the variables have\n%v\nwant\n%v", vars.Deployment.Zones, want)
			}
			// Terraform drops an attribute that its type lacks, and says nothing. So the keys are compared.
			variables, err := os.ReadFile(filepath.Join(work, apply.ManagedDir, "terraform", "variables.tf.json"))
			if err != nil {
				t.Fatal(err)
			}
			_, typ, _ := strings.Cut(string(variables), "dns_zones=map(object({")
			typ, _, _ = strings.Cut(typ, "})")
			var keys []string
			for _, field := range strings.Split(typ, ",") {
				key, _, _ := strings.Cut(field, "=")
				keys = append(keys, key)
			}
			slices.Sort(keys)
			for name, z := range vars.Deployment.Zones {
				if got := slices.Sorted(maps.Keys(z)); !slices.Equal(got, keys) {
					t.Errorf("%s: the scripts give %q, and Terraform takes %q", name, got, keys)
				}
			}
			var addresses []string
			for _, m := range regexp.MustCompile(`(?m)^ +\+ name +=? *"([^"]+)"\n(?: +\+ .*\n)*? +\+ type +=? *"A"`).FindAllStringSubmatch(out, -1) {
				addresses = append(addresses, m[1])
			}
			slices.Sort(addresses)
			if !slices.Equal(addresses, c.records) {
				t.Errorf("the plan makes the addresses %q, want %q:\n%s", addresses, c.records, out)
			}
			// Two pools and a CDN each have one of the names, and only the CDN's leads there over IPv6 too.
			for made, share := range map[string]int{"aws_acm_certificate.login[0]": 2, "aws_acm_certificate_validation.login[0]": 2, "aws_cognito_user_pool_domain.own[0]": 2,
				"aws_acm_certificate.this[0]": 1, "aws_acm_certificate_validation.this[0]": 1, `aws_route53_record.site_ipv6["notes"]`: 1} {
				if got := strings.Count(out, made+" will be created"); got != len(c.records)*share/3 {
					t.Errorf("%s is made %d times, want %d", made, got, len(c.records)*share/3)
				}
			}
			// The site has the name right above the login name in prod, so nobody has to make an address there.
			if warns := strings.Contains(out, "whether example.com has an A record"); warns {
				t.Errorf("it warns of an address that the plan makes:\n%s", out)
			}
			if env == "test" && !strings.Contains(out, "whether test.example.com has an A record") {
				t.Errorf("it does not say that nobody makes an address for test.example.com:\n%s", out)
			}
			calls, problems := fake.seen()
			if len(calls)+len(problems) != 0 {
				t.Errorf("the plan makes the changes %q, and the problems %q", calls, problems)
			}
			var roles []string
			for _, s := range fake.sessions {
				roles = append(roles, s.Get("RoleArn"))
				if s.Get("Policy") == "" {
					t.Error("a session has no policy")
				}
			}
			slices.Sort(roles)
			if got := slices.Compact(roles); !slices.Equal(got, c.roles) {
				t.Errorf("the sessions are with %q, want %q", got, c.roles)
			}
		})
	}
}
