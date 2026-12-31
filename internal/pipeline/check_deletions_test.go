package pipeline

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// poolChange is one change of a user pool that a module makes, as terraform show -json has
// it. before is the pool's protection in the state: "ACTIVE", "INACTIVE" or, to leave it
// out, "".
type poolChange struct {
	typ, before, after string
	id                 string // of the pool, if it matters
	actions            []string
	// properties is in place of the state's own.
	properties any
}

const (
	cloudControlType = "aws_cloudcontrolapi_resource"
	ordinaryPoolType = "aws_cognito_user_pool"
	poolAddress      = "module.people." + cloudControlType + ".this"
)

func (c poolChange) json(t *testing.T) string {
	t.Helper()
	side := func(protection string) map[string]any {
		props := map[string]any{"UserPoolName": "hunter2", "id": c.id}
		if c.typ == ordinaryPoolType {
			props["deletion_protection"] = nil
			if protection != "" {
				props["deletion_protection"] = protection
			}
			return props
		}
		if protection != "" {
			props["DeletionProtection"] = protection
		}
		text, err := json.Marshal(props)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"id": c.id, "type_name": "AWS::Cognito::UserPool", "desired_state": string(text), "properties": string(text)}
	}
	change := map[string]any{"actions": c.actions, "before": nil, "after": nil}
	if c.actions[0] != "create" || len(c.actions) > 1 {
		before := side(c.before)
		if c.properties != nil {
			before["properties"] = c.properties
			before["desired_state"] = `{"DeletionProtection": "INACTIVE"}`
		}
		change["before"] = before
	}
	if c.actions[0] != "delete" || len(c.actions) > 1 {
		change["after"] = side(c.after)
	}
	b, err := json.Marshal(map[string]any{"address": "module.people." + c.typ + ".this", "type": c.typ, "change": change})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func planOf(changes ...string) string {
	return `{"format_version": "1.2", "resource_changes": [` + strings.Join(changes, ",") + `]}`
}

const refusedDeletion = "deletes or replaces a Cognito user pool"

// AWS protects only the pool, so a plan that deletes it stops before its apps and login
// address are gone. What counts is the protection that AWS has now.
func TestCheckDeletions(t *testing.T) {
	t.Parallel()
	const unknown = "the plan does not say"
	for name, c := range map[string]struct {
		change  poolChange
		refused bool
		unknown bool
	}{
		"protected, deleted":               {poolChange{before: "ACTIVE", actions: []string{"delete"}}, true, false},
		"unprotected, deleted":             {poolChange{before: "INACTIVE", actions: []string{"delete"}}, false, false},
		"protected, changed":               {poolChange{before: "ACTIVE", after: "ACTIVE", actions: []string{"update"}}, false, false},
		"protected, replaced":              {poolChange{before: "ACTIVE", after: "ACTIVE", actions: []string{"delete", "create"}}, true, false},
		"protected, replaced, new first":   {poolChange{before: "ACTIVE", after: "ACTIVE", actions: []string{"create", "delete"}}, true, false},
		"replaced by an unprotected one":   {poolChange{before: "ACTIVE", after: "INACTIVE", actions: []string{"delete", "create"}}, true, false},
		"unprotected, replaced":            {poolChange{before: "INACTIVE", after: "ACTIVE", actions: []string{"delete", "create"}}, false, false},
		"protection turned off":            {poolChange{before: "ACTIVE", after: "INACTIVE", actions: []string{"update"}}, false, false},
		"made":                             {poolChange{after: "ACTIVE", actions: []string{"create"}}, false, false},
		"not changed":                      {poolChange{before: "ACTIVE", after: "ACTIVE", actions: []string{"no-op"}}, false, false},
		"left to AWS":                      {poolChange{before: "ACTIVE", actions: []string{"forget"}}, false, false},
		"not said, deleted":                {poolChange{actions: []string{"delete"}}, true, true},
		"not said, changed":                {poolChange{after: "ACTIVE", actions: []string{"update"}}, false, false},
		"a value nobody knows, deleted":    {poolChange{before: "hunter2", actions: []string{"delete"}}, true, true},
		"AWS says more than was asked for": {poolChange{typ: cloudControlType, actions: []string{"delete"}, properties: `{"DeletionProtection": "ACTIVE"}`}, true, false},
		"properties are not JSON":          {poolChange{typ: cloudControlType, actions: []string{"delete"}, properties: "hunter2"}, true, true},
		"properties are not an object":     {poolChange{typ: cloudControlType, actions: []string{"delete"}, properties: `"hunter2"`}, true, true},
	} {
		types := []string{cloudControlType, ordinaryPoolType}
		if c.change.typ != "" {
			types = []string{c.change.typ}
		}
		for _, typ := range types {
			t.Run(name+"/"+typ, func(t *testing.T) {
				s := newSandbox(t, sample())
				c.change.typ = typ
				code, out := s.run("check-deletions.sh", "dev", s.write("p.json", planOf(c.change.json(t))))
				mustNotContain(t, "output", out, "hunter2", "jq:")
				if !c.refused {
					if code != 0 || strings.Contains(out, "::") {
						t.Fatalf("exit %d:\n%s", code, out)
					}
					return
				}
				if code != 1 || strings.Count(out, "::error::") != 1 {
					t.Fatalf("exit %d:\n%s", code, out)
				}
				mustContain(t, "message", out, refusedDeletion, "The plan for dev", "module.people."+typ+".this", "Nothing has been changed", "deletion_protection: false", "deploy", "Then remove")
				if strings.Contains(out, unknown) != c.unknown {
					t.Errorf("says that it does not know = %v, want %v:\n%s", !c.unknown, c.unknown, out)
				}
			})
		}
	}
}

func TestCheckDeletionsLooksAtUserPoolsOnly(t *testing.T) {
	t.Parallel()
	protected := poolChange{typ: cloudControlType, before: "ACTIVE", actions: []string{"delete"}}.json(t)
	for name, c := range map[string]struct {
		plan string
		want []string // nothing: it passes
		not  []string
	}{
		"no changes at all":               {`{"format_version": "1.2"}`, nil, nil},
		"no pool":                         {planJSON, nil, nil},
		"another type of Cloud Control's": {planOf(strings.ReplaceAll(protected, "AWS::Cognito::UserPool", "AWS::Cognito::UserPoolClient")), nil, nil},
		"every one is named, and no other": {planOf(protected,
			strings.ReplaceAll(protected, "module.people", "module.staff"),
			strings.ReplaceAll(poolChange{typ: ordinaryPoolType, before: "INACTIVE", actions: []string{"delete"}}.json(t), "module.people", "module.old")),
			[]string{poolAddress, "module.staff." + cloudControlType + ".this"}, []string{"module.old"}},
		"an address is only text": {planOf(strings.ReplaceAll(protected, "module.people", `module.p[\"a\n::set-env name=X::%0Ay\"]`)), []string{"::error::"}, []string{"\n::set-env", "%0Ay"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			code, out := s.run("check-deletions.sh", "dev", s.write("p.json", c.plan))
			if (code != 0) != (c.want != nil) {
				t.Errorf("exit %d:\n%s", code, out)
			}
			mustContain(t, "output", out, c.want...)
			mustNotContain(t, "output", out, append(c.not, "hunter2")...)
		})
	}
}

// domainChange is one change of a login address, of the pool with that ID.
func domainChange(t *testing.T, pool string, after any, actions ...string) string {
	t.Helper()
	change := map[string]any{"actions": actions, "before": map[string]any{"domain": "demo-dev-people", "user_pool_id": pool}, "after": after}
	if actions[0] == "create" && len(actions) == 1 {
		change["before"] = nil
	}
	b, err := json.Marshal(map[string]any{"address": domainAddress, "type": "aws_cognito_user_pool_domain", "change": change})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const domainAddress = "module.people.aws_cognito_user_pool_domain.this"

// A passkey belongs to a login address. So a new name for a pool, whose address goes with it,
// stops as well, although the pool itself stays.
func TestCheckDeletionsKeepsALoginAddress(t *testing.T) {
	t.Parallel()
	const refusedAddress = "deletes or replaces a login address"
	stays := []string{"no-op"}
	renamed := map[string]any{"domain": "demo-dev-folk", "user_pool_id": "ours"}
	replaced := []string{"delete", "create"}
	for name, c := range map[string]struct {
		pool    poolChange
		id      string // the domain's pool; the one in the plan is "ours"
		after   any
		actions []string
		refused string
		not     string
	}{
		"replaced":                          {poolChange{before: "ACTIVE", after: "ACTIVE", actions: stays}, "ours", renamed, replaced, refusedAddress, refusedDeletion},
		"replaced, new first":               {poolChange{before: "ACTIVE", after: "ACTIVE", actions: stays}, "ours", renamed, []string{"create", "delete"}, refusedAddress, refusedDeletion},
		"deleted":                           {poolChange{before: "ACTIVE", after: "ACTIVE", actions: stays}, "ours", nil, []string{"delete"}, refusedAddress, refusedDeletion},
		"changed in place":                  {poolChange{before: "ACTIVE", after: "ACTIVE", actions: stays}, "ours", renamed, []string{"update"}, refusedAddress, refusedDeletion},
		"the pool changes too":              {poolChange{before: "ACTIVE", after: "ACTIVE", actions: []string{"update"}}, "ours", renamed, replaced, refusedAddress, refusedDeletion},
		"protection goes in the same plan":  {poolChange{before: "ACTIVE", after: "INACTIVE", actions: []string{"update"}}, "ours", renamed, replaced, refusedAddress, refusedDeletion},
		"Terraform lets go of the pool":     {poolChange{before: "ACTIVE", actions: []string{"forget"}}, "ours", nil, []string{"delete"}, refusedAddress, refusedDeletion},
		"nobody knows of a protection":      {poolChange{after: "ACTIVE", actions: stays}, "ours", renamed, replaced, "does not say if its pool is protected", refusedDeletion},
		"the pool is deleted too":           {poolChange{before: "ACTIVE", actions: []string{"delete"}}, "ours", nil, []string{"delete"}, refusedDeletion, refusedAddress},
		"the pool is replaced too":          {poolChange{before: "ACTIVE", after: "ACTIVE", actions: replaced}, "ours", renamed, replaced, refusedDeletion, refusedAddress},
		"no protection":                     {poolChange{before: "INACTIVE", after: "INACTIVE", actions: stays}, "ours", renamed, replaced, "", ""},
		"no protection, and the pool goes":  {poolChange{before: "INACTIVE", actions: []string{"delete"}}, "ours", nil, []string{"delete"}, "", ""},
		"a pool that is not in the plan":    {poolChange{before: "ACTIVE", after: "ACTIVE", actions: stays}, "another", nil, []string{"delete"}, "", ""},
		"no pool said":                      {poolChange{before: "ACTIVE", after: "ACTIVE", actions: stays}, "", nil, []string{"delete"}, "", ""},
		"the same address, changed":         {poolChange{before: "ACTIVE", after: "ACTIVE", actions: stays}, "ours", map[string]any{"domain": "demo-dev-people", "user_pool_id": "ours"}, []string{"update"}, "", ""},
		"not changed":                       {poolChange{before: "ACTIVE", after: "ACTIVE", actions: stays}, "ours", renamed, stays, "", ""},
		"made for a pool that is there now": {poolChange{before: "ACTIVE", after: "ACTIVE", actions: stays}, "ours", renamed, []string{"create"}, "", ""},
	} {
		for _, typ := range []string{cloudControlType, ordinaryPoolType} {
			t.Run(name+"/"+typ, func(t *testing.T) {
				s := newSandbox(t, sample())
				c.pool.typ, c.pool.id = typ, "ours"
				code, out := s.run("check-deletions.sh", "dev", s.write("p.json", planOf(domainChange(t, c.id, c.after, c.actions...), c.pool.json(t))))
				mustNotContain(t, "output", out, "hunter2", "jq:")
				if c.refused == "" {
					if code != 0 || strings.Contains(out, "::") {
						t.Fatalf("exit %d:\n%s", code, out)
					}
					return
				}
				if code != 1 || strings.Count(out, "::error::") != 1 {
					t.Fatalf("exit %d:\n%s", code, out)
				}
				mustContain(t, "message", out, c.refused, "Nothing has been changed")
				mustNotContain(t, "message", out, c.not)
				if c.refused != refusedDeletion {
					mustContain(t, "message", out, refusedAddress, "The plan for dev", domainAddress, "demo-dev-people", "passkey", "change the name back", "deletion_protection: false", "a deployment of its own")
					// A renamed environment starts with an empty state, so this is never the reason.
					mustNotContain(t, "message", out, "environment")
				}
			})
		}
	}
}

// One pool that goes says nothing of the address of another.
func TestCheckDeletionsNamesBoth(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	staff := strings.ReplaceAll(poolChange{typ: cloudControlType, id: "staff", before: "ACTIVE", actions: []string{"delete"}}.json(t), "module.people", "module.staff")
	people := poolChange{typ: cloudControlType, id: "ours", before: "ACTIVE", after: "ACTIVE", actions: []string{"no-op"}}.json(t)
	code, out := s.run("check-deletions.sh", "dev", s.write("p.json", planOf(staff, people, domainChange(t, "ours", nil, "delete"))))
	if code != 1 || strings.Count(out, "::error::") != 2 {
		t.Errorf("exit %d:\n%s", code, out)
	}
	mustContain(t, "messages", out, "module.staff."+cloudControlType+".this", domainAddress)
}

// cdnChange is one change of a CloudFront distribution, with the state's tags before it as JSON.
func cdnChange(address, before, after string, actions ...string) string {
	side := func(tags string) string {
		if tags == "" {
			return "null"
		}
		return `{"id": "hunter2", "tags": ` + tags + `, "tags_all": ` + tags + `}`
	}
	list, _ := json.Marshal(actions)
	return `{"address": "` + address + `", "type": "aws_cloudfront_distribution", "change": {"actions": ` + string(list) + `, "before": ` + side(before) + `, "after": ` + side(after) + `}}`
}

const (
	cdnAddress      = "module.site.aws_cloudfront_distribution.this"
	refusedCDN      = "deletes or replaces a CDN"
	deletableTags   = `{"Purpose": "hunter2", "rdk:deletable": "true"}`
	undeletableTags = `{"Purpose": "hunter2"}`
)

// Terraform turns a CDN off before it asks AWS to delete it. So a plan stops that deletes one
// which the apply role may not delete. The tags that AWS has now count, and not the plan's.
func TestCheckDeletionsKeepsACDN(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change  string
		refused bool
	}{
		"protected, deleted":             {cdnChange(cdnAddress, undeletableTags, "", "delete"), true},
		"protected, replaced":            {cdnChange(cdnAddress, undeletableTags, undeletableTags, "delete", "create"), true},
		"protected, replaced, new first": {cdnChange(cdnAddress, undeletableTags, undeletableTags, "create", "delete"), true},
		"protection off in that plan":    {cdnChange(cdnAddress, undeletableTags, deletableTags, "delete", "create"), true},
		"no tags":                        {cdnChange(cdnAddress, "null", "", "delete"), true},
		"another value":                  {cdnChange(cdnAddress, `{"rdk:deletable": "false"}`, "", "delete"), true},
		"in a module of the user's":      {cdnChange("module.mine.aws_cloudfront_distribution.x", undeletableTags, "", "delete"), true},
		"unprotected, deleted":           {cdnChange(cdnAddress, deletableTags, "", "delete"), false},
		"protection turned off":          {cdnChange(cdnAddress, undeletableTags, deletableTags, "update"), false},
		"changed":                        {cdnChange(cdnAddress, undeletableTags, undeletableTags, "update"), false},
		"made":                           {cdnChange(cdnAddress, "", undeletableTags, "create"), false},
		"not changed":                    {cdnChange(cdnAddress, undeletableTags, undeletableTags, "no-op"), false},
		"left to AWS":                    {cdnChange(cdnAddress, undeletableTags, "", "forget"), false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			code, out := s.run("check-deletions.sh", "dev", s.write("p.json", planOf(c.change)))
			mustNotContain(t, "output", out, "hunter2", "jq:", refusedDeletion)
			if !c.refused {
				if code != 0 || strings.Contains(out, "::") {
					t.Fatalf("exit %d:\n%s", code, out)
				}
				return
			}
			if code != 1 || strings.Count(out, "::error::") != 1 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			mustContain(t, "message", out, refusedCDN, "The plan for dev", ".aws_cloudfront_distribution.", "Nothing has been changed", "turned it off", "deletion_protection: false", "Then remove")
		})
	}
	// Every CDN is named, and what is said of one hides nothing of a pool.
	s := newSandbox(t, sample())
	pool := poolChange{typ: cloudControlType, before: "ACTIVE", actions: []string{"delete"}}.json(t)
	code, out := s.run("check-deletions.sh", "dev", s.write("p.json", planOf(pool, cdnChange(cdnAddress, undeletableTags, "", "delete"), cdnChange("module.old.aws_cloudfront_distribution.this", deletableTags, "", "delete"), cdnChange("module.docs.aws_cloudfront_distribution.this", undeletableTags, "", "delete"))))
	if code != 1 || strings.Count(out, "::error::") != 2 {
		t.Errorf("exit %d:\n%s", code, out)
	}
	mustContain(t, "messages", out, refusedDeletion, poolAddress, cdnAddress+", module.docs.")
	mustNotContain(t, "messages", out, "module.old")
}

// cdnNamed is one change of a CDN from one name to another. "" is no name, and "-" is no CDN.
func cdnNamed(address, tags, was, will string, actions ...string) string {
	side := func(name string) map[string]any {
		if name == "-" {
			return nil
		}
		var t any
		_ = json.Unmarshal([]byte(tags), &t)
		aliases := []string{}
		if name != "" {
			aliases = strings.Split(name, " ")
		}
		return map[string]any{"id": "hunter2", "aliases": aliases, "tags_all": t}
	}
	return change(address, "aws_cloudfront_distribution", side(was), side(will), actions...)
}

const refusedSite = "changes or removes a domain name of a CDN"

// What people installed from a site belongs to its address. So a protected CDN keeps its names.
func TestCheckDeletionsKeepsTheNamesOfACDN(t *testing.T) {
	t.Parallel()
	const app, www = "app.example.com", "www.example.com"
	unknown := func(plan string) string {
		return strings.Replace(plan, `"after":`, `"after_unknown": {"aliases": true}, "after":`, 1)
	}
	for name, c := range map[string]struct {
		change string
		says   string // "" is allowed
	}{
		"added":                       {cdnNamed(cdnAddress, undeletableTags, "", app, "update"), ""},
		"new, with a name":            {cdnNamed(cdnAddress, undeletableTags, "-", app, "create"), ""},
		"the same":                    {cdnNamed(cdnAddress, undeletableTags, app, app, "update"), ""},
		"in other letters":            {cdnNamed(cdnAddress, undeletableTags, app, "App.example.com", "update"), ""},
		"one more":                    {cdnNamed(cdnAddress, undeletableTags, app, app+" "+www, "update"), ""},
		"changed":                     {cdnNamed(cdnAddress, undeletableTags, app, www, "update"), app + ", of " + cdnAddress + ". Nothing"},
		"removed":                     {cdnNamed(cdnAddress, undeletableTags, app, "", "update"), app + ", of " + cdnAddress + ". Nothing"},
		"removed, no tags":            {cdnNamed(cdnAddress, "null", app, "", "update"), app + ", of " + cdnAddress},
		"one of two":                  {cdnNamed(cdnAddress, undeletableTags, app+" "+www, www, "update"), app + ", of " + cdnAddress},
		"both":                        {cdnNamed(cdnAddress, undeletableTags, app+" "+www, "", "update"), app + " and " + www + ", of"},
		"not known":                   {unknown(cdnNamed(cdnAddress, undeletableTags, app, "", "update")), app + ", of " + cdnAddress + " (the plan does not say which it will have)"},
		"not known, and had none":     {unknown(cdnNamed(cdnAddress, undeletableTags, "", "", "update")), ""},
		"removed from the user's own": {cdnNamed("module.mine.aws_cloudfront_distribution.x", undeletableTags, app, "", "update"), app + ", of module.mine."},
		"changed, without protection": {cdnNamed(cdnAddress, deletableTags, app, www, "update"), ""},
		"removed, without protection": {cdnNamed(cdnAddress, deletableTags, app, "", "update"), ""},
		"deleted, without protection": {cdnNamed(cdnAddress, deletableTags, app, "-", "delete"), ""},
		"left to AWS":                 {cdnNamed(cdnAddress, undeletableTags, app, "-", "forget"), ""},
		"removed in the plan that ends the protection": {strings.Replace(cdnNamed(cdnAddress, undeletableTags, app, "", "update"), `"after":{"aliases":[]`, `"after":{"tags":{"rdk:deletable":"true"},"aliases":[]`, 1), app + ", of"},
	} {
		s := newSandbox(t, sample())
		code, out := s.run("check-deletions.sh", "dev", s.write("p.json", planOf(c.change)))
		mustNotContain(t, name, out, "hunter2", "jq:", refusedCDN)
		if c.says == "" {
			if code != 0 || strings.Contains(out, "::") {
				t.Errorf("%s: exit %d:\n%s", name, code, out)
			}
			continue
		}
		if code != 1 || strings.Count(out, "::error::") != 1 {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
		mustContain(t, name, out, refusedSite, c.says, "The plan for dev", "installed", "two deployments", "deletion_protection: false", "Then make this change again")
	}
	// One that is deleted is said to be deleted, and hides nothing of another.
	s := newSandbox(t, sample())
	code, out := s.run("check-deletions.sh", "dev", s.write("p.json", planOf(cdnNamed(cdnAddress, undeletableTags, app, "-", "delete"), cdnNamed("module.docs.aws_cloudfront_distribution.this", undeletableTags, www, "", "update"))))
	if code != 1 || strings.Count(out, "::error::") != 2 {
		t.Errorf("exit %d:\n%s", code, out)
	}
	mustContain(t, "messages", out, refusedCDN, refusedSite, "protection: "+www+", of module.docs.")
	mustNotContain(t, "messages", out, app)
}

// A plan that can't be read says nothing about pools, so it does not pass.
func TestCheckDeletionsRefusesWhatIsNoPlan(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"empty": "", "cut short": `{"format_version": "1.2", "hunter2`, "not a plan": `{"resource_changes": []}`, "a list": `["hunter2"]`,
		"changes of another form": `{"format_version": "1.2", "resource_changes": "hunter2"}`,
		"actions of another form": `{"format_version": "1.2", "resource_changes": [{"change": {"actions": "hunter2"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			code, out := s.run("check-deletions.sh", "dev", s.write("p.json", text))
			if code != 1 {
				t.Errorf("exit %d", code)
			}
			mustContain(t, "message", out, "::error::", "cannot read the plan for dev", "Nothing has been changed")
			mustNotContain(t, "message", out, "hunter2", "jq:")
		})
	}
}

// noPlansLeft checks that no plan is left on the runner, as it can hold sensitive values.
func noPlansLeft(t *testing.T, s *sandbox) {
	t.Helper()
	for _, pattern := range []string{"*.tfplan", "rdk-plan-*.json", "rdk-apply-*"} {
		left, err := filepath.Glob(filepath.Join(s.tmp, pattern))
		if err != nil {
			t.Fatal(err)
		}
		if len(left) != 0 {
			t.Errorf("left behind: %q", left)
		}
	}
}

func TestApplyStopsBeforeAProtectedPoolIsDeleted(t *testing.T) {
	t.Parallel()
	for protection, refused := range map[string]bool{"ACTIVE": true, "INACTIVE": false} {
		t.Run(protection, func(t *testing.T) {
			s := newSandbox(t, sample())
			s.set("FAKE_PLAN_JSON=" + s.write("p.json", planOf(poolChange{typ: cloudControlType, before: protection, actions: []string{"delete"}}.json(t))))
			code, out := s.run("apply.sh", "dev")
			if (code != 0) != refused || strings.Contains(out, refusedDeletion) != refused {
				t.Errorf("exit %d:\n%s", code, out)
			}
			if strings.Contains(s.log(), "terraform apply") == refused {
				t.Errorf("calls:\n%s", s.log())
			}
			mustNotContain(t, "output", out, "hunter2")
			noPlansLeft(t, s)
		})
	}
}

func TestNoPlanIsLeftAfterAFailure(t *testing.T) {
	t.Parallel()
	for _, script := range []string{"apply.sh", "plan.sh"} {
		for _, step := range []string{"plan", "show", "apply"} {
			if script == "plan.sh" && step == "apply" {
				continue
			}
			t.Run(script+" "+step, func(t *testing.T) {
				s := newSandbox(t, sample())
				s.set("FAKE_TF_FAIL="+step, "FAKE_TF_STATUS=3", "FAKE_TF_STDERR="+s.write("stderr", "Error: no\n"))
				if code, out := s.run(script, "dev"); code != 3 {
					t.Errorf("exit %d, want terraform's 3:\n%s", code, out)
				}
				if step != "apply" {
					mustNotContain(t, "calls", s.log(), "terraform apply")
				}
				noPlansLeft(t, s)
			})
		}
	}
}

// The plan that a deployment makes is made with the apply role, so what is said of a refusal
// is about that one.
func TestAdviceAboutAnAppliesOwnPlan(t *testing.T) {
	t.Parallel()
	const refused = "Error: reading it: api error AccessDenied: User: u is not authorized to perform: events:DescribeRule on resource: r because no identity-based policy allows it\n\n  with module.jobs.x.y,\n"
	s := newSandbox(t, sample())
	s.set("FAKE_TF_FAIL=plan", "FAKE_TF_STDERR="+s.write("stderr", refused))
	s.write("rdk-managed/terraform/main.tf.json", `{"module": {}}`)
	_, out := s.run("apply.sh", "dev")
	mustContain(t, "a definition that is gone", out, "definition jobs is gone")

	s.write("rdk-managed/terraform/main.tf.json", `{"module": {"jobs": {}}}`)
	s.write("terraform/jobs/main.tf", "")
	_, out = s.run("apply.sh", "dev")
	mustContain(t, "the advice", out, "The deploy role may not do events:DescribeRule")
	mustNotContain(t, "the advice", out, "The plan role")
}

// A pull request's plan fails too, and people still see what it would do.
func TestPlanOfAProtectedPoolsDeletionFailsWithItsSummary(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	s.set("FAKE_PLAN_JSON="+s.write("p.json", planOf(poolChange{typ: cloudControlType, before: "ACTIVE", actions: []string{"delete"}}.json(t))),
		"GH_TOKEN=x", "PR_NUMBER=12", "GITHUB_RUN_ID=777", "FAKE_COMMENTS="+s.write("comments.json", "[]"))
	code, out := s.run("plan.sh", "dev")
	if code != 1 {
		t.Errorf("exit %d", code)
	}
	mustContain(t, "message", out, refusedDeletion)
	mustContain(t, "summary", s.file(filepath.Join(s.tmp, "rdk-plan-dev.md")), "- `"+poolAddress+"` (destroy)")
	noPlansLeft(t, s)

	// The step that comments a plan does not run after a failure. This one does.
	if code, out := s.run("plan-failed.sh", "dev"); code != 0 || strings.Contains(out, "::warning::") {
		t.Fatalf("plan-failed.sh: %d\n%s", code, out)
	}
	body := s.file(s.calls + ".body")
	mustContain(t, "comment", body, "<!-- rdk-plan:dev -->\n### Plan for `dev`\n\nThe plan failed: see https://github.com/Acme-Org/acme/actions/runs/777", "- `"+poolAddress+"` (destroy)")
	if n := strings.Count(body, "### Plan for"); n != 1 {
		t.Errorf("%d headings:\n%s", n, body)
	}
	if _, err := os.Stat(filepath.Join(s.repo, "rdk-managed", "pipeline", "check-deletions.sh")); err != nil {
		t.Error(err)
	}
}

// AWS makes and deletes one subscriber of an event bus at a time. Where Terraform has no order of its own for that, it does one
// thing at a time.
func TestApplyDeletesSubscribersOneAtATime(t *testing.T) {
	t.Parallel()
	change := func(typ, cloudType string, actions ...string) string {
		is := fmt.Sprintf(`{"type_name": %q}`, cloudType)
		before, after := is, is
		if actions[0] == "create" {
			before = "null"
		}
		if actions[len(actions)-1] == "delete" {
			after = "null"
		}
		b, _ := json.Marshal(actions)
		return fmt.Sprintf(`{"address": "module.x.%s.%s", "type": %q, "change": {"actions": %s, "before": %s, "after": %s}}`, typ, strings.Join(actions, "_"), typ, b, before, after)
	}
	subscriber := func(actions ...string) string {
		return change(cloudControlType, "AWS::EventsV2::Subscriber", actions...)
	}
	const bus = "aws_eventbridgev2_event_bus"
	for name, c := range map[string]struct {
		plan string
		one  bool
	}{
		"nothing":                      {planOf(), false},
		"some new":                     {planOf(subscriber("create"), subscriber("create"), change(bus, "", "update")), false},
		"some changed":                 {planOf(subscriber("update"), subscriber("update")), false},
		"one gone":                     {planOf(subscriber("delete"), subscriber("no-op"), change("aws_sqs_queue", "", "delete")), false},
		"one replaced":                 {planOf(subscriber("delete", "create")), false},
		"two gone":                     {planOf(subscriber("delete"), subscriber("delete")), true},
		"one gone and one new":         {planOf(subscriber("create"), subscriber("delete")), true},
		"one replaced and one changed": {planOf(subscriber("delete", "create"), subscriber("update")), true},
		"one gone and a bus changed":   {planOf(change(bus, "", "update"), subscriber("delete")), true},
		"another type of thing":        {planOf(change(cloudControlType, "AWS::S3::Bucket", "delete"), change(cloudControlType, "AWS::S3::Bucket", "delete")), false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			s.set("FAKE_PLAN_JSON=" + s.write("p.json", c.plan))
			code, out := s.run("apply.sh", "dev")
			if code != 0 || strings.Contains(s.log(), " -lock-timeout=10m -parallelism=1 "+s.tmp) != c.one || strings.Contains(out, "one after another") != c.one {
				t.Errorf("exit %d:\n%s\n%s", code, out, s.log())
			}
		})
	}
}
