package apply

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// deploymentsOut is where the last apply left one JSON file for each deployment.
const deploymentsOut = ManagedDir + "/deployments"

// checkMoves refuses to give everything in an environment another name, or its
// Terraform state another place (DD-27). AWS can rename nothing, so what is deployed
// would stay, with nothing that manages it. rdk calls no AWS and cannot know whether
// anything is deployed: the user says so with allowed.
//
// It compares with the files of the last apply, and only to refuse, never to decide
// what to generate (rule 13). There are two causes. The project's name is in every name
// and in the state's path. The account, region and state prefix are the name of the
// state's bucket. Both are in each deployment's own file, so a copy of a repository
// that takes a new project name from upstream is stopped too.
//
// An environment that is no longer there is not looked at, unless the project's name
// changed too: it was removed, or renamed, which rdk cannot tell apart. A file that
// cannot be read is a warning, as it may be what a merge conflict left.
func checkMoves(store repofs.Store, defs []parse.Definition, deps []deployment.Deployment, allowed bool) []diag.Diagnostic {
	if allowed {
		return nil
	}
	project, configFile := "", ""
	environmentFile := map[string]string{} // by the environment's name
	for _, d := range defs {
		switch d.Kind {
		case "config":
			project, configFile = d.Name, d.File
		case "environment":
			environmentFile[d.Name] = d.File
		}
	}
	files, ds := lastDeployments(store)
	var was string
	renamed := map[string]bool{} // environments
	for _, p := range slices.Sorted(maps.Keys(files)) {
		old := files[p]
		dep, ok := sameDeployment(deps, p, old.RepositoryID)
		if !ok {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(old.Environments)) {
			env := old.Environments[name]
			if from := env.StackParameters["Project"]; from != "" && from != project {
				was = from
				renamed[name] = true
			}
			now, ok := dep.Environments[name]
			if !ok {
				continue
			}
			moved := func(file, field, change string) {
				d := diag.Diagnostic{
					Code: diag.CodeEnvironmentMoved, File: file, Field: field,
					Summary: fmt.Sprintf("the environment %q would start again with an empty Terraform state, as %s", name, change),
					Hint:    "anything already deployed would stay in AWS with nothing managing it, and the data in it would not move.\n" + movesHint,
				}
				if !slices.ContainsFunc(ds, func(o diag.Diagnostic) bool { return o.File == d.File && o.Summary == d.Summary }) { // one definition, seen from several deployments
					ds = append(ds, d)
				}
			}
			if env.Account != "" && env.Account != now.Account {
				if env.AccountName != "" && env.AccountName != now.AccountName {
					moved(environmentFile[name], "account", fmt.Sprintf("it now uses the account %q, which has another number than %q had", now.AccountName, env.AccountName))
				} else {
					// The number is not repeated, as everywhere in rdk's messages.
					moved(dep.File, "aws.accounts."+now.AccountName, "its AWS account number changed")
				}
			}
			if env.Region != "" && env.Region != now.Region {
				moved(dep.File, "environments."+name+".region", fmt.Sprintf("its region changed from %q to %q", env.Region, now.Region))
			}
			if old.StatePrefix != "" && old.StatePrefix != dep.StatePrefix {
				moved(dep.File, "aws.state_prefix", fmt.Sprintf("aws.state_prefix changed from %q to %q", old.StatePrefix, dep.StatePrefix))
			}
		}
	}
	if len(renamed) > 0 {
		ds = append(ds, diag.Diagnostic{
			Code: diag.CodeProjectRenamed, File: configFile, Field: "name",
			Summary: fmt.Sprintf("the project's name changed from %q to %q, so everything in %s would get another name", was, project, strings.Join(slices.Sorted(maps.Keys(renamed)), ", ")),
			Hint:    "AWS cannot rename anything: what is already deployed would stay with nothing managing it, and the data in it would not move.\n" + movesHint,
		})
	}
	return ds
}

const movesHint = "if anything is deployed, undo the change. If nothing is, or you mean to leave it behind, run rdk apply --allow-renames. Nothing was written"

// lastDeployments reads the deployments that the last apply generated, by their path
// (host/owner/name). There are none before the first apply, or if it had no deployment
// files.
func lastDeployments(store repofs.Store) (map[string]deployment.Output, []diag.Diagnostic) {
	out := map[string]deployment.Output{}
	var ds []diag.Diagnostic
	unread := func(p string, err error) {
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		ds = append(ds, diag.Diagnostic{
			Code: diag.CodeMovesUnchecked, File: p,
			Summary: "cannot read what the last apply wrote here, so rdk did not check whether anything deployed would be left behind",
			Hint:    "if the project's name, or an environment's account, region or state prefix changed, look at the difference before you commit it",
		})
	}
	var walk func(rel string, depth int)
	walk = func(rel string, depth int) {
		dir := path.Join(deploymentsOut, rel)
		entries, err := store.ReadDir(dir)
		if err != nil {
			unread(dir, err)
			return
		}
		for _, e := range entries {
			at := path.Join(rel, e.Name)
			name, isJSON := strings.CutSuffix(at, ".json")
			switch {
			case e.IsDir && depth > 1:
				walk(at, depth-1)
			case !e.IsDir && depth == 1 && isJSON:
				var o deployment.Output
				raw, err := store.ReadFile(path.Join(deploymentsOut, at))
				if err == nil {
					err = json.Unmarshal(raw, &o)
				}
				if err != nil {
					unread(path.Join(deploymentsOut, at), err)
					continue
				}
				out[name] = o
			}
		}
	}
	walk("", 3) // host, owner, name
	return out, ds
}

// sameDeployment finds the deployment that an earlier one is now: the one with its
// path, or, after the repository was renamed, the one with its repository's id.
func sameDeployment(deps []deployment.Deployment, was, id string) (deployment.Deployment, bool) {
	for _, d := range deps {
		if d.Path.String() == was {
			return d, true
		}
	}
	for _, d := range deps {
		if id != "" && d.RepositoryID == id {
			return d, true
		}
	}
	return deployment.Deployment{}, false
}
