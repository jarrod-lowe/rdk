package main

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
)

// A project whose tables send events, and with no Go code of its own, needs no go.mod. The build makes
// one zip for each such table, the same each time, with the relay and the table's settings.
func TestTheRelayIsBuiltWithoutAGoMod(t *testing.T) {
	t.Parallel()
	work := goldenProject(t, "table-events")
	applyNew(t, work)
	if _, err := os.Stat(filepath.Join(work, "go.mod")); err == nil {
		t.Fatal("the project has a go.mod")
	}
	sources, err := filepath.Glob(filepath.Join(work, apply.ManagedDir, "build", "*.go"))
	if err != nil || len(sources) == 0 {
		t.Fatal(sources, err)
	}
	var zips [2][]byte
	for i := range zips {
		if err := os.RemoveAll(filepath.Join(work, ".rdk", "build")); err != nil {
			t.Fatal(err)
		}
		mustGo(t, work, nil, append([]string{"run"}, sources...)...)
		zips[i] = mustRead(t, filepath.Join(work, ".rdk", "build", "orders.zip"))
	}
	if !bytes.Equal(zips[0], zips[1]) {
		t.Errorf("two builds gave different zips")
	}
	if all, _ := filepath.Glob(filepath.Join(work, ".rdk", "build", "*.zip")); len(all) != 1 {
		t.Errorf("want one zip, and got %v", all)
	}
	zr, err := zip.NewReader(bytes.NewReader(zips[0]), int64(len(zips[0])))
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) != 2 || zr.File[0].Name != "bootstrap" || zr.File[1].Name != "settings.json" {
		t.Fatalf("the zip has %v", zr.File)
	}
	f, err := zr.File[1].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	settings, err := io.ReadAll(f)
	if want := mustRead(t, filepath.Join(work, apply.ManagedDir, "table-relay", "tables", "orders.json")); err != nil || !bytes.Equal(settings, want) {
		t.Errorf("the settings in the zip are not the table's: %v", err)
	}
	// It has to start fast, so it stays small.
	if len(zips[0]) > 4<<20 {
		t.Errorf("the zip has %d bytes", len(zips[0]))
	}
}
