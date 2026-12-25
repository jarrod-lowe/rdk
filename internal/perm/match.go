package perm

import "strings"

// canMatch says whether some text could match both patterns, in which * is any
// text and ? any one character. It ignores letter case. It is asked whether a
// statement could reach something that needs a denial, so it must never say no
// wrongly.
func canMatch(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	// reach[j] is whether the first i characters of a and j of b can match.
	reach := make([]bool, len(b)+1)
	for i := 0; i <= len(a); i++ {
		next := make([]bool, len(b)+1)
		for j := 0; j <= len(b); j++ {
			switch {
			case i == 0 && j == 0:
				next[j] = true
			case i > 0 && a[i-1] == '*':
				next[j] = reach[j] || j > 0 && next[j-1]
			}
			if j > 0 && b[j-1] == '*' {
				next[j] = next[j] || next[j-1] || i > 0 && reach[j]
			}
			if i > 0 && j > 0 && a[i-1] != '*' && b[j-1] != '*' && (a[i-1] == b[j-1] || a[i-1] == '?' || b[j-1] == '?') {
				next[j] = next[j] || reach[j-1]
			}
		}
		reach = next
	}
	return reach[len(b)]
}

// loose is a resource as a pattern for canMatch: what rdk or IAM fills in could be
// anything.
func loose(r string) string { return bracesPattern.ReplaceAllString(r, "*") }

// canReach says whether two resources could be the same, part by part. IAM matches an
// ARN as one text, so a * for the region can run on into a name that has a colon. The
// things this is asked about, API Gateway's paths and the sorts of a few other
// resources, have no name before the part that tells them apart.
func canReach(r, pattern string) bool {
	if r == "*" {
		return true
	}
	a, b := splitARN(r), splitARN(pattern)
	if len(a) != len(b) {
		return canMatch(loose(r), loose(pattern))
	}
	for i := range a {
		if !canMatch(loose(a[i]), loose(b[i])) {
			return false
		}
	}
	return true
}

// canBeSame is canReach for two resources of definitions, in which the project's name
// is the same text, and the region and account could be any.
func canBeSame(a, b string) bool {
	fill := Values{Project: "<project>", Environment: "<environment>", Account: "*", Region: "*", Partition: "*", Stack: "*"}.Fill
	return a == "*" || b == "*" || canReach(fill(a), fill(b))
}

// canDo says whether the statement could allow an action on a resource.
func (s Statement) canDo(action, resource string) bool {
	for _, a := range s.Actions {
		if !canMatch(a, action) {
			continue
		}
		for _, r := range s.Resources {
			if canReach(r, resource) {
				return true
			}
		}
	}
	return false
}
