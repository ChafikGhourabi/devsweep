package size

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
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
	res, err := Measure(context.Background(), root, Options{})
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
	want, err := Measure(context.Background(), single, Options{})
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.bin"), 1<<20)
	if err := os.Link(filepath.Join(root, "a.bin"), filepath.Join(root, "b.bin")); err != nil {
		t.Fatal(err)
	}
	got, err := Measure(context.Background(), root, Options{})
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
	res, err := Measure(context.Background(), root, Options{})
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
	res, err := Measure(context.Background(), root, Options{})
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
	res, err := Measure(context.Background(), root, Options{Exclude: []string{filepath.Join(root, "owned")}})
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
	res, err := Measure(context.Background(), root, Options{Exclude: []string{filepath.Join(root, "b")}})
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
	res, err := Measure(context.Background(), root, Options{Skip: []string{filepath.Join(root, "cloud")}})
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
	first, err := Measure(context.Background(), a, Options{Seen: seen})
	if err != nil {
		t.Fatal(err)
	}
	second, err := Measure(context.Background(), b, Options{Seen: seen})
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
	res, err := Measure(context.Background(), f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Bytes < 1<<20 || res.Files != 1 {
		t.Fatalf("got %+v", res)
	}
}

func TestMeasureMissing(t *testing.T) {
	_, err := Measure(context.Background(), filepath.Join(t.TempDir(), "nope"), Options{})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("got %v", err)
	}
}

func TestMeasureWorkersOne(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 5; i++ {
		for j := 0; j < 5; j++ {
			writeFile(t, filepath.Join(root, "d"+string(rune('a'+i)), "e"+string(rune('a'+j)), "f.bin"), 4096)
		}
	}
	want, err := Measure(context.Background(), root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Measure(context.Background(), root, Options{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got.Bytes != want.Bytes || got.Files != want.Files || got.Files != 25 {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestMeasureWideDeepExact(t *testing.T) {
	root := t.TempDir()
	var files int64
	var walk func(dir string, level int)
	walk = func(dir string, level int) {
		writeFile(t, filepath.Join(dir, "f.bin"), 100+level)
		files++
		if level == 3 {
			return
		}
		for i := 0; i < 30; i++ {
			if level == 2 && i >= 3 {
				break
			}
			walk(filepath.Join(dir, "d"+string(rune('a'+i%26))+string(rune('a'+i/26))), level+1)
		}
	}
	walk(root, 1)

	var want int64
	err := filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		b, _, _, _, _ := statInfo(fi)
		want += b
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []int{0, 1, 3} {
		res, err := Measure(context.Background(), root, Options{Workers: w})
		if err != nil {
			t.Fatal(err)
		}
		if res.Bytes != want || res.Files != files {
			t.Fatalf("workers=%d bytes=%d want %d files=%d want %d", w, res.Bytes, want, res.Files, files)
		}
	}
}

func TestMeasureNoExecDirUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root")
	}
	root := t.TempDir()
	d := filepath.Join(root, "noexec")
	writeFile(t, filepath.Join(d, "x.bin"), 1024)
	if err := os.Chmod(d, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(d, 0o755) })
	res, err := Measure(context.Background(), root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range res.Unreadable {
		if p == d {
			return
		}
	}
	t.Fatalf("Unreadable %v missing %s", res.Unreadable, d)
}

func TestMeasureBreakdown(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a", "x", "f"), 3<<20)
	writeFile(t, filepath.Join(root, "a", "x", "deep", "g"), 1<<20)
	writeFile(t, filepath.Join(root, "a", "y", "f"), 1<<20)
	writeFile(t, filepath.Join(root, "b", "f"), 2<<20)
	writeFile(t, filepath.Join(root, "big.bin"), 1<<20)

	whole := func(p string) int64 {
		r, err := Measure(context.Background(), p, Options{})
		if err != nil {
			t.Fatal(err)
		}
		return r.Bytes
	}
	res, err := Measure(context.Background(), root, Options{Breakdown: 2})
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"a", "a/x", "a/y", "b", "big.bin"} {
		p := filepath.Join(root, rel)
		if got, want := res.Dirs[p], whole(p); got != want {
			t.Errorf("Dirs[%s] = %d, want %d", rel, got, want)
		}
	}
	if _, ok := res.Dirs[filepath.Join(root, "a", "x", "deep")]; ok {
		t.Error("depth 3 dir recorded with Breakdown 2")
	}
	if len(res.Dirs) != 5 {
		t.Errorf("Dirs = %v", res.Dirs)
	}
	var sum int64
	for _, rel := range []string{"a", "b", "big.bin"} {
		sum += res.Dirs[filepath.Join(root, rel)]
	}
	rootFi, _ := os.Lstat(root)
	own, _, _, _, _ := statInfo(rootFi)
	if sum != res.Bytes-own {
		t.Errorf("depth-1 sum %d != Bytes %d - root own %d", sum, res.Bytes, own)
	}
	off, _ := Measure(context.Background(), root, Options{})
	if off.Dirs != nil {
		t.Error("Dirs set with Breakdown 0")
	}
}

func TestMeasureCancelled(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a", "f"), 1<<16)
	writeFile(t, filepath.Join(root, "g"), 1<<16)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Measure(ctx, root, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestNewest(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	oldT, newT := now.AddDate(0, 0, -10), now.AddDate(0, 0, -1)
	writeFile(t, filepath.Join(root, "old"), 4096)
	writeFile(t, filepath.Join(root, "sub", "new"), 4096)
	if err := os.Chtimes(filepath.Join(root, "old"), oldT, oldT); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(root, "sub", "new"), newT, newT); err != nil {
		t.Fatal(err)
	}
	got, err := Newest(context.Background(), root, nil, time.Time{})
	if err != nil || !got.Equal(newT) {
		t.Fatalf("got %v err %v want %v", got, err, newT)
	}
	got, err = Newest(context.Background(), root, nil, now.AddDate(0, 0, -5))
	if err != nil || !got.After(now.AddDate(0, 0, -5)) {
		t.Fatalf("early exit: got %v err %v", got, err)
	}
	got, err = Newest(context.Background(), root, []string{filepath.Join(root, "sub")}, time.Time{})
	if err != nil || !got.Equal(oldT) {
		t.Fatalf("skip: got %v err %v", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Newest(ctx, root, nil, time.Time{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

func TestNewestIncomplete(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
	root := t.TempDir()
	oldT := time.Now().AddDate(0, 0, -10)
	writeFile(t, filepath.Join(root, "old"), 4096)
	if err := os.Chtimes(filepath.Join(root, "old"), oldT, oldT); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(root, "locked")
	if err := os.MkdirAll(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bad, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bad, 0o755) })
	got, err := Newest(context.Background(), root, nil, time.Time{})
	if !errors.Is(err, ErrIncomplete) {
		t.Fatalf("err %v", err)
	}
	if !got.Equal(oldT) {
		t.Fatalf("got %v want %v", got, oldT)
	}
}

func TestDevice(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	if dev, ok := Device(fi); !ok || dev == 0 {
		t.Fatalf("dev=%d ok=%v", dev, ok)
	}
}

func TestMeasureSkipBySameFile(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	writeFile(t, filepath.Join(real, "keep", "k"), 1<<20)
	writeFile(t, filepath.Join(real, "cloud", "c"), 1<<20)
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	// The skip entry spells the directory through a symlink.
	res, err := Measure(context.Background(), real, Options{Skip: []string{filepath.Join(link, "cloud")}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 1 {
		t.Fatalf("files = %d, want 1 (cloud skipped by identity)", res.Files)
	}
	// Newest honours the same identity skip: the skipped dir is the only recent one.
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(filepath.Join(real, "keep", "k"), old, old); err != nil {
		t.Fatal(err)
	}
	newest, err := Newest(context.Background(), real, []string{filepath.Join(link, "cloud")}, time.Time{})
	if err != nil || newest.After(old.Add(time.Second)) {
		t.Fatalf("newest = %v, %v", newest, err)
	}
}

func TestNewestSymlinkRootIncomplete(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "real", "f"), 4096)
	link := filepath.Join(root, "lnk")
	if err := os.Symlink(filepath.Join(root, "real"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := Newest(context.Background(), link, nil, time.Time{}); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("err %v", err)
	}
}
