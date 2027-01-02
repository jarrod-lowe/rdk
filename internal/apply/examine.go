package apply

import (
	"cmp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/classification"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/settings"
	"github.com/jarrod-lowe/rdk/internal/sharedbus"
)

// Project is all that an apply works out of a repository before it writes anything, with nothing wrong in it.
type Project struct {
	// Definitions have what is in the files that they name, and the shared policies that they bring.
	Definitions []parse.Definition
	// Files are the deployment files as they are, and Deployments what they come to.
	Files       []deployment.File
	Deployments []deployment.Deployment
	Connections connect.Graph
	Settings    settings.Table
	Classes     classification.Table
	SchemaRules classification.SchemaRules
	Warnings    []diag.Diagnostic

	names   naming.Table
	context generate.Context
	created []diag.Diagnostic
}

// build is the files that an apply of the project writes, and what it warns of in the files that are there: copies that
// nothing wants, and Go files that no longer fit what is generated.
func (p Project) build(store repofs.Store) (*repofs.FileSet, []diag.Diagnostic, error) {
	set, err := generate.Build(p.Definitions, p.Deployments, p.Connections, p.names, p.context)
	if err != nil {
		return nil, nil, err
	}
	// Dependabot reads .yaml too, but .yml first, so the seed would hide the user's file.
	if _, err := store.ReadFile(".github/dependabot.yaml"); err == nil {
		set.DropSeed(repofs.AtRepoRoot(generate.DependabotFile))
	}
	warnings := unwantedWarnings(store, p.Definitions)
	dropBrowserSeeds(store, set, p.Definitions)
	return set, append(warnings, checkHandlers(store, set, p.Definitions, p.context.ModulePath)...), nil
}

// Examine is an apply that writes nothing, for what reports on a project (DD-88). It refuses what an apply by the
// same version refuses of the definitions, and of the files that they name. Its warnings are an apply's too, but for
// pipeline-removed, which is about what that one apply changes.
func Examine(store repofs.Store, version string) (Project, error) {
	opts := Options{Version: version}
	if _, err := checkVersion(readPreviousManifest(store, defaultOutside()), opts); err != nil {
		return Project{}, err
	}
	p, err := examine(store, opts, connect.Resolve, naming.Default{})
	if err != nil {
		return Project{}, err
	}
	_, warnings, err := p.build(store)
	if err != nil {
		return Project{}, err
	}
	p.Warnings = slices.Concat(p.Warnings, warnings, leftovers(store, p.Definitions))
	return p, nil
}

// examine reads the repository, and checks all of it.
func examine(store repofs.Store, opts Options, resolve resolver, policy naming.Policy) (Project, error) {
	defs, warnings, err := parse.Dir(store, DefsDir)
	if err != nil {
		return Project{}, err
	}
	set, schemaDiags := loadSchemas(store, defs)
	defs, wrong := readDocuments(store, defs, set, connect.Error(schemaDiags) == nil)
	defs, missing := readFetched(store, defs)
	if err := connect.Error(slices.Concat(wrong, missing, schemaDiags)); err != nil {
		return Project{}, err
	}
	warnings = append(warnings, schemaDiags...)
	// Before anything reads the connections, which have the schemas' fixed values from here on.
	defs, schemaDiags = withSchemas(defs, set)
	defs, tds := giveTypes(withUses(defs))
	// The deployment files say where the definitions run. Each is validated
	// as it is read; how they fit the definitions, and one another, is
	// checked below with every other error, so one run shows them all.
	files, loadWarnings, err := deployment.Load(store, deployment.DefaultDir)
	if err != nil {
		return Project{}, err
	}

	warnings = append(warnings, loadWarnings...)

	// Every error in one run: naming and connection errors are gathered
	// together and reported as one set, so fixing one never uncovers another
	// that was already there. Physical names are made first because checks
	// that read them (value lengths) need them: a target that could not be
	// named reports lengths with no maximum, and everything else in connection
	// resolution still runs. A broken definition is still reported
	// ahead of both, and both ahead of a missing go.mod.
	names, nds := NameTable(defs, policy)
	var envNames []string
	for _, e := range environments(defs) {
		envNames = append(envNames, e.Name)
	}
	graph, cds := resolve(defs, connect.Names{Table: names, Environments: envNames})
	// Naming first, then the resolver's own order (sorted by file and field);
	// a stable sort by file and field merges them, so the result does not
	// depend on definition order.
	zones := zonesIn(defs, graph)
	deps, dds := resolveDeployments(defs, files, zones)
	dds = append(dds, checkZones(defs, deps, zones, names)...)
	dds = append(dds, checkDeployment(defs, deps)...)
	all := append(append(slices.Clone(nds), cds...), dds...)
	// Clashes that only a deployment's real account numbers and regions show.
	all = append(all, NameClashes(defs, deps, policy)...)
	moves := checkMoves(store, defs, deps, opts.AllowRenames)
	all = append(all, moves...)
	given, sds := settings.Resolve(defs)
	all = append(all, sds...)
	classes, clds := classification.Resolve(defs)
	clds = append(clds, classes.Connections(defs, graph)...)
	clds = append(clds, classes.Schemas(defs, graph, set)...)
	clds = append(clds, classes.Handling(defs, given, deps)...)
	clds = append(clds, classes.Keys(defs)...)
	rules, rds := classification.ResolveSchemaRules(defs)
	clds = append(append(clds, rds...), rules.Missing(withoutSchemas(defs))...)
	all = append(all, clds...)
	all = append(all, tds...)
	shds := sharedbus.Check(defs, names, given)
	all = append(all, shds...)
	all = append(all, schemaDiags...)
	all = append(all, checkCalledFunctions(defs, given, environments(defs))...)
	all = append(all, checkTokens(defs)...)
	all = append(all, checkAlarms(defs, given, environments(defs))...)
	deps = giveAlarmTopics(defs, given, deps)
	all = append(all, checkAlarmTopics(defs, given, deps)...)
	tests := append(checkScheduledTests(defs, graph, given, environments(defs)), checkTestsOfNewVersions(defs, graph, given, environments(defs))...)
	all = append(all, tests...)
	all = append(all, checkCDNs(defs)...)
	all = append(all, checkDashboards(defs)...)
	all = append(all, checkAppBuckets(defs, graph, given, environments(defs))...)
	all = append(all, checkAppSamples(store, defs)...)
	mds, created, err := checkUserModules(store, defs)
	if err != nil {
		return Project{}, err
	}
	all = append(all, mds...)
	pds, err := checkPermissions(defs, deps)
	if err != nil {
		return Project{}, err
	}
	all = append(all, pds...)
	ids, err := checkInlinePolicies(defs, graph, classes)
	if err != nil {
		return Project{}, err
	}
	all = append(all, ids...)
	slices.SortStableFunc(all, func(a, b diag.Diagnostic) int {
		return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.At, b.At), strings.Compare(a.Field, b.Field))
	})
	if err := connect.Error(all); err != nil {
		return Project{}, err
	}
	// Warnings (a size rdk could not fully check) ride on the result like the
	// ignorable-file warnings, so a failed apply shows none of them.
	_, connWarnings := connect.Split(cds)
	if len(envNames) == 0 {
		// No environment means no names to measure; no-environments says so,
		// and a size warning for every connection would only repeat it.
		connWarnings = slices.DeleteFunc(connWarnings, func(d diag.Diagnostic) bool {
			return d.Code == diag.CodeEnvironmentSizeUnchecked || d.Code == diag.CodeLimitPolicyUnchecked
		})
	}
	warnings = append(warnings, connWarnings...)
	_, deployWarnings := connect.Split(dds)
	warnings = append(warnings, deployWarnings...)
	_, moduleWarnings := connect.Split(mds)
	warnings = append(warnings, moduleWarnings...)
	_, moveWarnings := connect.Split(moves)
	warnings = append(warnings, moveWarnings...)
	_, permissionWarnings := connect.Split(pds)
	warnings = append(warnings, permissionWarnings...)
	warnings = append(warnings, tests...)
	_, settingWarnings := connect.Split(sds)
	warnings = append(warnings, settingWarnings...)
	_, sharedWarnings := connect.Split(shds)
	warnings = append(warnings, sharedWarnings...)
	_, classWarnings := connect.Split(clds)
	warnings = append(warnings, classWarnings...)
	if len(envNames) == 0 {
		warnings = append(warnings, noEnvironments())
	}
	warnings = append(warnings, originWarning(files, len(envNames), opts.Origin)...)

	// After parsing, so a broken definition is reported first. Like a parse
	// error, a go.mod failure returns before anything is written, and flows
	// through the interrupted-swap notice defer in run.
	var gen *parse.Definition
	if d, ok := needsGoModule(defs); ok {
		gen = &d
	}
	gctx, err := generateContext(store, gen)
	if err != nil {
		return Project{}, err
	}
	if gen != nil {
		w, err := goModGaps(store, defs)
		if err != nil {
			return Project{}, err
		}
		warnings = append(warnings, w...)
	}

	gctx.Schemas, gctx.ToldApart, gctx.Bundled = set.GoFiles(), set.ToldApart, set.Bundled
	return Project{Definitions: defs, Files: files, Deployments: deps, Connections: graph, Settings: given, Classes: classes, SchemaRules: rules,
		Warnings: warnings, names: names, context: gctx, created: created}, nil
}
