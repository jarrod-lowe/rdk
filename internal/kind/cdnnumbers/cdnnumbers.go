// Package cdnnumbers is the helper function that reads how many answers in the 500s a CDN gave (DD-65).
// CloudFront's numbers are only in us-east-1, and an alarm sees its own Region only. So the alarm of
// a CDN asks this function, which is in the alarm's Region and looks in us-east-1.
//
// It is in Python, as a project with a CDN may have no Go of its own, and Lambda's Python has AWS's
// SDK. Its zip is in the module, so that neither Terraform nor the pipeline has anything to build. It is
// not compressed, and a test checks that it holds the source and nothing else.
package cdnnumbers

import (
	"embed"
	"io/fs"

	"github.com/jarrod-lowe/rdk/internal/kind/helper"
)

//go:embed module
var moduleFS embed.FS

// New returns the helper with its module subtree rooted for vendoring.
func New() helper.Helper {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return helper.Helper{Name: "cdn-numbers", Module: sub,
		Does: "reads the numbers of the project's CDNs for their alarms, as CloudFront has them in us-east-1 only"}
}
