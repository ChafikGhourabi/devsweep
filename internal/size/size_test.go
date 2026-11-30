package size

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, path string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, n), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMeasureCountsAllocated(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.bin"), 1<<20)
	res, err := Measure(root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Bytes < 1<<20 || res.Files != 1 {
		t.Fatalf("got bytes=%d files=%d", res.Bytes, res.Files)
	}
	if res.NewestMod.IsZero() {
		t.Fatal("NewestMod not set")
	}
}

func TestMeasureHardLinks(t *testing.T) {
	single := t.TempDir()
	writeFile(t, filepath.Join(single, "a.bin"), 1<<20)
	want, err := Measure(single, Options{})
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.bin"), 1<<20)
	if err := os.Link(filepath.Join(root, "a.bin"), filepath.Join(root, "b.bin")); err != nil {
		t.Fatal(err)
	}
	got, err := Measure(root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Bytes != want.Bytes {
		t.Fatalf("hard link double counted: got %d want %d", got.Bytes, want.Bytes)
	}
}

func TestMeasureSymlinks(t *testing.T) {
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "big.bin"), 1<<20)
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(sub, "loop")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "big.bin"), filepath.Join(sub, "link")); err != nil {
		t.Fatal(err)
	}
	res, err := Measure(root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Bytes >= 1<<20 {
		t.Fatalf("symlink followed: %d", res.Bytes)
	}
}

func TestMeasureUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root")
	}
	root := t.TempDir()
	locked := filepath.Join(root, "locked")
	writeFile(t, filepath.Join(locked, "x.bin"), 1024)
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	res, err := Measure(root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range res.Unreadable {
		if p == locked {
			found = true
		}
	}
	if !found {
		t.Fatalf("Unreadable %v does not contain %s", res.Unreadable, locked)
	}
}

func TestMeasureExclude(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "owned", "big.bin"), 1<<20)
	res, err := Measure(root, Options{Exclude: []string{filepath.Join(root, "owned")}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Bytes >= 1<<20 {
		t.Fatalf("exclude ignored: %d", res.Bytes)
	}
}

func TestMeasureExcludeIsExactPath(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "bc", "big.bin"), 1<<20)
	res, err := Measure(root, Options{Exclude: []string{filepath.Join(root, "b")}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Bytes < 1<<20 {
		t.Fatalf("prefix match wrongly excluded sibling: %d", res.Bytes)
	}
}

func TestMeasureSkip(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "cloud", "big.bin"), 1<<20)
	res, err := Measure(root, Options{Skip: []string{filepath.Join(root, "cloud")}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Bytes >= 1<<20 {
		t.Fatalf("skip ignored: %d", res.Bytes)
	}
}

func TestMeasureSharedSeen(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(a, "shared.bin"), 1<<20)
	if err := os.Link(filepath.Join(a, "shared.bin"), filepath.Join(b, "shared.bin")); err != nil {
		t.Fatal(err)
	}
	seen := NewInodeSet()
	first, err := Measure(a, Options{Seen: seen})
	if err != nil {
		t.Fatal(err)
	}
	second, err := Measure(b, Options{Seen: seen})
	if err != nil {
		t.Fatal(err)
	}
	if first.Bytes < 1<<20 {
		t.Fatalf("first should count shared file: %d", first.Bytes)
	}
	if second.Bytes >= 1<<20 {
		t.Fatalf("second counted shared file again: %d", second.Bytes)
	}
}

func TestMeasureRegularFileRoot(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "f.bin")
	writeFile(t, f, 1<<20)
	res, err := Measure(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Bytes < 1<<20 || res.Files != 1 {
		t.Fatalf("got %+v", res)
	}
}

func TestMeasureMissing(t *testing.T) {
	_, err := Measure(filepath.Join(t.TempDir(), "nope"), Options{})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("got %v", err)
	}
}
