// Package ownmod knows the versions in rdk's own go.mod. What rdk generates asks a
// project for the modules at the versions that rdk itself was built and tested with, so
// go.mod is the one place that has them, and Dependabot raises them there (DD-33).
//
// Go lets only a package in the root of the module embed go.mod, so main does, and gives
// it to Set as the program starts. In the tests of any other package, testkit.OwnModule does.
package ownmod

import (
	"golang.org/x/mod/modfile"
)

var versions map[string]string

// Set gives this package the content of rdk's go.mod. Call it from an init function, as
// nothing guards it against a call at the same time.
func Set(goMod []byte) {
	f, err := modfile.Parse("go.mod", goMod, nil)
	if err != nil {
		panic("ownmod: rdk's own go.mod: " + err.Error()) // unreachable: rdk was built with it
	}
	versions = map[string]string{}
	for _, r := range f.Require {
		versions[r.Mod.Path] = r.Mod.Version
	}
}

// Version is the version of a module that rdk's go.mod requires. To ask for one that is
// not there is a mistake in rdk, which every test that generates a Lambda finds.
func Version(module string) string {
	if versions == nil {
		panic("ownmod: Set was not called: a test needs testkit.OwnModule in an init function")
	}
	v, ok := versions[module]
	if !ok {
		panic("ownmod: rdk's go.mod does not require " + module)
	}
	return v
}
