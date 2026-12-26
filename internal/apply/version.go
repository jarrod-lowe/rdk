package apply

import (
	"fmt"

	"golang.org/x/mod/semver"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/version"
)

// checkVersion compares the running rdk with the one that made the files that are
// there (DD-25). An older one is refused, unless the user said to go back: what a
// newer rdk fixed would quietly go again, and nothing else would say so. Any other
// change is described by the diagnostic, which is nil when there is none.
//
// A version that cannot be compared never stops an apply: a development build's, or
// a manifest's that is missing or is not a version.
func checkVersion(prev previousManifest, opts Options) (*diag.Diagnostic, error) {
	from, to := prev.RdkVersion, opts.Version
	if version.Older(to, from) && !opts.AllowOlder {
		return nil, diag.New(diag.Diagnostic{
			Code:    diag.CodeOlderRdk,
			File:    manifestPath,
			Summary: fmt.Sprintf("a newer rdk made these files: %s, and this one is %s", from, to),
			Hint: "install that version: go install github.com/jarrod-lowe/rdk@" + from + "\n" +
				"to go back on purpose, revert the commit of the upgrade, or run rdk apply --allow-older. Nothing was written",
			Attrs: []diag.Attr{diag.Str("from", from), diag.Str("to", to)},
		})
	}
	if !prev.present || from == to {
		return nil, nil
	}
	if from != version.Dev && !semver.IsValid(from) {
		// Whatever else is there is not repeated: the file may have been edited.
		from = "an unknown version"
	}
	summary := fmt.Sprintf("rdk changed from %s to %s: read the diff before you commit it, and bootstrap if the pipeline asks", from, to)
	if to == version.Dev {
		summary += ". The pipeline does not check files from a development build"
	}
	return &diag.Diagnostic{
		Code:    diag.CodeRdkVersionChanged,
		Summary: summary,
		Attrs:   []diag.Attr{diag.Str("from", from), diag.Str("to", to)},
	}, nil
}
