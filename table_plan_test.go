package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable"
)

type jsonMap = map[string]any

// fakeTables keeps tables in memory, and refuses what AWS's documentation says that
// DynamoDB does. A ceiling of -1 is not in its answers, as a live test showed of the real one.
type fakeTables struct {
	mu     sync.Mutex
	tables map[string]jsonMap
	ttl    map[string]string
	tags   map[string]jsonMap
	// days are those of the backups. A table without backups is not here.
	days  map[string]float64
	calls []string // each change
	other []string // requests it does not know
}

func (f *fakeTables) seen() (calls, other []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls, f.calls = f.calls, nil
	return calls, slices.Clone(f.other)
}

func (f *fakeTables) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	target := r.Header.Get("X-Amz-Target")
	if target == "" { // STS
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write([]byte(`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult>
<Arn>arn:aws:iam::123456789012:user/x</Arn><UserId>x</UserId><Account>123456789012</Account>
</GetCallerIdentityResult></GetCallerIdentityResponse>`))
		return
	}
	var in jsonMap
	body, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(body, &in); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	_, action, _ := strings.Cut(target, ".")
	out, code := f.call(action, in)
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	if code != "" {
		w.WriteHeader(http.StatusBadRequest)
		out = jsonMap{"__type": "com.amazonaws.dynamodb.v20120810#" + code, "message": out["message"]}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeTables) call(action string, in jsonMap) (jsonMap, string) {
	refuse := func(text string) (jsonMap, string) { return jsonMap{"message": text}, "ValidationException" }
	name, _ := in["TableName"].(string)
	if arn, ok := in["ResourceArn"].(string); ok {
		_, name, _ = strings.Cut(arn, "table/")
	}
	table, there := f.tables[name]
	if !there && action != "CreateTable" {
		return jsonMap{"message": "Requested resource not found"}, "ResourceNotFoundException"
	}
	if !strings.HasPrefix(action, "Describe") && !strings.HasPrefix(action, "List") {
		said := maps.Clone(in)
		for _, k := range []string{"TableName", "ResourceArn", "AttributeDefinitions", "KeySchema", "Tags"} {
			delete(said, k)
		}
		b, _ := json.Marshal(said)
		f.calls = append(f.calls, action+" "+string(b))
	}
	switch action {
	case "CreateTable":
		if sse, _ := in["SSESpecification"].(jsonMap); sse["Enabled"] == true {
			return refuse("a key was asked for")
		}
		table = jsonMap{"TableName": name, "TableStatus": "ACTIVE", "TableArn": "arn:aws:dynamodb:ap-southeast-2:123456789012:table/" + name, "TableId": "x", "ItemCount": 0,
			"WarmThroughput": jsonMap{"ReadUnitsPerSecond": 12000, "WriteUnitsPerSecond": 4000, "Status": "ACTIVE"},
			"KeySchema":      in["KeySchema"], "AttributeDefinitions": in["AttributeDefinitions"], "DeletionProtectionEnabled": in["DeletionProtectionEnabled"] == true}
		if text := f.pay(table, in); text != "" {
			return refuse(text)
		}
		tags := jsonMap{}
		list, _ := in["Tags"].([]any)
		for _, t := range list {
			tags[t.(jsonMap)["Key"].(string)] = t.(jsonMap)["Value"]
		}
		f.tables[name], f.tags[name] = table, tags
		return jsonMap{"TableDescription": table}, ""
	case "UpdateTable":
		protect, says := in["DeletionProtectionEnabled"]
		if len(in) == 1 {
			return refuse("At least one of ProvisionedThroughput, BillingMode, UpdateStreamEnabled, ... is required")
		}
		if says && len(in) > 2 {
			return refuse("One or more parameter values were invalid: DeletionProtection modification must be the only operation in the request")
		}
		if says {
			table["DeletionProtectionEnabled"] = protect
		}
		if stream, ok := in["StreamSpecification"].(jsonMap); ok {
			on := stream["StreamEnabled"] == true
			if _, is := table["LatestStreamArn"]; is == on {
				return refuse("the stream is so already")
			}
			delete(table, "StreamSpecification")
			delete(table, "LatestStreamArn")
			if on {
				table["StreamSpecification"], table["LatestStreamArn"], table["LatestStreamLabel"] = stream, table["TableArn"].(string)+"/stream/2027-01-01T00:00:00.000", "2027-01-01T00:00:00.000"
			}
		}
		if sse, ok := in["SSESpecification"].(jsonMap); ok {
			delete(table, "SSEDescription")
			if sse["Enabled"] == true {
				table["SSEDescription"] = jsonMap{"Status": "ENABLED", "SSEType": "KMS", "KMSMasterKeyArn": sse["KMSMasterKeyId"]}
			}
		}
		if in["BillingMode"] != nil || in["ProvisionedThroughput"] != nil || in["OnDemandThroughput"] != nil {
			if text := f.pay(table, in); text != "" {
				return refuse(text)
			}
		}
		return jsonMap{"TableDescription": table}, ""
	case "DeleteTable":
		if table["DeletionProtectionEnabled"] == true {
			return refuse("Resource cannot be deleted as it is currently protected against deletion. Disable deletion protection first.")
		}
		delete(f.tables, name)
		return jsonMap{"TableDescription": table}, ""
	case "UpdateTimeToLive":
		spec := in["TimeToLiveSpecification"].(jsonMap)
		attribute, _ := spec["AttributeName"].(string)
		if on := f.ttl[name]; spec["Enabled"] == true && on != "" {
			if on == attribute {
				return refuse("TimeToLive is already enabled")
			}
			return refuse("TimeToLive is active on a different AttributeName: current AttributeName is " + on)
		}
		if f.ttl[name] = attribute; spec["Enabled"] != true {
			f.ttl[name] = ""
		}
		return jsonMap{"TimeToLiveSpecification": spec}, ""
	case "UpdateContinuousBackups":
		spec := in["PointInTimeRecoverySpecification"].(jsonMap)
		days, says := spec["RecoveryPeriodInDays"].(float64)
		if says && (days < 1 || days > 35) {
			return refuse("RecoveryPeriodInDays must be between 1 and 35")
		}
		if !says {
			days = 35
		}
		if f.days[name] = days; spec["PointInTimeRecoveryEnabled"] != true {
			delete(f.days, name)
		}
		return f.backups(name), ""
	case "TagResource":
		for _, t := range in["Tags"].([]any) {
			f.tags[name][t.(jsonMap)["Key"].(string)] = t.(jsonMap)["Value"]
		}
		return jsonMap{}, ""
	case "DescribeTable":
		return jsonMap{"Table": table}, ""
	case "DescribeTimeToLive":
		if f.ttl[name] == "" {
			return jsonMap{"TimeToLiveDescription": jsonMap{"TimeToLiveStatus": "DISABLED"}}, ""
		}
		return jsonMap{"TimeToLiveDescription": jsonMap{"TimeToLiveStatus": "ENABLED", "AttributeName": f.ttl[name]}}, ""
	case "DescribeContinuousBackups":
		return f.backups(name), ""
	case "ListTagsOfResource":
		var tags []any
		for _, k := range slices.Sorted(maps.Keys(f.tags[name])) {
			tags = append(tags, jsonMap{"Key": k, "Value": f.tags[name][k]})
		}
		return jsonMap{"Tags": tags}, ""
	}
	f.other = append(f.other, action)
	return refuse("not known here")
}

func (f *fakeTables) backups(name string) jsonMap {
	recovery := jsonMap{"PointInTimeRecoveryStatus": "DISABLED"}
	if days, on := f.days[name]; on {
		recovery = jsonMap{"PointInTimeRecoveryStatus": "ENABLED", "RecoveryPeriodInDays": days}
	}
	return jsonMap{"ContinuousBackupsDescription": jsonMap{"ContinuousBackupsStatus": "ENABLED", "PointInTimeRecoveryDescription": recovery}}
}

// pay sets how a table is paid for, or says why not.
func (f *fakeTables) pay(table, in jsonMap) string {
	mode, _ := in["BillingMode"].(string)
	if mode == "" {
		mode = table["BillingModeSummary"].(jsonMap)["BillingMode"].(string)
	}
	levels, _ := in["ProvisionedThroughput"].(jsonMap)
	ceilings, _ := in["OnDemandThroughput"].(jsonMap)
	if mode == "PROVISIONED" {
		if ceilings != nil {
			return "OnDemandThroughput cannot be specified when BillingMode is PROVISIONED"
		}
		if levels == nil {
			return "ProvisionedThroughput must be specified when BillingMode is PROVISIONED"
		}
		delete(table, "OnDemandThroughput")
		table["ProvisionedThroughput"] = jsonMap{"ReadCapacityUnits": levels["ReadCapacityUnits"], "WriteCapacityUnits": levels["WriteCapacityUnits"]}
	} else {
		if levels != nil {
			return "Neither ReadCapacityUnits nor WriteCapacityUnits can be specified when BillingMode is PAY_PER_REQUEST"
		}
		table["ProvisionedThroughput"] = jsonMap{"ReadCapacityUnits": 0, "WriteCapacityUnits": 0}
		now, _ := table["OnDemandThroughput"].(jsonMap)
		now = maps.Clone(now)
		if now == nil {
			now = jsonMap{}
		}
		for k, v := range ceilings {
			if now[k] = v; v == float64(-1) {
				delete(now, k)
			}
		}
		if table["OnDemandThroughput"] = now; len(now) == 0 {
			delete(table, "OnDemandThroughput")
		}
	}
	table["BillingModeSummary"] = jsonMap{"BillingMode": mode}
	return ""
}

const relayNamesInput = `{"function": "demo-dev-main-relay", "role": "demo-dev-main-relay", "log_group": "/demo/dev/main/relay", "waiting": "demo-dev-main-waiting", "unsent": "demo-dev-main-unsent",
"unsent_alarm": "demo-dev-main-unsent", "waiting_alarm": "demo-dev-main-waiting", "behind_alarm": "demo-dev-main-behind", "errors_alarm": "demo-dev-main-relay-errors"}`

// The table that rdk's module makes, through all the changes that a definition or a policy
// can bring: each is made in place, in one apply, with nothing left to change after it. So are
// the backups, on, off and for another number of days. A key's name needs a new table, which deletion protection stops.
func TestATableThroughItsChanges(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	const (
		small    = `{"mode": "on-demand", "max_read_units": 1000, "max_write_units": 500}`
		oneLimit = `{"max_read_units": "unlimited", "max_write_units": 500}`
		steady   = `{"mode": "provisioned", "read_units": 20, "write_units": 10}`
	)
	type step struct {
		name, capacity string
		input, value   string // of the module, beside the capacity
		want           string // the change that DynamoDB got, or part of it
		refused        string // what it says, if it refuses
		replaced       bool   // it is another table afterwards
		only           bool   // the table alone, and not the relay, which nothing here answers for
	}
	steps := []step{
		{name: "new", capacity: `{}`, want: `"BillingMode":"PAY_PER_REQUEST","DeletionProtectionEnabled":true,"OnDemandThroughput":{"MaxReadRequestUnits":12000,"MaxWriteRequestUnits":4000}`},
		{name: "fewer days of backups", capacity: `{}`, input: "backup", value: `{"days": 7}`, want: `"PointInTimeRecoveryEnabled":true,"RecoveryPeriodInDays":7`},
		{name: "no backups", capacity: `{}`, input: "backup", value: `{"days": "none"}`, want: `"PointInTimeRecoveryEnabled":false`},
		{name: "backups again", capacity: `{}`, input: "backup", value: `{"days": 7}`, want: `"PointInTimeRecoveryEnabled":true,"RecoveryPeriodInDays":7`},
		{name: "more days of backups", capacity: `{}`, input: "backup", value: `{"days": 35}`, want: `"PointInTimeRecoveryEnabled":true,"RecoveryPeriodInDays":35`},
		{name: "none for reads", capacity: oneLimit, want: `"MaxReadRequestUnits":-1`},
		{name: "a ceiling again", capacity: small, want: `"MaxReadRequestUnits":1000`},
		{name: "provisioned", capacity: steady, want: `{"BillingMode":"PROVISIONED","ProvisionedThroughput":{"ReadCapacityUnits":20,"WriteCapacityUnits":10}}`},
		{name: "on-demand again", capacity: small, want: `"BillingMode":"PAY_PER_REQUEST"`},
		{name: "another name for expiry", capacity: small, input: "expiry", value: `"expires_at"`, refused: "active on a different AttributeName"},
		{name: "another name for expiry, once someone turned it off", capacity: small, input: "expiry", value: `"expires_at"`, want: `"AttributeName":"expires_at","Enabled":true`},
		{name: "another partition key", capacity: small, input: "partition_key", value: `"ID"`, refused: "protected against deletion"},
		{name: "a key of the project's own", capacity: small, input: "encryption_key", value: `{"arn": "arn:aws:kms:ap-southeast-2:123456789012:key/a"}`,
			want: `{"SSESpecification":{"Enabled":true,"KMSMasterKeyId":"arn:aws:kms:ap-southeast-2:123456789012:key/a","SSEType":"KMS"}}`},
		{name: "AWS's key again", capacity: small, input: "encryption_key", value: `null`, want: `"SSESpecification":{"Enabled":false`},
		{name: "events", capacity: small, input: "relay", only: true, value: `{"events": ["events/x"], "filters": [], "zip_path": "${path.module}/relay.zip"}`,
			want: `{"StreamSpecification":{"StreamEnabled":true,"StreamViewType":"NEW_AND_OLD_IMAGES"}}`},
		{name: "no events any more", capacity: small, input: "relay", only: true, value: `null`, want: `{"StreamSpecification":{"StreamEnabled":false}}`},
		{name: "no protection, and another ceiling", capacity: oneLimit, input: "deletion_protection", value: `false`, refused: "must be the only operation"},
		{name: "no protection", capacity: small, input: "deletion_protection", value: `false`, want: `{"DeletionProtectionEnabled":false}`},
		{name: "no backups any more", capacity: small, input: "backup", value: `{"days": "none"}`, want: `"PointInTimeRecoveryEnabled":false`},
		{name: "a new table without backups", capacity: small, input: "name", value: `"demo-dev-other"`, want: "CreateTable", replaced: true},
	}
	fake := &fakeTables{tables: map[string]jsonMap{}, ttl: map[string]string{}, tags: map[string]jsonMap{}, days: map[string]float64{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "table"), dynamodbtable.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{"relay.zip": "not really a zip"})
	inputs := map[string]string{"relay_names": relayNamesInput, "source": `"./table"`, "name": `"demo-dev-main"`, "description": `"Rows"`, "partition_key": `"PK"`, "sort_key": `"SK"`, "expiry": `"ttl"`}
	write := func() {
		b, err := json.Marshal(func() map[string]json.RawMessage {
			out := map[string]json.RawMessage{}
			for k, v := range inputs {
				out[k] = json.RawMessage(v)
			}
			return out
		}())
		if err != nil {
			t.Fatal(err)
		}
		writeFiles(t, dir, map[string]string{"main.tf.json": fmt.Sprintf(`{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1}},
"module":{"main":%s}}`, b)})
	}
	for i, s := range steps {
		was := inputs[s.input]
		if inputs["capacity"] = s.capacity; s.input != "" {
			inputs[s.input] = s.value
		}
		if strings.Contains(s.name, "someone turned it off") {
			fake.mu.Lock()
			fake.ttl["demo-dev-main"] = ""
			fake.mu.Unlock()
		}
		write()
		if i == 0 {
			initTerraform(t, tf, dir)
		}
		var target []string
		if s.only {
			// The whole plan first: the table is not replaced, and a stream that is not there yet stops nothing.
			out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color")
			if err != nil || !strings.Contains(out, "1 to change, 0 to destroy") {
				t.Errorf("%s: want the table changed in place: %v\n%s", s.name, err, out)
			}
			target = []string{"-target=module.main.aws_dynamodb_table.this"}
		}
		out, err := terraformAt(server.URL, tf, dir, append([]string{"apply", "-input=false", "-no-color", "-auto-approve"}, target...)...)
		calls, other := fake.seen()
		if len(other) > 0 {
			t.Fatalf("%s: the provider asked for %v, which the deploy roles may lack too", s.name, other)
		}
		if s.refused != "" {
			if err == nil || !strings.Contains(strings.Join(strings.Fields(out), " "), s.refused) {
				t.Fatalf("%s: want it refused, %q: %v\n%s", s.name, s.refused, err, out)
			}
			if len(fake.tables) != 1 {
				t.Fatalf("%s: the table is gone", s.name)
			}
			inputs[s.input] = was
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v\n%s\n%v", s.name, err, out, calls)
		}
		if !strings.Contains(strings.Join(calls, "\n"), s.want) {
			t.Errorf("%s: want %s in %v", s.name, s.want, calls)
		}
		done := "0 added, 1 changed, 0 destroyed"
		if s.replaced {
			done = "1 added, 0 changed, 1 destroyed"
		}
		if i > 0 && !strings.Contains(out, done) {
			t.Errorf("%s: want %s:\n%s", s.name, done, out)
		}
		if out, err := terraformAt(server.URL, tf, dir, append([]string{"plan", "-input=false", "-no-color", "-detailed-exitcode"}, target...)...); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
	}
}
