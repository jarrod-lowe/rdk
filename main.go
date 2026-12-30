package main

import (
	_ "embed"
	"os"

	"github.com/jarrod-lowe/rdk/cmd"
	"github.com/jarrod-lowe/rdk/internal/ownmod"
)

// goMod is rdk's own, which has the versions that a project's go.mod needs (ownmod). Only
// a package in this directory can embed it.
//
//go:embed go.mod
var goMod []byte

//go:embed go.sum
var goSum []byte

func init() { ownmod.Set(goMod, goSum) }

func main() {
	os.Exit(cmd.Execute())
}
