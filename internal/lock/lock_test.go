package lock

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAcquireTwiceHeld(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state", "lock")
	l1, err := Acquire(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(p); !errors.Is(err, ErrHeld) {
		t.Fatalf("second Acquire = %v, want ErrHeld", err)
	}
	if err := l1.Release(); err != nil {
		t.Fatal(err)
	}
	l2, err := Acquire(p)
	if err != nil {
		t.Fatalf("after Release: %v", err)
	}
	_ = l2.Release()
}

func TestAcquireStaleFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "lock")
	if err := os.WriteFile(p, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := Acquire(p)
	if err != nil {
		t.Fatalf("stale lock file must be acquirable: %v", err)
	}
	_ = l.Release()
}

func TestLockModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	p := filepath.Join(dir, "lock")
	l, err := Acquire(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()
	di, _ := os.Stat(dir)
	fi, _ := os.Stat(p)
	if di.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", di.Mode().Perm())
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v", fi.Mode().Perm())
	}
}
