package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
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
	"testing/fstest"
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
	alarms   fakeAlarms
	on       []string  // the ARNs on the Free plan; none if there is no plan
	ended    time.Time // when the last plan ended, which CloudFront learns fakeLag later
	made     int
	refuse   map[string]int  // how many more times an action is refused; less than none is always
	used     map[string]bool // each action, which the deploy roles need as well
	calls    []string        // each change
	problems []string        // requests it does not know, and what AWS or the role would refuse
}

// fakeLag is how long CloudFront goes on saying that a CDN is on a plan that has ended. In AWS that
// was between 10 and 13 seconds, on 30 December 2026.
const fakeLag = 4 * time.Second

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

// refuseNext sets how many more times an action is refused. Requests are answered in goroutines of
// their own, so a test may not write to the fake without its lock.
func (f *fakeCDNs) refuseNext(action string, times int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refuse[action] = times
}

// refused reports whether this call of an action is one to refuse.
func (f *fakeCDNs) refused(action string) bool {
	if f.refuse[action] == 0 {
		return false
	}
	f.refuse[action]--
	f.calls = append(f.calls, "refused "+action)
	return true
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
	if action := cloudWatchAction(r); action != "" {
		f.note("cloudwatch:"+action, "")
		if !f.alarms.answer(w, action, raw) {
			f.wrong("not known here: %s", action)
		}
		return
	}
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
	case r.URL.Query().Has("policy"): // of the bucket
		f.bucketPolicy(w, r.Method, body)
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

// bucketPolicy is what opens the bucket to the CDN, and so the site to everyone.
func (f *fakeCDNs) bucketPolicy(w http.ResponseWriter, method, body string) {
	switch method {
	case http.MethodPut:
		f.note("s3:PutBucketPolicy", "")
		f.parts["policy"] = body
	case http.MethodDelete:
		f.note("s3:DeleteBucketPolicy", "")
		delete(f.parts, "policy")
		w.WriteHeader(http.StatusNoContent)
	default:
		if f.parts["policy"] == "" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`<Error><Code>NoSuchBucketPolicy</Code><Message>x</Message></Error>`))
			return
		}
		_, _ = w.Write([]byte(f.parts["policy"]))
	}
}

func (f *fakeCDNs) firewall(action string, in jsonMap) (jsonMap, string) {
	id, _ := in["Id"].(string)
	arn, _ := in["ResourceARN"].(string)
	f.note("wafv2:"+action, "")
	acl, there := f.walls[id]
	if f.refused(action) {
		return nil, "AccessDeniedException"
	}
	switch action {
	case "CreateWebACL":
		if in["Scope"] != "CLOUDFRONT" {
			f.wrong("the firewall is not CloudFront's: %v", in)
		}
		for _, w := range f.walls {
			if w["Name"] == in["Name"] {
				return nil, "WAFDuplicateItemException"
			}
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
			if strings.HasPrefix(part, "distribution") && strings.Contains(text, arn) {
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

// A Free plan starts at once, and ends at once, but CloudFront learns of the end later.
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
	if f.refused(action) {
		w.Header().Set("X-Amzn-Errortype", "ServiceQuotaExceededException")
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`{"message": "no more Free plans"}`))
		return true
	}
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
		f.on, f.ended = nil, time.Now()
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
	operation := map[string]string{"function publish POST": "PublishFunction", "function describe GET": "DescribeFunction", "origin-access-control  GET": "GetOriginAccessControl", "distribution  GET": "GetDistribution"}[typ+" "+rest+" "+r.Method]
	if f.refused(operation) {
		refuse(http.StatusForbidden, "AccessDenied")
		return
	}
	if r.Method == http.MethodDelete && r.Header.Get("If-Match") != "t" {
		f.wrong("%s %s is deleted without its version", typ, id)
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
		if wall(config) != wall(part) && (f.on != nil || time.Since(f.ended) < fakeLag) {
			f.wrong("the firewall changes while the CDN is on a plan, or was a moment ago")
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
		if f.parts["function "+name] != "" {
			refuse(http.StatusConflict, "FunctionAlreadyExists")
			return
		}
		f.parts["function "+name] = body
		remember(fakeCDNARN + "function/" + name)
		answer(http.StatusCreated, function(name))
	case "function publish POST":
		f.note("cloudfront:PublishFunction", id)
		f.parts["live "+id] = part
		answer(http.StatusOK, function(id))
	case "function describe GET":
		f.note("cloudfront:DescribeFunction", id)
		if r.URL.Query().Get("Stage") == "LIVE" && f.parts["live "+id] == "" {
			refuse(http.StatusNotFound, "NoSuchFunctionExists")
			return
		}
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
		delete(f.parts, "live "+id)
		answer(http.StatusNoContent, "")
	case "origin-access-control  POST":
		config := between(body, "OriginAccessControlConfig")
		f.note("cloudfront:CreateOriginAccessControl", between(config, "Name"))
		for there, other := range f.parts {
			if strings.HasPrefix(there, "origin-access-control ") && between(other, "Name") == between(config, "Name") {
				refuse(http.StatusConflict, "OriginAccessControlAlreadyExists")
				return
			}
		}
		f.made++
		id = fmt.Sprintf("A%d", f.made)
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

// cdnProject is a project with a CDN, and the policy that opens its bucket, in place of the bucket's
// whole module. That the two modules are no cycle is TestACDNAndItsBucketAreNoCycle's to show.
type cdnProject struct {
	fake         *fakeCDNs
	url, tf, dir string
}

// quickCDN is the CDN's module with a shorter wait after a Free plan. The module's own is as long as
// AWS needs, and Terraform runs it even if a test has a mock of AWS.
func quickCDN(t *testing.T, seconds string) fstest.MapFS {
	t.Helper()
	module := fstest.MapFS{}
	files, err := fs.ReadDir(cdn.New().ModuleFS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := fs.ReadFile(cdn.New().ModuleFS(), f.Name())
		if err != nil {
			t.Fatal(err)
		}
		module[f.Name()] = &fstest.MapFile{Data: b, Mode: 0o644}
	}
	const wait = `"sleep 60"`
	main := string(module["main.tf"].Data)
	if strings.Count(main, wait) != 1 {
		t.Fatalf("the module has not one %s", wait)
	}
	module["main.tf"].Data = []byte(strings.Replace(main, wait, `"sleep `+seconds+`"`, 1))
	return module
}

func newCDNProject(t *testing.T) *cdnProject {
	t.Helper()
	fake := &fakeCDNs{parts: map[string]string{}, walls: map[string]jsonMap{}, alarms: fakeAlarms{}, tags: map[string]map[string]string{}, used: map[string]bool{}, refuse: map[string]int{}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	p := &cdnProject{fake: fake, url: server.URL, tf: terraformBinary(t), dir: t.TempDir()}
	if err := os.CopyFS(filepath.Join(p.dir, "cdn"), quickCDN(t, "5")); err != nil {
		t.Fatal(err)
	}
	// Terraform waits for half a minute for each change that CloudFront puts into effect.
	writeFiles(t, p.dir, map[string]string{"cdn/quick_override.tf.json": `{"resource": {"aws_cloudfront_distribution": {"this": {"wait_for_deployment": false}}}}`})
	p.write(t, "")
	initTerraform(t, p.tf, p.dir)
	return p
}

// write makes the root module, with inputs beside those that the CDN always has.
func (p *cdnProject) write(t *testing.T, inputs string) {
	t.Helper()
	if !strings.Contains(inputs, "unknown_paths") {
		inputs += `, "unknown_paths": "not-found"`
	}
	writeFiles(t, p.dir, map[string]string{"main.tf.json": `{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1}},
"resource":{"aws_s3_bucket_policy":{"open":{"bucket":"demo-dev-files","policy":"{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":{\"Service\":\"cloudfront.amazonaws.com\"},\"Action\":\"s3:GetObject\",\"Resource\":\"arn:aws:s3:::demo-dev-files/*\",\"Condition\":{\"StringEquals\":{\"AWS:SourceArn\":\"${module.site.arn}\"}}}]}"}}},
"module":{"site":{"source": "./cdn", "function_name": "demo-dev-site", "access_name": "demo-dev-site", "firewall_name": "demo-dev-site", "errors_alarm_name": "demo-dev-site-errors", "alarm_topic": "arn:aws:sns:ap-southeast-2:123456789012:on-call", "helper_function": "demo-dev-rdk-cdn-numbers", "description": "The web app", "bucket_domain_name": "demo-dev-files.s3.ap-southeast-2.amazonaws.com"` + inputs + `}}}`})
}

// apply is a deployment, and the changes that AWS got.
func (p *cdnProject) apply(t *testing.T, more ...string) (calls []string, out string, err error) {
	t.Helper()
	out, err = terraformAt(p.url, p.tf, p.dir, append([]string{"apply", "-input=false", "-no-color", "-auto-approve"}, more...)...)
	calls, problems := p.fake.seen()
	if len(problems) > 0 {
		t.Fatalf("%v\n%s\n%q\nwrong: %s", err, out, calls, strings.Join(problems, "\n"))
	}
	return calls, out, err
}

func (p *cdnProject) noChangeLeft(t *testing.T) {
	t.Helper()
	if out, err := terraformAt(p.url, p.tf, p.dir, "plan", "-input=false", "-no-color", "-detailed-exitcode"); err != nil {
		t.Errorf("there is still something to change: %v\n%s", err, out)
	}
}

const byUse = `, "plan": "pay-as-you-go"`

// A CDN that changes its plan, and back, and goes. What only the real provider and the order of its
// changes can show: AWS does not let go of a firewall or a CDN that is on a plan, and the apply role
// may not change an origin access control or a plan. And the bucket is opened last, and closed first.
func TestACDNThroughItsChanges(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("the provider waits for CloudFront")
	}
	p := newCDNProject(t)
	for _, s := range []struct {
		name, inputs string
		gone         bool
		order        []string // of the changes that AWS got
		never        []string // the start of a change that it did not get
		summary      string
	}{
		{"on the Free plan", "", false, []string{"CreateDistribution", "CreateSubscription", "PutBucketPolicy"}, []string{"UpdateDistribution"}, "8 added, 0 changed, 0 destroyed"},
		{"a new rate, and the start page", `, "requests_per_address": 50, "unknown_paths": "start-page"`, false, []string{"UpdateFunction", "PublishFunction"}, []string{"Cancel", "Create", "Delete", "UpdateDistribution", "Put"}, "0 added, 2 changed, 0 destroyed"},
		{"charged by use", byUse, false, []string{"CancelSubscription", "UpdateDistribution without", "DeleteWebACL"}, []string{"Create", "DeleteDistribution", "DeleteBucket", "Put"}, "0 added, 2 changed, 3 destroyed"},
		{"back on the Free plan", "", false, []string{"CreateWebACL", "UpdateDistribution with a", "CreateSubscription"}, []string{"Cancel", "Delete", "Put"}, "3 added, 1 changed, 0 destroyed"},
		{"a later alarm", `, "alarm": {"errors": 50, "send": false}`, false, []string{"PutMetricAlarm"}, []string{"Cancel", "Create", "Delete", "Update", "PutBucket"}, "0 added, 1 changed, 0 destroyed"},
		{"the alarm as it was", "", false, []string{"PutMetricAlarm"}, []string{"Cancel", "Create", "Delete", "Update", "PutBucket"}, "0 added, 1 changed, 0 destroyed"},
		{"no protection", `, "deletion_protection": false`, false, []string{"TagResource"}, []string{"Cancel", "Create", "Delete", "Update", "Put"}, "0 added, 1 changed, 0 destroyed"},
		{"gone", `, "deletion_protection": false`, true, []string{"DeleteBucketPolicy", "CancelSubscription", "DeleteDistribution", "DeleteWebACL"}, []string{"Create"}, "8 destroyed"},
	} {
		p.write(t, s.inputs)
		var more []string
		if s.gone {
			more = []string{"-destroy"}
			// This is what the provider does first, and would wait for.
			p.fake.mu.Lock()
			p.fake.parts["distribution E1"] = strings.Replace(p.fake.parts["distribution E1"], "<Enabled>true</Enabled>", "<Enabled>false</Enabled>", 1)
			p.fake.mu.Unlock()
		}
		calls, out, err := p.apply(t, more...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", s.name, err, out)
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
		if !s.gone {
			p.noChangeLeft(t)
		}
		t.Logf("%s: %q", s.name, calls)
	}
	if len(p.fake.parts)+len(p.fake.walls)+len(p.fake.on)+len(p.fake.alarms) != 0 {
		t.Errorf("left behind: %v, %v, %v, %v", p.fake.parts, p.fake.walls, p.fake.on, p.fake.alarms)
	}
	t.Logf("the actions that it takes: %v", slices.Sorted(maps.Keys(p.fake.used)))
}

// Terraform makes a part again if a call right after the one that made it failed. AWS refuses two
// functions, firewalls or origin access controls of one name, and the next deployment must work.
func TestACDNRecoversFromAPartThatFailed(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"PublishFunction", "DescribeFunction", "GetWebACL", "GetOriginAccessControl"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			p := newCDNProject(t)
			p.fake.refuseNext(action, 1)
			calls, out, err := p.apply(t)
			if err == nil || !slices.Contains(calls, "refused "+action) || slices.Contains(calls, "PutBucketPolicy") {
				t.Fatalf("want a failure, and a closed bucket: %v, %q\n%s", err, calls, out)
			}
			if calls, out, err = p.apply(t); err != nil || !slices.Contains(calls, "PutBucketPolicy") {
				t.Fatalf("the next deployment: %v, %q\n%s", err, calls, out)
			}
			p.noChangeLeft(t)
			if len(p.fake.walls) != 1 || len(p.fake.parts) != 5 {
				t.Errorf("there is one of each, and not %v, %v", p.fake.walls, p.fake.parts)
			}
		})
	}
}

// OpenTofu says "it must", and Terraform does not.
var taintedRE = regexp.MustCompile(`is tainted, so (it )?must be replaced`)

// A CDN whose creation failed halfway is the one part that needs a person. The pipeline does not let
// a deployment delete it (check-deletions.sh), so someone does that in the console. Nobody has its
// address yet, as the bucket is still closed.
func TestACDNThatFailedIsDeletedByAPerson(t *testing.T) {
	t.Parallel()
	p := newCDNProject(t)
	p.fake.refuseNext("GetDistribution", 1)
	if calls, out, err := p.apply(t); err == nil || !slices.Contains(calls, "refused GetDistribution") || p.fake.parts["policy"] != "" {
		t.Fatalf("want a failure, and a closed bucket: %v, %q\n%s", err, calls, out)
	}
	if out, err := terraformAt(p.url, p.tf, p.dir, "plan", "-input=false", "-no-color"); err != nil || !taintedRE.MatchString(out) {
		t.Fatalf("want a plan that would replace it: %v\n%s", err, out)
	}
	p.fake.mu.Lock()
	delete(p.fake.parts, "distribution E1")
	p.fake.mu.Unlock()
	if calls, out, err := p.apply(t); err != nil || !inOrder(calls, "CreateDistribution", "CreateSubscription", "PutBucketPolicy") {
		t.Fatalf("the next deployment: %v, %q\n%s", err, calls, out)
	}
	p.noChangeLeft(t)
}

// An account has three Free plans. Without one the CDN would be charged by use, so nobody may
// reach the files until someone has chosen that.
func TestACDNWithoutItsFreePlanStaysClosed(t *testing.T) {
	t.Parallel()
	p := newCDNProject(t)
	p.fake.refuseNext("CreateSubscription", -1)
	for _, when := range []string{"at first", "again"} {
		calls, out, err := p.apply(t)
		if err == nil || p.fake.parts["distribution E1"] == "" || p.fake.parts["policy"] != "" {
			t.Fatalf("%s: want a CDN, and a closed bucket: %v, %q\n%s", when, err, calls, out)
		}
	}
	p.write(t, byUse)
	if calls, out, err := p.apply(t); err != nil || !inOrder(calls, "UpdateDistribution without", "PutBucketPolicy") {
		t.Fatalf("charged by use: %v, %q\n%s", err, calls, out)
	}
	p.noChangeLeft(t)
	// One that is open stays open, whatever becomes of the plan.
	p.write(t, "")
	calls, out, err := p.apply(t)
	if err == nil || p.fake.parts["policy"] == "" || slices.Contains(calls, "PutBucketPolicy") {
		t.Fatalf("a move to the Free plan that is refused: %v, %q\n%s", err, calls, out)
	}
	p.fake.refuseNext("CreateSubscription", 0)
	if calls, out, err := p.apply(t); err != nil || len(p.fake.on) != 2 {
		t.Fatalf("a Free plan is free again: %v, %q\n%s", err, calls, out)
	}
	p.noChangeLeft(t)
}

func fromBase64(s string) []byte {
	b, _ := base64.StdEncoding.DecodeString(s)
	return b
}
