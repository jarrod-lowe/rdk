package classification

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

func environment(name, typ string) parse.Definition {
	return parse.Definition{Kind: "environment", Name: name, File: name + ".yaml", Attrs: m{"name": name, "type": typ}}
}

// deployed is a deployment with the Region of each of its environments, such as "dev ap-southeast-2". A name with a
// star has a domain name of its own there.
func deployed(file string, envs ...string) deployment.Deployment {
	out := deployment.Deployment{File: file, Environments: map[string]deployment.DeployedEnvironment{}}
	for _, e := range envs {
		name, region, _ := strings.Cut(e, " ")
		name, named := strings.CutSuffix(name, "*")
		zone := deployment.DNSZone{Type: deployment.ZoneNone}
		if named {
			zone.Type = deployment.ZoneRoute53
		}
		out.Environments[name] = deployment.DeployedEnvironment{Region: region, DNSZones: map[string]deployment.DNSZone{"main": zone}}
	}
	return out
}

func with(d parse.Definition, more m) parse.Definition {
	maps.Copy(d.Attrs, more)
	return d
}

// rules is a policy with the classification protected, whose rules these are, beside one that may be anywhere.
func ours(rules m) parse.Definition {
	class := m{"description": "Mail", "regions": []string{"ap-southeast-2", "ap-southeast-4"}}
	maps.Copy(class, rules)
	return data("ours", m{"classifications": m{"protected": class, "internal": m{"description": "Counts", "regions": "anywhere"}}})
}

func accepts(resource, finding, level string, regions any) m {
	e := m{"resource": resource, "finding": finding, "level": level, "reason": "There is a good reason for it"}
	if regions != nil {
		e["accepted_regions"] = regions
	}
	return e
}

func levels(finding, project, kind, level string, exceptions ...m) parse.Definition {
	out := m{}
	if project != "" {
		out["findings"] = m{finding: project}
	}
	if kind != "" {
		out["findings_by_kind"] = m{kind: m{finding: level}}
	}
	if len(exceptions) > 0 {
		out["exceptions"] = exceptions
	}
	return data("levels", out)
}

func handled(t *testing.T, defs []parse.Definition, deps ...deployment.Deployment) []diag.Diagnostic {
	t.Helper()
	table, ds := Resolve(defs)
	if len(Mistakes(ds)) > 0 {
		t.Fatalf("%+v", ds)
	}
	given, ds := settings.Resolve(defs)
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	return table.Handling(defs, given, deps)
}

type handlingCase struct {
	defs []parse.Definition
	deps []deployment.Deployment
	want []string // as said has them
	says []string // of the first, in its summary or its hint
}

func checkHandling(t *testing.T, cases map[string]handlingCase) {
	t.Helper()
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ds := handled(t, tc.defs, tc.deps...)
			if got := said(ds); !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q: %+v", got, tc.want, ds)
			}
			for _, says := range tc.says {
				if !strings.Contains(ds[0].Summary+"\n"+ds[0].Hint, says) {
					t.Errorf("%q does not say %q", ds[0].Summary+"\n"+ds[0].Hint, says)
				}
			}
		})
	}
}

const (
	outsideFiles = " files.yaml data_classification"
	sydney       = "dev ap-southeast-2"
	dublin       = "dev eu-west-1"
)

func TestWhereDataIs(t *testing.T) {
	dev, prod := environment("dev", "dev"), environment("prod", "prod")
	files := func() parse.Definition { return resource("s3-bucket", "files", "protected") }
	model := func(attrs m) parse.Definition {
		return with(resource("ai-model", "writer", "protected"), attrs)
	}
	site := func(class string) parse.Definition { return resource("cdn", "site", class) }
	one := func(envs ...string) []deployment.Deployment {
		return []deployment.Deployment{deployed("d.yaml", envs...)}
	}
	defs := func(more ...parse.Definition) []parse.Definition {
		return append([]parse.Definition{ours(nil), dev}, more...)
	}
	asks := func(d parse.Definition, to string, stated ...string) parse.Definition {
		for _, class := range stated {
			d.Connections = append(d.Connections, parse.Connection{Target: to, Stated: &schema.DataStatement{Class: class}})
		}
		return d
	}
	checkHandling(t, map[string]handlingCase{
		"where it may be":             {defs: defs(files()), deps: one(sydney)},
		"a project with no class":     {defs: []parse.Definition{dev, resource("s3-bucket", "files", "")}, deps: one(dublin)},
		"anywhere":                    {defs: defs(resource("s3-bucket", "files", "internal")), deps: one(dublin)},
		"no classification":           {defs: defs(resource("s3-bucket", "files", "")), deps: one(dublin)},
		"no data":                     {defs: defs(resource("schedule", "nightly", "")), deps: one(dublin)},
		"no deployment yet":           {defs: defs(files())},
		"no environment yet":          {defs: []parse.Definition{ours(nil), files()}},
		"a deployment without it":     {defs: append(defs(files()), prod), deps: one("prod ap-southeast-4")},
		"the environment's Region":    {defs: defs(files()), deps: one(dublin), want: []string{"outside-regions error" + outsideFiles}, says: []string{`"files" (kind "s3-bucket") is protected, which may be only in ap-southeast-2 and ap-southeast-4 (ours.yaml), and its data is in eu-west-1 in dev, by d.yaml`, "change it there if nothing is deployed yet", "add that to its regions", "accepted_regions: [eu-west-1]"}},
		"one environment of two":      {defs: append(defs(files()), prod), deps: one(sydney, "prod us-east-1"), want: []string{"outside-regions error" + outsideFiles}, says: []string{"is in us-east-1 in prod, by d.yaml"}},
		"two environments, one place": {defs: append(defs(files()), prod), deps: one(dublin, "prod eu-west-1"), want: []string{"outside-regions error" + outsideFiles}, says: []string{"in dev and prod, by d.yaml"}},
		"two places":                  {defs: append(defs(files()), prod), deps: one(dublin, "prod us-east-1"), want: []string{"outside-regions error" + outsideFiles, "outside-regions error" + outsideFiles}},
		"one deployment of two": {defs: defs(files()), deps: []deployment.Deployment{deployed("a.yaml", sydney), deployed("b.yaml", dublin)},
			want: []string{"outside-regions error" + outsideFiles}, says: []string{"in dev, by b.yaml"}},

		"a model elsewhere":                              {defs: defs(model(m{"model": "amazon.rerank-v1:0", "region": "us-west-2"})), deps: one(sydney), want: []string{"outside-regions error writer.yaml region"}, says: []string{"its data is in us-west-2", "move it to one of those Regions"}},
		"the same, not deployed":                         {defs: defs(model(m{"model": "amazon.rerank-v1:0", "region": "us-west-2"})), want: []string{"outside-regions error writer.yaml region"}},
		"a model in a good place, called from a bad one": {defs: defs(model(m{"model": "amazon.rerank-v1:0", "region": "ap-southeast-4"})), deps: one(dublin)},
		"a model of a geography":                         {defs: defs(model(m{"model": "au.anthropic.claude-haiku-4-5-20251001-v1:0"})), deps: one(sydney)},
		"a model of the world": {defs: defs(model(m{"model": "global.anthropic.claude-haiku-4-5-20251001-v1:0"})), deps: one(sydney),
			want: []string{"outside-regions error writer.yaml model"}, says: []string{"its data goes to any Region in the world", "accepted_regions: anywhere"}},

		"a CDN": {defs: defs(site("protected")), deps: one(sydney), want: []string{"outside-regions error site.yaml data_classification"}, says: []string{"its data is kept all over the world", "give it a classification that may be anywhere"}},
		"tests on GitHub": {defs: defs(resource("deploy-tests", "smoke", "protected"), resource("browser-tests", "looks", "protected")),
			want: []string{"outside-regions error looks.yaml data_classification", "outside-regions error smoke.yaml data_classification"}, says: []string{"its data goes to GitHub's machines"}},

		"no classification, and data of one": {defs: defs(model(m{"data_classification": nil, "model": "amazon.rerank-v1:0", "region": "us-west-2"}), asks(resource("lambda", "ask", "protected"), "writer", "protected")), deps: one(sydney),
			want: []string{"outside-regions error writer.yaml region"}, says: []string{`"writer" (kind "ai-model") has no classification, and what is said of its connections gives it data that is protected`}},
		"its own classification, and data of another": {defs: defs(model(m{"data_classification": "internal", "model": "amazon.rerank-v1:0", "region": "us-west-2"}), asks(resource("lambda", "ask", "protected"), "writer", "protected")), deps: one(sydney)},
	})
}

func TestTheLevelsOfWhereDataIs(t *testing.T) {
	const finding = "outside_regions"
	dev := environment("dev", "dev")
	one := []deployment.Deployment{deployed("d.yaml", dublin)}
	model := with(resource("ai-model", "writer", "protected"), m{"model": "amazon.rerank-v1:0", "region": "us-west-2"})
	profile := with(resource("ai-model", "writer", "protected"), m{"model": "au.anthropic.claude-haiku-4-5-20251001-v1:0"})
	defs := func(policies parse.Definition, more ...parse.Definition) []parse.Definition {
		return append([]parse.Definition{ours(nil), dev, policies}, more...)
	}
	files, api := resource("s3-bucket", "files", "protected"), resource("lambda", "api", "protected")
	const unused = "finding-level-unused error levels.yaml exceptions[0]"
	checkHandling(t, map[string]handlingCase{
		"a warning for the project": {defs: defs(levels(finding, "warning", "", ""), files), deps: one, want: []string{"outside-regions warning" + outsideFiles}},
		"nothing for the project":   {defs: defs(levels(finding, "ignore", "", ""), files), deps: one},
		"a warning for the kind":    {defs: defs(levels(finding, "", "s3-bucket", "warning"), files), deps: one, want: []string{"outside-regions warning" + outsideFiles}},
		"an error for the kind":     {defs: defs(levels(finding, "ignore", "s3-bucket", "error"), files), deps: one, want: []string{"outside-regions error" + outsideFiles}},
		"another finding's level":   {defs: defs(levels("tls_too_old", "ignore", "", ""), files), deps: one, want: []string{"outside-regions error" + outsideFiles}},

		"an exception":                  {defs: defs(levels(finding, "", "", "", accepts("files", finding, "ignore", []string{"eu-west-1"})), files), deps: one},
		"an exception that warns":       {defs: defs(levels(finding, "", "", "", accepts("files", finding, "warning", []string{"eu-west-1"})), files), deps: one, want: []string{"outside-regions warning" + outsideFiles}},
		"an exception that is stricter": {defs: defs(levels(finding, "ignore", "", "", accepts("files", finding, "error", nil)), files), deps: one, want: []string{"outside-regions error" + outsideFiles}},
		"an exception for another Region": {defs: defs(levels(finding, "", "", "", accepts("files", finding, "ignore", []string{"us-west-2"})), files), deps: one,
			want: []string{"outside-regions error" + outsideFiles, unused}, says: []string{"Its exception (exceptions[0] in levels.yaml) accepts us-west-2, and not this: that takes accepted_regions: [eu-west-1]"}},
		"for more Regions than it needs": {defs: defs(levels(finding, "", "", "", accepts("files", finding, "ignore", []string{"eu-west-1", "us-west-2"})), files), deps: one,
			want: []string{unused}, says: []string{"its accepted_regions has us-west-2", `"files" has no data there`}},
		"for one that is allowed": {defs: defs(levels(finding, "", "", "", accepts("files", finding, "ignore", []string{"eu-west-1", "ap-southeast-4"})), files), deps: one,
			want: []string{unused}, says: []string{"has ap-southeast-4, which the classification of \"files\" allows"}},
		"before anything is deployed": {defs: defs(levels(finding, "", "", "", accepts("files", finding, "ignore", []string{"eu-west-1"})), files)},
		"a stricter one, for nothing": {defs: defs(levels(finding, "ignore", "", "", accepts("files", finding, "error", nil)), files), deps: []deployment.Deployment{deployed("d.yaml", sydney)}, want: []string{unused}, says: []string{"in no Region that its classification does not allow"}},
		"for data that may be anywhere": {defs: defs(levels(finding, "", "", "", accepts("files", finding, "ignore", []string{"eu-west-1"})), resource("s3-bucket", "files", "internal")), deps: one,
			want: []string{unused}, says: []string{"lists no Regions"}},
		"for what has no classification": {defs: defs(levels(finding, "", "", "", accepts("files", finding, "ignore", []string{"eu-west-1"})), resource("s3-bucket", "files", "")), deps: one,
			want: []string{unused}, says: []string{"or it has none"}},

		"anywhere for a CDN":      {defs: defs(levels(finding, "", "", "", accepts("site", finding, "ignore", "anywhere")), resource("cdn", "site", "protected")), deps: one},
		"a Region for a CDN":      {defs: defs(levels(finding, "", "", "", accepts("site", finding, "ignore", []string{"us-east-1"})), resource("cdn", "site", "protected")), deps: one, want: []string{"outside-regions error site.yaml data_classification", unused}},
		"anywhere for the others": {defs: defs(levels(finding, "", "", "", accepts("files", finding, "ignore", "anywhere")), files), deps: one, want: []string{"outside-regions error" + outsideFiles, unused}},
		"a model":                 {defs: defs(levels(finding, "", "", "", accepts("writer", finding, "ignore", []string{"us-west-2"})), model), deps: one},

		// AWS alone knows these Regions, and a function's role may need any.
		"a model of a geography":             {defs: defs(levels(finding, "", "", "", accepts("writer", finding, "ignore", []string{"us-west-2"})), profile), deps: []deployment.Deployment{deployed("d.yaml", sydney)}},
		"a stricter one for such a model":    {defs: defs(levels(finding, "warning", "", "", accepts("writer", finding, "error", nil)), profile), deps: []deployment.Deployment{deployed("d.yaml", sydney)}},
		"a function that calls AWS there":    {defs: defs(levels(finding, "", "", "", accepts("api", finding, "ignore", []string{"us-west-2"})), api), deps: []deployment.Deployment{deployed("d.yaml", sydney)}},
		"a function, where it may be anyway": {defs: defs(levels(finding, "", "", "", accepts("api", finding, "ignore", []string{"ap-southeast-4"})), api), deps: []deployment.Deployment{deployed("d.yaml", sydney)}, want: []string{unused}},
	})
}

func TestHowOldTLSMayBe(t *testing.T) {
	const finding = "tls_too_old"
	dev, prod := environment("dev", "dev"), environment("prod", "prod")
	zone := parse.Definition{Kind: "dns-zone", Name: "main", File: "main.yaml", Attrs: m{"name": "main"}}
	site := func(connected bool) parse.Definition {
		d := with(resource("cdn", "site", "internal"), nil)
		if connected {
			d.Connections = []parse.Connection{{Target: "main"}}
		}
		return d
	}
	defs := func(tls string, more ...parse.Definition) []parse.Definition {
		p := ours(m{"minimum_tls": tls})
		p.Attrs["classifications"].(m)["internal"].(m)["minimum_tls"] = tls
		return append([]parse.Definition{p, dev, zone}, more...)
	}
	one := func(envs ...string) []deployment.Deployment {
		return []deployment.Deployment{deployed("d.yaml", envs...)}
	}
	const old, unused = "tls-too-old error site.yaml data_classification", "finding-level-unused error levels.yaml exceptions[0]"
	checkHandling(t, map[string]handlingCase{
		"no rule":                          {defs: []parse.Definition{ours(nil), dev, site(false)}, deps: one(sydney)},
		"a CDN with no name":               {defs: defs("1.2", site(false)), deps: one(sydney), want: []string{old}, says: []string{"needs TLS 1.2 or newer (ours.yaml), and it accepts TLS 1.0", "give it a domain name", "add an exception for tls_too_old"}},
		"a CDN with a name":                {defs: defs("1.2", site(true)), deps: one("dev* ap-southeast-2")},
		"a CDN that asks, with none there": {defs: append(defs("1.2", site(true)), prod), deps: one("dev ap-southeast-2", "prod* ap-southeast-2"), want: []string{old}, says: []string{"accepts TLS 1.0 in dev"}},
		"before anything is deployed":      {defs: defs("1.2", site(true))},
		"the newest":                       {defs: defs("1.3", resource("s3-bucket", "files", "protected")), deps: one(sydney), want: []string{"tls-too-old error" + outsideFiles}, says: []string{"AWS has no setting for it here", "lower its minimum_tls"}},
		"tests, which nobody connects to":  {defs: defs("1.3", resource("deploy-tests", "smoke", "internal")), deps: one(sydney)},
		"custom Terraform":                 {defs: defs("1.3", resource("terraform", "mine", "protected")), deps: one(sydney)},
		"a warning for the project":        {defs: defs("1.2", site(false), levels(finding, "warning", "", "")), deps: one(sydney), want: []string{"tls-too-old warning site.yaml data_classification"}},
		"nothing for the kind":             {defs: defs("1.2", site(false), levels(finding, "", "cdn", "ignore")), deps: one(sydney)},
		"an exception":                     {defs: defs("1.2", site(false), levels(finding, "", "", "", accepts("site", finding, "ignore", nil))), deps: one(sydney)},
		"an exception for nothing":         {defs: defs("1.2", site(true), levels(finding, "", "", "", accepts("site", finding, "ignore", nil))), deps: one("dev* ap-southeast-2"), want: []string{unused}},
		"the same, before a deployment":    {defs: defs("1.2", site(true), levels(finding, "", "", "", accepts("site", finding, "ignore", nil)))},
	})
}

// logPolicy has an entry for each number of days, and may have a default.
func logPolicy(byDefault any, entries ...int) parse.Definition {
	logs, attrs := m{}, m{"name": "house"}
	for _, days := range entries {
		logs[fmt.Sprint("for-", days)] = m{"keep_days": m{"default": days}}
	}
	attrs["logs"] = logs
	if byDefault != nil {
		attrs["defaults"] = m{"log": byDefault}
	}
	return parse.Definition{Kind: "policy/logs", Name: "house", File: "house.yaml", Attrs: attrs}
}

func recording(name, entry string, stated *schema.DataStatement) *parse.Recording {
	return &parse.Recording{Policy: entry, Stated: stated, Place: schema.Place{Line: 4, Field: "connections." + name + "[0]"}}
}

func TestHowLongLogsAreKept(t *testing.T) {
	const finding = "logs_kept_too_long"
	dev, prod := environment("dev", "dev"), environment("prod", "prod")
	api := func(days int) parse.Definition {
		d := resource("lambda", "api", "protected")
		if days > 0 {
			d.Logs = recording("$logs", fmt.Sprint("for-", days), nil)
		}
		return d
	}
	says := func(d parse.Definition, class string) parse.Definition {
		d.Logs = recording("$logs", "", &schema.DataStatement{Class: class})
		return d
	}
	table := func(sends bool) parse.Definition {
		d := resource("dynamodb-table", "rows", "protected")
		if sends {
			d.Attrs["events sent"] = []events.Sent{{}} // as its connections do
		}
		return d
	}
	job := func(typ string) parse.Definition {
		d := resource("stepfunction", "job", "protected")
		d.Attrs["type"] = typ
		return d
	}
	defs := func(days int, more ...parse.Definition) []parse.Definition {
		return append([]parse.Definition{ours(m{"maximum_log_retention_days": days}), dev, prod}, more...)
	}
	all := logPolicy(nil, 30, 90, 365)
	house := logPolicy(m{"default": "for-7", "prod": "for-365"}, 7, 365)
	one := []deployment.Deployment{deployed("d.yaml", sydney, "prod ap-southeast-2")}
	const byDefault, named, unused = "logs-kept-too-long error api.yaml data_classification", "logs-kept-too-long error api.yaml connections.$logs[0]", "finding-level-unused error levels.yaml exceptions[0]"
	checkHandling(t, map[string]handlingCase{
		"no rule":                      {defs: []parse.Definition{ours(nil), dev, api(365), all}, deps: one},
		"as long as it may":            {defs: defs(30, api(30), all), deps: one},
		"rdk's own default":            {defs: defs(14, api(0)), deps: one, want: []string{byDefault}, says: []string{"whose logs may be kept for 14 days at most (ours.yaml), and the function's log is kept for 30 days", "whose keep_days is 14 or less, with log_policy under $logs"}},
		"too long":                     {defs: defs(20, api(90), all), deps: one, want: []string{named}, says: []string{"kept for 90 days, by house.yaml", "keep_days is 14 or less"}},
		"before a deployment":          {defs: defs(30, api(90), all), want: []string{named}},
		"by a policy, in one":          {defs: defs(30, api(0), house), deps: one, want: []string{byDefault}, says: []string{"is kept for 365 days in prod, by house.yaml"}},
		"an API":                       {defs: defs(7, resource("http-api", "core", "protected")), deps: one, want: []string{"logs-kept-too-long error core.yaml data_classification"}, says: []string{"the log of requests"}},
		"what has no log":              {defs: defs(1, resource("s3-bucket", "files", "protected"), table(false)), deps: one},
		"a warning for the kind":       {defs: defs(14, api(0), levels(finding, "", "lambda", "warning")), deps: one, want: []string{"logs-kept-too-long warning api.yaml data_classification"}},
		"nothing for the project":      {defs: defs(14, api(0), levels(finding, "ignore", "", "")), deps: one},
		"an exception":                 {defs: defs(14, api(0), levels(finding, "", "", "", accepts("api", finding, "ignore", nil))), deps: one},
		"an exception for nothing":     {defs: defs(30, api(0), levels(finding, "", "", "", accepts("api", finding, "ignore", nil))), want: []string{unused}},
		"an express job's errors":      {defs: defs(14, job("express")), deps: one, want: []string{"logs-kept-too-long error job.yaml data_classification"}, says: []string{"the log of its errors is kept for 30 days"}},
		"a standard job has none":      {defs: defs(14, job("standard")), deps: one},
		"what sends events":            {defs: defs(14, table(true), resource("event-bus", "events", "internal")), deps: one, want: []string{"logs-kept-too-long error rows.yaml data_classification"}, says: []string{"the log of what sends its events is kept for 30 days"}},
		"tests that run on a schedule": {defs: defs(14, resource("scheduled-tests", "watch", "protected")), deps: one, want: []string{"logs-kept-too-long error watch.yaml data_classification"}, says: []string{"the tests' log is kept for 30 days", "with log_policy under $logs"}},
		// The rule is that of the classification that the log has.
		"a log of a lower classification":       {defs: defs(14, says(api(0), "internal")), deps: one},
		"one of a higher classification":        {defs: defs(14, says(resource("lambda", "api", "internal"), "protected")), deps: one, want: []string{named}, says: []string{`what "api" (kind "lambda") logs is protected, whose logs may be kept for 14 days at most`}},
		"an exception for the log's":            {defs: defs(14, says(resource("lambda", "api", "internal"), "protected"), levels(finding, "", "", "", accepts("api", finding, "ignore", nil))), deps: one},
		"an exception that a log needs no more": {defs: defs(14, says(api(0), "internal"), levels(finding, "", "", "", accepts("api", finding, "ignore", nil))), deps: one, want: []string{unused}},
	})
}

// A log and traces are in the environment's Region, which their own classification has to allow.
func TestWhereLogsOfAnotherClassificationAre(t *testing.T) {
	api := resource("lambda", "api", "internal")
	api.Logs = recording("$logs", "", &schema.DataStatement{Class: "protected"})
	far := []deployment.Deployment{deployed("d.yaml", "dev us-east-1")}
	defs := []parse.Definition{ours(nil), environment("dev", "dev"), api}
	accept := func(region string) []parse.Definition {
		return append(slices.Clone(defs), levels("outside_regions", "", "", "", accepts("api", "outside_regions", "ignore", []string{region})))
	}
	checkHandling(t, map[string]handlingCase{
		"there":              {defs: defs, deps: []deployment.Deployment{deployed("d.yaml", sydney)}},
		"somewhere else":     {defs: defs, deps: far, want: []string{"outside-regions error api.yaml data_classification"}, says: []string{`what "api" (kind "lambda") logs is protected, which may be only in`, "its data is in us-east-1 in dev"}},
		"with an exception":  {defs: accept("us-east-1"), deps: far},
		"one for no purpose": {defs: accept("ap-southeast-2"), deps: []deployment.Deployment{deployed("d.yaml", sydney)}, want: []string{"finding-level-unused error levels.yaml exceptions[0]"}},
	})
}

// AWS keeps traces for 30 days, and nobody can change that. So a rule for fewer is a rule for none.
func TestHowLongTracesAreKept(t *testing.T) {
	const finding = "traces_kept_too_long"
	dev, prod := environment("dev", "dev"), environment("prod", "prod")
	function := func(class, entry, stated string) parse.Definition {
		d := resource("lambda", "api", class)
		if entry+stated != "" {
			d.Traces = recording("$traces", entry, nil)
		}
		if stated != "" {
			d.Traces.Stated = &schema.DataStatement{Class: stated}
		}
		return d
	}
	never := parse.Definition{Kind: "policy/traces", Name: "house", File: "house.yaml", Attrs: m{"name": "house", "traces": m{"never": m{"record": m{"default": false}}}}}
	notInProd := never
	notInProd.Attrs = m{"name": "house", "traces": never.Attrs["traces"], "defaults": m{"trace": m{"prod": "never"}}}
	defs := func(days int, more ...parse.Definition) []parse.Definition {
		return append([]parse.Definition{ours(m{"maximum_trace_retention_days": days}), dev, prod}, more...)
	}
	one := []deployment.Deployment{deployed("d.yaml", sydney, "prod ap-southeast-2")}
	const byDefault, named, unused = "traces-kept-too-long error api.yaml data_classification", "traces-kept-too-long error api.yaml connections.$traces[0]", "finding-level-unused error levels.yaml exceptions[0]"
	plain := function("protected", "", "")
	checkHandling(t, map[string]handlingCase{
		"no rule":                        {defs: []parse.Definition{ours(nil), dev, plain}, deps: one},
		"as long as AWS keeps them":      {defs: defs(30, plain), deps: one},
		"longer":                         {defs: defs(90, plain), deps: one},
		"shorter":                        {defs: defs(29, plain), deps: one, want: []string{byDefault}, says: []string{"whose traces may be kept for 29 days at most (ours.yaml), and traces are recorded, which AWS keeps for 30 days", "record: false, with trace_policy under $traces"}},
		"before a deployment":            {defs: defs(7, plain), want: []string{byDefault}},
		"none recorded":                  {defs: defs(7, function("protected", "never", ""), never), deps: one},
		"none recorded in one":           {defs: defs(7, plain, notInProd), deps: one, want: []string{byDefault}, says: []string{"traces are recorded in dev, which"}},
		"of a lower classification":      {defs: defs(7, function("protected", "", "internal")), deps: one},
		"of a higher classification":     {defs: defs(7, function("internal", "", "protected")), deps: one, want: []string{named}, says: []string{`the traces of "api" (kind "lambda") are protected, whose traces`}},
		"of a higher, and none recorded": {defs: defs(7, function("internal", "never", "protected"), never), deps: one},
		"what has no traces":             {defs: defs(7, resource("http-api", "core", "protected")), deps: one},
		"a warning for the kind":         {defs: defs(7, plain, levels(finding, "", "lambda", "warning")), deps: one, want: []string{"traces-kept-too-long warning api.yaml data_classification"}},
		"an exception":                   {defs: defs(7, plain, levels(finding, "", "", "", accepts("api", finding, "ignore", nil))), deps: one},
		"an exception for nothing":       {defs: defs(7, function("protected", "never", ""), never, levels(finding, "", "", "", accepts("api", finding, "ignore", nil))), deps: one, want: []string{unused}},
	})
}

// What the module of a function or of a model gets.
func TestTheRuleOfADefinition(t *testing.T) {
	const finding = "outside_regions"
	files := resource("s3-bucket", "files", "protected")
	both := []string{"ap-southeast-2", "ap-southeast-4"}
	for name, tc := range map[string]struct {
		defs []parse.Definition
		want schema.RegionRule
		none bool
	}{
		"its classification's":         {defs: []parse.Definition{files}, want: schema.RegionRule{Allowed: both, Level: "error"}},
		"anywhere":                     {defs: []parse.Definition{resource("s3-bucket", "files", "internal")}, none: true},
		"no classification":            {defs: []parse.Definition{resource("s3-bucket", "files", ""), levels("not_classified", "ignore", "", "")}, none: true},
		"a level":                      {defs: []parse.Definition{files, levels(finding, "ignore", "s3-bucket", "warning")}, want: schema.RegionRule{Allowed: both, Level: "warning"}},
		"an exception":                 {defs: []parse.Definition{files, levels(finding, "", "", "", accepts("files", finding, "ignore", []string{"us-west-2"}))}, want: schema.RegionRule{Allowed: append(both[:2:2], "us-west-2"), Level: "error"}},
		"an exception that warns":      {defs: []parse.Definition{files, levels(finding, "", "", "", accepts("files", finding, "warning", []string{"us-west-2"}))}, want: schema.RegionRule{Allowed: both, Accepted: []string{"us-west-2"}, Level: "error"}},
		"an exception with no Regions": {defs: []parse.Definition{files, levels(finding, "ignore", "", "", accepts("files", finding, "error", nil))}, want: schema.RegionRule{Allowed: both, Level: "error"}},
		"all that it is given": {defs: []parse.Definition{
			data("more", m{"classifications": m{"health": m{"description": "Illnesses", "regions": []string{"ap-southeast-4", "eu-west-1"}}}}), levels("not_classified", "ignore", "", ""),
			resource("s3-bucket", "files", ""), {Kind: "lambda", Name: "api", File: "api.yaml", Attrs: m{"name": "api", "data_classification": "protected"}, Connections: []parse.Connection{
				{Target: "files", Stated: &schema.DataStatement{Class: "health"}}, {Target: "files", Stated: &schema.DataStatement{Class: "protected"}}, {Target: "files", Stated: &schema.DataStatement{Class: "internal"}}}}},
			want: schema.RegionRule{Allowed: []string{"ap-southeast-4"}, Level: "error"}},
	} {
		t.Run(name, func(t *testing.T) {
			table, ds := Resolve(append([]parse.Definition{ours(nil)}, tc.defs...))
			if wrong := Mistakes(ds); len(wrong) > 0 {
				t.Fatalf("%+v", wrong)
			}
			got, ok := table.RegionRule("files")
			if ok == tc.none || !slices.Equal(got.Allowed, tc.want.Allowed) || !slices.Equal(got.Accepted, tc.want.Accepted) || got.Level != tc.want.Level {
				t.Errorf("%+v, %v, want %+v", got, ok, tc.want)
			}
		})
	}
}
