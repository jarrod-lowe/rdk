package main

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// Running Terraform by hand leaves the provider (hundreds of megabytes) and state, which
// can hold secrets, in rdk-managed/terraform. git leaves them out, and everything that rdk
// generates in, whatever the user's own .gitignore says of those names. This one has the
// lines of the usual .gitignore for Terraform, and rdk does not change it.
// The other has lines that people add for their own build output, notes and secrets.
func TestGitLeavesOutWhatTerraformWrites(t *testing.T) {
	t.Parallel()
	const theirs = "**/.terraform/*\n*.tfstate\n*.tfstate.*\n*.tfvars\n*.tfvars.json\n.terraform*\n"
	const hidesMuch = "build/\nlambda/\nmodules/\nterraform/\npipeline/\n*.sh\n*.json\n*.md\n*.yml\n*.yaml\n*.go\n*.txt\n*.hcl\n.*\n"
	for name, gitignore := range map[string]string{"none of the user's own": "", "the usual one": theirs, "one that hides much": hidesMuch} {
		t.Run(name, func(t *testing.T) {
			work := t.TempDir()
			copyDir(t, filepath.Join("testdata", "golden", "sizes", "rdk"), filepath.Join(work, "rdk"))
			files := map[string]string{
				"go.mod": "module example.com/x\n\ngo 1.24\n",
				// The name is like a plan's, and it is the name of a generated directory.
				"rdk/tfplan.yaml": "kind: lambda\nname: tfplan-out\ndescription: Reads plans\ninput: { type: In }\noutput: { type: Out }\n",
			}
			if gitignore != "" {
				files[".gitignore"] = gitignore
			}
			writeFiles(t, work, files)
			store, err := repofs.New(work)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := apply.Run(store, "golden"); err != nil {
				t.Fatal(err)
			}
			generated := readTree(t, filepath.Join(work, apply.ManagedDir))
			writeFiles(t, filepath.Join(work, apply.ManagedDir, "terraform"), map[string]string{
				".terraform/providers/aws":             "x",
				".terraform/terraform.tfstate":         "x",
				"terraform.tfstate":                    "x",
				"terraform.tfstate.backup":             "x",
				".terraform.tfstate.lock.info":         "x",
				"terraform.tfstate.d/dev/x.tfstate":    "x",
				"dev.tfplan":                           "x",
				"tfplan":                               "x",
				"tfplan-dev":                           "x",
				"plan.out":                             "x",
				"crash.log":                            "x",
				".DS_Store":                            "x",
				"modules/s3-bucket/.terraform/modules": "x",
			})
			writeFiles(t, work, map[string]string{".rdk/build/thumbnailer.zip": "x"})
			git := func(args ...string) []string {
				cmd := exec.Command("git", args...)
				cmd.Dir = work
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
				return strings.Split(strings.TrimSpace(string(out)), "\n")
			}
			git("init", "-q")
			git("add", "-A")
			var want []string
			for f := range generated {
				want = append(want, apply.ManagedDir+"/"+f)
			}
			slices.Sort(want)
			if got := git("ls-files", apply.ManagedDir, ".rdk"); !slices.Equal(got, want) {
				t.Errorf("git has\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			if gitignore != "" && readTree(t, work)[".gitignore"] != gitignore {
				t.Error("rdk changed the user's .gitignore")
			}
		})
	}
}
