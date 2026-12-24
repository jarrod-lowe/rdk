package naming

import (
	"errors"
	"fmt"
	"strings"
)

// MaxRolePathLength is rdk's limit for a path, a quarter of IAM's 512. Each
// character counts several times against the size of the apply role's policies.
const MaxRolePathLength = 128

// CheckRolePath reports the first rule an IAM role path breaks, whichever policy
// it came from. The path goes into the patterns of the apply role's permissions
// (role<path>*), so this is stricter than IAM: a wildcard, a policy variable or
// a quote would change what those permissions mean.
//
// "/" alone is refused, as every role is under it, and so is every name with no
// path. rdk's own plan role, apply role and boundary policy have none, and their
// names cannot hold a slash, so no path that passes can contain them.
func CheckRolePath(p string) error {
	switch {
	case p == "":
		return errors.New("the path is empty")
	case len(p) > MaxRolePathLength:
		return fmt.Errorf("path %q is %d characters; over the limit of %d", p, len(p), MaxRolePathLength)
	case p == "/":
		return errors.New("path \"/\" holds every role in the account, rdk's own included")
	case !strings.HasPrefix(p, "/"), !strings.HasSuffix(p, "/"):
		return fmt.Errorf("path %q must begin and end with a slash", p)
	}
	segments := strings.Split(p[1:len(p)-1], "/")
	for _, s := range segments {
		if s == "" {
			return fmt.Errorf("path %q has an empty segment", p)
		}
		for _, r := range s {
			if !strings.ContainsRune(rolePathCharacters, r) {
				return fmt.Errorf("path %q: only letters, digits and +=,.@_- are allowed between slashes, not %q", p, r)
			}
		}
	}
	if s := segments[0]; s == "aws-service-role" || s == "aws-reserved" {
		return fmt.Errorf("path %q: AWS keeps /%s/ for itself", p, s)
	}
	return nil
}

// rolePathCharacters are the ones IAM takes in a role's name.
const rolePathCharacters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+=,.@_-"

// RolePathsOverlap says whether one path holds the other, or they are equal: a
// permission for the roles under one would then reach roles under the other.
// Both must have passed CheckRolePath; ending in a slash is what makes a plain
// prefix the right test.
func RolePathsOverlap(a, b string) bool { return strings.HasPrefix(a, b) || strings.HasPrefix(b, a) }
