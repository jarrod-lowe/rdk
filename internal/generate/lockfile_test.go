package generate

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// The lock is in every generated tree, for the version the root requires.
func TestBuildLocksTheProvider(t *testing.T) {
	set, err := Build(demoDefs(), nil, connect.Graph{}, naming.Table{}, Context{})
	if err != nil {
		t.Fatal(err)
	}
	if !set.Has(repofs.Managed("terraform/.terraform.lock.hcl")) {
		t.Fatal("no lock file generated")
	}
	lock := providerLockFile()
	for _, want := range []string{
		`provider "registry.terraform.io/` + awsProviderSource + `" {`,
		`  version     = "` + awsProviderVersion + `"`,
		`  constraints = "` + awsProviderVersion + `"`,
	} {
		if !strings.Contains(lock, want+"\n") {
			t.Errorf("lock lacks %q:\n%s", want, lock)
		}
	}
}

// Terraform writes hashes sorted and without repeats; the same form here keeps
// it from finding anything to rewrite.
func TestProviderHashesAreWellFormed(t *testing.T) {
	h1 := regexp.MustCompile(`^h1:[A-Za-z0-9+/]{43}=$`)
	zh := regexp.MustCompile(`^zh:[0-9a-f]{64}$`)
	var h1s, zhs int
	for _, h := range awsProviderHashes {
		switch {
		case h1.MatchString(h):
			h1s++
		case zh.MatchString(h):
			zhs++
		default:
			t.Errorf("malformed hash %q", h)
		}
	}
	if h1s != 4 || zhs == 0 {
		t.Errorf("%d h1 and %d zh hashes, want one h1 for each of the four platforms and the release's zh", h1s, zhs)
	}
	if !slices.IsSorted(awsProviderHashes) || len(slices.Compact(slices.Clone(awsProviderHashes))) != len(awsProviderHashes) {
		t.Error("hashes are not sorted and unique")
	}
}
