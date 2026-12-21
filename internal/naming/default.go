package naming

import (
	"errors"
	"fmt"
	"strings"
)

// Default is the default policy. It is not configurable yet; DD-7's policy
// layer will make it replaceable.
//
//	Flat:         <project>-<env>-<resource>
//	Flat, global: <project>-<env>-<resource>-<account>
//	Path:         /<project>/<env>/<resource>
//	Path, global: /<project>/<env>/<resource>/<account>
//
// A qualifier is appended after all of those (-<qualifier> or /<qualifier>),
// so the account always sits next to the resource and the qualifier is last.
// The namespace, environment type and region play no part in the name.
//
// The account makes a global name implausible to collide with a stranger's:
// the other parts are only unique within this repo, while no one else can own
// resources in this account.
//
// The default policy never renames to avoid a clash: it reports clashes, and
// since its names include the environment and the unique logical resource
// name, a clash means a kind asked twice in one namespace without
// qualifiers. A name depends on its request alone, so adding a resource can
// never rename another.
type Default struct{}

// NewNamer starts a naming run.
func (Default) NewNamer() Namer { return &defaultNamer{} }

type defaultNamer struct{ tracker Tracker }

func (n *defaultNamer) Name(req NameRequest) (string, error) {
	req.Shape = req.Shape.clone()
	if err := req.Shape.Valid(); err != nil {
		return "", fmt.Errorf("invalid shape: %w", err)
	}
	d := req.Data
	parts := []string{d.Project, d.Environment.Name, d.Resource}
	if req.Shape.Global {
		if d.Environment.Account == "" {
			return "", errors.New("a global name needs the environment's account, which is empty")
		}
		parts = append(parts, d.Environment.Account)
	}
	if d.Qualifier != "" {
		parts = append(parts, d.Qualifier)
	}
	var name string
	if req.Shape.Style == Path {
		name = "/" + strings.Join(parts, "/")
	} else {
		name = strings.Join(parts, "-")
	}
	if err := Check(req.Shape, name); err != nil {
		return "", err
	}
	n.tracker.Add(req, name)
	return name, nil
}

func (n *defaultNamer) Clashes() []Clash { return n.tracker.Clashes() }
