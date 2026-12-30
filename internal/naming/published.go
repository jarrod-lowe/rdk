package naming

import (
	"errors"
	"fmt"
	"strings"
)

// PublishedRoot is where the default policy has every address that a project publishes for
// others (DD-43). The path holds nothing else, as whoever may look in a path sees all that is
// below it. A project's own parameters are under its name, so no project can be called this.
const PublishedRoot = "published"

// MaxPublishedNameLength is rdk's limit for the name of one published value. SSM takes about
// 1,000 characters with the ARN's start.
const MaxPublishedNameLength = 512

// MaxPublishedPathLength is rdk's limit for the two paths of published values. Each deploy
// role has them in its policies more than once, and IAM limits the size of those. The default's
// longest is 41.
const MaxPublishedPathLength = 64

// CheckPublishedPath is CheckParameterPath for the paths of published values, which are shorter.
func CheckPublishedPath(p string) error {
	if len(p) > MaxPublishedPathLength {
		return fmt.Errorf("path %q is %d characters; over the limit of %d", p, len(p), MaxPublishedPathLength)
	}
	return CheckParameterPath(p)
}

// maxParameterLevels is SSM's limit on the levels of a parameter's name.
const maxParameterLevels = 15

// CheckPublishedName reports the first rule that the name of a published value breaks, whichever
// policy it came from. path is that of the project's published values. The apply role may
// write nowhere else, and readers look nowhere else, so the name has to be inside it.
func CheckPublishedName(path, name string) error {
	rest, inside := strings.CutPrefix(name, path)
	switch {
	case !inside:
		return fmt.Errorf("name %q is not inside the project's path %q", name, path)
	case rest == "":
		return fmt.Errorf("name %q is the project's path, and names nothing in it", name)
	case strings.HasSuffix(name, "/"):
		return fmt.Errorf("name %q may not end with a slash", name)
	case len(name) > MaxPublishedNameLength:
		return fmt.Errorf("name %q is %d characters; over the limit of %d", name, len(name), MaxPublishedNameLength)
	case strings.Count(name, "/") > maxParameterLevels:
		return fmt.Errorf("name %q has %d levels, and SSM takes %d", name, strings.Count(name, "/"), maxParameterLevels)
	}
	_, err := checkSegments(name+"/", "._-")
	return err
}

// IsFlat says whether s has the form of Flat, which the names of addresses and of their values
// have: a policy can put them in a name as they are.
func IsFlat(s string) bool { return flatProblem(s) == "" }

// EntryInput is the Input of a Need for one entry of a module's input that is a map of names.
func EntryInput(input, entry string) string { return input + "/" + entry }

// FlatPattern is IsFlat as a regular expression, for a field's schema.
const FlatPattern = `^[a-z0-9]+(-[a-z0-9]+)*$`

// PublishedPath is /published/<env>/. An environment's name cannot hold a slash, so no two have
// paths of which one begins with the other.
func (n *defaultNamer) PublishedPath(env Environment) (string, error) {
	if err := checkPart("environment name", env.Name); err != nil {
		return "", err
	}
	p := "/" + PublishedRoot + "/" + env.Name + "/"
	return p, CheckPublishedPath(p)
}

// ProjectPublishedPath is /published/<env>/<project>/.
func (n *defaultNamer) ProjectPublishedPath(project string, env Environment) (string, error) {
	p, err := n.PublishedPath(env)
	if err != nil {
		return "", err
	}
	if err := checkPart("project", project); err != nil {
		return "", err
	}
	p += project + "/"
	return p, CheckPublishedPath(p)
}

// PublishedName is /published/<env>/<project>/<address>/<value>.
func (n *defaultNamer) PublishedName(project string, env Environment, address, value string) (string, error) {
	p, err := n.ProjectPublishedPath(project, env)
	if err != nil {
		return "", err
	}
	if err := errors.Join(checkPart("address", address), checkPart("value", value)); err != nil {
		return "", err
	}
	name := p + address + "/" + value
	return name, CheckPublishedName(p, name)
}
