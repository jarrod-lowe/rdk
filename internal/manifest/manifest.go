// Package manifest implements DD-14: rdk's only cross-apply state, recording
// the last-apply version and a content hash for every rdk-owned file that
// lives outside the managed directory.
package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
)

// Manifest is persisted as manifest.json inside the managed dir.
type Manifest struct {
	RdkVersion   string            `json:"rdk_version"`
	OutsideFiles map[string]string `json:"outside_files"` // repo-relative path -> sha256

	// StaleOutsideFiles are files rdk wrote that this manifest's apply no
	// longer generates and is deleting. It is present only in the manifest
	// published for the span between the managed-dir swap and the deletes
	// (apply then publishes a final manifest without it), so a crash in that
	// span leaves a manifest that still names what must be deleted, instead
	// of orphaning the file for ever. The hash has the same meaning as in
	// OutsideFiles: what rdk last wrote there.
	StaleOutsideFiles map[string]string `json:"stale_outside_files,omitempty"`
}

// Parse reads a manifest.json. Unknown fields are ignored (a newer rdk may
// have added some); anything that is not a JSON object is an error.
func Parse(b []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return Manifest{}, fmt.Errorf("not a valid manifest: %w", err)
	}
	return m, nil
}

// Version is the rdk_version in a manifest, also in one that Parse refuses, or
// empty if there is none to read. Every rdk that was ever released reads it in this
// way to see that a newer one made the files (DD-25). So a manifest must always be a
// JSON object in this place, with the version as a string under this name; anything
// else in it may change.
func Version(b []byte) string {
	var m struct {
		RdkVersion json.RawMessage `json:"rdk_version"`
	}
	var v string
	if json.Unmarshal(b, &m) != nil || json.Unmarshal(m.RdkVersion, &v) != nil {
		return ""
	}
	return v
}

// Tracked is every path rdk has written and not yet confirmed removed, with
// the hash it wrote: the outside files and the pending removals together.
func (m Manifest) Tracked() map[string]string {
	t := make(map[string]string, len(m.OutsideFiles)+len(m.StaleOutsideFiles))
	for p, h := range m.StaleOutsideFiles {
		t[p] = h
	}
	for p, h := range m.OutsideFiles {
		t[p] = h
	}
	return t
}

// Hash returns the hex sha256 of content.
func Hash(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// LF is content with Git's line endings. On Windows Git can check a file out with
// others, which is not an edit, and which checking it out again does not change.
func LF(content []byte) []byte { return bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n")) }

// Plan is the outcome of Reconcile: what to write and what to delete.
type Plan struct {
	Writes  []string
	Deletes []string
}

// Kind classifies a conflict.
type Kind int

const (
	// Collision: the file exists and rdk never wrote it.
	Collision Kind = iota
	// Edited: rdk wrote it, it still generates it, and the hash differs.
	Edited
	// StaleEdited: rdk wrote it, no longer generates it, and the hash differs.
	StaleEdited
)

// Conflict is one file Reconcile refuses to touch.
type Conflict struct {
	Path string
	Kind Kind
}

// Reconcile applies the DD-14 decision table. planned maps repo-relative
// paths to the content rdk wants to write this apply; readDisk reports the
// current on-disk content of a repo-relative path (and whether there is any),
// or an error when it cannot tell. Any detected user edit of an rdk-owned
// file is a conflict — never a silent overwrite or delete — and every
// conflict is returned, sorted by path, so one run reports them all. An error
// is for a file that could not be read at all.
//
// One addition to DD-14's table: a file whose content already equals what is
// about to be written is written without conflict, whatever the manifest says
// (see DD-14's note on crash recovery). Overwriting identical bytes destroys
// nothing, and it is what a previous apply that wrote the file and then
// failed before publishing the manifest looks like.
func Reconcile(prev Manifest, planned map[string][]byte, readDisk func(string) ([]byte, bool, error)) (Plan, []Conflict, error) {
	var plan Plan
	var conflicts []Conflict
	tracked := prev.Tracked()

	var paths []string
	for p := range planned {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		prevHash, isTracked := tracked[p]
		current, exists, err := readDisk(p)
		if err != nil {
			return Plan{}, nil, fmt.Errorf("%s: %w", p, err)
		}
		switch {
		case exists && Hash(current) == Hash(planned[p]):
			plan.Writes = append(plan.Writes, p)
		case !isTracked && exists:
			conflicts = append(conflicts, Conflict{p, Collision})
		case isTracked && exists && Hash(current) != prevHash:
			conflicts = append(conflicts, Conflict{p, Edited})
		default:
			// New, or ours-untouched, or ours-but-vanished: write
			// unconditionally (philosophy rule 13 — never diff).
			plan.Writes = append(plan.Writes, p)
		}
	}

	var stale []string
	for p := range tracked {
		if _, still := planned[p]; !still {
			stale = append(stale, p)
		}
	}
	sort.Strings(stale)
	for _, p := range stale {
		current, exists, err := readDisk(p)
		if err != nil {
			return Plan{}, nil, fmt.Errorf("%s: %w", p, err)
		}
		switch {
		case !exists:
			// already gone; nothing to do
		case Hash(current) == tracked[p]:
			plan.Deletes = append(plan.Deletes, p)
		default:
			conflicts = append(conflicts, Conflict{p, StaleEdited})
		}
	}
	if len(conflicts) > 0 {
		// Planned and stale files were checked in two passes; one run reports
		// them in one order, by path.
		sort.Slice(conflicts, func(i, j int) bool { return conflicts[i].Path < conflicts[j].Path })
		return Plan{}, conflicts, nil
	}
	return plan, nil, nil
}
