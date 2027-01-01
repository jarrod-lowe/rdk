//go:build !unix

package main

import "os/exec"

// Lambda runs Linux. This is so that the repository's other tools can read the package elsewhere.
func ownGroup(*exec.Cmd) {}

func stop(cmd *exec.Cmd) error { return cmd.Process.Kill() }
