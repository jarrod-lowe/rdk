package perm

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// What `permissions` add to the policy that both deploy roles have (DD-34). The plan
// role must read what the apply role makes, and any branch can use the plan role. So the
// reads are of settings, by service, and the denial of contents that both roles have
// stays. A definition can take one thing out of that: its own plain parameters.

// readParameter is the only call with which the AWS provider reads a parameter.
const readParameter = "ssm:GetParameter"

// ownParameters begins the resource of every parameter that is the environment's own.
const ownParameters = "parameter" + phParameterPath

// opensParameters says whether the statement asks to read parameters, by a wildcard too. The
// denial leaves out what it names.
func (s Statement) opensParameters() bool {
	return slices.ContainsFunc(s.Actions, func(a string) bool { return canMatch(a, readParameter) })
}

// ownParameters refuses a statement that asks to read any parameter but the
// environment's own, with a reason too: the denial would be open for every branch, and
// what is in the account's other parameters is another project's secret.
func (c *checker) ownParameters(field string, s Statement) {
	if !s.opensParameters() {
		return
	}
	for _, r := range s.Resources {
		p := splitARN(r)
		why := ""
		switch {
		case len(p) != 6 || p[2] != "ssm" || p[3] != phRegion || p[4] != phAccount || !strings.HasPrefix(p[5], ownParameters):
			why = "the statement allows " + readParameter + ", and this is not only a path of this environment's own parameters"
		case slices.ContainsFunc(bracesPattern.FindAllString(p[5], -1), isVariable):
			why = "a statement that allows " + readParameter + " may have no IAM variable: a denial is made from it, which must not depend on who asks"
		default:
			continue
		}
		c.add(diag.CodePermissionRefused, field, fmt.Sprintf("%s has %s: %s", field, quote(r), why),
			`write "arn:aws:ssm:${region}:${account}:parameter${parameter_path}*", or a longer path; for anything else in SSM, use another statement, whose actions are written out and do not have or match `+readParameter)
	}
}

// heldToNames are the services that every repository's roles may read by this
// environment's names. What a definition adds of them is held to what it names too: their
// things outside rdk often have no tags, and their settings can hold secrets.
var heldToNames = lowerSet("iam", "lambda", "logs", "s3")

// Reads is what the policy of both deploy roles gets, after what every repository has:
// the settings of each service that a statement names, and a denial in place of rdk's
// own for parameters, if a path is opened (OpensParameters).
func (p Policy) Reads() []Out {
	var wide, narrow, named, paths []string
	for _, g := range p.Grants {
		s := g.Statement
		if s.opensParameters() {
			paths = append(paths, s.Resources...)
		}
		for _, a := range s.Actions {
			svc := service(a)
			switch {
			case !heldToNames[svc] || slices.Contains(s.Resources, "*"):
				wide = append(wide, svc)
			default:
				narrow = append(narrow, svc)
				for _, r := range s.Resources {
					if splitARN(r)[2] == svc {
						named = append(named, r)
					}
				}
			}
		}
	}
	wide, narrow = sortedSet(wide), sortedSet(narrow)
	narrow = slices.DeleteFunc(narrow, func(svc string) bool { return slices.Contains(wide, svc) })
	named = slices.DeleteFunc(sortedSet(named), func(r string) bool { return !slices.Contains(narrow, splitARN(r)[2]) })
	var out []Out
	if len(wide) > 0 {
		out = append(out, Out{Sid: "ReadServices", Actions: reading(wide), Resources: []string{"*"}, Condition: ifTagged(),
			Why: "Both roles, and so any branch, may read the settings of everything in " + strings.Join(wide, ", ") + ". What has another project's or environment's tags is refused, where the service shows them to IAM."})
	}
	if len(named) > 0 {
		out = append(out, Out{Sid: "ReadNamed", Actions: reading(narrow), Resources: named, Condition: ifTagged(),
			Why: "Both roles, and so any branch, may read the settings in " + strings.Join(narrow, ", ") + " of what the statements name."})
	}
	if paths = sortedSet(paths); len(paths) > 0 {
		var short []string
		for _, r := range paths {
			short = append(short, strings.TrimPrefix(splitARN(r)[5], "parameter"))
		}
		out = append(out, Out{Sid: "NeverReadParameters", Deny: true, Actions: []string{readParameter}, NotResources: paths,
			Why: "Any branch can read the plain (not encrypted) parameters in " + strings.Join(sortedSet(short), ", ") + ". No other parameter can be read, and no encrypted one."})
	}
	return out
}

// OpensParameters says that Reads has its own denial of ssm:GetParameter, in place of
// the one that every repository has.
func (p Policy) OpensParameters() bool {
	return slices.ContainsFunc(p.Grants, func(g Grant) bool { return g.Statement.opensParameters() })
}

func reading(services []string) []string {
	var out []string
	for _, svc := range services {
		out = append(out, svc+":Describe*", svc+":Get*", svc+":List*")
	}
	return out
}

// ifTagged is this project's and environment's tags, for a thing that has any, or whose
// service shows them to IAM.
func ifTagged() []Operator {
	out := tagged(nil)
	for i := range out {
		out[i].Name += "IfExists"
	}
	return out
}
