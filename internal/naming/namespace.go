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
// Empty parts are an error rather than a silent "//", which would make two
// differently scoped namespaces look alike. The namespace is opaque to the
// policy; the "aws/" prefix keeps other providers' namespaces apart.
func AWS(service string, parts ...string) (string, error) {
	if service == "" {
		return "", errors.New("namespace has no service")
	}
	for i, p := range parts {
		if p == "" {
			return "", fmt.Errorf("namespace for %q: part %d is empty", service, i+1)
		}
	}
	return "aws/" + service + strings.Join(append([]string{""}, parts...), "/"), nil
}
