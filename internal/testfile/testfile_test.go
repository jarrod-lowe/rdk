package testfile

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

// With os.WriteFile in place of Write, some of these fail with "text file busy".
func TestAProgramCanBeRunAsSoonAsItIsWritten(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Go(func() {
			for i := range 100 {
				p := filepath.Join(dir, fmt.Sprintf("%d-%d", worker, i))
				if err := Write(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
					t.Error(err)
				} else if out, err := exec.Command(p).CombinedOutput(); err != nil {
					t.Errorf("%v\n%s", err, out)
				}
			}
		})
	}
	wg.Wait()
}
