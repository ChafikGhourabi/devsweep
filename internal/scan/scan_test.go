package scan

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
)

const mib = 1 << 20

func write(t *testing.T, path string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, n), 0o644); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, o Options) Report {
	t.Helper()
	o.Runner = &execx.FakeRunner{}
	o.GOOS = "linux"
	r, err := Run(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestScanOrdersAndLimits(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a", "f"), 3*mib)
	write(t, filepath.Join(root, "b", "f"), 2*mib)
	write(t, filepath.Join(root, "c", "f"), 1*mib)
	r := run(t, Options{Root: root, Depth: 1, Limit: 2})
	if len(r.Top) != 2 {
		t.Fatalf("got %d entries: %+v", len(r.Top), r.Top)
	}
	if r.Top[0].Path != filepath.Join(root, "a") || r.Top[1].Path != filepath.Join(root, "b") {
		t.Errorf("order: %+v", r.Top)
	}
	if r.Top[0].Bytes < 3*mib {
		t.Errorf("size %d", r.Top[0].Bytes)
	}
}

func TestScanRecursesDepthFirst(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a", "x", "f"), 3*mib)
	write(t, filepath.Join(root, "a", "y", "f"), 1*mib)
	write(t, filepath.Join(root, "b", "f"), 2*mib)
	r := run(t, Options{Root: root, Depth: 2, Limit: 5})
	want := []string{"a", "a/x", "a/y", "b"}
	if len(r.Top) != len(want) {
		t.Fatalf("%+v", r.Top)
	}
	for i, w := range want {
		if r.Top[i].Path != filepath.Join(root, w) {
			t.Errorf("entry %d = %s, want %s", i, r.Top[i].Path, w)
		}
	}
	if r.Top[1].Depth != 1 || r.Top[1].Bytes < 3*mib {
		t.Errorf("a/x: %+v", r.Top[1])
	}
}

func TestScanSkipsCloud(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "Library", "CloudStorage", "big", "f"), 2*mib)
	write(t, filepath.Join(home, "Library", "other", "f"), 1*mib)
	r := run(t, Options{Root: home, Depth: 4, Limit: 10, Skip: paths.CloudDirs(home)})
	for _, e := range r.Top {
		if e.Path == filepath.Join(home, "Library", "CloudStorage") ||
			e.Path == filepath.Join(home, "Library", "CloudStorage", "big") {
			t.Errorf("cloud path present: %s", e.Path)
		}
	}
	if len(r.Top) == 0 {
		t.Fatal("empty")
	}
}

func TestScanDotfiles(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, ".cache", "f"), mib)
	r := run(t, Options{Root: root, Depth: 1, Limit: 5})
	if len(r.Top) != 1 || r.Top[0].Path != filepath.Join(root, ".cache") {
		t.Errorf("%+v", r.Top)
	}
}

func TestScanFilesAppear(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "big.bin"), 2*mib)
	r := run(t, Options{Root: root, Depth: 2, Limit: 5})
	if len(r.Top) != 1 || r.Top[0].Path != filepath.Join(root, "big.bin") {
		t.Errorf("%+v", r.Top)
	}
}

func TestScanCountsSharedOnce(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a", "f"), 2*mib)
	if err := os.MkdirAll(filepath.Join(root, "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(root, "a", "f"), filepath.Join(root, "b", "g")); err != nil {
		t.Skip(err)
	}
	r := run(t, Options{Root: root, Depth: 1, Limit: 5})
	var sum int64
	for _, e := range r.Top {
		sum += e.Bytes
	}
	if sum >= 4*mib {
		t.Errorf("shared file counted twice: %+v", r.Top)
	}
}
