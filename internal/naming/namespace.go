package naming

import (
	"errors"
	"fmt"
	"strings"
)

// AWS builds a namespace for names AWS itself requires to be unique within
// the given scope: the service's resource type, then whatever scopes that
// uniqueness (an account, a region, or nothing for a global name). Kinds that
// create the same type of resource call this with the same arguments, so they
// compare against each other:
//
//	AWS("iam-role", account)
//	AWS("lambda-function", account, region)
//	AWS("log-group", account, region)
//	AWS("s3-bucket")
//
// Empty parts and any "/" are errors: "//" or a slash inside a part would let
// two differently scoped namespaces build the same string ("a","b/c" and
// "a/b","c"). The namespace is opaque to the
// policy; the "aws/" prefix keeps other providers' namespaces apart.
func AWS(service string, parts ...string) (string, error) {
	if service == "" {
		return "", errors.New("namespace has no service")
	}
	if strings.Contains(service, "/") {
		return "", fmt.Errorf("namespace service %q contains \"/\"", service)
	}
	for i, p := range parts {
		switch {
		case p == "":
			return "", fmt.Errorf("namespace for %q: part %d is empty", service, i+1)
		case strings.Contains(p, "/"):
			return "", fmt.Errorf("namespace for %q: part %d (%q) contains \"/\"", service, i+1, p)
		}
	}
	return "aws/" + service + strings.Join(append([]string{""}, parts...), "/"), nil
}
