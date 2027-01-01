package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/liveupdates"
)

// fakeAppSync keeps an API of AppSync Events with its namespaces and data sources, roles with
// their policies, and alarms in memory. It refuses what would be left hanging: a data source that a
// namespace still asks, and a namespace that would ask one which is not there.
type fakeAppSync struct {
	mu       sync.Mutex
	made     int
	apis     map[string]jsonMap
	parts    map[string]jsonMap // channelNamespaces/<name> and datasources/<name>
	roles    map[string]url.Values
	policies map[string]string // by role and name
	alarms   fakeAlarms
	calls    []string // each change
	other    []string // requests it does not know
}

const fakeAPIsARN = "arn:aws:appsync:ap-southeast-2:123456789012:apis/"

func (f *fakeAppSync) seen() (calls, other []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls, f.calls = f.calls, nil
	return calls, slices.Clone(f.other)
}

func (f *fakeAppSync) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	if action := cloudWatchAction(r); action != "" {
		if !strings.HasPrefix(action, "Describe") && !strings.HasPrefix(action, "List") {
			f.calls = append(f.calls, action+" "+fmt.Sprint(fromCBOR(body)))
		}
		if !f.alarms.answer(w, action, body) {
			f.other = append(f.other, action)
		}
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v2/apis") || strings.HasPrefix(r.URL.Path, "/v1/") {
		status, out := f.appsync(r, body)
		w.Header().Set("Content-Type", "application/json")
		if status >= 400 {
			w.Header().Set("X-Amzn-Errortype", map[int]string{404: "NotFoundException", 400: "BadRequestException"}[status])
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	f.iam(w, r, body)
}

func (f *fakeAppSync) appsync(r *http.Request, body []byte) (int, jsonMap) {
	path := strings.Split(strings.Trim(r.URL.Path, "/"), "/")[1:] // without the version
	var in jsonMap
	_ = json.Unmarshal(body, &in)
	if r.Method != http.MethodGet {
		f.calls = append(f.calls, r.Method+" "+strings.Join(path, "/")+" "+string(body))
	}
	wrong := func(why string) (int, jsonMap) { return http.StatusBadRequest, jsonMap{"message": why} }
	gone := func() (int, jsonMap) { return http.StatusNotFound, jsonMap{"message": "it is not there"} }
	switch {
	case path[0] == "tags":
		// The path ends with the ARN, which has slashes of its own.
		for _, thing := range slices.Concat(slices.Collect(maps.Values(f.apis)), slices.Collect(maps.Values(f.parts))) {
			if arn := strings.Join(path[1:], "/"); arn == thing["apiArn"] || arn == thing["channelNamespaceArn"] {
				return http.StatusOK, jsonMap{"tags": thing["tags"]}
			}
		}
		return http.StatusOK, jsonMap{"tags": jsonMap{}}
	case path[0] != "apis":
	case len(path) == 1 && r.Method == http.MethodPost:
		f.made++
		id := fmt.Sprintf("api%d", f.made)
		in["apiId"], in["apiArn"], in["created"] = id, fakeAPIsARN+id, 1767000000
		in["dns"] = jsonMap{"HTTP": id + ".http.example.com", "REALTIME": id + ".realtime.example.com"}
		f.apis[id] = in
		return http.StatusOK, jsonMap{"api": in}
	case len(path) >= 2:
		api, there := f.apis[path[1]]
		if !there {
			return gone()
		}
		if len(path) == 2 {
			switch r.Method {
			case http.MethodDelete:
				if len(f.parts) > 0 {
					return wrong("something is still in it")
				}
				delete(f.apis, path[1])
				return http.StatusOK, jsonMap{}
			case http.MethodPost:
				maps.Copy(api, in)
			}
			return http.StatusOK, jsonMap{"api": api}
		}
		field := map[string]string{"channelNamespaces": "channelNamespace", "datasources": "dataSource"}[path[2]]
		if field == "" {
			break
		}
		name, _ := in["name"].(string)
		if len(path) == 4 {
			name = path[3]
		}
		key := path[2] + "/" + name
		part, there := f.parts[key]
		if len(path) == 4 && !there {
			return gone()
		}
		switch r.Method {
		case http.MethodDelete:
			for _, p := range f.parts {
				if path[2] == "datasources" && strings.Contains(fmt.Sprint(p["handlerConfigs"]), "dataSourceName:"+name+" ") {
					return wrong("a namespace still asks it")
				}
			}
			delete(f.parts, key)
			return http.StatusOK, jsonMap{}
		case http.MethodPost:
			if !there {
				part = jsonMap{"apiId": path[1], "name": name, "channelNamespaceArn": fakeAPIsARN + path[1] + "/channelNamespace/" + name, "dataSourceArn": fakeAPIsARN + path[1] + "/datasources/" + name}
			}
			maps.Copy(part, in)
			if text := fmt.Sprint(part["handlerConfigs"]); path[2] == "channelNamespaces" {
				_, source, _ := strings.Cut(text, "dataSourceName:")
				source, _, _ = strings.Cut(source, " ")
				if f.parts["datasources/"+source] == nil {
					return wrong("the namespace asks a data source that is not there")
				}
			}
			if role, _ := part["serviceRoleArn"].(string); path[2] == "datasources" && f.policies[role[strings.LastIndexByte(role, '/')+1:]+"/call-demo-dev-live"] == "" {
				return wrong("the role may not call the function yet")
			}
			f.parts[key] = part
		}
		return http.StatusOK, jsonMap{field: part}
	}
	f.other = append(f.other, r.Method+" "+r.URL.Path)
	return gone()
}

func (f *fakeAppSync) iam(w http.ResponseWriter, r *http.Request, body []byte) {
	form, _ := url.ParseQuery(string(body))
	w.Header().Set("Content-Type", "text/xml")
	role, action, result := form.Get("RoleName"), form.Get("Action"), ""
	key := role + "/" + form.Get("PolicyName")
	missing := func() {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`<ErrorResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><Error><Type>Sender</Type><Code>NoSuchEntity</Code><Message>x</Message></Error></ErrorResponse>`))
	}
	switch action {
	case "GetCallerIdentity":
		_, _ = w.Write([]byte(`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult>
<Arn>arn:aws:iam::123456789012:user/x</Arn><UserId>x</UserId><Account>123456789012</Account>
</GetCallerIdentityResult></GetCallerIdentityResponse>`))
		return
	case "GetUser": // the provider's first way to find the account, which a role is refused
		w.WriteHeader(http.StatusForbidden)
		return
	case "CreateRole", "GetRole":
		if action == "CreateRole" {
			f.roles[role] = form
		}
		has, there := f.roles[role]
		if !there {
			missing()
			return
		}
		result = fmt.Sprintf(`<%[1]sResult><Role><RoleName>%[2]s</RoleName><Path>%[3]s</Path><Arn>arn:aws:iam::123456789012:role%[3]s%[2]s</Arn><RoleId>AROA</RoleId><CreateDate>2026-12-30T00:00:00Z</CreateDate><MaxSessionDuration>3600</MaxSessionDuration>`+
			`<AssumeRolePolicyDocument>%[4]s</AssumeRolePolicyDocument><PermissionsBoundary><PermissionsBoundaryArn>%[5]s</PermissionsBoundaryArn><PermissionsBoundaryType>Policy</PermissionsBoundaryType></PermissionsBoundary></Role></%[1]sResult>`,
			action, role, has.Get("Path"), url.QueryEscape(has.Get("AssumeRolePolicyDocument")), has.Get("PermissionsBoundary"))
	case "DeleteRole":
		delete(f.roles, role)
	case "ListRolePolicies", "ListAttachedRolePolicies", "ListInstanceProfilesForRole":
		field := map[string]string{"ListRolePolicies": "PolicyNames", "ListAttachedRolePolicies": "AttachedPolicies", "ListInstanceProfilesForRole": "InstanceProfiles"}[action]
		result = fmt.Sprintf(`<%[1]sResult><IsTruncated>false</IsTruncated><%[2]s></%[2]s></%[1]sResult>`, action, field)
	case "PutRolePolicy":
		f.policies[key] = form.Get("PolicyDocument")
	case "DeleteRolePolicy":
		delete(f.policies, key)
	case "GetRolePolicy":
		document, there := f.policies[key]
		if !there {
			missing()
			return
		}
		result = fmt.Sprintf(`<GetRolePolicyResult><RoleName>%s</RoleName><PolicyName>%s</PolicyName><PolicyDocument>%s</PolicyDocument></GetRolePolicyResult>`, role, form.Get("PolicyName"), url.QueryEscape(document))
	default:
		f.other = append(f.other, r.Method+" "+r.URL.Path+" "+action)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !strings.HasPrefix(action, "Get") && !strings.HasPrefix(action, "List") {
		f.calls = append(f.calls, action+" "+key)
	}
	_, _ = fmt.Fprintf(w, `<%[1]sResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">%[2]s</%[1]sResponse>`, action, result)
}

// Live updates that are made, get another function, and go again. What only the real provider and
// an order of changes can show: a namespace is never there without its check, another function is
// a change in place, nothing is left to change after an apply, and all of it can be deleted.
func TestLiveUpdatesThroughTheirChanges(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	fake := &fakeAppSync{apis: map[string]jsonMap{}, parts: map[string]jsonMap{}, roles: map[string]url.Values{}, policies: map[string]string{}, alarms: fakeAlarms{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "live-updates"), liveupdates.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	for i, s := range []struct {
		name, function, action string
		want                   []string // in the changes that AWS got, in this order
		summary                string
	}{
		{"new", "may-listen", "apply", []string{"CreateRole demo-dev-live/", "PutRolePolicy demo-dev-live/call-demo-dev-live", "POST apis/api1/datasources ", "POST apis/api1/channelNamespaces "}, "6 added, 0 changed, 0 destroyed"},
		// The role may call live before AppSync is told to, and the bare function for as long as it is not.
		{"the function gets versions", "may-listen:live", "apply", []string{"PutRolePolicy demo-dev-live/", "POST apis/api1/datasources/demo_dev_live "}, "0 added, 2 changed, 0 destroyed"},
		{"another function", "gate:live", "apply", []string{"PutRolePolicy demo-dev-live/", "POST apis/api1/datasources/demo_dev_live "}, "0 added, 2 changed, 0 destroyed"},
		{"gone", "gate:live", "destroy", []string{"DELETE apis/api1/channelNamespaces/demo-dev-live", "DELETE apis/api1/datasources/demo_dev_live", "DeleteRolePolicy", "DeleteRole "}, "6 destroyed"},
	} {
		writeFiles(t, dir, map[string]string{"main.tf.json": fmt.Sprintf(`{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1}},
"module":{"live":{"source": "./live-updates", "name": "demo-dev-live", "role_name": "demo-dev-live", "role_path": "/rdk/demo/dev/", "role_boundary_name": "boundary", "errors_alarm_name": "demo-dev-live-errors", "alarm_topic": "arn:aws:sns:ap-southeast-2:123456789012:on-call", "description": "Changes",
"pool_id": "ap-southeast-2_pool", "issuer": "https://issuer.example.com/pool", "scope": "demo/api", "function_arn": "arn:aws:lambda:ap-southeast-2:123456789012:function:demo-dev-%s"}}}`, s.function)})
		if i == 0 {
			initTerraform(t, tf, dir)
		}
		out, err := terraformAt(server.URL, tf, dir, s.action, "-input=false", "-no-color", "-auto-approve")
		calls, other := fake.seen()
		if err != nil || len(other) > 0 {
			t.Fatalf("%s: %v\n%s\n%v\nnot known here: %v", s.name, err, out, strings.Join(calls, "\n"), other)
		}
		rest := strings.Join(calls, "\n")
		for _, want := range s.want {
			_, after, ok := strings.Cut(rest, want)
			if !ok {
				t.Errorf("%s: want %s, in this order, in\n%s", s.name, want, strings.Join(calls, "\n"))
				break
			}
			rest = after
		}
		if !strings.Contains(out, s.summary) {
			t.Errorf("%s: want %s:\n%s", s.name, s.summary, out)
		}
		if s.action == "destroy" {
			continue
		}
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color", "-detailed-exitcode"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
		if text := fmt.Sprint(fake.parts["channelNamespaces/demo-dev-live"]); !strings.Contains(text, "behavior:DIRECT") || !strings.Contains(text, "dataSourceName:demo_dev_live") || !strings.Contains(text, "invokeType:REQUEST_RESPONSE") {
			t.Errorf("%s: the namespace is %s", s.name, text)
		}
	}
	if len(fake.apis)+len(fake.parts)+len(fake.roles)+len(fake.policies)+len(fake.alarms) != 0 {
		t.Errorf("there are still %v, %v, %v, %v and %v", fake.apis, fake.parts, fake.roles, fake.policies, fake.alarms)
	}
}
