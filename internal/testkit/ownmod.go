package testkit

import (
	"os"
	"path/filepath"

	"github.com/jarrod-lowe/rdk/internal/ownmod"
)

// OwnModule gives ownmod rdk's go.mod and go.sum, as main does in the program. The init function of
// a test file calls it, in each package whose tests generate a Lambda.
func OwnModule() {
	dir, err := os.Getwd() // of the package, for a test
	if err != nil {
		panic(err)
	}
	for {
		b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil {
			sums, err := os.ReadFile(filepath.Join(dir, "go.sum"))
			if err != nil {
				panic(err)
			}
			ownmod.Set(b, sums)
			return
		}
		if parent := filepath.Dir(dir); parent != dir {
			dir = parent
			continue
		}
		panic("testkit: there is no go.mod above the package")
	}
}
