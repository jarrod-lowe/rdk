package repofs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUpdate(t *testing.T) {
	root := t.TempDir()
	real, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]Store{"disk": real, "memory": NewMem()} {
		t.Run(name, func(t *testing.T) {
			has := func(want map[string]string) {
				t.Helper()
				for file, text := range want {
					if b, err := s.ReadFile(file); (text == "") != (err != nil) || string(b) != text {
						t.Errorf("%s has %q, %v", file, b, err)
					}
				}
			}
			if err := s.Update("copies", map[string][]byte{"copies/a/x.json": []byte("1"), "copies/b/y.json": []byte("2")}, nil); err != nil {
				t.Fatal(err)
			}
			if err := s.Update("copies", map[string][]byte{"copies/a/x.json": []byte("3")}, []string{"copies/b/y.json", "copies/b/gone.json"}); err != nil {
				t.Fatal(err)
			}
			has(map[string]string{"copies/a/x.json": "3", "copies/b/y.json": ""})
			if entries, err := s.ReadDir("copies"); err != nil || len(entries) != 1 {
				t.Errorf("an empty directory is left: %v, %v", entries, err)
			}
			for _, bad := range []string{"other/x", "copies", "copies/../x", "/copies/x", "copies/", "copiesx/a"} {
				if s.Update("copies", map[string][]byte{bad: []byte("x")}, nil) == nil || s.Update("copies", nil, []string{bad}) == nil {
					t.Errorf("%q is taken", bad)
				}
			}
			info, err := s.HoldLock("mine")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Update("copies", map[string][]byte{"copies/a/x.json": []byte("4")}, nil); !errors.Is(err, ErrLocked) {
				t.Errorf("under a lock: %v", err)
			}
			has(map[string]string{"copies/a/x.json": "3"})
			if err := s.Unlock(info.ID); err != nil {
				t.Fatal(err)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(root, ".rdk", "apply.lock")); err == nil {
		t.Error("the lock is still there")
	}
	// Neither goes through a symlink to what is not rdk's.
	if err := os.MkdirAll(filepath.Join(root, "mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "mine", "x.json"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../mine", filepath.Join(root, "copies", "link")); err != nil {
		t.Skip("no symlinks here")
	}
	if err := real.Update("copies", map[string][]byte{"copies/link/x.json": []byte("x")}, nil); !errors.Is(err, ErrUnsafePath) {
		t.Errorf("a write through a symlink: %v", err)
	}
	if err := real.Update("copies", nil, []string{"copies/link/x.json"}); !errors.Is(err, ErrUnsafePath) {
		t.Errorf("a removal through a symlink: %v", err)
	}
}
