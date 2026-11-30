package volume

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
)

func TestGetStatfs(t *testing.T) {
	s, err := Get(context.Background(), &execx.FakeRunner{}, "linux", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if s.Total == 0 {
		t.Fatal("Total = 0")
	}
	if s.HasMacInfo {
		t.Fatal("HasMacInfo on linux")
	}
}

func macRunner(t *testing.T, path string) *execx.FakeRunner {
	t.Helper()
	plist, err := os.ReadFile("testdata/diskutil_info.plist")
	if err != nil {
		t.Fatal(err)
	}
	return &execx.FakeRunner{Out: map[string][]byte{
		"diskutil info -plist " + path: plist,
		"tmutil listlocalsnapshots " + path: []byte("Snapshots for disk " + path + ":\n" +
			"com.apple.TimeMachine.2026-11-30-093000.local\n" +
			"com.apple.TimeMachine.2026-11-30-103000.local\n"),
	}}
}

func TestGetMacInfo(t *testing.T) {
	dir := t.TempDir()
	s, err := Get(context.Background(), macRunner(t, mountPoint(dir)), "darwin", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !s.HasMacInfo {
		t.Fatal("HasMacInfo = false")
	}
	if s.ContainerFree != 57692213248 {
		t.Fatalf("ContainerFree = %d", s.ContainerFree)
	}
	if s.LocalSnapshots != 2 {
		t.Fatalf("LocalSnapshots = %d, want 2", s.LocalSnapshots)
	}
}

func TestGetMacInfoToolFails(t *testing.T) {
	dir := t.TempDir()
	r := &execx.FakeRunner{Err: map[string]error{
		"diskutil info -plist " + mountPoint(dir):      errors.New("boom"),
		"tmutil listlocalsnapshots " + mountPoint(dir): errors.New("boom"),
	}}
	s, err := Get(context.Background(), r, "darwin", dir)
	if err != nil {
		t.Fatal(err)
	}
	if s.HasMacInfo {
		t.Fatal("HasMacInfo = true")
	}
	if s.Total == 0 {
		t.Fatal("statfs values lost")
	}
}

func TestGetUsesMountPoint(t *testing.T) {
	dir := t.TempDir()
	sub := dir + "/sub"
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	mp := mountPoint(sub)
	if mp == sub {
		t.Skipf("mount point %q is not distinct from the path", mp)
	}
	r := macRunner(t, mp)
	s, err := Get(context.Background(), r, "darwin", sub)
	if err != nil {
		t.Fatal(err)
	}
	if s.Path != sub {
		t.Errorf("Path = %q, want %q", s.Path, sub)
	}
	if !s.HasMacInfo {
		t.Errorf("HasMacInfo = false; calls: %v", r.Calls)
	}
	for _, c := range r.Calls {
		if !strings.HasSuffix(c, " "+mp) {
			t.Errorf("call %q not made with mount point %q", c, mp)
		}
	}
}
