package openapi

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// segment is a part of a path between two slashes.
type segment struct {
	name     string // of the variable; "" if the segment is fixed text
	catchAll bool   // {name+}
	text     string
}

var (
	variable = regexp.MustCompile(`^\{([A-Za-z0-9._-]+)(\+?)\}$`)
	// fixed is what a URL has in a segment without an escape. An escape is left out, as
	// API Gateway matches the path after it has decoded it. So is *, which a URL may have: in
	// an IAM policy it matches anything, so who may make one call could make others.
	fixed = regexp.MustCompile(`^[A-Za-z0-9._~!$&'()+,;=:@-]+$`)
)

// checkVariableSegment holds the rule that a variable is a whole segment, so that
// /labels/{id}:restore is refused. What AWS makes of such a path is not documented, and a
// route that takes other requests than it seems to is worse than none. If a live test
// shows that it works, this is the one place to change.
func checkVariableSegment(s string) (summary, hint string) {
	if !strings.ContainsAny(s, "{}") || variable.MatchString(s) {
		return "", ""
	}
	if before, after, ok := strings.Cut(s, "}"); ok && strings.HasPrefix(s, "{") && variable.MatchString(before+"}") {
		return fmt.Sprintf("the variable %s} is only a part of the segment %q, and AWS takes only whole segments", before, s),
			fmt.Sprintf("give what follows a segment of its own, such as %s}/%s", before, strings.TrimLeft(after, ":.-_~"))
	}
	return fmt.Sprintf("the segment %q is not one whole variable", s), "a variable is a whole segment between slashes, such as {id}, and its name has letters, digits, dots, dashes and underscores"
}

// path reads a path. It reports what AWS cannot have, and returns nil then.
func (r *reader) path(n *node) []segment {
	bad := func(summary, hint string) []segment {
		r.report(n, RulePath, summary, hint)
		return nil
	}
	if n.key == "/" {
		return []segment{}
	}
	var out []segment
	parts := strings.Split(n.key[1:], "/")
	for i, part := range parts {
		if part == "" {
			return bad("the path has an empty segment", "remove the slash at the end, or the double one")
		}
		if summary, hint := checkVariableSegment(part); summary != "" {
			return bad(summary, hint)
		}
		s := segment{text: part}
		if m := variable.FindStringSubmatch(part); m != nil {
			s.name, s.catchAll = m[1], m[2] == "+"
		} else if !fixed.MatchString(part) {
			return bad(fmt.Sprintf("the segment %q has a character that a path cannot have as it is", part), "use letters, digits, and - . _ ~ ! $ & ' ( ) + , ; = : @")
		}
		if s.catchAll && i != len(parts)-1 {
			return bad(fmt.Sprintf("%s takes the rest of the path, and it is not the last segment", part), "move it to the end, or remove the +")
		}
		if s.name != "" && slices.ContainsFunc(out, func(o segment) bool { return o.name == s.name }) {
			return bad(fmt.Sprintf("the path has two variables %q", s.name), "give each a name of its own")
		}
		out = append(out, s)
	}
	return out
}

// shape is what a path matches: two paths with one shape are one route to AWS, whatever
// the names of their variables.
func shape(path []segment) string {
	var b strings.Builder
	for _, s := range path {
		switch {
		case s.catchAll:
			b.WriteString("/{+}")
		case s.name != "":
			b.WriteString("/{}")
		default:
			b.WriteString("/" + s.text)
		}
	}
	return b.String()
}
