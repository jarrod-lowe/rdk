// Package gitfiles lists the files of a repository, as git sees them.
package gitfiles

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// List is every file below dir that git tracks, or would if it were added, sorted, with paths from dir. A file that
// git ignores is not one of them, and neither are a link, a submodule and a file that is gone.
func List(dir string) ([]string, error) {
	cmd := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = dir
	var out, says bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &says
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git cannot list the files: %w: %s", err, strings.TrimSpace(says.String()))
	}
	var files []string
	for name := range strings.SplitSeq(out.String(), "\x00") {
		if name == "" {
			continue
		}
		if info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name))); err == nil && info.Mode().IsRegular() {
			files = append(files, name)
		}
	}
	slices.Sort(files)
	return slices.Compact(files), nil // git lists one with a merge conflict more than once
}
