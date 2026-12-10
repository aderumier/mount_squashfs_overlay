package main

// Overlay regressions found with Windows' cache on (-fileinfotimeout): WinFsp writes
// a file's cached pages through ANY open of the file, a read-only one included, as
// whole pages past the end of the file. Run with `make test-win` (Wine; the test
// image is made by mksquashfs first).

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/winfsp/go-winfsp"
	"github.com/winfsp/go-winfsp/gofs"
	"golang.org/x/sys/windows"
)

// testdata/test.squashfs holds lower.txt: lowerContent()
func lowerContent() []byte {
	return bytes.Repeat([]byte("0123456789"), 2000)
}

func testOverlay(t *testing.T) (*OverlayFileSystem, string) {
	t.Helper()
	img := os.Getenv("SQUASH_TEST_IMAGE")
	if img == "" {
		img = filepath.Join("testdata", "test.squashfs")
	}
	if _, err := os.Stat(img); err != nil {
		t.Skipf("no test image %s (make test-win)", img)
	}
	sq, err := NewSquashLayer(img)
	if err != nil {
		t.Fatal(err)
	}
	// removed best effort: a handle a test cannot close keeps its file
	upper, err := os.MkdirTemp("", "overlay-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(upper) })
	return &OverlayFileSystem{squash: sq, upperDir: upper}, upper
}

// A read-only open of a file of the upper layer can be written through: the data
// another open wrote was lost (a zero-filled DLL in the save folder).
func TestReadOnlyUpperOpenCanBeWrittenThrough(t *testing.T) {
	ofs, upper := testOverlay(t)
	if err := os.WriteFile(filepath.Join(upper, "saved.bin"), make([]byte, 8192), 0644); err != nil {
		t.Fatal(err)
	}
	f, err := ofs.OpenFile(`\saved.bin`, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("DATA"), 4096); err != nil {
		t.Fatalf("write through a read-only open: %v", err)
	}
	f.Close()
	got, _ := os.ReadFile(filepath.Join(upper, "saved.bin"))
	if string(got[4096:4100]) != "DATA" {
		t.Fatalf("upper file not written: %q", got[4096:4100])
	}
}

// A write-only open can be read back through: the cache reads pages back through
// the writer's open (ERROR_ACCESS_DENIED once the data was written).
func TestWriteOnlyOpenCanBeReadBack(t *testing.T) {
	ofs, _ := testOverlay(t)
	f, err := ofs.OpenFile(`\new.bin`, os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt([]byte("hello"), 0); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 5)
	if _, err := f.ReadAt(b, 0); err != nil || string(b) != "hello" {
		t.Fatalf("read back through a write-only open: %q %v", b, err)
	}
}

// A read-only open of an image file, written after another open copied it up,
// writes into that copy instead of copying the image's file over it.
func TestReadOnlyLowerOpenWritesIntoExistingCopy(t *testing.T) {
	ofs, upper := testOverlay(t)
	ro, err := ofs.OpenFile(`\lower.txt`, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	w, err := ofs.OpenFile(`\lower.txt`, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt([]byte("AAAA"), 0); err != nil {
		t.Fatal(err)
	}
	w.Close()
	if _, err := ro.WriteAt([]byte("BB"), 2); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(upper, "lower.txt"))
	want := append([]byte("AABB"), lowerContent()[4:]...)
	if !bytes.Equal(got, want) {
		t.Fatalf("upper copy starts %q, want %q", got[:8], want[:8])
	}
}

// A cached (constrained) paging write covers whole pages past the end of the file:
// only the part up to the end is written (go-winfsp sliced out of range: panic).
func TestConstrainedPagingWriteStopsAtEndOfFile(t *testing.T) {
	ofs, upper := testOverlay(t)
	fs := gofs.New(ofs)
	var info winfsp.FSP_FSCTL_FILE_INFO
	h, err := fs.(winfsp.BehaviourCreate).Create(nil, `\paged.bin`,
		windows.FILE_OVERWRITE_IF<<24, windows.FILE_READ_DATA|windows.FILE_WRITE_DATA, 0, nil, 0, &info)
	if err != nil {
		t.Fatal(err)
	}
	// (no Close: it frees a WinFsp directory buffer, the WinFsp DLL is absent under Wine)
	w := fs.(winfsp.BehaviourWrite)
	if _, err := w.Write(nil, h, make([]byte, 5000), 0, false, false, &info); err != nil {
		t.Fatal(err)
	}
	page := bytes.Repeat([]byte{'x'}, 8192)
	n, err := w.Write(nil, h, page, 4096, false, true, &info)
	if err != nil || n != 5000-4096 {
		t.Fatalf("constrained write: %d bytes, %v (want %d)", n, err, 5000-4096)
	}
	got, _ := os.ReadFile(filepath.Join(upper, "paged.bin"))
	if len(got) != 5000 || got[4095] != 0 || got[4096] != 'x' || got[4999] != 'x' {
		t.Fatalf("file %d bytes after the constrained write", len(got))
	}
}

// A cached (constrained) paging write through a read-only open of an image file that
// another open copied up and made larger is sized from the copy: it was cut at the
// image file's size (a 3 MB DLL copied over a 19456-byte one was zeros from there to
// 256 KiB).
func TestLowerOpenFollowsLargerCopy(t *testing.T) {
	ofs, upper := testOverlay(t)
	fs := gofs.New(ofs)
	var info winfsp.FSP_FSCTL_FILE_INFO
	h, err := fs.(winfsp.BehaviourCreate).Create(nil, `\lower.txt`,
		windows.FILE_OPEN<<24, windows.FILE_READ_DATA, 0, nil, 0, &info)
	if err != nil {
		t.Fatal(err)
	}
	w, err := ofs.OpenFile(`\lower.txt`, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Truncate(0); err != nil {
		t.Fatal(err)
	}
	if err := w.Truncate(65536); err != nil {
		t.Fatal(err)
	}
	w.Close()
	page := bytes.Repeat([]byte{'y'}, 32768)
	n, err := fs.(winfsp.BehaviourWrite).Write(nil, h, page, 0, false, true, &info)
	if err != nil || n != len(page) {
		t.Fatalf("constrained write through the image file's open: %d bytes, %v (want %d)", n, err, len(page))
	}
	got, _ := os.ReadFile(filepath.Join(upper, "lower.txt"))
	if len(got) != 65536 || got[0] != 'y' || got[32767] != 'y' || got[32768] != 0 {
		t.Fatalf("copy %d bytes, byte 32767 %q after the write", len(got), got[min(32767, len(got)-1)])
	}
}
