package kind

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// The locals of classificationFile. One is for a definition's own data, and the other for what never has any.
const (
	ownTag    = "classification_tag"
	noDataTag = "no_data_tag"
	untagged  = "left out"          // AWS can tag it, and rdk does not
	inAList   = "never in its list" // the order of which AWS decides, so a change could go to another tag
	noTags    = "cannot have tags"
)

// tagOf is which tag each type of resource in rdk's modules gets. What the Cloud Control API makes is there by AWS's
// name for it. TestTheProviderHasTheSameTypesWithTags, in the root package, checks which of the others can have one.
//
// Two have none of them. The stage of an API: AWS judges what may be done to a stage with tags by those alone. And the
// subscriber of an event bus, whose tags are a list: see the queue module's subscriber/main.tf.
var tagOf = map[string]string{}

//go:embed testdata/tags.json
var tagsFile []byte

func init() {
	if err := json.Unmarshal(tagsFile, &tagOf); err != nil {
		panic(err)
	}
}

const cloudControl = "aws_cloudcontrolapi_resource"

// tagProblems is what is wrong with the tags of the module in a directory, whose files are its own.
func tagProblems(t *testing.T, module fs.FS) []string {
	t.Helper()
	var out []string
	blocks, locals := blocksOf(t, module), map[string]hclsyntax.Expression{}
	for _, b := range blocks {
		if b.Type == "locals" {
			for name, a := range b.Body.Attributes {
				locals[name] = a.Expr
			}
		}
	}
	needs := false // the input
	for _, b := range blocks {
		if b.Type == "module" {
			// Its own module is judged by itself, so here it is only that the input reaches it.
			if a := b.Body.Attributes[InputClassification]; a == nil || !refersTo(a.Expr, "var", InputClassification) {
				out = append(out, fmt.Sprintf("the module %s does not get var.%s", b.Labels[0], InputClassification))
			}
			needs = true
		}
		if b.Type != "resource" {
			continue
		}
		what, name := b.Labels[0], b.Labels[0]+"."+b.Labels[1]
		tags := b.Body.Attributes["tags"]
		if what == cloudControl {
			v, _ := b.Body.Attributes["type_name"].Expr.Value(nil)
			what, tags = v.AsString(), b.Body.Attributes["desired_state"]
		}
		want, known := tagOf[what]
		if !known {
			out = append(out, fmt.Sprintf("%s: tagOf does not say whether AWS can tag a %s, and with what", name, what))
			continue
		}
		switch {
		case want == untagged:
			if p := b.Body.Attributes["provider"]; tags != nil || p == nil || !refersTo(p.Expr, "aws", "untagged") {
				out = append(out, name+" has to stay without tags, with the provider aws.untagged")
			}
		case want == noTags:
		case want == inAList:
			if tags == nil || refersTo(tags.Expr, "local", ownTag) || refersTo(tags.Expr, "local", noDataTag) || refersTo(tags.Expr, "var", InputClassification) {
				out = append(out, name+" may not have its classification among its tags, which are a list")
			}
		case b.Labels[0] == cloudControl:
			needs = true
			if tags == nil || !refersTo(tags.Expr, "local", want) {
				out = append(out, fmt.Sprintf("%s has no local.%s in what it asks for", name, want))
			}
		default:
			needs = true
			if tags == nil || !endsWith(tags.Expr, want, locals) {
				out = append(out, fmt.Sprintf("%s: its tags have to be local.%s, or a merge that ends with it", name, want))
			}
		}
	}
	if takes := IsClassified(module); takes != needs {
		out = append(out, fmt.Sprintf("it has something to tag: %v, and it has %s: %v", needs, classificationFile, takes))
	}
	return out
}

func refersTo(e hclsyntax.Expression, root, name string) bool {
	return slices.ContainsFunc(e.Variables(), func(v hcl.Traversal) bool {
		if v.RootName() != root || len(v) < 2 {
			return false
		}
		a, ok := v[1].(hcl.TraverseAttr)
		return ok && a.Name == name
	})
}

// endsWith reports whether tags are the local, or a merge whose last part it is, so that nothing in the module
// can put another value over it. They can be in a local themselves. A log's can be what the definition's $logs says
// of it instead (DD-90).
func endsWith(tags hclsyntax.Expression, local string, locals map[string]hclsyntax.Expression) bool {
	switch e := tags.(type) {
	case *hclsyntax.ConditionalExpr:
		return refersTo(e.Condition, "var", schema.InputLogs) && refersTo(e.FalseResult, "var", schema.InputLogs) && endsWith(e.TrueResult, local, locals)
	case *hclsyntax.FunctionCallExpr:
		return e.Name == "merge" && endsWith(e.Args[len(e.Args)-1], local, locals)
	case *hclsyntax.ScopeTraversalExpr:
		if refersTo(e, "local", local) {
			return true
		}
		for name, value := range locals {
			if refersTo(e, "local", name) {
				return endsWith(value, local, locals)
			}
		}
	}
	return false
}

// It reads every module that is in rdk's source, so a new one needs nothing here but for new types of
// resources in tagOf.
func TestEverythingThatAWSCanTagHasItsClassification(t *testing.T) {
	source := os.DirFS("..")
	first, used, modules := "", map[string]bool{}, 0
	err := fs.WalkDir(source, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		module, err := fs.Sub(source, p)
		if err != nil {
			return err
		}
		if files, err := fs.Glob(module, "*.tf"); err != nil || len(files) == 0 || path.Base(p) == "testdata" {
			return err
		}
		if path.Base(p) == "sharing" {
			// It goes into the directory of the module beside it (EventSharer), so it is judged with that.
			module = inOne(t, module, os.DirFS(path.Join("..", path.Dir(p), "module")))
		}
		modules++
		for _, problem := range tagProblems(t, module) {
			t.Errorf("internal/%s: %s", p, problem)
		}
		for _, b := range blocksOf(t, module) {
			if b.Type != "resource" {
				continue
			}
			used[b.Labels[0]] = true
			if b.Labels[0] == cloudControl {
				v, _ := b.Body.Attributes["type_name"].Expr.Value(nil)
				used[v.AsString()] = true
			}
		}
		if text, err := fs.ReadFile(module, classificationFile); err == nil {
			if first == "" {
				first = string(text)
			}
			if string(text) != first {
				t.Errorf("internal/%s/%s is not what it is in the other modules", p, classificationFile)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for what := range tagOf {
		if !used[what] {
			t.Errorf("no module has a %s: remove it from tagOf", what)
		}
	}
	if modules < 20 {
		t.Errorf("only %d modules were found", modules)
	}
}

// inOne is the files of several directories, no two of which have one of the same name.
func inOne(t *testing.T, all ...fs.FS) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	for _, one := range all {
		files, err := fs.Glob(one, "*.tf")
		if err != nil || len(files) == 0 {
			t.Fatalf("no files: %v", err)
		}
		for _, name := range files {
			b, err := fs.ReadFile(one, name)
			if err != nil || out[name] != nil {
				t.Fatalf("%s: there already: %v, %v", name, out[name] != nil, err)
			}
			out[name] = &fstest.MapFile{Data: b}
		}
	}
	return out
}

// What the test above is for: each of these has to be found.
func TestAResourceWithoutItsClassificationIsFound(t *testing.T) {
	const file = "resource \"aws_sqs_queue\" \"ok\" {\n  tags = local.classification_tag\n}\n"
	for name, tc := range map[string]struct{ tf, want string }{
		"fine":                {"", ""},
		"through a local":     {"locals {\n  mine = merge({ a = \"b\" }, local.classification_tag)\n}\nresource \"aws_iam_role\" \"x\" {\n  tags = local.mine\n}\n", ""},
		"no tags":             {"resource \"aws_iam_role\" \"x\" {}\n", "aws_iam_role.x: its tags"},
		"other tags":          {"resource \"aws_iam_role\" \"x\" {\n  tags = { a = \"b\" }\n}\n", "aws_iam_role.x: its tags"},
		"a tag that can lose": {"resource \"aws_iam_role\" \"x\" {\n  tags = merge(local.classification_tag, var.more)\n}\n", "aws_iam_role.x: its tags"},
		"a log's own":         {"resource \"aws_iam_role\" \"x\" {\n  tags = var.logs.classification == null ? local.classification_tag : { a = var.logs.classification }\n}\n", ""},
		"another choice":      {"resource \"aws_iam_role\" \"x\" {\n  tags = var.more == null ? local.classification_tag : { a = var.more }\n}\n", "aws_iam_role.x: its tags"},
		"an alarm with data":  {"resource \"aws_cloudwatch_metric_alarm\" \"x\" {\n  tags = local.classification_tag\n}\n", "local.no_data_tag"},
		"a type that is new":  {"resource \"aws_sns_topic\" \"x\" {}\n", "does not say whether AWS can tag a aws_sns_topic"},
		"one more of Cloud Control's": {"resource \"aws_cloudcontrolapi_resource\" \"x\" {\n  type_name = \"AWS::SNS::Topic\"\n}\n",
			"does not say whether AWS can tag a AWS::SNS::Topic"},
		"a pool with no tag":      {"resource \"aws_cloudcontrolapi_resource\" \"x\" {\n  type_name     = \"AWS::Cognito::UserPool\"\n  desired_state = \"{}\"\n}\n", "in what it asks for"},
		"a list with the tag":     {"resource \"aws_cloudcontrolapi_resource\" \"x\" {\n  type_name     = \"AWS::EventsV2::Subscriber\"\n  desired_state = jsonencode({ Tags = [local.classification_tag] })\n}\n", "which are a list"},
		"a stage with tags":       {"resource \"aws_apigatewayv2_stage\" \"x\" {\n  tags = local.classification_tag\n}\n", "without tags"},
		"a module that gets none": {"module \"x\" {\n  source = \"./x\"\n}\n", "does not get var.classification"},
	} {
		t.Run(name, func(t *testing.T) {
			got := strings.Join(tagProblems(t, fstest.MapFS{"main.tf": {Data: []byte(file + tc.tf)}, classificationFile: {}}), "\n")
			if !strings.Contains(got, tc.want) || (got == "") != (tc.want == "") {
				t.Errorf("found %q, want %q", got, tc.want)
			}
		})
	}
	if got := tagProblems(t, fstest.MapFS{"main.tf": {Data: []byte(file)}}); len(got) != 1 || !strings.Contains(got[0], classificationFile) {
		t.Errorf("a module without the input: %q", got)
	}
	if got := tagProblems(t, fstest.MapFS{"main.tf": {}, classificationFile: {}}); len(got) != 1 {
		t.Errorf("a module with nothing to tag: %q", got)
	}
}
