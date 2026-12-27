// Package testfile is for tests that write programs, and run them.
package testfile

import (
	"io/fs"
	"os"
	"syscall"
)

// Write is os.WriteFile for a file that will be run, in a test that runs beside
// others. A process that another test starts while the file is open for writing has
// it open too, for a moment, and until then nobody can run the file: "text file
// busy". So nothing is started while this writes.
func Write(name string, data []byte, perm fs.FileMode) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(name, data, perm)
}
