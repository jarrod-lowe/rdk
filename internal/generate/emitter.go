package generate

import (
	"bytes"
	"fmt"

	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// emitter is the emit.Emitter that Build hands to code-generating kinds. It
// sits in front of the FileSet because FileSet.Bytes and Seed overwrite
// silently, which would make the output depend on definition order when two
// definitions collide; here a collision is an error naming the path.
type emitter struct {
	set     *repofs.FileSet
	managed map[string]emitted // by path relative to the managed directory
	seeds   map[string]bool    // by repo-relative path
}

type emitted struct {
	data   []byte
	shared bool
}

func newEmitter(set *repofs.FileSet) *emitter {
	return &emitter{set: set, managed: map[string]emitted{}, seeds: map[string]bool{}}
}

// Managed adds a file only this definition produces.
func (e *emitter) Managed(path string, data []byte) error {
	if _, dup := e.managed[path]; dup {
		return fmt.Errorf("generated file %s is produced twice", path)
	}
	return e.add(path, data, false)
}

// Shared adds a file several definitions produce; identical repeats are
// dropped, so it is written once whichever definition comes first.
func (e *emitter) Shared(path string, data []byte) error {
	if prev, dup := e.managed[path]; dup {
		if !prev.shared {
			return fmt.Errorf("generated file %s is produced both as a shared file and by a single definition", path)
		}
		if !bytes.Equal(prev.data, data) {
			return fmt.Errorf("shared generated file %s is produced with two different contents", path)
		}
		return nil
	}
	return e.add(path, data, true)
}

func (e *emitter) add(path string, data []byte, shared bool) error {
	// Build writes README.md, the Terraform document and vendored modules
	// straight to the set, before any kind generates code; FileSet.Bytes would
	// let a kind silently replace them.
	if e.set.Has(repofs.Managed(path)) {
		return fmt.Errorf("generated file %s collides with a file rdk already produces", path)
	}
	if err := e.set.Bytes(repofs.Managed(path), data); err != nil {
		return err
	}
	e.managed[path] = emitted{data: data, shared: shared}
	return nil
}

// Seed adds a user-owned file, created once by Materialize.
func (e *emitter) Seed(path string, data []byte) error {
	return e.seed(path, data, false)
}

// SeedExecutable is Seed for a file created executable. It shares Seed's
// collision check, so one path cannot be seeded both ways.
func (e *emitter) SeedExecutable(path string, data []byte) error {
	return e.seed(path, data, true)
}

// SeedDir adds a user-owned directory. The set refuses one that holds another seed.
func (e *emitter) SeedDir(path string, files map[string][]byte) error {
	return e.set.SeedDir(repofs.AtRepoRoot(path), files)
}

func (e *emitter) seed(path string, data []byte, executable bool) error {
	if e.seeds[path] {
		return fmt.Errorf("seed file %s is produced twice", path)
	}
	add := e.set.Seed
	if executable {
		add = e.set.SeedExecutable
	}
	if err := add(repofs.AtRepoRoot(path), data); err != nil {
		return err
	}
	e.seeds[path] = true
	return nil
}
