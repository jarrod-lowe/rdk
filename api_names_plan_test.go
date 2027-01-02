package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/dnszone"
	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
)

// fakeNames is API Gateway with names for its APIs, beside the certificates and the zone. It refuses
// what AWS's documentation says that AWS does where the order of the changes matters.
type fakeNames struct {
	*fakeDomains
	apis     *fakeAPIs
	names    map[string]jsonMap            // by the full name
	mappings map[string]map[string]jsonMap // by the full name and the ID
}

func newFakeNames() *fakeNames {
	f := &fakeNames{fakeDomains: newFakeDomains(domainEnvAccount), names: map[string]jsonMap{}, mappings: map[string]map[string]jsonMap{},
		apis: &fakeAPIs{parts: map[string]map[string]jsonMap{"apis": {}, "integrations": {}, "authorizers": {}, "routes": {}, "stages": {}}}}
	f.region = "ap-southeast-2"
	f.usedBy = func(arn string) bool {
		for _, n := range f.names {
			if n["certificateArn"] == arn {
				return true
			}
		}
		return false
	}
	return f
}

func (f *fakeNames) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rest, isName := strings.CutPrefix(r.URL.Path, "/v2/domainnames")
	if r.Method == http.MethodPost && strings.HasSuffix(strings.TrimSuffix(r.URL.Path, "/"), "/rrset") {
		f.checkIPv6(r)
	}
	switch {
	case isName:
		f.name(w, r, strings.Split(strings.Trim(rest, "/"), "/"))
	case strings.HasPrefix(r.URL.Path, "/v2/"):
		f.apis.ServeHTTP(w, r)
	default:
		f.fakeDomains.ServeHTTP(w, r)
	}
}

// checkIPv6 finds a record for IPv6 that is made while the name does not answer there.
func (f *fakeNames) checkIPv6(r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var change struct {
		Changes []struct {
			Action            string
			ResourceRecordSet fakeEntry
		} `xml:"ChangeBatch>Changes>Change"`
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := xml.Unmarshal(raw, &change); err != nil {
		f.problems = append(f.problems, err.Error())
	}
	for _, c := range change.Changes {
		name := strings.TrimSuffix(c.ResourceRecordSet.Name, ".")
		if c.Action != "DELETE" && c.ResourceRecordSet.Type == "AAAA" && (f.names[name] == nil || f.names[name]["ip"] != "dualstack") {
			f.problems = append(f.problems, name+" has a record for IPv6 before it answers there")
		}
	}
}

// name answers for /v2/domainnames, and what is below it.
func (f *fakeNames) name(w http.ResponseWriter, r *http.Request, path []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	refuse := func(status int, kind, message string) {
		w.Header().Set("X-Amzn-ErrorType", kind)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(jsonMap{"message": message})
	}
	var in jsonMap
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &in)
	name := path[0]
	switch {
	case name == "" && r.Method == http.MethodPost:
		name = text(in["domainName"])
		all, _ := in["domainNameConfigurations"].([]any)
		if len(all) != 1 || f.names[name] != nil {
			refuse(http.StatusBadRequest, "BadRequestException", "The domain name you provided already exists.")
			return
		}
		one, _ := all[0].(jsonMap)
		arn := text(one["certificateArn"])
		f.calls = append(f.calls, strings.TrimSuffix(fmt.Sprintf("name %s %s %s %s", name, one["endpointType"], one["securityPolicy"], text(one["ipAddressType"])), " "))
		if !f.proved(arn) || f.certificates[arn] != name {
			f.problems = append(f.problems, "a name before its certificate is proved")
		}
		if tags, _ := in["tags"].(jsonMap); tags["rdk:project"] != "demo" || tags["rdk:environment"] != "dev" || tags["Purpose"] == nil {
			f.problems = append(f.problems, fmt.Sprintf("the name has the tags %v", tags))
		}
		maps.Copy(one, jsonMap{"apiGatewayDomainName": "d-" + strings.ReplaceAll(name, ".", "-") + ".execute-api.ap-southeast-2.amazonaws.com", "hostedZoneId": "Z2RPCDW04V8134", "domainNameStatus": "AVAILABLE"})
		if one["ipAddressType"] == nil {
			one["ipAddressType"] = "ipv4"
		}
		f.names[name] = jsonMap{"certificateArn": arn, "ip": one["ipAddressType"], "answer": jsonMap{"domainName": name, "apiMappingSelectionExpression": "$request.basepath", "domainNameConfigurations": all, "tags": in["tags"]}}
		f.mappings[name] = map[string]jsonMap{}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(f.names[name]["answer"])
	case f.names[name] == nil:
		refuse(http.StatusNotFound, "NotFoundException", "Invalid domain name identifier specified")
	case len(path) == 1 && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(f.names[name]["answer"])
	case len(path) == 1 && r.Method == http.MethodPatch:
		all, _ := in["domainNameConfigurations"].([]any)
		if len(all) != 1 {
			refuse(http.StatusBadRequest, "BadRequestException", "Invalid domain name configuration")
			return
		}
		one, _ := all[0].(jsonMap)
		f.calls = append(f.calls, fmt.Sprintf("%s becomes %s", name, one["ipAddressType"]))
		if one["certificateArn"] != f.names[name]["certificateArn"] {
			f.problems = append(f.problems, "the name gets another certificate")
		}
		f.names[name]["ip"] = one["ipAddressType"]
		maps.Copy(f.names[name]["answer"].(jsonMap)["domainNameConfigurations"].([]any)[0].(jsonMap), one)
		_ = json.NewEncoder(w).Encode(f.names[name]["answer"])
	case len(path) == 1 && r.Method == http.MethodDelete:
		f.calls = append(f.calls, "no name "+name)
		for _, typ := range []string{" A", " AAAA"} {
			if _, there := f.records[name+typ]; there {
				f.problems = append(f.problems, name+" goes while the zone leads there, so someone else could take it")
			}
		}
		delete(f.names, name)
		w.WriteHeader(http.StatusNoContent)
	case len(path) == 2 && r.Method == http.MethodPost:
		f.calls = append(f.calls, fmt.Sprintf("%s leads to the stage %s", name, in["stage"]))
		f.apis.mu.Lock()
		if f.apis.parts["apis"][text(in["apiId"])] == nil || f.apis.parts["stages"][text(in["stage"])] == nil || text(in["apiMappingKey"]) != "" {
			f.problems = append(f.problems, fmt.Sprintf("the name leads to %v", in))
		}
		f.apis.mu.Unlock()
		f.made++
		in["apiMappingId"] = fmt.Sprintf("m%d", f.made)
		f.mappings[name][text(in["apiMappingId"])] = in
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(in)
	case len(path) == 3 && f.mappings[name][path[2]] == nil:
		refuse(http.StatusNotFound, "NotFoundException", "Invalid API mapping identifier specified")
	case len(path) == 3 && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(f.mappings[name][path[2]])
	case len(path) == 3 && r.Method == http.MethodDelete:
		f.calls = append(f.calls, name+" leads nowhere")
		delete(f.mappings[name], path[2])
		w.WriteHeader(http.StatusNoContent)
	default:
		f.problems = append(f.problems, "not known here: "+r.Method+" "+r.URL.String())
		refuse(http.StatusBadRequest, "BadRequestException", "not known here")
	}
}

// apiWithName is the http-api module without the permissions, the log and the alarm, which have no
// part in what a name does, and with what makes the name.
func apiWithName(t *testing.T) map[string]string {
	t.Helper()
	files := routesAndStage(t)
	whole, err := fs.ReadFile(httpapi.New().ModuleFS(), "main.tf")
	if err != nil {
		t.Fatal(err)
	}
	_, name, found := strings.Cut(string(whole), "# A name of our own")
	name, _, ends := strings.Cut(name, "# AWS counts every answer")
	if !found || !ends {
		t.Fatal("the module's name is not where it was")
	}
	files["main.tf"] += "\n#" + name
	outputs, err := fs.ReadFile(httpapi.New().ModuleFS(), "outputs.tf")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`(?ms)^output "(\w+)" \{.*?^\}\n`).FindAllStringSubmatch(string(outputs), -1) {
		if m[1] != "dashboard" {
			files["outputs.tf"] += m[0]
		}
	}
	return files
}

// A live API gets a name for IPv4 alone, then the same over IPv6 too, then another, and then none. Its own address and all that answers there
// stay as they are throughout, and each new name is there before the old one goes.
func TestANameForAnAPIComesAndGoes(t *testing.T) {
	t.Parallel()
	fake := newFakeNames()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	tf, dir := terraformBinary(t), t.TempDir()
	api := apiWithName(t)
	zone := map[string]string{}
	for _, name := range []string{"main.tf", "variables.tf", "outputs.tf"} {
		b, err := fs.ReadFile(dnszone.New().ModuleFS(), name)
		if err != nil {
			t.Fatal(err)
		}
		zone[name] = string(b)
	}
	// The first name is made as rdk did before, for IPv4 alone, and is live when the rest comes.
	const both = "    ip_address_type = \"dualstack\"\n"
	old := maps.Clone(api)
	if old["main.tf"] = strings.Replace(api["main.tf"], both, "", 1); old["main.tf"] == api["main.tf"] {
		t.Fatal("the module does not say that a name answers over IPv6")
	}

	// root is as rdk writes it: see testdata/golden/api-names.
	root := func(name string, ipv6 ...string) string {
		var doc jsonMap
		text := apiRoot(t, jsonMap{"functions": jsonMap{"a": "arn:aws:lambda:ap-southeast-2:123456789012:function:a"}, "document_function": "a", "description": "Everyone",
			"routes":      jsonMap{"GET /a": jsonMap{"function": "a", "authorization": "AWS_IAM"}},
			"domain_name": `${module.main.names["api"]}`, "domain_proved": `${module.main.proved["api"]}`})
		if err := json.Unmarshal([]byte(text), &doc); err != nil {
			t.Fatal(err)
		}
		providers := doc["provider"].(jsonMap)["aws"].([]any)
		providers[0].(jsonMap)["default_tags"] = jsonMap{"tags": jsonMap{"rdk:project": "demo", "rdk:environment": "dev"}}
		is := jsonMap{"type": "none", "zone_id": "", "names": jsonMap{}}
		if name != "" {
			is = jsonMap{"type": "route53", "zone_id": domainZoneID, "names": jsonMap{"api": name}}
		}
		doc["module"].(jsonMap)["main"] = jsonMap{"source": "./zone", "zone": is, "asked": []string{"api"}, "proofs": jsonMap{"api": "${module.api.domain_proof}"}, "addresses": jsonMap{"api": "${module.api.domain_address}"}, "ipv6_names": append([]string{}, ipv6...)}
		doc["output"] = jsonMap{"url": jsonMap{"value": "${module.api.url}"}, "aws_url": jsonMap{"value": "${module.api.aws_url}"}}
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	run := func(args ...string) (string, error) {
		return terraformAt(server.URL, tf, dir, append(args, "-input=false", "-no-color")...)
	}
	for i, s := range []struct {
		name, domain, summary string
		want                  []string
	}{
		{"no domain", "", "0 changed, 0 destroyed", nil},
		{"a name for IPv4 alone", "api.example.com", "6 added, 0 changed, 0 destroyed", []string{
			"RequestCertificate api.example.com", "CREATE _0123456789abcdef0123456789abcdef.api.example.com CNAME", "name api.example.com REGIONAL TLS_1_2",
			"CREATE api.example.com A", "api.example.com leads to the stage $default"}},
		{"the same name, over IPv6 too", "api.example.com", "1 added, 1 changed, 0 destroyed", []string{"api.example.com becomes dualstack", "CREATE api.example.com AAAA"}},
		{"another name", "notes.example.com", "7 added, 0 changed, 7 destroyed", []string{
			"DELETE api.example.com A", "DELETE api.example.com AAAA", "DELETE _0123456789abcdef0123456789abcdef.api.example.com CNAME", "RequestCertificate notes.example.com", "CREATE _0123456789abcdef0123456789abcdef.notes.example.com CNAME",
			"name notes.example.com REGIONAL TLS_1_2 dualstack", "CREATE notes.example.com A", "CREATE notes.example.com AAAA", "api.example.com leads nowhere", "notes.example.com leads to the stage $default",
			"no name api.example.com", "DeleteCertificate api.example.com"}},
		{"no name any more", "", "0 added, 0 changed, 7 destroyed", []string{
			"DELETE notes.example.com A", "DELETE notes.example.com AAAA", "notes.example.com leads nowhere", "no name notes.example.com", "DELETE _0123456789abcdef0123456789abcdef.notes.example.com CNAME", "DeleteCertificate notes.example.com"}},
	} {
		module, ipv6 := api, []string{"api"}
		if i < 2 {
			module, ipv6 = old, nil
		}
		writeFiles(t, filepath.Join(dir, "api"), module)
		writeFiles(t, filepath.Join(dir, "zone"), zone)
		writeFiles(t, dir, map[string]string{"main.tf.json": root(s.domain, ipv6...)})
		if i == 0 {
			initTerraform(t, tf, dir)
		}
		out, err := run("apply", "-auto-approve")
		calls, problems := fake.seen()
		changes, other := fake.apis.seen()
		if err != nil || len(problems)+len(other) > 0 {
			t.Fatalf("%s: %v\n%s\n%q\n%q\n%q", s.name, err, out, calls, problems, other)
		}
		for i := range calls {
			calls[i], _, _ = strings.Cut(calls[i], " by DNS")
		}
		t.Logf("%s:\n%s", s.name, strings.Join(calls, "\n"))
		if !slices.Equal(slices.Sorted(slices.Values(calls)), slices.Sorted(slices.Values(s.want))) || !strings.Contains(out, s.summary) {
			t.Errorf("%s: want the changes\n%s\nand %s:\n%s", s.name, strings.Join(s.want, "\n"), s.summary, out)
		}
		if i > 0 && len(changes) > 0 {
			t.Errorf("%s: the API itself changes: %q", s.name, changes)
		}
		// The order that matters. The rest is Terraform's to choose, and the fake says what is wrong.
		before := func(first, then string) {
			if a, b := slices.Index(calls, first), slices.Index(calls, then); a >= 0 && b >= 0 && a > b {
				t.Errorf("%s: %q comes after %q", s.name, first, then)
			}
		}
		before("api.example.com becomes dualstack", "CREATE api.example.com AAAA")
		before("name notes.example.com REGIONAL TLS_1_2 dualstack", "no name api.example.com")
		before("api.example.com leads nowhere", "no name api.example.com")
		var got struct {
			URL  struct{ Value string } `json:"url"`
			AWS  struct{ Value string } `json:"aws_url"`
			More map[string]any         `json:"-"`
		}
		out, err = terraformAt(server.URL, tf, dir, "output", "-json")
		if err == nil {
			err = json.Unmarshal([]byte(out), &got)
		}
		want := got.AWS.Value
		if s.domain != "" {
			want = "https://" + s.domain
		}
		if u, parsed := url.Parse(got.AWS.Value); err != nil || parsed != nil || strings.Contains(u.Host, "example") || got.URL.Value != want {
			t.Errorf("%s: %v: the addresses are %+v, want %q", s.name, err, got, want)
		}
		if out, err := run("plan", "-detailed-exitcode"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
	}
	if len(fake.records)+len(fake.certificates)+len(fake.names) != 0 || len(fake.apis.parts["apis"]) != 1 {
		t.Errorf("left: %v, %v, %v", fake.records, fake.certificates, fake.names)
	}
}
