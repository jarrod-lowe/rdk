package naming

import (
	"fmt"
	"strings"
)

// Default is the default policy. It is not configurable yet; DD-7's policy
// layer will make it replaceable.
//
//	Flat:         <project>-<env>-<resource>
//	Flat, global: <project>-<env>-<resource>-{account}
//	Path:         /<project>/<env>/<resource>
//	Path, global: /<project>/<env>/<resource>/{account}
//
// The IAM path of an environment's roles is /rdk/<project>/<env>/ (RolePath). An address that
// a project publishes for others is /published/<env>/<project>/<address>/<value> (published.go).
//
// A qualifier is appended after all of those (-<qualifier> or /<qualifier>),
// so the account always sits next to the resource and the qualifier is last.
// The namespace, environment type and region play no part in the name.
//
// {account} is AccountPlaceholder: the name holds no account number, because
// the number is per-deployment data; the Terraform root fills it in from
// var.deployment.account. Length and characters are checked with a 12-digit
// number there, and the tracker tells two global names apart by the account of
// the request, so the same name in two accounts is no clash.
//
// The account makes a global name implausible to collide with a stranger's:
// the other parts are only unique within this repo, while no one else can own
// resources in this account.
//
// The default policy never renames to avoid a clash: it reports clashes. Parts
// are joined with "-" and may contain "-", so different definitions can
// collide (environment prod and resource eu-api, or environment prod-eu and
// resource api, both give acme-prod-eu-api); that is allowed and reported, and
// is the user's to fix by renaming. Only a clash between two requests from the
// same resource in the same environment is an rdk bug: a kind asked twice in
// one namespace without qualifiers. A name depends on its request alone, so adding a resource can
// never rename another.
type Default struct{}

// NewNamer starts a naming run.
func (Default) NewNamer() Namer { return &defaultNamer{} }

type defaultNamer struct{ tracker Tracker }

func (n *defaultNamer) Name(req NameRequest) (string, error) {
	if err := req.Shape.Valid(); err != nil {
		return "", fmt.Errorf("invalid shape: %w", err)
	}
	d := req.Data
	parts := []string{d.Project, d.Environment.Name, d.Resource}
	for _, p := range []struct{ what, v string }{
		{"project", d.Project}, {"environment name", d.Environment.Name}, {"resource", d.Resource},
	} {
		if err := checkPart(p.what, p.v); err != nil {
			return "", err
		}
	}
	if req.Shape.Global {
		if err := checkPart("account", d.Environment.Account); err != nil {
			return "", fmt.Errorf("a global name needs the environment's account: %w", err)
		}
		parts = append(parts, AccountPlaceholder)
	}
	if d.Qualifier != "" {
		if err := checkPart("qualifier", d.Qualifier); err != nil {
			return "", err
		}
		parts = append(parts, d.Qualifier)
	}
	var name string
	if req.Shape.Style == Path {
		name = "/" + strings.Join(parts, "/")
	} else {
		name = strings.Join(parts, "-")
	}
	if err := Check(req.Shape, name); err != nil {
		return "", err
	}
	n.tracker.Add(req, name)
	return name, nil
}

// RolePath is /rdk/<project>/<env>/. Neither part can hold a slash, so no two
// projects or environments have paths of which one begins with the other, as
// the names joined with dashes can.
func (n *defaultNamer) RolePath(project string, env Environment) (string, error) {
	if err := checkPart("project", project); err != nil {
		return "", err
	}
	if err := checkPart("environment name", env.Name); err != nil {
		return "", err
	}
	return "/rdk/" + project + "/" + env.Name + "/", nil
}

// ParameterPath is /<project>/<env>/, the same as the default log groups have.
func (n *defaultNamer) ParameterPath(project string, env Environment) (string, error) {
	if err := checkPart("project", project); err != nil {
		return "", err
	}
	if err := checkPart("environment name", env.Name); err != nil {
		return "", err
	}
	p := "/" + project + "/" + env.Name + "/"
	return p, CheckParameterPath(p) // a project may not be called aws or ssm
}

// checkPart rejects a part that is empty or outside the Flat grammar, naming
// it. Checking parts, not just the joined name, stops a "/" in one part from
// passing as a path separator.
func checkPart(what, v string) error {
	if v == "" {
		return fmt.Errorf("%s is empty", what)
	}
	if why := flatProblem(v); why != "" {
		return fmt.Errorf("%s %q: %s", what, v, why)
	}
	return nil
}

func (n *defaultNamer) Clashes() []Clash { return n.tracker.Clashes() }
