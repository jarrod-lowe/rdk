// Package sharedbus is what an event bus with subscribe_permissions comes to (DD-91): the bus's resource policy in each
// environment, and what is wrong with the permissions once all of the definitions are known.
package sharedbus

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/events"
)

// What the policy has in place of what only the deployment knows. The module fills them in.
const (
	PartitionPlaceholder = "{partition}"
	AccountPlaceholder   = "{account}"
	BusPlaceholder       = "{bus}"
)

const (
	// maxPolicy is the most that AWS takes, which its documentation calls 20 KB:
	// https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-quota.html
	maxPolicy = 20_000
	// maxClauses ends the work on permissions whose policy would be far too long anyway.
	maxClauses = 500

	eventKey     = "events:Metadata/" + events.NameAttribute
	principalARN = "aws:PrincipalArn"
	principalTag = "aws:PrincipalTag/"
	projectTag   = "rdk:project"

	roleARN = "arn:" + PartitionPlaceholder + ":iam::" + AccountPlaceholder + ":role"
	// administrators are the roles that IAM Identity Center makes for a permission set whose name ends in
	// AdministratorAccess. Nobody else can make a role at that path. They can change the policy anyway, and need to
	// send events again that were not delivered, with a subscriber whose filter names no event.
	administrators = roleARN + "/aws-reserved/sso.amazonaws.com/*AWSReservedSSO_*AdministratorAccess_*"
)

// clause is one way in which a role can fail to fit: for each condition key, by its name in small letters, the values of which
// it has none.
type clause map[string][]string

func (c clause) with(key string, values []string) clause {
	out := maps.Clone(c)
	out[key] = union(c[key], values)
	return out
}

func union(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

// covers reports whether c holds wherever o does, so that o adds nothing.
func (c clause) covers(o clause) bool {
	for key, values := range c {
		others, there := o[key]
		if !there || slices.ContainsFunc(values, func(v string) bool { return !slices.Contains(others, v) }) {
			return false
		}
	}
	return true
}

func (c clause) String() string {
	var parts []string
	for _, key := range slices.Sorted(maps.Keys(c)) {
		parts = append(parts, key+"="+strings.Join(c[key], "\n"))
	}
	return strings.Join(parts, "\n\n")
}

// arnsOf is the ARNs that a role's path and name come to. It is nil for a role with neither.
func arnsOf(r events.Role) []string {
	var out []string
	switch {
	case r.Paths == nil && r.Names == nil:
		return nil
	case r.Names == nil:
		for _, p := range r.Paths {
			out = append(out, roleARN+p+"*")
		}
	case r.Paths == nil: // a role with no path has its name right after role/
		for _, n := range r.Names {
			out = append(out, roleARN+"/"+n, roleARN+"/*/"+n)
		}
	default: // right at the path, or at one under it
		for _, p := range r.Paths {
			for _, n := range r.Names {
				out = append(out, roleARN+p+n, roleARN+p+"*/"+n)
			}
		}
	}
	return union(out, nil)
}

// failing is each way in which a role can fail to fit all of them. Each of the policy's statements can hold only one: its conditions
// have to hold together, and a role that fails one of the roles here can do so by any part of it. base holds for everyone who is not exempt.
func failing(roles []events.Role, base clause) ([]clause, bool) {
	ways := []clause{base}
	for _, r := range roles {
		var next []clause
		for _, w := range ways {
			for _, key := range slices.Sorted(maps.Keys(r.Tags)) {
				next = append(next, w.with(strings.ToLower(principalTag+key), r.Tags[key]))
			}
			if arns := arnsOf(r); arns != nil {
				next = append(next, w.with(strings.ToLower(principalARN), arns))
			}
		}
		if ways = fewest(next); len(ways) > maxClauses {
			return nil, false
		}
	}
	return ways, true
}

// fewest leaves out what another one covers.
func fewest(all []clause) []clause {
	slices.SortFunc(all, func(a, b clause) int { return strings.Compare(a.String(), b.String()) })
	all = slices.CompactFunc(all, func(a, b clause) bool { return a.String() == b.String() })
	var out []clause
	for i, c := range all {
		if !slices.ContainsFunc(all, func(o clause) bool { return o.covers(c) && o.String() != all[i].String() }) {
			out = append(out, c)
		}
	}
	return out
}

// one is a list, or the only value in it. AWS gives back a list of one as that one.
func one(values []string) any {
	if len(values) == 1 {
		return values[0]
	}
	return values
}

// group is events that the same roles may have.
type group struct {
	events []string
	roles  []events.Role
}

func groups(permissions []events.Permission, environment, typ string) []group {
	roles := map[string]map[string]events.Role{} // by event, and then by what the role is
	for _, p := range permissions {
		for _, e := range p.Events {
			if roles[e] == nil {
				roles[e] = map[string]events.Role{}
			}
			for _, g := range p.Roles {
				r := g.In(environment, typ)
				roles[e][fmt.Sprintf("%q", r)] = r
			}
		}
	}
	var out []group
	same := map[string]int{}
	for _, e := range slices.Sorted(maps.Keys(roles)) {
		keys := slices.Sorted(maps.Keys(roles[e]))
		all := strings.Join(keys, "\n")
		i, seen := same[all]
		if !seen {
			i = len(out)
			same[all] = i
			g := group{}
			for _, k := range keys {
				g.roles = append(g.roles, roles[e][k])
			}
			out = append(out, g)
		}
		out[i].events = append(out[i].events, e)
	}
	return out
}

// Policy is the bus's resource policy in one environment. It is false if it would be far too long to work out.
//
// It only denies. In one account a role needs no leave from the bus, only its own, so what is not denied is for each
// project's own roles to say. AWS looks at the policy when a subscriber is made, and when its filter changes:
// https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-permissions.html
// events:Metadata/event has each name that the filter asks for, and is not there if it asks for none. A condition with a
// negated operator holds where the key is not there, such as for a role without the tag, and a list with one holds if none
// of its values does.
//
// AWS takes a statement about the names only with another one that refuses a filter without names under exactly the same other
// conditions. So there is one for each set of those, though the first of them refuses it to all the others' callers too.
func Policy(project, environment, typ string, permissions []events.Permission) (map[string]any, bool) {
	everyoneElse := clause{strings.ToLower(principalTag + projectTag): {project}, strings.ToLower(principalARN): {administrators}}
	spelling := map[string]string{strings.ToLower(principalARN): principalARN} // IAM takes any, and people read it
	var shared []string
	for _, p := range permissions {
		shared = union(shared, p.Events)
		for _, g := range p.Roles {
			for _, key := range slices.Sorted(maps.Keys(g.Tags)) {
				if low := strings.ToLower(principalTag + key); spelling[low] == "" {
					spelling[low] = principalTag + key
				}
			}
		}
	}
	spelling[strings.ToLower(principalTag+projectTag)] = principalTag + projectTag
	statement := func(sid, operator string, value any, who clause) map[string]any {
		conditions := map[string]map[string]any{operator: {eventKey: value}}
		for key, values := range who {
			not := "StringNotEquals"
			if key == strings.ToLower(principalARN) {
				not = "ArnNotLike"
			}
			if conditions[not] == nil {
				conditions[not] = map[string]any{}
			}
			conditions[not][spelling[key]] = one(values)
		}
		return map[string]any{"Sid": sid, "Effect": "Deny", "Principal": "*", "Action": []string{"events:CreateSubscriber", "events:UpdateSubscriber"},
			"Resource": BusPlaceholder, "Condition": conditions}
	}
	statements := []map[string]any{
		statement("NamesNoEvent", "Null", "true", everyoneElse),
		statement("NotShared", "ForAnyValue:StringNotEquals", one(shared), everyoneElse),
	}
	nameless := map[string]bool{everyoneElse.String(): true}
	for i, g := range groups(permissions, environment, typ) {
		ways, ok := failing(g.roles, everyoneElse)
		if !ok {
			return nil, false
		}
		for j, w := range ways {
			if !nameless[w.String()] {
				nameless[w.String()] = true
				statements = append(statements, statement(fmt.Sprintf("NamesNoEvent%d", len(nameless)), "Null", "true", w))
			}
			statements = append(statements, statement(fmt.Sprintf("NotGranted%dx%d", i+1, j+1), "ForAnyValue:StringEquals", one(g.events), w))
		}
	}
	return map[string]any{"Version": "2012-10-17", "Statement": statements}, true
}

// size is how long the policy can be in AWS, with the longest partition and Region.
func size(policy map[string]any, busName string) int {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if enc.Encode(policy) != nil {
		return maxPolicy + 1 // unreachable: it is only texts and lists
	}
	const partition, account = "aws-us-gov", "123456789012"
	bus := "arn:" + partition + ":events:ap-northeast-1:" + account + ":event-busv2/" + busName + "/" + strings.Repeat("x", 36)
	return len(strings.NewReplacer(PartitionPlaceholder, partition, AccountPlaceholder, account, BusPlaceholder, bus).Replace(out.String())) - 1
}
