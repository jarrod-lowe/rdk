package fetch

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/manifest"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/sharedpolicies"
)

const (
	// maxUnpacked is how much an archive can come to, and maxPolicy the largest file that is a policy.
	maxUnpacked = 256 << 20
	maxPolicy   = 256 << 10
	// maxPolicies is how many of those a source can have.
	maxPolicies = 100
	// maxRefused is how many of the files that cannot be there a message names.
	maxRefused = 5
)

// archive is what rdk takes from the archive of a repository. A stranger made it, so nothing of it
// is written under a name, or shown in a message, that is not checked first.
type archive struct {
	commit string
	// files are those in rdk/ that can be policies, by their names, with Git's line endings.
	files map[string][]byte
	// refused says what else is in rdk/, and may not be.
	refused []string
}

var commitRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// unpack reads an archive as GitHub makes them: everything is in one directory, and the commit is
// in a comment. The error is for something else, or for more than rdk reads.
func unpack(raw []byte) (archive, error) {
	out := archive{files: map[string][]byte{}}
	broken := errors.New("it is not a whole archive of a repository")
	unzipped, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return out, broken
	}
	limit := &io.LimitedReader{R: unzipped, N: maxUnpacked + 1}
	entries := tar.NewReader(limit)
	seen := map[string]bool{} // in small letters, as some file systems take those for the same
	said := map[string]bool{}
	refuse := func(name, why string) {
		if !said[name] { // a directory has many files
			out.refused = append(out.refused, quoted(name)+" "+why)
		}
		said[name] = true
	}
	for {
		h, err := entries.Next()
		if limit.N <= 0 {
			return out, fmt.Errorf("it comes to more than %d MiB", maxUnpacked>>20)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil && !errors.Is(err, tar.ErrInsecurePath) { // the name is checked here, as rdk's own rule
			return out, broken
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			out.commit = h.PAXRecords["comment"]
			continue
		}
		parts := strings.Split(strings.TrimSuffix(h.Name, "/"), "/")
		if strings.ContainsAny(h.Name, "\\\x00") || slices.ContainsFunc(parts, func(p string) bool { return p == "" || p == "." || p == ".." }) {
			return out, fmt.Errorf("it has a file with the unsafe name %q", quoted(h.Name))
		}
		if len(parts) < 2 || parts[1] != apply.DefsDir {
			continue
		}
		parts = parts[1:]
		shown := strings.Join(parts[:min(len(parts), 2)], "/")
		isDir, isFile := h.Typeflag == tar.TypeDir, h.Typeflag == tar.TypeReg
		if len(parts) == 1 {
			if !isDir {
				refuse(shown, "is not a directory")
			}
			continue
		}
		name := parts[1]
		switch {
		case name == parse.DeploymentsDir && (isDir || len(parts) > 2), name == "config.yaml" && isFile && len(parts) == 2:
		case isDir || len(parts) > 2:
			refuse(shown, "is a directory")
		case !isFile:
			refuse(shown, "is a link, or something else that is not a file")
		case !sharedpolicies.ValidName(name):
			refuse(shown, "is not a policy: the name of one ends in .yaml, and has only letters, digits, dots, dashes and underscores")
		case seen[strings.ToLower(shown)]:
			refuse(shown, "is there twice, or differs from another only in capital letters")
		case len(out.files) == maxPolicies:
			return out, fmt.Errorf("it has more than %d policies", maxPolicies)
		default:
			seen[strings.ToLower(shown)] = true
			text, err := io.ReadAll(io.LimitReader(entries, maxPolicy+1))
			if err != nil {
				return out, broken
			}
			if len(text) > maxPolicy {
				refuse(shown, fmt.Sprintf("is larger than %d KiB", maxPolicy>>10))
				continue
			}
			out.files[name] = manifest.LF(text)
		}
	}
	if !commitRE.MatchString(out.commit) {
		return out, errors.New("it does not say which commit it is of")
	}
	if len(out.files)+len(out.refused) == 0 {
		out.refused = []string{"there is no policy in " + apply.DefsDir + "/"}
	}
	if more := len(out.refused) - maxRefused; more > 0 {
		out.refused = append(out.refused[:maxRefused], fmt.Sprintf("and %d more", more))
	}
	return out, nil
}
