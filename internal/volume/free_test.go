package volume

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSampleDistinctDevices(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	missing := filepath.Join(a, "no", "such")
	ps, err := Sample([]string{a, b, missing})
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 {
		t.Fatalf("probes = %d, want 1 (same device)", len(ps))
	}
	ps, err = Sample([]string{missing})
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].Path != a {
		t.Fatalf("missing path probe = %+v, want %s", ps, a)
	}
}

func TestFreedSumsDeltas(t *testing.T) {
	before := []Probe{{Dev: 1, Free: 100}, {Dev: 2, Free: 500}, {Dev: 3, Free: 9}}
	after := []Probe{{Dev: 1, Free: 160}, {Dev: 2, Free: 490}, {Dev: 4, Free: 1}}
	if got := Freed(before, after); got != 50 {
		t.Errorf("Freed = %d, want 50", got)
	}
	neg := []Probe{{Dev: 1, Free: 10}}
	if got := Freed(before[:1], neg); got != 0 {
		t.Errorf("negative Freed = %d, want 0", got)
	}
}

func TestSampleDanglingSymlinkUsesParent(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "dangling")
	if err := os.Symlink(filepath.Join(dir, "nowhere"), link); err != nil {
		t.Fatal(err)
	}
	ps, err := Sample([]string{link})
	if err != nil {
		t.Fatalf("dangling symlink must not error: %v", err)
	}
	if len(ps) != 1 || ps[0].Path != dir {
		t.Fatalf("probe = %+v, want parent %s", ps, dir)
	}
}
