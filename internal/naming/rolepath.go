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
	first, err := checkSegments(p, "+=,.@_-")
	if err != nil {
		return err
	}
	if first == "aws-service-role" || first == "aws-reserved" {
		return fmt.Errorf("path %q: AWS keeps /%s/ for itself", p, first)
	}
	return nil
}

// checkSegments checks what is between the slashes of a path that begins and ends
// with one: letters, digits and the marks. It returns the first segment.
func checkSegments(p, marks string) (string, error) {
	segments := strings.Split(p[1:len(p)-1], "/")
	for _, s := range segments {
		if s == "" {
			return "", fmt.Errorf("path %q has an empty segment", p)
		}
		for _, r := range s {
			if !strings.ContainsRune(lettersAndDigits+marks, r) {
				return "", fmt.Errorf("path %q: only letters, digits and %s are allowed between slashes, not %q", p, marks, r)
			}
		}
	}
	return segments[0], nil
}

// CheckParameterPath reports the first rule that the path of an environment's SSM
// parameters breaks, whichever policy it came from. What the deploy roles may never
// read is written with it (DD-34), so a wildcard or a policy variable in it would open
// what is another's. "/" would open every parameter in the account.
func CheckParameterPath(p string) error {
	switch {
	case p == "":
		return errors.New("the path is empty")
	case len(p) > MaxParameterPathLength:
		return fmt.Errorf("path %q is %d characters; over the limit of %d", p, len(p), MaxParameterPathLength)
	case p == "/":
		return errors.New("path \"/\" holds every parameter in the account")
	case !strings.HasPrefix(p, "/"), !strings.HasSuffix(p, "/"):
		return fmt.Errorf("path %q must begin and end with a slash", p)
	}
	first, err := checkSegments(p, "._-")
	if err != nil {
		return err
	}
	if KeptBySSM(first) {
		return fmt.Errorf("path %q: AWS keeps what begins with aws or ssm for itself", p)
	}
	return nil
}

// KeptBySSM says whether AWS keeps the names under /<first>/ in Parameter Store for
// itself: it refuses all that begin with aws or ssm, /awsome/ too (measured). A project's name comes first in the default policy's path, so the config
// refuses such a name, whichever policy is used: a project should not be stuck with it.
func KeptBySSM(first string) bool {
	s := strings.ToLower(first)
	return strings.HasPrefix(s, "aws") || strings.HasPrefix(s, "ssm")
}

// MaxParameterPathLength is rdk's limit. SSM takes a name of about 1,000 characters,
// but each one counts against the size of the roles' policies.
const MaxParameterPathLength = 128

const lettersAndDigits = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// PathsOverlap says whether one path holds the other, or they are equal: a
// permission for what is under one would then reach what is under the other.
// Both must have passed CheckRolePath or CheckParameterPath; ending in a slash is
// what makes a plain prefix the right test.
func PathsOverlap(a, b string) bool { return strings.HasPrefix(a, b) || strings.HasPrefix(b, a) }
