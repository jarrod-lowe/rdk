package audit

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/externalpolicies"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/sharedpolicies"
)

// with is a small project with two environments, and more files.
func with(more map[string]string) map[string]string {
	files := map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\n",
		"rdk/dev.yaml":    "kind: environment\nname: dev\ndescription: Development\ntype: dev\naccount: work\n",
		"rdk/prod.yaml":   "kind: environment\nname: prod\ndescription: Production\ntype: prod\naccount: work\n",
		"rdk/deployments/github.com/acme-org/demo.yaml": "github: { repository_id: \"1\", owner_id: \"2\" }\naws: { accounts: { work: \"111111111111\" } }\n" +
			"environments:\n  dev: { region: ap-southeast-2, alarm_topic: \"arn:aws:sns:ap-southeast-2:111111111111:on-call\" }\n" +
			"  prod: { region: ap-southeast-2, reviewers: [acme-org/ops], alarm_topic: \"arn:aws:sns:ap-southeast-2:111111111111:on-call\" }\n",
	}
	maps.Copy(files, more)
	return files
}

func report(t *testing.T, files map[string]string) Report {
	t.Helper()
	s, list := store(files)
	r, _, err := Make(s, "v1.0.0", list)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func definition(t *testing.T, r Report, file string) Definition {
	t.Helper()
	for _, d := range r.Definitions {
		if d.File == file {
			return d
		}
	}
	t.Fatalf("the report has no %s", file)
	return Definition{}
}

func setting(t *testing.T, d Definition, name, env string) Setting {
	t.Helper()
	for _, s := range d.Settings {
		if s.Setting == name && s.Environment == env {
			return s
		}
	}
	t.Fatalf("%s has no %s in %s", d.File, name, env)
	return Setting{}
}

func said(s *string) string {
	if s == nil {
		return "<null>"
	}
	return *s
}

const function = "kind: lambda\nname: api\ndescription: An API\ninput: { type: In }\noutput: { type: Out }\n"

const bucket = "kind: s3-bucket\nname: photos\ndescription: Photos\n"

func TestSettingsThatNobodyWroteAreThere(t *testing.T) {
	d := definition(t, report(t, with(map[string]string{"rdk/photos.yaml": bucket})), "rdk/photos.yaml")
	for name, value := range map[string]any{"account_local": true, "versions": true, "cors_origins": nil} {
		if s := setting(t, d, name, "prod"); s.Value != value || s.Default != value || s.Differs || s.From != nil {
			t.Errorf("%s is %+v, want rdk's own %v", name, s, value)
		}
	}
	if d.AsWritten["description"] != "Photos" {
		t.Errorf("as written: %v", d.AsWritten)
	}
}

// A number is marked if it differs, in either direction, and is no bypass.
func TestANumberDiffersAndIsNoBypass(t *testing.T) {
	r := report(t, with(map[string]string{
		"rdk/api.yaml":  function,
		"rdk/logs.yaml": "kind: policy/logs\nname: logs\ndescription: How long logs are kept\nlogs:\n  ours: { keep_days: { default: 14, prod: 400 } }\ndefaults:\n  log: { default: ours }\n",
		"go.mod":        "module example.com/demo\n\ngo 1.25\n",
	}))
	for env, want := range map[string]int{"dev": 14, "prod": 400} {
		for file, name := range map[string]string{"rdk/api.yaml": "$logs.keep_days", "rdk/logs.yaml": "logs.ours.keep_days"} {
			s := setting(t, definition(t, r, file), name, env)
			if s.Value != want || s.Default != 30 || !s.Differs || said(s.From) != "rdk/logs.yaml" {
				t.Errorf("%s in %s is %+v", file, env, s)
			}
		}
	}
	if len(r.Bypasses) != 0 {
		t.Errorf("bypasses: %+v", r.Bypasses)
	}
}

// Where logs and traces go, how they are kept and what is in them (DD-90) is there, also if nobody said anything of it.
func TestLogsAndTracesAreThere(t *testing.T) {
	r := report(t, project(t, "logs-and-traces"))
	for _, d := range r.Definitions {
		if d.Kind != "lambda" {
			continue
		}
		for _, name := range []string{"$logs.keep_days", "$logs.lowest_level", "$traces.record"} {
			if s := setting(t, d, name, "prod"); s.Value == nil || s.Default == nil {
				t.Errorf("%s: %+v", d.File, s)
			}
		}
	}
	find := func(r Report, from, to string) Connection {
		t.Helper()
		n := slices.IndexFunc(r.Connections, func(c Connection) bool { return c.How == records && c.From == from && c.To == to })
		if n < 0 {
			t.Fatalf("no record of %s to %s", from, to)
		}
		return r.Connections[n]
	}
	r = report(t, project(t, "data-classification"))
	want := Connection{How: records, From: "count", To: "$logs", File: "rdk/count.yaml", Description: "writes", Data: "to the target",
		Classification: &Classification{From: "protected", To: "internal", Stated: "internal", Reason: "Only the numbers are logged, and no names", LoweredFrom: []string{"protected"}}}
	if got := find(r, "count", "$logs"); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if got := find(r, "tidy", "$logs"); !reflect.DeepEqual(got.Settings, map[string]any{"encryption_key": "shared-key"}) {
		t.Errorf("the key of a log: %+v", got)
	}
	if got := find(r, "count", "$traces"); got.Settings != nil || got.Classification.To != "protected" || got.Classification.Stated != "" {
		t.Errorf("the traces: %+v", got)
	}
	if !slices.ContainsFunc(r.Bypasses, func(x Bypass) bool { return x.Resource == "count" && x.About == "what it logs, lowered from protected" }) {
		t.Errorf("bypasses: %+v", r.Bypasses)
	}
}

func TestSharedPoliciesAreThere(t *testing.T) {
	r := report(t, project(t, "shared-policies"))
	d := definition(t, r, "rdk-fetched/house-rules/functions.yaml")
	if d.Policy != "house-rules/functions" || d.Version != "v1.2.0" {
		t.Errorf("it is %q %q", d.Policy, d.Version)
	}
	s := setting(t, definition(t, r, "rdk/thumbnailer.yaml"), "memory_mb", "prod")
	if s.Value != 512 || said(s.From) != d.File || s.Version != "v1.2.0" || s.Entry["size"] != "large" || len(s.InPlaceOf) != 1 {
		t.Errorf("memory_mb = %+v", s)
	}
}

// Before there are environments, a report still has each setting, by type.
func TestWithoutEnvironments(t *testing.T) {
	r := report(t, map[string]string{"rdk/config.yaml": "kind: config\nname: demo\n", "rdk/photos.yaml": bucket})
	setting(t, definition(t, r, "rdk/photos.yaml"), "account_local", "stage")
	if !strings.Contains(strings.Join(r.NotSeen, "\n"), "there are none yet") {
		t.Errorf("not seen: %q", r.NotSeen)
	}
}

// Each bypass, as files that make it and nothing else.
func TestBypasses(t *testing.T) {
	const mod = "module example.com/demo\n\ngo 1.25\n"
	table := "kind: dynamodb-table\nname: orders\ndescription: Orders\npartition_key: PK\n"
	for name, tc := range map[string]struct {
		files map[string]string
		want  Bypass
	}{
		"deletion protection": {map[string]string{"rdk/orders.yaml": "kind: queue\nname: orders\ndescription: Orders\ndeletion_protection: false\n"},
			Bypass{Type: "deletion-protection-off", Resource: "orders", File: "rdk/orders.yaml", Setting: "deletion_protection", Value: false, Default: true, Environments: []string{"dev", "prod"}}},
		"deletion protection, from a policy": {map[string]string{"rdk/orders.yaml": "kind: queue\nname: orders\ndescription: Orders\n",
			"rdk/queues.yaml": "kind: policy/queue\nname: queues\ndescription: Queues\ndefaults:\n  deletion_protection: { dev: false }\n"},
			Bypass{Type: "deletion-protection-off", Resource: "orders", File: "rdk/queues.yaml", Setting: "deletion_protection", Value: false, Default: true, Environments: []string{"dev"}}},
		"account_local": {map[string]string{"rdk/photos.yaml": bucket + "account_local: false\n"},
			Bypass{Type: "account-local-off", Resource: "photos", File: "rdk/photos.yaml", Setting: "account_local", Value: false, Default: true, Environments: []string{"dev", "prod"}}},
		"versions": {map[string]string{"rdk/photos.yaml": bucket + "versions: false\n"},
			Bypass{Type: "versions-off", Resource: "photos", File: "rdk/photos.yaml", Setting: "versions", Value: false, Default: true, Environments: []string{"dev", "prod"}}},
		"backups": {map[string]string{"rdk/orders.yaml": table,
			"rdk/tables.yaml": "kind: policy/dynamodb-table\nname: tables\ndescription: Tables\nbackup:\n  off: { days: { default: none } }\ndefaults:\n  backup: { dev: \"off\" }\n"},
			Bypass{Type: "backups-off", Resource: "orders", File: "rdk/tables.yaml", Setting: "backup.days", Value: "none", Default: 35, Environments: []string{"dev"}}},
		"key rotation": {map[string]string{"rdk/key.yaml": "kind: encryption-key\nname: key\ndescription: A key\n",
			"rdk/keys.yaml": "kind: policy/encryption-key\nname: keys\ndescription: Keys\nrotation:\n  off: { rotate_every_days: { default: never } }\ndefaults:\n  rotation: { default: \"off\" }\n"},
			Bypass{Type: "key-rotation-off", Resource: "key", File: "rdk/keys.yaml", Setting: "rotation.rotate_every_days", Value: "never", Default: 365, Environments: []string{"dev", "prod"}}},
		"alarms that are silent, once for the project": {map[string]string{
			"rdk/orders.yaml": strings.ReplaceAll(function, "api", "orders"), "rdk/api.yaml": function,
			"rdk/quiet.yaml": "kind: policy/alarms\nname: quiet\ndescription: Quiet\nsend: { default: true, dev: false }\n"},
			Bypass{Type: "alarms-silent", File: "rdk/quiet.yaml", Setting: "alarm.send", Value: false, Default: true, Environments: []string{"dev"}}},
		"no reviewers": {map[string]string{"rdk/deployments/github.com/acme-org/demo.yaml": strings.Replace(with(nil)["rdk/deployments/github.com/acme-org/demo.yaml"], "reviewers: [acme-org/ops], ", "", 1)},
			Bypass{Type: noReviewers, File: "rdk/deployments/github.com/acme-org/demo.yaml", Setting: "reviewers", Environments: []string{"prod"}}},
		"an accepted vulnerability": {map[string]string{".govulncheck-accept": "# Until they have a fix\n\nGO-2026-1234 2026-12-31 we do not call it\n"},
			Bypass{Type: acceptedFound, File: ".govulncheck-accept", Line: 3, About: "GO-2026-1234", Until: "2026-12-31", Reason: reason("we do not call it")}},
		"an accepted vulnerability of a package": {map[string]string{".osv-accept": "CVE-2026-1234 2026-12-31 only tests\n"},
			Bypass{Type: acceptedFound, File: ".osv-accept", Line: 1, About: "CVE-2026-1234", Until: "2026-12-31", Reason: reason("only tests")}},
		"an accepted finding of trivy": {map[string]string{".trivyignore": "# The bucket is for a website\nAVD-AWS-0086\n"},
			Bypass{Type: acceptedFound, File: ".trivyignore", Line: 2, About: "AVD-AWS-0086", Reason: reason("The bucket is for a website")}},
		"an accepted secret": {map[string]string{".betterleaksignore": "# it is the one of the sandbox\n0123456789abcdef0123456789abcdef01234567:api/main.go:generic-api-key:12\n"},
			Bypass{Type: acceptedSecret, File: ".betterleaksignore", Line: 2, About: "generic-api-key, at api/main.go:12"}},
		"own settings": {map[string]string{".golangci.yml": "version: \"2\"\n"},
			Bypass{Type: checkSettings, File: ".golangci.yml", About: "it takes the place of rdk's settings for golangci-lint"}},
		"a comment": {map[string]string{"api/main.go": "package main\n\nvar x = 1 //nolint:unused,mnd // for later\n"},
			Bypass{Type: ruleOff, File: "api/main.go", Line: 3, About: "nolint: unused, mnd", Reason: reason("for later")}},
		"permissions": {map[string]string{"rdk/mail.yaml": "kind: terraform\nname: mail\ndescription: Mail\npermissions:\n  - Effect: Allow\n    Action: \"ses:*\"\n    Resource: \"arn:aws:ses:*:*:identity/*\"\n    without_tags: SES has no tags\n",
			"terraform/mail/outputs.tf": ""},
			Bypass{Type: ownPermissions, Resource: "mail", File: "rdk/mail.yaml", Setting: "permissions[0]", About: "for deploying: ses:* on arn:aws:ses:*:*:identity/*", Reason: reason("SES has no tags")}},
	} {
		t.Run(name, func(t *testing.T) {
			tc.files["go.mod"] = mod
			r := report(t, with(tc.files))
			if len(r.Bypasses) != 1 || !reflect.DeepEqual(r.Bypasses[0], tc.want) {
				got, _ := json.MarshalIndent(r.Bypasses, "", " ")
				want, _ := json.MarshalIndent(tc.want, "", " ")
				t.Errorf("got %s\nwant %s", got, want)
			}
		})
	}
}

// What lets more roles have the events of a bus than it should (DD-91).
func TestBypassesOfSharedEvents(t *testing.T) {
	files := with(map[string]string{
		"rdk/events.yaml": "kind: event-bus\nname: events\ndescription: Events\nsubscribe_permissions:\n  - events: [placed]\n    granted_to_roles:\n" +
			"      - tags: { \"rdk:project\": [other], \"rdk:environment\": [\"${environment}\"] }\n" +
			"      - tags: { \"rdk:environment\": [\"${environment}\"] }\n" +
			"      - tags: { \"rdk:project\": [other] }\n" +
			"      - name: [\"*\"]\n",
		"rdk/orders.yaml": "kind: dynamodb-table\nname: orders\ndescription: Orders\npartition_key: PK\nconnections:\n  events:\n    - { event: placed, on: [added], filter: { new: { PK: [{ starts_with: \"ORDER#\" }] } }, reshape: { id: \"${new.id}\" } }\n",
	})
	of := func(r Report) []string {
		var got []string
		for _, x := range r.Bypasses {
			got = append(got, fmt.Sprintf("%s %s %s %s %v", x.Type, x.Resource, x.File, x.Setting, x.Value))
		}
		return got
	}
	const roles = "events rdk/events.yaml subscribe_permissions[0].granted_to_roles"
	want := []string{sharedWithAny + " " + roles + "[1] <nil>", sharedEverywhere + " " + roles + "[2] <nil>", sharedEverywhere + " " + roles + "[3] <nil>", sharedWithAny + " " + roles + "[3] <nil>"}
	r := report(t, files)
	if got := of(r); !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	if n := len(slices.DeleteFunc(slices.Clone(r.Warnings), func(w Warning) bool { return w.Code != "role-in-every-environment" })); n != 2 {
		t.Errorf("%d warnings, want 2: %+v", n, r.Warnings)
	}
	// Switching the check off is one more, and the others stay.
	files["rdk/buses.yaml"] = "kind: policy/event-bus\nname: buses\ndescription: Buses\nfindings: { role_in_every_environment: ignore }\n"
	r = report(t, files)
	if got := of(r); !slices.Equal(got, append(want, sharedUnchecked+"  rdk/buses.yaml findings.role_in_every_environment ignore")) {
		t.Errorf("got %q", got)
	}
	// A level that is stricter is none.
	files["rdk/buses.yaml"] = strings.Replace(files["rdk/buses.yaml"], "ignore", "warning", 1)
	if got := of(report(t, files)); !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

// Those that the golden projects have: they need more files.
func TestBypassesOfGoldenProjects(t *testing.T) {
	for name, want := range map[string][]string{
		"open-call":          {"open-call core api/openapi.yaml An app needs this before anyone can log in", "open-call core api/openapi.yaml An app can break before anyone has logged in"},
		"typescript":         {"new-package web rdk/web.yaml Fixes a security hole"},
		"stepfunction-extra": {ownPermissions},
		"data-classification": {policy.FindingLowered + "  rdk/our-levels.yaml <null>", policy.FindingException + " scratch rdk/our-levels.yaml Only made-up", schema.ClassificationLowered + " core api/openapi.yaml Only the IDs",
			schema.ClassificationLowered + " count rdk/count.yaml Only the numbers are logged"},
		"classified-schemas": {policy.NoSchemaAccepted + " returns rdk/our-schemas.yaml The warehouse replaces it", policy.NoSchemaLowered + "  rdk/our-schemas.yaml <null>", schema.ClassificationLowered + " warehouse"},
	} {
		var got []string
		for _, x := range report(t, project(t, name)).Bypasses {
			got = append(got, x.Type+" "+x.Resource+" "+x.File+" "+said(x.Reason))
		}
		for _, w := range want {
			if !slices.ContainsFunc(got, func(g string) bool { return strings.HasPrefix(g, w) }) {
				t.Errorf("%s has no %q: %q", name, w, got)
			}
		}
	}
}

// Test logins are allowed by rdk itself outside production, so only production is a bypass.
func TestABypassIsOnlyWhereRdkSaysOtherwise(t *testing.T) {
	files := project(t, "test-login")
	files["rdk/pools.yaml"] = "kind: policy/user-pool\nname: pools\ndescription: Logins\ndefaults:\n  allow_test_logins: { default: true }\n"
	found := 0
	for _, x := range report(t, files).Bypasses {
		if x.Type == "test-logins" {
			found++
			if x.Resource != "people" || !slices.Equal(x.Environments, []string{"prod"}) {
				t.Errorf("test logins are a bypass of %s in %v", x.Resource, x.Environments)
			}
		}
	}
	if found != 1 {
		t.Errorf("%d bypasses for test logins, want 1", found)
	}
}

// The text in the files of the secret scanner can be a secret, and a line that it may pass is next to one.
func TestNoSecretIsInTheReport(t *testing.T) {
	const secret = "hunter2hunter2"
	r := report(t, with(map[string]string{
		".betterleaksignore":              "# " + secret + "\napi/main.go:generic-api-key:12\n" + secret + "\n# " + secret + "\n",
		".betterleaks.toml":               "regexes = ['''" + secret + "''']\n",
		".gitleaks.toml":                  "regexes = ['''" + secret + "''']\n",
		"docs/notes.txt":                  "password = " + secret + " # gitleaks:allow " + secret + "\n",
		"api/testdata/x.sh":               "export X=" + secret + " # betterleaks:allow\n",
		"rdk/theirs.yaml":                 "kind: external-api\nname: theirs\ndescription: Theirs\nproject: theirs\naddress: api\nopenapi: https://api.example.com/openapi.json?key=" + secret + "\n",
		"rdk-fetched/theirs/openapi.json": `{"openapi":"3.0.3","info":{"title":"t","version":"1"},"paths":{"/a":{"get":{"operationId":"getA","responses":{"200":{"description":"ok"}}}}}}`,
	}))
	out, err := r.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), secret) || strings.Contains(r.Text(), secret) {
		t.Errorf("the report has the secret: %s", out)
	}
	var got []string
	for _, x := range r.Bypasses {
		got = append(got, x.Type+" "+x.where())
	}
	want := []string{"secret-accepted .betterleaksignore:2", "secret-accepted .betterleaksignore:3", "check-settings-own .betterleaks.toml",
		"rule-switched-off api/testdata/x.sh:1", "rule-switched-off docs/notes.txt:1"}
	if !slices.Equal(got, want) {
		t.Errorf("bypasses %q, want %q", got, want)
	}
	if !strings.Contains(strings.Join(r.NotSeen, "\n"), ".betterleaksignore") || !strings.Contains(strings.Join(r.NotSeen, "\n"), ".gitleaks.toml") {
		t.Errorf("not seen: %q", r.NotSeen)
	}
}

func TestComments(t *testing.T) {
	r := report(t, with(map[string]string{
		"a.go":                       "package a\n\nconst s = \"//nolint:all // in a text\"\n\nvar y = 1 // #nosec G304 G101 -- a path of our own\n\nvar z = 1 //nolint\n",
		"b.sh":                       "#!/bin/sh\n# shellcheck disable=SC2034,SC2016 # others use it\nx=1\n# shellcheck disable=SC2154\necho \"$y\"\n",
		"c.ts":                       "// oxlint-disable-next-line no-eval -- the text is ours\neval(x);\n/* eslint-disable no-console */\n// @ts-expect-error the types are wrong\nf();\n",
		"terraform/mail/main.tf":     "# AWS needs it\n# tflint-ignore: terraform_unused_declarations\nvariable \"x\" {}\n#trivy:ignore:AVD-AWS-0086\n",
		"README.md":                  "Write `<!-- rumdl-disable MD013 -->`.\n\n<!-- a long table -->\n<!-- rumdl-disable-next-line MD013 MD033 -->\n\n```md\n<!-- rumdl-disable -->\n```\n",
		".github/workflows/mine.yml": "jobs:\n  x: # zizmor: ignore[bot-conditions] it only says something\n",
		".github/workflows/rdk.yml":  "  x: # zizmor: ignore[bot-conditions] rdk's own\n",
		"rdk-managed/scripts/x.sh":   "# shellcheck disable=SC2034\n",
		"lib/vendor/x.sh":            "# shellcheck disable=SC2034\n",
		"image.sh":                   "\x00# shellcheck disable=SC2034\n",
		"hooks/before-apply":         "#!/bin/sh\n",
	}))
	var got []string
	for _, c := range r.Checks {
		if c.Type == comment {
			got = append(got, strings.Join([]string{Bypass{File: c.File, Line: c.Line}.where(), c.Form, strings.Join(c.Rules, "+"), said(c.Reason)}, "|"))
		}
	}
	want := []string{
		".github/workflows/mine.yml:2|zizmor: ignore|bot-conditions|it only says something",
		"README.md:4|rumdl-disable|MD013+MD033|a long table",
		"a.go:5|#nosec|G304+G101|a path of our own",
		"a.go:7|nolint||<null>",
		"b.sh:2|shellcheck disable|SC2034+SC2016|others use it",
		"b.sh:4|shellcheck disable|SC2154|<null>",
		"c.ts:1|oxlint-disable|no-eval|the text is ours",
		"c.ts:3|oxlint-disable|no-console|<null>",
		"c.ts:4|@ts-expect-error||the types are wrong",
		"terraform/mail/main.tf:2|tflint-ignore|terraform_unused_declarations|AWS needs it",
		"terraform/mail/main.tf:4|trivy:ignore|AVD-AWS-0086|<null>",
	}
	if !slices.Equal(got, want) {
		t.Errorf("comments:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	seen := strings.Join(r.NotSeen, "\n")
	if !strings.Contains(seen, "the hook hooks/before-apply") || !strings.Contains(seen, "the workflow .github/workflows/mine.yml") || strings.Contains(seen, "workflows/rdk.yml") {
		t.Errorf("not seen: %q", r.NotSeen)
	}
}

func TestACommentInAnAPIDocument(t *testing.T) {
	files := project(t, "open-call")
	files["api/openapi.yaml"] = "# The name is from before\nx-lint-ignore: info-contact # asked for\n" + files["api/openapi.yaml"]
	files["docs/other.yaml"] = "x-lint-ignore: info-contact\n"
	var got []Check
	for _, c := range report(t, files).Checks {
		if c.Form == "x-lint-ignore" {
			got = append(got, c)
		}
	}
	if len(got) != 1 || got[0].File != "api/openapi.yaml" || got[0].Line != 2 || !slices.Equal(got[0].Rules, []string{"info-contact"}) || said(got[0].Reason) != "asked for" {
		t.Errorf("got %+v", got)
	}
}

// A schema with a file of its own is part of each API's document that uses it, and the code check looks at it there.
func TestASchemasFileIsPartOfADocument(t *testing.T) {
	files := project(t, "api-schemas")
	files["schemas/address.yaml"] += "x-lint-ignore: owasp-no-additionalProperties # asked for\n"
	files["schemas/unused.yaml"] = "description: Nobody's\ntype: string\nx-lint-ignore: info-contact\n"
	r := report(t, files)
	var documents, ignored []string
	for _, d := range r.Documents {
		documents = append(documents, d.File)
	}
	for _, c := range r.Checks {
		if c.Form == "x-lint-ignore" {
			ignored = append(ignored, fmt.Sprintf("%s:%d %s", c.File, c.Line, said(c.Reason)))
		}
	}
	slices.Sort(documents)
	if want := []string{"api/desk.yaml", "api/v1/kiosk.yaml", "schemas/address.yaml", "schemas/parcel.yaml"}; !slices.Equal(slices.Compact(documents), want) {
		t.Errorf("the documents are %q, want %q", documents, want)
	}
	if want := []string{"schemas/address.yaml:10 asked for"}; !slices.Equal(ignored, want) {
		t.Errorf("what is accepted is %q, want %q", ignored, want)
	}
}

func TestTheReasonInAnAPIDocumentCanBeAboveTheKey(t *testing.T) {
	f := forms[slices.IndexFunc(forms, func(f form) bool { return f.name == "x-lint-ignore" })]
	for name, tc := range map[string]struct{ text, want string }{
		"above its key":       {"# Accepted\n  /a:modify:\n    x-lint-ignore: some-rule", "Accepted"},
		"above the line":      {"# No\n  /a:modify:\n    # Accepted\n    x-lint-ignore: some-rule", "Accepted"},
		"of another key":      {"# No\n  /a:\n    get: {}\n    x-lint-ignore: some-rule", "<null>"},
		"a neighbour's":       {"    # No\n    other:\n    x-lint-ignore: some-rule", "<null>"},
		"on the line, and up": {"# No\n  /a:modify:\n    x-lint-ignore: some-rule # Accepted", "Accepted"},
	} {
		lines := strings.Split(tc.text, "\n")
		got, err := f.inDocument("a.yaml", []byte(tc.text), lines)
		if err != nil || len(got) != 1 || said(got[0].Reason) != tc.want {
			t.Errorf("%s: %v, %+v, want %s", name, err, got, tc.want)
		}
	}
}

func TestEveryEntryInAnAPIDocumentIsFound(t *testing.T) {
	f := forms[slices.IndexFunc(forms, func(f form) bool { return f.name == "x-lint-ignore" })]
	for name, tc := range map[string]struct {
		text string
		want [][]string
	}{
		"in a mapping on one line": {"a: { type: array, x-lint-ignore: one } # Accepted\nb: 1", [][]string{{"one"}}},
		"a list on one line":       {"a:\n  x-lint-ignore: [one, two]", [][]string{{"one", "two"}}},
		"a list below":             {"a:\n  x-lint-ignore:\n    - one\n    - two\n  b: 1", [][]string{{"one", "two"}}},
		"in a list":                {"a:\n  - x-lint-ignore: one\n    b: 1", [][]string{{"one"}}},
		"two on one line":          {"a: { x-lint-ignore: one, b: { x-lint-ignore: two } }", [][]string{{"one"}, {"two"}}},
		"JSON on one line":         {`{"a": {"x-lint-ignore": ["one"], "b": 1}}`, [][]string{{"one"}}},
		"JSON":                     {"{\n  \"a\": {\n    \"x-lint-ignore\": \"one\"\n  }\n}", [][]string{{"one"}}},
		"in a text":                {"a: |\n  x-lint-ignore: one\n# x-lint-ignore: two", nil},
	} {
		got, err := f.inDocument("a.yaml", []byte(tc.text), strings.Split(tc.text, "\n"))
		var rules [][]string
		for _, c := range got {
			rules = append(rules, c.Rules)
		}
		slices.SortFunc(rules, slices.Compare)
		if err != nil || !reflect.DeepEqual(rules, tc.want) {
			t.Errorf("%s: %v, %v, want %v", name, err, rules, tc.want)
		}
	}
}

func TestAConnectionsMessageIsThereWhole(t *testing.T) {
	message := map[string]any{"ratio": 1.5, "big": uint64(1 << 40), "below": int64(-3), "list": []any{2.5, nil, "a"}, "in": map[string]any{"deep": 0.25}}
	if got := plain(map[string]any{"message": message}, nil, ""); !reflect.DeepEqual(got, map[string]any{"message": message}) {
		t.Errorf("got %#v", got)
	}
}

func TestATypeIsAsItIsWritten(t *testing.T) {
	for ref, want := range map[schema.TypeRef]string{{AWS: "sqs.batch"}: "aws", {Type: "Note"}: "type", {Schema: "note"}: "schema"} {
		if got, _ := plain(ref, nil, "").(map[string]any); len(got) != 1 || got[want] == nil || got[want] == "" {
			t.Errorf("%#v: got %v, want its %s", ref, got, want)
		}
	}
}

func TestAnAddressIsCutHoweverItIsWritten(t *testing.T) {
	for _, address := range []string{"https://a.example.com/x?key=abc", "HTTPS://a.example.com/x?key=abc", "HttpS://a.example.com/x?key=abc"} {
		got, _ := withoutKeys(map[string]any{"openapi": []any{address}}).(map[string]any)
		if text := fmt.Sprint(got); strings.Contains(text, "abc") || !strings.Contains(text, "a.example.com/x") {
			t.Errorf("%s: %s", address, text)
		}
	}
}

func TestTheWarningsOfAnApplyAreThere(t *testing.T) {
	files := with(nil)
	files["rdk/deployments/github.com/acme-org/demo.yaml"] = strings.Replace(files["rdk/deployments/github.com/acme-org/demo.yaml"], "reviewers: [acme-org/ops], ", "", 1)
	r := report(t, files)
	if !slices.ContainsFunc(r.Warnings, func(w Warning) bool { return w.Code == "production-unreviewed" && w.Text != "" }) {
		t.Errorf("no warning about reviewers: %+v", r.Warnings)
	}
}

func TestWithoutAListOfFiles(t *testing.T) {
	s, _ := store(with(map[string]string{".osv-accept": "CVE-2026-1234 2026-12-31 only tests\n"}))
	r, _, err := Make(s, "v1.0.0", func() ([]string, error) { return nil, errors.New("git is not here") })
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Bypasses) != 1 || !strings.Contains(strings.Join(r.NotSeen, "\n"), "git is not here") {
		t.Errorf("bypasses %+v, not seen %q", r.Bypasses, r.NotSeen)
	}
}

// A bypass that a field names needs a place in the text.
func TestEveryBypassOfAFieldHasAGroup(t *testing.T) {
	var look func(f schema.Field)
	look = func(f schema.Field) {
		if b := f.LessSafe.Bypass; b != "" && groupOf(b) == len(groups) {
			t.Errorf("%q, which %s names, is in no group of internal/audit: add it to one", b, f.Name)
		}
		for _, inner := range slices.Concat(f.Fields, f.Entry) {
			look(inner)
		}
		if f.Item != nil {
			look(*f.Item)
		}
	}
	for _, k := range kind.All() {
		for _, f := range slices.Concat(k.Schema().PolicyFields(), k.Schema().ForAll) {
			look(f)
		}
	}
	for _, f := range slices.Concat(schema.DataStatementFields(), policy.AuditFields(), []schema.Field{policy.SendField(), policy.PlaceField(), policy.AuditPlaceField(), policy.RolloutField()}) {
		look(f)
	}
}

// The scripts of the checks say which settings files take the place of rdk's.
func TestOwnSettingsFilesAreThoseOfTheChecks(t *testing.T) {
	scripts, err := filepath.Glob("../pipeline/static/scripts/checks/*.sh")
	if err != nil || len(scripts) == 0 {
		t.Fatal(scripts, err)
	}
	line := regexp.MustCompile(`(?m)^\s*own_config ([^#\n]+)`)
	var want, got []string
	for _, s := range scripts {
		raw, err := os.ReadFile(s)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range line.FindAllStringSubmatch(string(raw), -1) {
			want = append(want, strings.TrimSpace(m[1]))
		}
	}
	for _, o := range ownFiles {
		got = append(got, strings.Join(o.files, " "))
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("internal/audit knows %q, and the checks use %q", got, want)
	}
}

func TestRefusesWhatApplyRefuses(t *testing.T) {
	s, list := store(with(map[string]string{"rdk/photos.yaml": bucket + "no_such: true\n"}))
	if _, _, err := Make(s, "v1.0.0", list); err == nil {
		t.Error("there is a report on a definition that is broken")
	}
}

func TestText(t *testing.T) {
	r := Report{Bypasses: []Bypass{
		{Type: "deletion-protection-off", Resource: "orders", File: "rdk/orders.yaml", Setting: "deletion_protection", Value: false, Default: true, Environments: []string{"dev", "prod"}},
		{Type: openCall, Resource: "core", File: "api/openapi.yaml", Line: 4, About: "GET /a (getA)", Reason: reason("before\na \x1blogin")},
		{Type: acceptedSecret, File: ".betterleaksignore", Line: 1, About: "generic-api-key, at a.go:3"},
	}, NotSeen: []string{"What the hook hooks/x does"}}
	want := `3 things are less safe than rdk's own defaults.

Protection turned off
  orders: deletion_protection is false, and rdk's default is true, in dev and prod
    rdk/orders.yaml
    no reason given

Open to anyone
  core: GET /a (getA)
    api/openapi.yaml:4
    reason: before a login

Accepted findings
  generic-api-key, at a.go:3
    .betterleaksignore:1
    rdk doesn't show if there is a reason, as the text in this file could have a secret

What rdk can't see
  What the hook hooks/x does`
	if got := r.Text(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if got := (Report{}).Text(); got != "Nothing that rdk can see is less safe than its own defaults." {
		t.Errorf("without bypasses: %q", got)
	}
}

// A rollout is compared with the one that rdk has for the same type of environment.
func TestARolloutIsLessSafeThanRdksForItsType(t *testing.T) {
	canary := func(shares ...string) string {
		out := "{ strategy: canary, steps: ["
		for _, s := range shares {
			out += "{ share: " + s + ", test_runs: 3, wait_after_each: 2 minutes }, "
		}
		return out + "] }"
	}
	for name, c := range map[string]struct{ rollouts, defaults, want string }{
		"rdk's own":                   {"", "", "[]"},
		"quick for production":        {"", "{ prod: quick }", "[rollout-without-real-calls rollout.steps [prod]]"},
		"immediate everywhere":        {"", "{ default: immediate }", "[rollout-all-at-once rollout.strategy [dev prod]]"},
		"immediate for dev":           {"", "{ dev: immediate }", "[rollout-all-at-once rollout.strategy [dev]]"},
		"only tests, everywhere":      {canary("0%", "0%"), "{ default: own }", "[rollout-without-real-calls rollout.steps [prod]]"},
		"any real calls, everywhere":  {canary("0%", "1%"), "{ default: own }", "[]"},
		"every call while it watches": {canary("100%"), "{ prod: own }", "[]"},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"rdk/api.yaml": function, "go.mod": "module example.com/demo\n\ngo 1.25\n"}
			if c.defaults != "" {
				files["rdk/rollout.yaml"] = "kind: policy/rollout\nname: rollout\ndescription: d\ndefaults: { rollout: " + c.defaults + " }\n"
			}
			if c.rollouts != "" {
				files["rdk/rollout.yaml"] += "rollouts: { own: " + c.rollouts + " }\n"
			}
			got := []string{}
			for _, b := range report(t, with(files)).Bypasses {
				if b.File != "rdk/rollout.yaml" || b.Setting == "rollout.strategy" && b.Resource != "" {
					t.Errorf("%+v", b)
				}
				got = append(got, fmt.Sprint(b.Type, " ", b.Setting, " ", b.Environments))
			}
			if fmt.Sprint(got) != c.want {
				t.Errorf("%v, want %s", got, c.want)
			}
		})
	}
}

// A run of the pipeline that bypasses the rollout is in its report, and no file says it.
func TestARunThatBypassesTheRollout(t *testing.T) {
	run := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": "workflow_dispatch", "GITHUB_REF": "refs/heads/main", "RDK_BYPASS": "true", "RDK_BYPASS_REASON": " prod is\ndown\x1b[31m <b> ",
		"GITHUB_ACTOR": "jo", "GITHUB_SERVER_URL": "https://github.com", "GITHUB_REPOSITORY": "acme-org/demo", "GITHUB_RUN_ID": "42"}
	in := func(change map[string]string) Report {
		r := report(t, with(nil))
		r.InRun(func(name string) string {
			if v, ok := change[name]; ok {
				return v
			}
			return run[name]
		})
		return r
	}
	r := in(nil)
	want := Bypass{Type: "rollout-bypassed", StartedBy: "jo", Run: "https://github.com/acme-org/demo/actions/runs/42", Reason: reason("prod is down[31m <b>")}
	if len(r.Bypasses) != 1 || !reflect.DeepEqual(r.Bypasses[0], want) {
		t.Fatalf("%+v", r.Bypasses)
	}
	out, err := r.JSON()
	if err != nil || strings.Contains(string(out), `"file":""`) {
		t.Errorf("%v, %s", err, out)
	}
	const text = "\nDeployment\n  this run gives new code every call at once, whatever the policy and the alarms say. Started by jo\n    https://github.com/acme-org/demo/actions/runs/42\n    reason: prod is down[31m <b>\n"
	if !strings.Contains(r.Text()+"\n", text) {
		t.Errorf("%s", r.Text())
	}
	for name, change := range map[string]map[string]string{"a laptop": {"GITHUB_ACTIONS": ""}, "a merge": {"GITHUB_EVENT_NAME": "push"}, "another branch": {"GITHUB_REF": "refs/heads/x"}, "not ticked": {"RDK_BYPASS": "false"}} {
		if r := in(change); len(r.Bypasses) != 0 {
			t.Errorf("%s: %+v", name, r.Bypasses)
		}
	}
}

// A shared policy/schemas that loosens one kind, and the project's own that loosens the whole, each with its file.
func TestBypassesOfSharedLevelsForSchemas(t *testing.T) {
	const (
		rules  = "kind: external-policies\nname: house-rules\ndescription: d\nrepository: https://github.com/acme/rules\nversion: v1.2.0\n"
		shared = "kind: policy/schemas\nname: levels\ndescription: d\nfindings: { no_schema: error }\nfindings_by_kind: { queue: { no_schema: warning } }\n"
		own    = "kind: policy/schemas\nname: ours\ndescription: d\nfindings: { no_schema: ignore }\n"
	)
	files := map[string]string{"rdk/config.yaml": "kind: config\nname: demo\n", "rdk/house-rules.yaml": rules, "rdk-fetched/house-rules/levels.yaml": shared,
		"rdk-fetched/house-rules/record.json": string(sharedpolicies.NewRecord(externalpolicies.Source{URL: "https://github.com/acme/rules", Version: "v1.2.0"}, "c", map[string][]byte{"levels.yaml": []byte(shared)}).Bytes())}
	lowered := func() []string {
		var got []string
		for _, b := range report(t, files).Bypasses {
			if b.Type == policy.NoSchemaLowered {
				got = append(got, fmt.Sprint(b.File, " ", b.Setting, " ", b.Value, ": ", b.About))
			}
		}
		return got
	}
	if got, want := lowered(), []string{"rdk-fetched/house-rules/levels.yaml findings_by_kind.queue.no_schema warning: no_schema for the kind queue, which is otherwise error"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	files["rdk/ours.yaml"] = own
	if got, want := lowered(), []string{"rdk/ours.yaml findings.no_schema ignore: no_schema, which is otherwise error"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// The audit can be made to say less, too (DD-88).
func TestBypassesOfTheAuditItself(t *testing.T) {
	r := report(t, project(t, "audit-policy"))
	if len(r.Bypasses) != 1 || r.Bypasses[0].Type != auditElsewhere || r.Bypasses[0].File != "rdk/audit.yaml" || r.Bypasses[0].Value != "https://audit.dev.example.com/rdk" || !slices.Equal(r.Bypasses[0].Environments, []string{"dev"}) {
		t.Errorf("%+v", r.Bypasses)
	}
	for i, want := range []Audited{{"https://audit.dev.example.com/rdk", 30, "continue"}, {"https://audit.example.com/rdk", 300, "stop"}} {
		if got := r.Environments[0].Environments[i].Audit; got == nil || *got != want {
			t.Errorf("%+v, want %+v", got, want)
		}
	}
	if s := setting(t, definition(t, r, "rdk/audit.yaml"), "wait_seconds", "dev"); s.Value != 30 || s.Default != 120 || !s.Differs {
		t.Errorf("%+v", s)
	}

	const policy = "kind: policy/audit\nname: audit\ndescription: d\nwhen_unanswered: { default: continue }\n"
	const place = "places: { us: { address: { default: \"https://audit.example.com\" } } }\ndefaults: { place: { default: us } }\n"
	r = report(t, with(map[string]string{"rdk/audit.yaml": policy + place}))
	if len(r.Bypasses) != 1 || r.Bypasses[0].Type != "audit-unanswered-continues" || r.Bypasses[0].File != "rdk/audit.yaml" || !slices.Equal(r.Bypasses[0].Environments, []string{"prod"}) {
		t.Errorf("%+v", r.Bypasses)
	}
	if r = report(t, with(map[string]string{"rdk/audit.yaml": policy})); len(r.Bypasses) != 0 || r.Environments[0].Environments[0].Audit != nil {
		t.Errorf("nobody is asked, and there is %+v", r.Bypasses)
	}
}
