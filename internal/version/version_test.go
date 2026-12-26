package version

import (
	"runtime/debug"
	"testing"
)

func TestFrom(t *testing.T) {
	const sum = "h1:6NEbCh6MxxLdJEX/KsvicqaYyykocc07YjsziH0WpHE="
	tests := []struct {
		name    string
		version string
		sum     string
		want    string
	}{
		{"tag", "v1.2.3", sum, "v1.2.3"},
		{"pseudo-version", "v0.0.0-20261222042451-7d04deb3dea2", sum, "v0.0.0-20261222042451-7d04deb3dea2"},
		{"pseudo-version after a tag", "v1.2.4-0.20261222042453-c435886758c6", sum, "v1.2.4-0.20261222042453-c435886758c6"},
		{"devel", "(devel)", "", Dev},
		{"empty", "", "", Dev},
		{"not semver", "1.2.3", sum, Dev},
		{"checkout VCS stamp without sum", "v0.0.0-20261222042451-7d04deb3dea2", "", Dev},
		{"checkout tag without sum", "v1.2.3", "", Dev},
		{"dirty", "v1.2.4-0.20261222042453-c435886758c6+dirty", sum, Dev},
		{"dirty without sum", "v1.2.3+dirty", "", Dev},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := &debug.BuildInfo{Main: debug.Module{Version: tt.version, Sum: tt.sum}}
			if got := From(info, true); got != tt.want {
				t.Errorf("From(%q, sum %q) = %q, want %q", tt.version, tt.sum, got, tt.want)
			}
		})
	}
	t.Run("no build info", func(t *testing.T) {
		if got := From(nil, false); got != Dev {
			t.Errorf("From(nil,false) = %q", got)
		}
		info := &debug.BuildInfo{Main: debug.Module{Version: "v1.2.3", Sum: "x"}}
		if got := From(info, false); got != Dev {
			t.Errorf("From(info,false) = %q", got)
		}
	})
}

func TestOlder(t *testing.T) {
	const (
		commit1 = "v0.0.0-20261226081711-c0b70b812fec"
		commit2 = "v0.0.0-20261226103424-0c89a2035333"
	)
	// Each is older than the next.
	ordered := []string{commit1, commit2, "v0.1.0-rc.1", "v0.1.0", "v0.1.1-0.20261227000000-abcdef123456", "v0.1.1", "v0.2.0", "v0.10.0", "v1.0.0"}
	for i, a := range ordered {
		for j, b := range ordered {
			if got := Older(a, b); got != (i < j) {
				t.Errorf("Older(%q, %q) = %v", a, b, got)
			}
		}
		for _, unknown := range []string{Dev, "", "golden", "0.1.0", "(devel)"} {
			if Older(a, unknown) || Older(unknown, a) {
				t.Errorf("%q and %q were compared", a, unknown)
			}
		}
	}
}

// Commits that a rebase or a script made in one second.
func TestCommitsOfTheSameSecondAreNotCompared(t *testing.T) {
	for _, base := range []string{"v0.0.0-20261226105141-", "v0.1.1-0.20261226105141-", "v0.2.0-rc.1.0.20261226105141-"} {
		a, b := base+"6b6d20a6bdea", base+"86c3f88ade2b"
		if Older(a, b) || Older(b, a) {
			t.Errorf("%s and %s were compared", a, b)
		}
	}
}

func TestCurrentInTestBinary(t *testing.T) {
	if got := Current(); got != Dev {
		t.Errorf("Current() in a test binary = %q, want %q", got, Dev)
	}
}
