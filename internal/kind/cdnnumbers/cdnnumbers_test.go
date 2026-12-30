package cdnnumbers

import (
	"archive/zip"
	"bytes"
	"flag"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

var update = flag.Bool("update", false, "make the module's zip again from its source")

const (
	source = "cdn_numbers.py"
	packed = "cdn_numbers.zip"
)

// pack is a zip with the source alone. It is not compressed, so its bytes never depend on the version of
// Go. Its sizes come before the text and not after it, as not everything reads that in a file
// without compression.
func pack(t *testing.T, code []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	h := &zip.FileHeader{Name: source, Method: zip.Store, CRC32: crc32.ChecksumIEEE(code),
		CompressedSize64: uint64(len(code)), UncompressedSize64: uint64(len(code)),
		ModifiedDate: 1<<5 | 1} //nolint:staticcheck // 1 January 1980, the first that there is. CreateRaw takes no other field.
	h.SetMode(0o644)
	f, err := w.CreateRaw(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(code); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// What runs in AWS is the zip, and what people read is the source.
func TestTheZipHoldsExactlyTheSource(t *testing.T) {
	code, err := os.ReadFile(filepath.Join("module", source))
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(filepath.Join("module", packed), pack(t, code), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := fs.ReadFile(New().Module, packed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, pack(t, code)) {
		t.Fatalf("%s is not %s: go test ./internal/kind/cdnnumbers -run TestTheZip -update", packed, source)
	}
	r, err := zip.NewReader(bytes.NewReader(got), int64(len(got)))
	if err != nil || len(r.File) != 1 || r.File[0].Name != source || r.File[0].Mode() != 0o644 {
		t.Fatalf("%v, %+v", err, r)
	}
	f, err := r.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	if held, err := io.ReadAll(f); err != nil || !bytes.Equal(held, code) {
		t.Errorf("the zip holds something else: %v", err)
	}
}

// This runs the function from its zip, in Python, with a CloudWatch that is not there.
func TestTheNumbers(t *testing.T) {
	t.Parallel()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal("python3 is not installed, and an alarm must not pass without a test of its numbers")
	}
	out, err := exec.Command(python, "-B", filepath.Join("testdata", "cdn_numbers_test.py"), filepath.Join("module", packed)).CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("Ran 13 tests")) {
		t.Fatalf("%v\n%s", err, out)
	}
}
