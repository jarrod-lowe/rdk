package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jarrod-lowe/rdk/internal/kind/cdn"
)

// fakeCDNs keeps a CDN and its parts in memory. It refuses what AWS's documentation says that AWS
// does where the order of the changes matters, and what the apply role may not do.
type fakeCDNs struct {
	mu       sync.Mutex
	parts    map[string]string  // what is there, as AWS got it: by its type and its id or name
	walls    map[string]jsonMap // the firewalls, by id
	tags     map[string]map[string]string
	on       []string // the ARNs on the Free plan; none if there is no plan
	made     int
	used     map[string]bool // each action, which the deploy roles need as well
	calls    []string        // each change
	problems []string        // requests it does not know, and what AWS or the role would refuse
}

const (
	fakeCDNARN  = "arn:aws:cloudfront::123456789012:"
	fakeWallARN = "arn:aws:wafv2:us-east-1:123456789012:global/webacl/"
	fakePlanARN = "arn:aws:pricingplanmanager::123456789012:subscription:sub_1"
)

func (f *fakeCDNs) seen() (calls, problems []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls, f.calls = f.calls, nil
	return calls, slices.Clone(f.problems)
}

func (f *fakeCDNs) note(action, said string) {
	f.used[action] = true
	if _, verb, _ := strings.Cut(action, ":"); !strings.HasPrefix(verb, "Get") && !strings.HasPrefix(verb, "List") && !strings.HasPrefix(verb, "Describe") {
		f.calls = append(f.calls, strings.TrimSpace(verb+" "+said))
	}
}

func (f *fakeCDNs) wrong(format string, args ...any) {
	f.problems = append(f.problems, fmt.Sprintf(format, args...))
}

func (f *fakeCDNs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/CancelSubscription") {
		// Whatever Terraform does not hold back until the plan has ended now comes first.
		time.Sleep(3 * time.Second)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	body := string(raw)
	switch target := r.Header.Get("X-Amz-Target"); {
	case strings.HasPrefix(target, "AWSWAF_"):
		_, action, _ := strings.Cut(target, ".")
		var in jsonMap
		_ = json.Unmarshal(raw, &in)
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		out, code := f.firewall(action, in)
		if code != "" {
			w.WriteHeader(http.StatusBadRequest)
			out = jsonMap{"__type": code, "Message": code}
		}
		_ = json.NewEncoder(w).Encode(out)
	case strings.HasPrefix(r.URL.Path, "/2020-05-31/"):
		f.cloudFront(w, r, strings.TrimPrefix(r.URL.Path, "/2020-05-31/"), body)
	case strings.Contains(body, "Action=GetCallerIdentity"):
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write([]byte(`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult>
<Arn>arn:aws:iam::123456789012:user/x</Arn><UserId>x</UserId><Account>123456789012</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`))
	case strings.Contains(body, "Action=GetUser"): // the provider's first way to find the account, which a role is refused
		w.WriteHeader(http.StatusForbidden)
	default:
		if !f.pricingPlan(w, r, raw) {
			f.wrong("not known here: %s %s %v %q", r.Method, r.URL, r.Header, body)
			w.WriteHeader(http.StatusBadRequest)
		}
	}
}

func (f *fakeCDNs) firewall(action string, in jsonMap) (jsonMap, string) {
	id, _ := in["Id"].(string)
	arn, _ := in["ResourceARN"].(string)
	f.note("wafv2:"+action, "")
	acl, there := f.walls[id]
	switch action {
	case "CreateWebACL":
		if in["Scope"] != "CLOUDFRONT" {
			f.wrong("the firewall is not CloudFront's: %v", in)
		}
		f.made++
		id = fmt.Sprintf("wall-%d", f.made)
		arn = fakeWallARN + in["Name"].(string) + "/" + id
		f.tags[arn] = tagsIn(in["Tags"])
		in["Id"], in["ARN"], in["LabelNamespace"], in["Capacity"] = id, arn, "x", 2
		f.walls[id] = in
		return jsonMap{"Summary": jsonMap{"Id": id, "ARN": arn, "Name": in["Name"], "LockToken": "t"}}, ""
	case "ListTagsForResource":
		var list []jsonMap
		for k, v := range f.tags[arn] {
			list = append(list, jsonMap{"Key": k, "Value": v})
		}
		return jsonMap{"TagInfoForResource": jsonMap{"ResourceARN": arn, "TagList": list}}, ""
	}
	if !there {
		return nil, "WAFNonexistentItemException"
	}
	arn = acl["ARN"].(string)
	switch action {
	case "GetWebACL":
		return jsonMap{"WebACL": acl, "LockToken": "t"}, ""
	case "UpdateWebACL":
		maps.Copy(acl, in)
		return jsonMap{"NextLockToken": "t"}, ""
	case "DeleteWebACL":
		for part, text := range f.parts {
			if strings.Contains(text, arn) {
				f.wrong("the firewall is deleted while %s has it", part)
			}
		}
		delete(f.walls, id)
		return jsonMap{}, ""
	}
	f.wrong("not known here: %s", action)
	return nil, "WAFInvalidOperationException"
}

func tagsIn(v any) map[string]string {
	out := map[string]string{}
	list, _ := v.([]any)
	for _, t := range list {
		m := t.(jsonMap)
		out[m["Key"].(string)] = m["Value"].(string)
	}
	return out
}

// A Free plan starts at once, and ends at once.
func (f *fakeCDNs) pricingPlan(w http.ResponseWriter, r *http.Request, raw []byte) bool {
	action := strings.TrimPrefix(r.URL.Path, "/v1/")
	if !slices.Contains([]string{"CreateSubscription", "GetSubscription", "CancelSubscription"}, action) {
		return false
	}
	var in jsonMap
	_ = json.Unmarshal(raw, &in)
	f.note("pricingplanmanager:"+action, "")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("ETag", "t")
	switch action {
	case "CreateSubscription":
		if in["planTier"] != "FREE" || in["planFamily"] != "CloudFront" || in["approvalMode"] != nil {
			f.wrong("the plan is not the Free one: %s", raw)
		}
		list, _ := in["resourceArns"].([]any)
		for _, arn := range list {
			f.on = append(f.on, arn.(string))
		}
		if len(f.on) != 2 {
			f.wrong("on the plan are %v", f.on)
		}
	case "CancelSubscription":
		f.on = nil
	}
	if action == "GetSubscription" && f.on == nil {
		w.Header().Set("X-Amzn-Errortype", "ResourceNotFoundException")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message": "x"}`))
		return true
	}
	_ = json.NewEncoder(w).Encode(jsonMap{"arn": fakePlanARN, "planFamily": "CloudFront", "planTier": "FREE", "resourceArns": f.on, "status": "ACTIVE", "usageLevel": "DEFAULT",
		"createdAt": "2026-12-30T00:00:00Z", "updatedAt": "2026-12-30T00:00:00Z"})
	return true
}

var (
	xmlTag  = regexp.MustCompile(`<Tag><Key>([^<]*)</Key><Value>([^<]*)</Value></Tag>`)
	xmlKey  = regexp.MustCompile(`<Key>([^<]*)</Key>`)
	xmlWall = regexp.MustCompile(`<WebACLId>([^<]*)</WebACLId>`)
)

// between is the text inside an element, or "".
func between(text, element string) string {
	at := regexp.MustCompile(`(?s)<` + element + `(?: [^>]*)?>(.*)</` + element + `>`).FindStringSubmatch(text)
	if at == nil {
		return ""
	}
	return at[1]
}

func (f *fakeCDNs) cloudFront(w http.ResponseWriter, r *http.Request, path, body string) {
	w.Header().Set("Content-Type", "text/xml")
	w.Header().Set("ETag", "t")
	answer := func(status int, text string) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(text))
	}
	refuse := func(status int, code string) {
		answer(status, `<ErrorResponse xmlns="http://cloudfront.amazonaws.com/doc/2020-05-31/"><Error><Type>Sender</Type><Code>`+code+`</Code><Message>x</Message></Error></ErrorResponse>`)
	}
	remember := func(arn string) {
		f.tags[arn] = map[string]string{}
		for _, m := range xmlTag.FindAllStringSubmatch(body, -1) {
			f.tags[arn][m[1]] = m[2]
		}
	}
	segments := strings.Split(strings.Trim(path, "/"), "/")
	typ, id, rest := segments[0], "", ""
	if len(segments) > 1 {
		id = segments[1]
	}
	if len(segments) > 2 {
		rest = segments[2]
	}
	part, there := f.parts[typ+" "+id]
	if typ != "tagging" && id != "" && !there {
		refuse(http.StatusNotFound, map[string]string{"distribution": "NoSuchDistribution", "function": "NoSuchFunctionExists", "origin-access-control": "NoSuchOriginAccessControl"}[typ])
		return
	}
	inUse := func(what string) {
		if d := f.parts["distribution E1"]; what != "" && strings.Contains(d, what) {
			f.wrong("%s is deleted while the CDN has it", what)
		}
	}
	distribution := func(config string) string {
		if !strings.Contains(config, "<OriginGroups>") { // which AWS always answers with
			config += "<OriginGroups><Quantity>0</Quantity></OriginGroups>"
		}
		return `<Distribution xmlns="http://cloudfront.amazonaws.com/doc/2020-05-31/"><Id>E1</Id><ARN>` + fakeCDNARN + `distribution/E1</ARN><Status>Deployed</Status><LastModifiedTime>2026-12-30T00:00:00Z</LastModifiedTime>` +
			`<InProgressInvalidationBatches>0</InProgressInvalidationBatches><DomainName>d1.cloudfront.net</DomainName><DistributionConfig>` + config + `</DistributionConfig></Distribution>`
	}
	function := func(name string) string {
		return `<FunctionSummary xmlns="http://cloudfront.amazonaws.com/doc/2020-05-31/"><Name>` + name + `</Name><Status>DEPLOYED</Status>` + `<FunctionConfig>` + between(f.parts["function "+name], "FunctionConfig") + `</FunctionConfig>` +
			`<FunctionMetadata><FunctionARN>` + fakeCDNARN + `function/` + name + `</FunctionARN><Stage>LIVE</Stage><LastModifiedTime>2026-12-30T00:00:00Z</LastModifiedTime></FunctionMetadata></FunctionSummary>`
	}
	access := func(id, config string) string {
		return `<OriginAccessControl xmlns="http://cloudfront.amazonaws.com/doc/2020-05-31/"><Id>` + id + `</Id><OriginAccessControlConfig>` + config + `</OriginAccessControlConfig></OriginAccessControl>`
	}
	wall := func(config string) string {
		if m := xmlWall.FindStringSubmatch(config); m != nil {
			return m[1]
		}
		return ""
	}
	switch typ + " " + rest + " " + r.Method {
	case "distribution  POST":
		config := between(body, "DistributionConfig")
		f.note("cloudfront:CreateDistribution", "")
		f.parts["distribution E1"] = config
		remember(fakeCDNARN + "distribution/E1")
		answer(http.StatusCreated, distribution(config))
	case "distribution  GET":
		f.note("cloudfront:GetDistribution", "")
		answer(http.StatusOK, distribution(part))
	case "distribution config PUT":
		config := between(body, "DistributionConfig")
		said := "with a firewall"
		if wall(config) == "" {
			said = "without a firewall"
		}
		f.note("cloudfront:UpdateDistribution", said)
		if f.on != nil && wall(config) != wall(part) {
			f.wrong("the firewall changes while the CDN is on a plan")
		}
		f.parts["distribution E1"] = config
		answer(http.StatusOK, distribution(config))
	case "distribution  DELETE":
		f.note("cloudfront:DeleteDistribution", "")
		if f.on != nil {
			f.wrong("the CDN is deleted while it is on a plan")
		}
		if f.tags[fakeCDNARN+"distribution/E1"]["rdk:deletable"] != "true" {
			f.wrong("the CDN is deleted without the tag for it")
		}
		delete(f.parts, "distribution E1")
		answer(http.StatusNoContent, "")
	case "function  POST":
		name := between(body, "Name")
		f.note("cloudfront:CreateFunction", name)
		f.parts["function "+name] = body
		remember(fakeCDNARN + "function/" + name)
		answer(http.StatusCreated, function(name))
	case "function publish POST":
		f.note("cloudfront:PublishFunction", id)
		answer(http.StatusOK, function(id))
	case "function describe GET":
		f.note("cloudfront:DescribeFunction", id)
		answer(http.StatusOK, function(id))
	case "function  GET":
		f.note("cloudfront:GetFunction", id)
		w.Header().Set("Content-Type", "application/octet-stream")
		answer(http.StatusOK, string(fromBase64(between(part, "FunctionCode"))))
	case "function  PUT":
		f.note("cloudfront:UpdateFunction", id)
		f.parts["function "+id] = body
		answer(http.StatusOK, function(id))
	case "function  DELETE":
		f.note("cloudfront:DeleteFunction", id)
		inUse("function/" + id + "<")
		delete(f.parts, "function "+id)
		answer(http.StatusNoContent, "")
	case "origin-access-control  POST":
		f.made++
		id = fmt.Sprintf("A%d", f.made)
		config := between(body, "OriginAccessControlConfig")
		f.note("cloudfront:CreateOriginAccessControl", between(config, "Name"))
		f.parts["origin-access-control "+id] = config
		answer(http.StatusCreated, access(id, config))
	case "origin-access-control  GET":
		f.note("cloudfront:GetOriginAccessControl", "")
		answer(http.StatusOK, access(id, part))
	case "origin-access-control  DELETE":
		f.note("cloudfront:DeleteOriginAccessControl", between(part, "Name"))
		inUse(">" + id + "<")
		delete(f.parts, "origin-access-control "+id)
		answer(http.StatusNoContent, "")
	case "tagging  GET":
		f.note("cloudfront:ListTagsForResource", "")
		text := ""
		for k, v := range f.tags[r.URL.Query().Get("Resource")] {
			text += "<Tag><Key>" + k + "</Key><Value>" + v + "</Value></Tag>"
		}
		answer(http.StatusOK, `<Tags xmlns="http://cloudfront.amazonaws.com/doc/2020-05-31/"><Items>`+text+`</Items></Tags>`)
	case "tagging  POST":
		arn, operation := r.URL.Query().Get("Resource"), r.URL.Query().Get("Operation")
		f.note("cloudfront:"+operation+"Resource", "")
		for _, m := range xmlTag.FindAllStringSubmatch(body, -1) {
			f.tags[arn][m[1]] = m[2]
		}
		if operation == "Untag" {
			for _, m := range xmlKey.FindAllStringSubmatch(body, -1) {
				delete(f.tags[arn], m[1])
			}
		}
		answer(http.StatusNoContent, "")
	default:
		f.wrong("not known here: %s %s %s", r.Method, r.URL, body)
		refuse(http.StatusBadRequest, "InvalidArgument")
	}
}

// inOrder reports whether the first call that starts with one of the texts comes before the next's,
// and so on.
func inOrder(calls []string, starts ...string) bool {
	last := -1
	for _, s := range starts {
		at := slices.IndexFunc(calls, func(c string) bool { return strings.HasPrefix(c, s) })
		if at <= last {
			return false
		}
		last = at
	}
	return true
}

// A CDN that changes its plan, and back, gets another name, and goes. What only the real provider
// and the order of its changes can show: AWS does not let go of a firewall or a CDN that is on a
// plan, and the apply role may not change an origin access control or a plan.
func TestACDNThroughItsChanges(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("the provider waits for CloudFront")
	}
	tf := terraformBinary(t)
	fake := &fakeCDNs{parts: map[string]string{}, walls: map[string]jsonMap{}, tags: map[string]map[string]string{}, used: map[string]bool{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "cdn"), cdn.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	const byUse, open = `, "plan": "pay-as-you-go"`, `, "deletion_protection": false`
	steps := []struct {
		name, site, inputs string
		order              []string // of the changes that AWS got
		never              []string // the start of a change that it did not get
		summary            string
	}{
		{"on the Free plan", "site", "", []string{"CreateDistribution", "CreateSubscription"}, []string{"UpdateDistribution"}, "5 added, 0 changed, 0 destroyed"},
		{"a new rate, and the start page", "site", `, "requests_per_address": 50, "unknown_paths": "start-page"`, []string{"UpdateFunction", "PublishFunction"}, []string{"Cancel", "Create", "Delete", "UpdateDistribution"}, "0 added, 2 changed, 0 destroyed"},
		{"charged by use", "site", byUse, []string{"CancelSubscription", "UpdateDistribution without", "DeleteWebACL"}, []string{"Create", "DeleteDistribution"}, "0 added, 2 changed, 2 destroyed"},
		{"back on the Free plan", "site", "", []string{"CreateWebACL", "UpdateDistribution with a", "CreateSubscription"}, []string{"Cancel", "Delete"}, "2 added, 1 changed, 0 destroyed"},
		{"other names", "web", "", []string{"CancelSubscription", "UpdateDistribution with a", "CreateSubscription"}, []string{"DeleteDistribution", "CreateDistribution", "UpdateFunction"}, "4 added, 1 changed, 4 destroyed"},
		{"no protection", "web", open, []string{"TagResource"}, []string{"Cancel", "Create", "Delete", "Update"}, "0 added, 1 changed, 0 destroyed"},
		{"gone", "", "", []string{"CancelSubscription", "DeleteDistribution", "DeleteWebACL"}, []string{"Create"}, "0 added, 0 changed, 5 destroyed"},
	}
	// Terraform waits for half a minute for each change that CloudFront puts into effect.
	writeFiles(t, dir, map[string]string{"cdn/quick_override.tf.json": `{"resource": {"aws_cloudfront_distribution": {"this": {"wait_for_deployment": false}}}}`})
	for i, s := range steps {
		module := ""
		if s.site != "" {
			name := "demo-dev-" + s.site
			paths := `, "unknown_paths": "not-found"`
			if strings.Contains(s.inputs, "unknown_paths") {
				paths = ""
			}
			module = fmt.Sprintf(`,
"module":{"site":{"source": "./cdn", "function_name": %q, "access_name": %q, "firewall_name": %q, "description": "The web app", "bucket_domain_name": "demo-dev-files.s3.ap-southeast-2.amazonaws.com"%s%s}}`, name, name, name, paths, s.inputs)
		} else {
			// This is what the provider does first, and would wait for.
			fake.mu.Lock()
			fake.parts["distribution E1"] = strings.Replace(fake.parts["distribution E1"], "<Enabled>true</Enabled>", "<Enabled>false</Enabled>", 1)
			fake.mu.Unlock()
		}
		writeFiles(t, dir, map[string]string{"main.tf.json": `{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1}}` + module + `}`})
		if i == 0 {
			initTerraform(t, tf, dir)
		}
		out, err := terraformAt(server.URL, tf, dir, "apply", "-input=false", "-no-color", "-auto-approve")
		calls, problems := fake.seen()
		if err != nil || len(problems) > 0 {
			t.Fatalf("%s: %v\n%s\n%s\nwrong: %s", s.name, err, out, strings.Join(calls, "\n"), strings.Join(problems, "\n"))
		}
		if !inOrder(calls, s.order...) {
			t.Errorf("%s: want %q in this order in %q", s.name, s.order, calls)
		}
		for _, c := range calls {
			if slices.ContainsFunc(s.never, func(n string) bool { return strings.HasPrefix(c, n) }) {
				t.Errorf("%s: %s is not wanted in %q", s.name, c, calls)
			}
		}
		if !strings.Contains(out, s.summary) {
			t.Errorf("%s: want %s:\n%s", s.name, s.summary, out)
		}
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color", "-detailed-exitcode"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
		t.Logf("%s: %q", s.name, calls)
	}
	if len(fake.parts)+len(fake.walls)+len(fake.on) != 0 {
		t.Errorf("left behind: %v, %v, %v", fake.parts, fake.walls, fake.on)
	}
	t.Logf("the actions that it takes: %v", slices.Sorted(maps.Keys(fake.used)))
}

func fromBase64(s string) []byte {
	b, _ := base64.StdEncoding.DecodeString(s)
	return b
}
