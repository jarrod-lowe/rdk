package generate

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/classification"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/kind/helper"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/kind/publishedaddresses"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/pipeline"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
	"github.com/jarrod-lowe/rdk/internal/sharedbus"
)

// The AWS provider pin applied to every generated stack. Held here so the
// version rdk generates against is one edit, not a literal buried in a map.
// It is an exact version, like pipeline.TerraformVersion, and the generated
// lock file holds its hashes (awsProviderHashes), which must be raised with it.
// 6.75.0 (3 December 2026) is the last release before HashiCorp's CI compromise
// (HCSEC-2026-64, from 5 December); so
// scripts/update-versions.sh raises it only when somebody names it.
const (
	awsProviderSource  = "hashicorp/aws"
	awsProviderVersion = "6.75.0"
)

// sourceKey is Terraform's reserved argument naming a module's source. A kind
// may not map a module input onto it (see newModuleCall).
const sourceKey = "source"

// providersKey is the same for the providers that a module gets.
const providersKey = "providers"

// untagged is the alias of the provider that puts no tags on what it creates. Only a
// module that has to create something without tags gets it (kind.UntaggedCreator). It is
// in every project, as Terraform needs the provider of a resource to remove it: without it
// a project could not remove its last API.
const untagged = "untagged"

// tfRoot is the root Terraform document rdk emits (terraform/main.tf.json):
// the stack-level provider pin plus one module block per resource definition,
// keyed by definition name. Field names are fixed by Terraform's JSON syntax,
// so the struct tags are the schema, not decoration.
type tfRoot struct {
	Terraform tfSettings     `json:"terraform"`
	Resource  map[string]any `json:"resource"`
	// Module is left out without definitions, as Terraform refuses an empty block.
	Module map[string]moduleCall `json:"module,omitempty"`
	// Data is only there for modules of the user's (kind.UserModule), and Output for those and
	// for tests of a deployment (kind.DeployTester).
	Data   map[string]any `json:"data,omitempty"`
	Output map[string]any `json:"output,omitempty"`
}

// tfSettings is the `terraform` block.
type tfSettings struct {
	// RequiredVersion is 1.10 for the S3 backend's use_lockfile (Terraform and
	// OpenTofu both added it in 1.10); it also covers 1.4's
	// `terraform workspace select -or-create`.
	RequiredVersion   string                         `json:"required_version"`
	Backend           map[string]map[string]string   `json:"backend"`
	RequiredProviders map[string]providerRequirement `json:"required_providers"`
}

// s3Backend is the root's backend block, deliberately empty: Terraform
// requires the backend to be named in the configuration, but the bucket and
// region are the deployment's own, so they arrive at init as -backend-config
// arguments from the deployment's JSON, beside backend.s3.tfbackend (see
// backendFile). State is then in the shared bucket bootstrap creates (DD-15),
// never in rdk-managed/, which every apply replaces.
func s3Backend() map[string]map[string]string {
	return map[string]map[string]string{"s3": {}}
}

// backendFile is the partial backend configuration every deployment and
// environment shares, in HCL because that is what -backend-config reads. It
// holds no data of any deployment: the bucket and region are passed beside it
// from the deployment's JSON (pipeline scripts, README). The workspace is named
// for the environment (workspaceGuard enforces it), and the S3 backend stores a
// non-default workspace at <workspace_key_prefix>/<workspace>/<key>, so state
// lands at <project>/<env>/terraform.tfstate and the native lock beside it at
// <project>/<env>/terraform.tfstate.tflock: exactly the objects bootstrap's
// bucket policy and roles allow. The default workspace would be stored at the
// bare key, outside that layout, so workspaceGuard refuses it. Fixed order and
// alignment keep it deterministic (DD-1).
func backendFile(spec bootstrap.Spec) string {
	return fmt.Sprintf(`key                  = "terraform.tfstate"
workspace_key_prefix = %q
use_lockfile         = true
encrypt              = true
`, spec.Project)
}

// workspaceGuard is a resource whose only job is its precondition: the
// workspace must be named for the environment whose variables file is in use,
// or state for one environment would be written under another's name. The
// default workspace is refused even for an environment of that name: the S3
// backend stores it at the bare key, outside the project/environment path
// bootstrap's bucket policy allows. A
// precondition fails the plan; a check block would only warn.
func workspaceGuard() map[string]any {
	return map[string]any{
		"lifecycle": map[string]any{"precondition": map[string]any{
			"condition": `${terraform.workspace == var.environment.name && terraform.workspace != "default"}`,
			"error_message": "The Terraform workspace must be named for the environment: select it with " +
				"`terraform workspace select -or-create <environment>` and pass the matching -var-file=environments/<environment>.tfvars.json.",
		}},
	}
}

// appSettingsVariable is the root's variable with the settings of the apps, by app and then by the
// name of each value, all as text that is safe to print. The pipeline writes it from what it downloaded
// and checked (app-settings.sh). appSettingsData begins the name of the resource that keeps those
// of one app in the state, which is all that says what the last ones were: the deploy roles may not
// read a file in the bucket (DD-59). settings-lib.sh knows both names.
const (
	appSettingsVariable = "app_settings"
	appSettingsData     = "app_settings_"
)

// rootData is the root's own resources, by name. None makes anything in AWS.
func rootData(apps []schema.PublishedApp) map[string]any {
	out := map[string]any{"workspace_guard": workspaceGuard()}
	for _, app := range apps {
		if app.Settings != nil {
			out[appSettingsData+app.Name] = map[string]any{"input": fmt.Sprintf("${try(var.%s[%q], null)}", appSettingsVariable, app.Name)}
		}
	}
	return out
}

func haveSettings(apps []schema.PublishedApp) bool {
	return slices.ContainsFunc(apps, func(a schema.PublishedApp) bool { return a.Settings != nil })
}

// providerRequirement is one entry of `required_providers`.
type providerRequirement struct {
	Source  string `json:"source"`
	Version string `json:"version"`
}

// moduleCall is one `module "<name>"` block: the vendored module's source path
// plus that kind's module inputs. Inputs stays map[string]any deliberately —
// its shape is owned by the kind (kind.Resource.ModuleCall), not by the spine,
// so the spine can only promise it is a JSON object.
type moduleCall struct {
	Source string
	Inputs map[string]any
	// Untagged gives the module the provider without tags, beside the usual one.
	Untagged bool
	// Provider is the alias of the one provider that the module gets in place of the usual one.
	Provider string
}

// newModuleCall builds a module call, rejecting inputs that would collide with
// the reserved source argument. Terraform JSON flattens inputs alongside
// source, so a kind mapping an input named "source" would otherwise silently
// redirect the module call at another module.
func newModuleCall(source string, inputs map[string]any) (moduleCall, error) {
	for _, key := range []string{sourceKey, providersKey} {
		if _, clash := inputs[key]; clash {
			return moduleCall{}, fmt.Errorf("module input %q collides with Terraform's reserved module argument of the same name", key)
		}
	}
	return moduleCall{Source: source, Inputs: inputs}, nil
}

// MarshalJSON flattens the inputs alongside source, as Terraform's JSON syntax
// requires: a module block is one object of arguments, with no nesting for the
// kind-specific ones. Key order is left to encoding/json, which sorts map keys,
// keeping output deterministic (DD-1). Callers build through newModuleCall, so
// Inputs never carries a source key of its own.
func (m moduleCall) MarshalJSON() ([]byte, error) {
	obj := make(map[string]any, len(m.Inputs)+2)
	obj[sourceKey] = m.Source
	if m.Untagged {
		obj[providersKey] = map[string]string{"aws": "aws", "aws." + untagged: "aws." + untagged}
	}
	if m.Provider != "" {
		obj[providersKey] = map[string]string{"aws": "aws." + m.Provider}
	}
	for name, v := range m.Inputs {
		obj[name] = v
	}
	return json.Marshal(obj)
}

// tfDoc builds the root Terraform document as a data structure: one module
// block per resource definition, or one for all those that publish addresses, plus
// the stack-level provider pin. Non-resource
// kinds (e.g. config) contribute no module block. Serialized to deterministic
// JSON by repofs (DD-1); this function does not encode.
func tfDoc(defs []parse.Definition, graph connect.Graph, given settings.Table, classes classification.Table) (tfRoot, error) {
	modules := map[string]moduleCall{}
	published := map[string]any{}
	var data map[string]any
	outputs, tested, opened := map[string]any{}, map[string]string{}, map[string]string{}
	inPolicies := outputsInPolicies(graph)
	listening, err := listenersOf(defs, classes)
	if err != nil {
		return tfRoot{}, err
	}
	maps.Copy(modules, listening.calls)
	for _, d := range defs {
		r, ok, err := module(d)
		if err != nil {
			return tfRoot{}, err
		}
		if !ok {
			continue // config and other kinds with no module produce no module block
		}
		attrs := withVariables(d, given.Variables(d.Name))
		delete(attrs, schema.DataClassification) // some kinds pass on what they do not know, and InputClassification has it
		inputs, err := r.ModuleCall(attrs)
		if err != nil {
			return tfRoot{}, fmt.Errorf("%s: mapping module inputs: %w", d.File, err)
		}
		inputs = withLog(d, withSettings(d, inputs, given.Of(d.Name)), classes)
		if len(sharedbus.Of(d)) > 0 {
			node, _ := graph.Node(d.Name)
			if err := publish(published, d, node); err != nil {
				return tfRoot{}, err
			}
		}
		if _, publishes := r.(kind.AddressPublisher); publishes {
			if len(inputs) > 0 {
				return tfRoot{}, fmt.Errorf("%s: internal error: kind %q has inputs of its own, and all that publish share one module call", d.File, d.Kind)
			}
			node, _ := graph.Node(d.Name)
			if err := publish(published, d, node); err != nil {
				return tfRoot{}, err
			}
			continue
		}
		if c, isConsumer := consumer(d); isConsumer {
			node, connected := graph.Node(d.Name)
			if !connected && len(d.Connections) > 0 {
				return tfRoot{}, fmt.Errorf("%s: internal error: %q declares connections but the resolved graph has none for it; refusing to generate it without their IAM", d.File, d.Name)
			}
			if len(node.Out) < len(d.Connections) {
				return tfRoot{}, fmt.Errorf("%s: internal error: %q declares %d connections and the resolved graph has %d", d.File, d.Name, len(d.Connections), len(node.Out))
			}
			if connected {
				extra, err := c.ConnectionInputs(node.Rendered())
				if err != nil {
					return tfRoot{}, fmt.Errorf("%s: kind %q: connection inputs: %w", d.File, d.Kind, err)
				}
				if inputs, err = mergeInputs(d.File, d.Name, inputs, extra); err != nil {
					return tfRoot{}, err
				}
			}
		}
		if u, ok := userModule(d); ok {
			node, _ := graph.Node(d.Name)
			if want := len(u.References(d.Attrs)); len(node.Uses) != want {
				return tfRoot{}, fmt.Errorf("%s: internal error: %q takes %d values by reference and the resolved graph has %d", d.File, d.Name, want, len(node.Uses))
			}
			if inputs, err = mergeInputs(d.File, d.Name, inputs, userModuleInputs(d, node)); err != nil {
				return tfRoot{}, err
			}
			calls, err := permissionCalls(node)
			if err != nil {
				return tfRoot{}, fmt.Errorf("%s: %w", d.File, err)
			}
			maps.Copy(modules, calls)
			maps.Copy(outputs, rootOutputs(u, d, inPolicies[d.Name]))
			data = map[string]any{"aws_partition": map[string]any{"current": map[string]any{}}}
		} else if n, isNamed := namedKind(d, defs); isNamed {
			if inputs, err = withNameInputs(d.File, d.Name, inputs, n.NameInputs()); err != nil {
				return tfRoot{}, err
			}
		}
		if e, ok := r.(kind.EntryNamer); ok && len(e.EntryNames(d.Attrs)) > 0 {
			byEntry := map[string]any{}
			for _, entry := range e.EntryNames(d.Attrs) {
				byEntry[entry] = nameExpression(d.Name, naming.EntryInput(e.EntryNamesInput(), entry))
			}
			if inputs, err = mergeInputs(d.File, d.Name, inputs, map[string]any{e.EntryNamesInput(): byEntry}); err != nil {
				return tfRoot{}, err
			}
		}
		if inputs, err = mergeInputs(d.File, d.Name, inputs, readInputs(d)); err != nil {
			return tfRoot{}, err
		}
		if inputs, err = mergeInputs(d.File, d.Name, inputs, listening.inputs[d.Name]); err != nil {
			return tfRoot{}, err
		}
		if inputs, err = mergeInputs(d.File, d.Name, inputs, sharingInputs(d)); err != nil {
			return tfRoot{}, err
		}
		if kind.MakesRole(r, d.Attrs) && !connect.WithoutRole(d, defs, kind.Lookup) {
			if inputs, err = mergeInputs(d.File, d.Name, inputs, roleInputs()); err != nil {
				return tfRoot{}, err
			}
		}
		class := classes.Of(d.Name)
		if d.Kind == encryptionkey.Name {
			class = encryptionkey.Classification(d.Attrs, policy.AnyClassification)
			if inputs, err = mergeInputs(d.File, d.Name, inputs, keyInputs(d.Name, defs)); err != nil {
				return tfRoot{}, err
			}
		}
		if inputs, err = mergeInputs(d.File, d.Name, inputs, classificationInput(classes, moduleFS(r), class)); err != nil {
			return tfRoot{}, err
		}
		if h, ok := r.(kind.RegionHolder); ok {
			if rule, listed := classes.RegionRule(d.Name); listed {
				if inputs, err = mergeInputs(d.File, d.Name, inputs, h.RegionInputs(attrs, rule)); err != nil {
					return tfRoot{}, err
				}
			}
		}
		if _, usesProject := r.(kind.ProjectUser); usesProject {
			if inputs, err = mergeInputs(d.File, d.Name, inputs, map[string]any{kind.InputProject: projectOf(defs)}); err != nil {
				return tfRoot{}, err
			}
		}
		if kind.AlarmsOf(r, d.Attrs) {
			if inputs, err = mergeInputs(d.File, d.Name, inputs, map[string]any{kind.InputAlarmTopic: "${var.deployment.alarm_topic}"}); err != nil {
				return tfRoot{}, err
			}
		}
		if u, ok := r.(kind.HelperUser); ok {
			if inputs, err = mergeInputs(d.File, d.Name, inputs, map[string]any{kind.InputHelperFunction: "${module." + u.Helper().Call() + "." + helper.Output + "}"}); err != nil {
				return tfRoot{}, err
			}
		}
		zone, isZone := r.(kind.ZoneKeeper)
		if isZone {
			node, _ := graph.Node(d.Name)
			extra, err := zoneInputs(d, zone, node)
			if err != nil {
				return tfRoot{}, err
			}
			if inputs, err = mergeInputs(d.File, d.Name, inputs, extra); err != nil {
				return tfRoot{}, err
			}
		}
		if _, shows := r.(kind.Dashboard); shows {
			if inputs, err = mergeInputs(d.File, d.Name, inputs, map[string]any{kind.InputShown: shownBy(defs)}); err != nil {
				return tfRoot{}, err
			}
		}
		call, err := newModuleCall(moduleSource(d), inputs)
		if err != nil {
			return tfRoot{}, fmt.Errorf("%s: kind %q: %w", d.File, d.Kind, err)
		}
		_, call.Untagged = r.(kind.UntaggedCreator)
		if isZone {
			call.Provider = zoneProvider(d.Name)
		}
		if _, tests := r.(kind.DeployTester); tests {
			tested[d.Name] = "${module." + d.Name + "." + kind.OutputTests + "}"
		}
		if _, tests := r.(kind.BrowserTester); tests {
			opened[d.Name] = "${module." + d.Name + "." + kind.OutputTests + "}"
		}
		modules[d.Name] = call
	}
	if len(published) > 0 {
		inputs := map[string]any{kind.InputPublished: published}
		maps.Copy(inputs, classificationInput(classes, publishedaddresses.New().ModuleFS(), policy.Unclassified)) // an address is no data
		if modules[publishedModule], err = newModuleCall(moduleDir(publishedaddresses.New().Name()), inputs); err != nil {
			return tfRoot{}, err
		}
	}
	for _, h := range helpersOf(defs) {
		inputs := roleInputs()
		for _, in := range helper.NameInputs() {
			inputs[in] = nameExpression(h.Call(), in)
		}
		maps.Copy(inputs, classificationInput(classes, h.Module, policy.Unclassified)) // it is every definition's
		inputs = withSettings(parse.Definition{Name: h.Call()}, inputs, given.Of(h.Call()))
		call, err := newModuleCall(moduleDir(h.Name), inputs)
		if err != nil {
			return tfRoot{}, fmt.Errorf("the helper %q: %w", h.Name, err)
		}
		modules[h.Call()] = call
	}
	if len(opened) > 0 {
		outputs[pipeline.BrowserTestsOutput] = map[string]any{"value": opened,
			"description": "For rdk's pipeline, which runs these tests in a browser after the deployment: for each definition, the address of the site, and for those that log in, how to and with which role."}
	}
	if len(tested) > 0 {
		outputs[pipeline.DeployTestsOutput] = map[string]any{"value": tested,
			"description": "For rdk's pipeline, which runs these tests after the deployment: for each definition, the role to use and the environment variables."}
	}
	return tfRoot{
		Terraform: tfSettings{
			RequiredVersion: ">= 1.10",
			Backend:         s3Backend(),
			RequiredProviders: map[string]providerRequirement{
				"aws": {Source: awsProviderSource, Version: awsProviderVersion},
			},
		},
		Resource: map[string]any{"terraform_data": rootData(publishedApps(defs))},
		Module:   modules,
		Data:     data,
		Output:   outputs,
	}, nil
}

// moduleFS is the module of a kind, or nil for one that the user writes: its author tags what it makes.
func moduleFS(m kind.Module) fs.FS {
	if r, ok := m.(kind.Resource); ok {
		return r.ModuleFS()
	}
	return nil
}

// classificationInput is the input of a call of a module with the classification for its tags. It is
// empty in a project with no classifications, and for a module that has nothing to tag.
func classificationInput(classes classification.Table, module fs.FS, class string) map[string]any {
	if !classes.Any() || module == nil || !kind.IsClassified(module) {
		return nil
	}
	return map[string]any{kind.InputClassification: class}
}

// withSettings puts what policies give to d in place of its kind's own values. One that
// is the same in every environment is written as it is; one that differs is a
// reference to the settings variable. One that is inside others, such as a bucket's
// retention, is put there. base is not modified.
func withSettings(d parse.Definition, base map[string]any, given []settings.Setting) map[string]any {
	out := maps.Clone(base)
	for _, s := range given {
		value := s.Same
		if value == nil {
			value = fmt.Sprintf("${var.settings[%q][%q]}", d.Name, s.Name)
		}
		in, last := out, len(s.Path)-1
		for _, name := range s.Path[:last] {
			// A kind gives the module nothing where a policy can, so what is there is ours.
			inner, ok := in[name].(map[string]any)
			if !ok {
				inner = map[string]any{}
				in[name] = inner
			}
			in = inner
		}
		in[s.Path[last]] = value
	}
	return out
}

// withLog tells the module of d which data its log has, if that is not what d is prepared for, and which key of the project's
// own it has, if any (DD-90). inputs are those of withSettings.
func withLog(d parse.Definition, inputs map[string]any, classes classification.Table) map[string]any {
	class := classes.LogsOf(d.Name)
	if d.Logs == nil {
		return inputs
	}
	more := map[string]any{}
	if class != classes.Of(d.Name) {
		more[schema.InputRecordClass] = class
	}
	if d.Logs.Key != "" {
		more[schema.InputRecordKey] = encryptionkey.LogARN(d.Logs.Key)
	}
	if len(more) == 0 {
		return inputs
	}
	out := maps.Clone(inputs)
	logs, _ := out[schema.InputLogs].(map[string]any)
	if logs = maps.Clone(logs); logs == nil {
		logs = map[string]any{}
	}
	maps.Copy(logs, more)
	out[schema.InputLogs] = logs
	return out
}

// withVariables is d's attributes with the text of each item that may be given by type of
// environment (schema.Field.ByType) in place of what the definition has, so that a kind
// sees one value. As in withSettings, one that differs is a reference. d is not modified, and the map is a new one.
func withVariables(d parse.Definition, variables []settings.Variable) map[string]any {
	attrs := maps.Clone(d.Attrs)
	variables = slices.DeleteFunc(slices.Clone(variables), settings.Variable.OnlyForRdk)
	given := make([]settings.Setting, len(variables))
	for i, v := range variables {
		given[i] = v.Setting
		// withSettings writes in the maps on the way to it, so they may not be d's.
		in := attrs
		for _, name := range v.Path[:len(v.Path)-1] {
			inner, ok := in[name].(map[string]any)
			if inner = maps.Clone(inner); !ok { // a list, of which every item is in the variables
				inner = map[string]any{}
			}
			in[name], in = inner, inner
		}
	}
	return withSettings(d, attrs, given)
}

// roleInputs are the inputs of a module that creates IAM roles, whatever its
// kind: the path the naming policy chose for the environment, and the boundary
// (DD-22). Both are in the environment's variables file.
func roleInputs() map[string]any {
	return map[string]any{kind.InputRolePath: "${var.roles.path}", kind.InputRoleBoundaryName: "${var.roles.boundary}"}
}

// namedKind returns d's kind as a Named, if it is one, and d has names.
func namedKind(d parse.Definition, defs []parse.Definition) (kind.Named, bool) {
	k, ok := kind.Lookup(d.Kind)
	if !ok || connect.WithoutRole(d, defs, kind.Lookup) {
		return nil, false
	}
	n, ok := k.(kind.Named)
	return n, ok
}

// consumer returns d's kind as a Consumer, if it is one.
func consumer(d parse.Definition) (kind.Consumer, bool) {
	k, ok := kind.Lookup(d.Kind)
	if !ok {
		return nil, false
	}
	c, ok := k.(kind.Consumer)
	return c, ok
}

// mergeInputs adds inputs the spine computes (from connections, or for roles) to
// a module call's own. A key in both is an rdk bug,
// not something the user wrote, so it is an error naming the definition and
// the key rather than a silent overwrite either way. Neither map is modified.
func mergeInputs(file, name string, base, extra map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for _, k := range slices.Sorted(maps.Keys(extra)) {
		if _, clash := out[k]; clash {
			return nil, fmt.Errorf("%s: internal error: added input %q for %q is also a module input the kind sets itself", file, k, name)
		}
		out[k] = extra[k]
	}
	return out, nil
}

// withNameInputs adds, for each name input of a Named kind, a reference to the
// names variable, with the account and region placeholders replaced by the
// deployment's: ${replace(replace(var.names["<resource>"]["<input>"],
// "{account}", var.deployment.account), "{region}", var.deployment.region)}. A
// name holds a placeholder because those are the deployment's data, not the
// definitions'; a name without one is unchanged. The reference has the same form
// for every name and every environment; only the variables file differs. A key the kind's
// ModuleCall already sets is an rdk bug, so it is an error and not an
// overwrite either way. base is not modified.
func withNameInputs(file, name string, base map[string]any, inputs []string) (map[string]any, error) {
	extra := make(map[string]any, len(inputs))
	for _, in := range inputs {
		extra[in] = nameExpression(name, in)
	}
	out := make(map[string]any, len(base)+len(extra))
	maps.Copy(out, base)
	for _, k := range slices.Sorted(maps.Keys(extra)) {
		if _, clash := out[k]; clash {
			return nil, fmt.Errorf("%s: internal error: name input %q for %q is also a module input the kind sets itself", file, k, name)
		}
		out[k] = extra[k]
	}
	return out, nil
}

// nameExpression is a reference to one name in the names variable (see
// withNameInputs).
func nameExpression(resource, input string) string {
	return fmt.Sprintf("${replace(replace(var.names[%q][%q], %q, var.deployment.account), %q, var.deployment.region)}", resource, input, naming.AccountPlaceholder, naming.RegionPlaceholder)
}

// variablesDoc is variables.tf.json: the variables every environment's
// variables files fill. The environment's own fields (name, type) are in
// environments/<env>.tfvars.json; the deployment's (account, region, topic for alarms) come from
// the deployment's JSON, which the scripts and the README write into a variables
// file passed after it. All are typed so a hand-edited file with a missing field
// fails at plan time, not mid-apply.
//
// The deployment variable has no default and validates its fields, so the
// provider's account guard fails closed: a missing, empty or malformed account,
// region or topic stops the plan at the variable, and never becomes an
// allowed_account_ids that allows the wrong account (or, if it were empty, any).
// The patterns are RE2, where $ matches only at the end of the text.
//
// The settings variable is there only when a setting, or a variable of a function,
// differs between environments, or a bus is shared. The deployment's repository is there only for tests of a
// deployment whose role trusts it (trustsRepository). The file always has it, and
// Terraform leaves out what the type does not have. The same goes for the zones (kind.ZoneKeeper).
//
// The variable for the settings of apps is there only if an app has some. It has a default, so that
// a person can plan without them. Terraform then forgets the last ones.
func variablesDoc(given settings.Table, shared, tested, zones, appSettings bool) map[string]any {
	fields := "account=string,region=string,alarm_topic=string"
	if tested {
		fields += ",repository=object({owner=string,owner_id=string,name=string,id=string})"
	}
	if zones {
		fields += "," + zonesType
	}
	variables := map[string]any{
		"environment": map[string]any{
			"type":        "object({name=string,type=string})",
			"description": "The environment this stack is deployed to, from the file for it in environments/.",
		},
		"deployment": map[string]any{
			"type":        "object({" + fields + "})",
			"description": "Where this deployment runs the environment, from the deployment's JSON (rdk-managed/deployments/). The provider refuses any other account.",
			"validation": []any{
				map[string]any{
					"condition":     `${can(regex("^[0-9]{12}$", var.deployment.account))}`,
					"error_message": "The deployment's account must be twelve digits: pass the variables file written from the deployment's JSON (see the README).",
				},
				map[string]any{
					"condition":     `${can(regex("^[a-z0-9-]+$", var.deployment.region))}`,
					"error_message": "The deployment's region must be an AWS region name: pass the variables file written from the deployment's JSON (see the README).",
				},
				map[string]any{
					"condition":     `${can(regex("^(arn:aws[a-z-]*:sns:[a-z0-9-]+:[0-9]{12}:[A-Za-z0-9_-]+)?$", var.deployment.alarm_topic))}`,
					"error_message": "The deployment's alarm_topic must be the ARN of a standard SNS topic, or empty: pass the variables file written from the deployment's JSON (see the README).",
				},
			},
		},
		"roles": map[string]any{
			"type":        "object({path=string,boundary=string,parameter_path=string})",
			"description": "For every IAM role a module creates in this environment: the path the naming policy chose, and the name of the permissions boundary. The apply role can create no other. And the path of the environment's own SSM parameters, which is the only one that the roles can be let read.",
		},
		"names": map[string]any{
			"type":        "map(map(string))",
			"description": "Physical names chosen by rdk's naming policy for this environment: resource, module input, then name. Terraform only looks them up, replacing \"{account}\" and \"{region}\" in a name with the deployment's account number and region.",
		},
	}
	deployment, _ := variables["deployment"].(map[string]any)
	if tested {
		checks, _ := deployment["validation"].([]any)
		deployment["validation"] = append(checks, map[string]any{
			"condition":     `${can(regex("^[A-Za-z0-9-]+$", var.deployment.repository.owner)) && can(regex("^[A-Za-z0-9._-]+$", var.deployment.repository.name)) && can(regex("^[0-9]+$", var.deployment.repository.owner_id)) && can(regex("^[0-9]+$", var.deployment.repository.id))}`,
			"error_message": "The deployment's repository must have an owner, a name and both of GitHub's ids: pass the variables file written from the deployment's JSON (see the README).",
		})
	}
	if zones {
		checks, _ := deployment["validation"].([]any)
		deployment["validation"] = append(checks, zonesValidation(), zonesSizeValidation())
	}
	if given.Varies() || shared {
		description := "What the project's policies give to this environment, where it differs between environments: definition, setting, then value."
		if given.VariablesVary() {
			description = "What the project's policies and definitions give to this environment, where it differs between environments: definition, setting, then value."
		}
		if shared {
			description += " And who may subscribe to an event bus, as the bus's policy, where the module fills in what is in braces."
		}
		variables["settings"] = map[string]any{
			// Not map(map(any)): Terraform would then want all values of one type.
			"type":        "any",
			"description": description,
		}
	}
	if appSettings {
		variables[appSettingsVariable] = map[string]any{
			"type":        "map(map(string))",
			"default":     map[string]any{},
			"description": "What the settings of each web app are now: app, field, then value, from app-settings.sh. Terraform only remembers them, so that the next plan says what changed.",
		}
	}
	return map[string]any{"variable": variables}
}

// providersDoc is providers.tf.json. Region and allowed account come from the
// deployment variable, so applying with another account's credentials fails
// before any change.
//
// default_tags puts the project's and the environment's tags on everything the
// provider creates. The apply role may create only what carries them and change
// only what already does (DD-21), so no module may set one of these itself. The queue kind has
// another rdk: tag, rdk:deletable, without which the role may not delete a queue (DD-44).
//
// The second has no tags, and is otherwise the same: see untagged. Each of zones has one more: see
// zoneProviderDoc.
func providersDoc(project string, zones []string) map[string]any {
	provider := func() map[string]any {
		return map[string]any{
			"region":              "${var.deployment.region}",
			"allowed_account_ids": []string{"${var.deployment.account}"},
		}
	}
	tagged, plain := provider(), provider()
	tagged["default_tags"] = []map[string]any{{"tags": map[string]string{
		bootstrap.TagProject:     project,
		bootstrap.TagEnvironment: "${var.environment.name}",
	}}}
	plain["alias"] = untagged
	providers := []any{tagged, plain}
	doc := map[string]any{}
	if len(zones) > 0 {
		doc["locals"] = zoneLocals(project, zones)
		for _, zone := range zones {
			providers = append(providers, zoneProviderDoc(zone))
		}
	}
	doc["provider"] = map[string]any{"aws": providers}
	return doc
}

// checkNames confirms that every Named resource has every name input it
// declares in env, and every address its parameter's. Apply stops on any naming error first, so a gap here is an
// rdk bug; refusing is better than a variables file that deploys an empty name.
func checkNames(defs []parse.Definition, graph connect.Graph, env naming.Environment, names naming.Table) error {
	for _, d := range defs {
		node, _ := graph.Node(d.Name)
		inputs := addressNames(d, node)
		if n, ok := namedKind(d, defs); ok {
			inputs = append(inputs, kind.NameInputsOf(n, d.Attrs)...)
		}
		for _, in := range inputs {
			if _, have := names.Get(env.Name, d.Name, in); !have {
				return fmt.Errorf("%s: internal error: no name for input %q of %q in environment %q", d.File, in, d.Name, env.Name)
			}
		}
	}
	for _, h := range helpersOf(defs) {
		for _, in := range helper.NameInputs() {
			if _, have := names.Get(env.Name, h.Call(), in); !have {
				return fmt.Errorf("internal error: no name for input %q of the helper %q in environment %q", in, h.Name, env.Name)
			}
		}
	}
	return nil
}

// tfvarsDoc is one environment's variables file. It holds no account or region:
// they are the deployment's, passed in a second variables file. shared has more settings, by definition.
func tfvarsDoc(env naming.Environment, names naming.Table, given settings.Table, shared map[string]map[string]any) (map[string]any, error) {
	own := bootstrap.Environment{Environment: env}
	if err := own.FillNames(names); err != nil {
		return nil, fmt.Errorf("internal error: %w", err)
	}
	byResource := map[string]any{}
	for _, r := range names.Resources(env.Name) {
		if r == bootstrap.Resource {
			continue // rdk's roles and stack are CloudFormation's, not Terraform's
		}
		byInput := map[string]string{}
		for _, it := range names.Names(env.Name, r) {
			byInput[it.Input] = it.Name
		}
		byResource[r] = byInput
	}
	doc := map[string]any{
		"environment": map[string]string{"name": env.Name, "type": env.Type},
		"roles":       map[string]string{"path": own.RolePath, "boundary": own.Boundary, "parameter_path": own.ParameterPath},
		"names":       byResource,
	}
	if given.Varies() || len(shared) > 0 {
		varying := given.Varying(env.Name)
		for name, more := range shared {
			if varying[name] == nil {
				varying[name] = map[string]any{}
			}
			maps.Copy(varying[name], more)
		}
		doc["settings"] = varying
	}
	return doc, nil
}
