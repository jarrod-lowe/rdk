package perm

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// What `permissions` add to the policy that both deploy roles have (DD-34). The plan
// role must read what the apply role makes, and any branch can use the plan role. So both
// get the reads of each service by their verbs, whatever those return, and a denial of the
// ones that rdk knows to return contents (known.go), beside the one that all have. A
// definition can take one thing out of that: its own plain parameters.

// readParameter is the only call with which the AWS provider reads a parameter.
const readParameter = "ssm:GetParameter"

// ownParameters begins the resource of every parameter that is the environment's own.
const ownParameters = "parameter" + phParameterPath

// publishedParameters is what projects publish for each other in the environment, which both
// roles read in every repository (DD-43).
const publishedParameters = "arn:" + phPartition + ":ssm:" + phRegion + ":" + phAccount + ":parameter" + phPublishedPath + "*"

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
// the reads of each service that a statement names, the denial of what returns contents
// there, and one in place of rdk's own for parameters, if a path is opened
// (OpensParameters).
func (p Policy) Reads() []Out {
	var wide, narrow, named, paths, single []string
	for _, g := range p.Grants {
		s := g.Statement
		if s.opensParameters() {
			paths = append(paths, s.Resources...)
		}
		for _, a := range s.Actions {
			svc := service(a)
			single = append(single, a)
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
		out = append(out, Out{Sid: "ReadServices", Actions: reading(wide, single), Resources: []string{"*"}, Condition: ifTagged(),
			Why: "Both roles, and so any branch, may " + inWords(wide) + ". That is settings, and whatever else those calls return that rdk does not deny. What has another project's or environment's tags is refused, where the service shows them to IAM."})
	}
	if len(named) > 0 {
		out = append(out, Out{Sid: "ReadNamed", Actions: reading(narrow, single), Resources: named, Condition: ifTagged(),
			Why: "Both roles, and so any branch, may make every " + readCalls + " call in " + strings.Join(narrow, ", ") + " on what the statements name. That is settings, and whatever else those calls return that rdk does not deny."})
	}
	var denied, of []string
	for _, svc := range slices.Concat(wide, narrow) {
		if c := Contents(svc); len(c) > 0 {
			denied, of = append(denied, c...), append(of, svc)
		}
	}
	if len(denied) > 0 {
		slices.Sort(denied)
		out = append(out, Out{Sid: "NeverReadContents", Deny: true, Actions: denied, Resources: []string{"*"},
			Why: "Neither role may make the calls of " + strings.Join(sortedSet(of), ", ") + " that rdk knows to return what is stored, or a way in, whatever the statements say."})
	}
	if paths = sortedSet(paths); len(paths) > 0 {
		var short []string
		for _, r := range paths {
			short = append(short, strings.TrimPrefix(splitARN(r)[5], "parameter"))
		}
		out = append(out, Out{Sid: "NeverReadParameters", Deny: true, Actions: []string{readParameter}, NotResources: append([]string{publishedParameters}, paths...),
			Why: "Any branch can read the plain (not encrypted) parameters in " + strings.Join(sortedSet(short), ", ") + ". Of the others, only what projects publish for each other can be read, and no encrypted one."})
	}
	return out
}

// OpensParameters says that Reads has its own denial of ssm:GetParameter, in place of
// the one that every repository has.
func (p Policy) OpensParameters() bool {
	return slices.ContainsFunc(p.Grants, func(g Grant) bool { return g.Statement.opensParameters() })
}

// readCalls is what both roles get of a service, in words.
const readCalls = "BatchGet, Describe, Get and List"

// inWords is what reading gives of everything in the services.
func inWords(services []string) string {
	var out []string
	if rest := slices.DeleteFunc(slices.Clone(services), func(svc string) bool { return svc == "ssm" }); len(rest) > 0 {
		out = append(out, "make every "+readCalls+" call, on everything, in "+strings.Join(rest, ", "))
	}
	if slices.Contains(services, "ssm") {
		out = append(out, "read in ssm what a parameter needs, and the settings that a statement writes out a call for")
	}
	return strings.Join(out, "; and ")
}

// reading is what both roles may do in the services: what reads by its verb, and of the
// actions that statements write out in full, those that are known to read too.
func reading(services, single []string) []string {
	var out []string
	for _, svc := range services {
		if svc == "ssm" {
			out = append(out, ssmReads...)
			continue
		}
		out = append(out, svc+":BatchGet*", svc+":Describe*", svc+":Get*", svc+":List*")
	}
	for _, a := range slices.Concat(otherReads, ssmSettings) {
		if slices.Contains(services, service(a)) && slices.ContainsFunc(single, func(s string) bool { return strings.EqualFold(s, a) }) {
			out = append(out, a)
		}
	}
	slices.Sort(out)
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
