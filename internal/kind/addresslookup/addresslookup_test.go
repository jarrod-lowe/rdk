package addresslookup

import (
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestAModuleWithTheLookup(t *testing.T) {
	module := In(fstest.MapFS{"main.tf": {Data: []byte("a")}, "outputs.tf": {Data: []byte("b")}, "more/x.tf": {Data: []byte("c")}})
	if err := fstest.TestFS(module, "main.tf", "outputs.tf", "more/x.tf"); err != nil {
		t.Error(err)
	}
	var names []string
	if err := fs.WalkDir(module, ".", func(p string, _ fs.DirEntry, err error) error { names = append(names, p); return err }); err != nil || len(names) != 6 {
		t.Errorf("%q, %v", names, err)
	}
	if b, err := fs.ReadFile(module, "lookup.tf"); err != nil || len(b) == 0 {
		t.Errorf("%s, %v", b, err)
	}
}
