package ghrepo

import (
	"strings"
	"testing"
)

func TestRepositoryRules(t *testing.T) {
	long := strings.Repeat("a", 39)
	good := []string{"acme/acme", "Acme-Org/my.repo_1", "a/b", long + "/x", "o/" + strings.Repeat("n", 100), "o/.github", "o/...", "o/-x", "a-b-c/n"}
	bad := []string{"", "acme", "/x", "x/", "a/b/c", "-a/b", "a-/b", "a--b/n", "a_b/n", "o/.", "o/..", "o/has space", "o/" + strings.Repeat("n", 101), long + "a/x", "o/n@x", "https://github.com/a/b"}
	for _, r := range good {
		if !ValidRepository(r) {
			t.Errorf("repository %q rejected", r)
		}
	}
	for _, r := range bad {
		if ValidRepository(r) {
			t.Errorf("repository %q accepted", r)
		}
	}
}

func TestIDRules(t *testing.T) {
	for _, good := range []string{"1", "41766555", "1508062318"} {
		if !ValidID(good) {
			t.Errorf("id %q rejected", good)
		}
	}
	for _, bad := range []string{"", "abc", "-1", "1 2", "012", "0", "123456789012345678901"} {
		if ValidID(bad) {
			t.Errorf("id %q accepted", bad)
		}
	}
}
