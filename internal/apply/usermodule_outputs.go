package apply

import (
	"fmt"
	pathpkg "path"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// outputBlocks picks the output blocks out of a file and leaves the rest alone.
var outputBlocks = &hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{{Type: "output", LabelNames: []string{"name"}}}}

// checkOutputs reports each output that a definition declares and its module, in
// dir with these files, has no block for. Terraform would refuse the call too, but
// often as a cycle, which names neither the output nor the module.
//
// It parses the files as Terraform does and looks only at which blocks there are,
// so it needs no provider and evaluates nothing. If any file cannot be read or
// parsed, an output may be in it, so nothing is claimed but that.
func checkOutputs(store repofs.Store, u kind.UserModule, d parse.Definition, dir string, files []repofs.Entry) []diag.Diagnostic {
	declared := u.Outputs(d.Attrs)
	if len(declared) == 0 {
		return nil
	}
	unchecked := func(p, why string) []diag.Diagnostic {
		return []diag.Diagnostic{{Code: diag.CodeModuleOutputsUnchecked, File: p,
			Summary: fmt.Sprintf("cannot read it as Terraform, so whether the module has the outputs that %s declares was not checked: %s", d.File, why),
			Hint:    "fix the problem named above; Terraform needs it fixed too"}}
	}
	found := map[string]bool{}
	for _, f := range files {
		if f.IsDir || !holdsBlocks(f.Name) {
			continue
		}
		p := pathpkg.Join(dir, f.Name)
		b, err := store.ReadFile(p)
		if err != nil {
			return unchecked(p, err.Error())
		}
		read := hclparse.NewParser().ParseHCL
		if strings.HasSuffix(f.Name, ".json") {
			read = hclparse.NewParser().ParseJSON
		}
		file, diags := read(b, p)
		if diags.HasErrors() {
			return unchecked(p, firstError(diags))
		}
		content, _, diags := file.Body.PartialContent(outputBlocks)
		if diags.HasErrors() {
			return unchecked(p, firstError(diags))
		}
		for _, block := range content.Blocks {
			found[block.Labels[0]] = true
		}
	}
	var ds []diag.Diagnostic
	for _, o := range declared { // sorted
		if !found[o] {
			ds = append(ds, diag.Diagnostic{Code: diag.CodeModuleOutputMissing, File: d.File, Field: "outputs." + o,
				Summary: fmt.Sprintf("the module in %s/ has no output %q", dir, o),
				Hint:    fmt.Sprintf("add `output %q { value = ... }` to %s/outputs.tf, or remove it from the definition", o, dir)})
		}
	}
	return ds
}

// holdsBlocks reports whether a file of this name can have an output's block. An
// override file cannot: Terraform only merges it into blocks that others have.
// OpenTofu's own extensions count, as rdk's output runs under either.
func holdsBlocks(name string) bool {
	if strings.HasPrefix(name, ".") {
		return false
	}
	for _, ext := range []string{".tf", ".tf.json", ".tofu", ".tofu.json"} {
		if base, ok := strings.CutSuffix(name, ext); ok {
			return base != "override" && !strings.HasSuffix(base, "_override")
		}
	}
	return false
}

// firstError is the first error's place and summary. Its detail can quote the
// file, which rdk does not need to repeat.
func firstError(diags hcl.Diagnostics) string {
	for _, d := range diags {
		if d.Severity != hcl.DiagError {
			continue
		}
		if d.Subject != nil {
			return fmt.Sprintf("line %d: %s", d.Subject.Start.Line, d.Summary)
		}
		return d.Summary
	}
	return "unknown error"
}
