package android

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

const psKey = "ps -A -o args="

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// avd creates <root>/<name>.ini and <root>/<name>.avd/ and returns the dir.
func avd(t *testing.T, root, name, target string) string {
	t.Helper()
	dir := filepath.Join(root, name+".avd")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ini := "avd.ini.encoding=UTF-8\npath=" + dir + "\n"
	if target != "" {
		ini += "target=" + target + "\n"
	}
	write(t, filepath.Join(root, name+".ini"), ini)
	return dir
}

func newEnv(t *testing.T, ps string) (audit.Env, string) {
	t.Helper()
	home := t.TempDir()
	r := &execx.FakeRunner{Out: map[string][]byte{psKey: []byte(ps)}}
	return audit.Env{Home: home, GOOS: "linux", Runner: r, Getenv: func(string) string { return "" }}, filepath.Join(home, ".android/avd")
}

func collect(t *testing.T, e audit.Env) []audit.Candidate {
	t.Helper()
	c, err := NewAVDs().Collect(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAVDsFromIni(t *testing.T) {
	e, root := newEnv(t, "")
	d1 := avd(t, root, "Pixel_9", "android-35")
	avd(t, root, "Tablet_A", "")
	cands := collect(t, e)
	if len(cands) != 2 {
		t.Fatalf("got %+v", cands)
	}
	a, b := cands[0], cands[1]
	if a.Suffix != "Pixel_9" || a.Name != "Android emulator Pixel_9 (android-35)" || a.Risk != rules.Review ||
		len(a.Paths) != 1 || a.Paths[0] != d1 || a.Busy {
		t.Fatalf("got %+v", a)
	}
	if strings.Join(a.Clean, " ") != "avdmanager delete avd -n Pixel_9" ||
		a.Notes != "Snapshots and installed apps are lost; recreate it in Device Manager" {
		t.Fatalf("got %+v", a)
	}
	if b.Suffix != "Tablet_A" || b.Name != "Android emulator Tablet_A" {
		t.Fatalf("got %+v", b)
	}
	info := NewAVDs().Info()
	if info.ID != "android-avds" || info.Category != "android" || len(info.Platforms) != 0 || strings.Join(info.Tools, ",") != "ps" {
		t.Fatalf("info %+v", info)
	}
}

func TestAVDPathRelFallback(t *testing.T) {
	e, root := newEnv(t, "")
	dir := filepath.Join(root, "Rel.avd")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "Rel.ini"), "# comment\n\n  path.rel = avd/Rel.avd \n")
	cands := collect(t, e)
	if len(cands) != 1 || cands[0].Paths[0] != dir {
		t.Fatalf("got %+v", cands)
	}
}

func TestAVDOutOfScopeDropped(t *testing.T) {
	e, root := newEnv(t, "")
	outside := t.TempDir()
	cases := map[string]string{
		"Outside":   "path=" + outside + "\n",
		"Rel":       "path=avd/Rel.avd\n",
		"Escape":    "path=" + root + "/../Escape.avd\n",
		"Equal":     "path=" + root + "\n",
		"Elsewhere": "path=/tmp/elsewhere.avd\n",
	}
	for name, body := range cases {
		write(t, filepath.Join(root, name+".ini"), body)
	}
	if err := os.MkdirAll(filepath.Join(root, "..", "Escape.avd"), 0o755); err != nil {
		t.Fatal(err)
	}
	avd(t, root, "Good", "")
	cands := collect(t, e)
	if len(cands) != 1 || cands[0].Suffix != "Good" {
		t.Fatalf("got %+v", cands)
	}
}

func TestAVDRelativeRootIgnoredOverride(t *testing.T) {
	e, root := newEnv(t, "")
	avd(t, root, "Home_One", "")
	e.Getenv = func(k string) string {
		if k == "ANDROID_AVD_HOME" {
			return "relative/avd"
		}
		return ""
	}
	cands := collect(t, e)
	if len(cands) != 1 || cands[0].Suffix != "Home_One" {
		t.Fatalf("got %+v", cands)
	}
}

func TestAVDBusyExactName(t *testing.T) {
	e, root := newEnv(t, "/sdk/emulator/qemu -avd Pixel_9 -netdelay none\n/usr/bin/other -x\n")
	avd(t, root, "Pixel_9", "")
	avd(t, root, "Pixel_9_Pro", "")
	cands := collect(t, e)
	if len(cands) != 2 {
		t.Fatalf("got %+v", cands)
	}
	if !cands[0].Busy || cands[0].BusyReason != "emulator is running" || cands[1].Busy {
		t.Fatalf("got %+v", cands)
	}
	if calls := e.Runner.(*execx.FakeRunner).Calls; len(calls) != 1 {
		t.Fatalf("ps calls %v", calls)
	}
}

func TestAVDPsFailureBusy(t *testing.T) {
	e, root := newEnv(t, "")
	e.Runner = &execx.FakeRunner{Err: map[string]error{psKey: errors.New("boom")}}
	avd(t, root, "Pixel_9", "")
	cands := collect(t, e)
	if len(cands) != 1 || !cands[0].Busy || cands[0].BusyReason != "could not check running emulators" {
		t.Fatalf("got %+v", cands)
	}
}

func TestAVDSymlinkedDirSkipped(t *testing.T) {
	e, root := newEnv(t, "")
	target := filepath.Join(root, "real.avd")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "Linked.avd")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	write(t, filepath.Join(root, "Linked.ini"), "path="+link+"\n")
	var warns []string
	e = audit.WithWarn(e, func(r string) { warns = append(warns, r) })
	if cands := collect(t, e); len(cands) != 0 {
		t.Fatalf("got %+v", cands)
	}
	if len(warns) != 1 || warns[0] != "dropped "+link+" (symlink)" {
		t.Fatalf("warns %v", warns)
	}
}

func TestAVDHomeOverride(t *testing.T) {
	e, _ := newEnv(t, "")
	alt := filepath.Join(t.TempDir(), "custom-avd")
	avd(t, alt, "Custom_One", "android-34")
	e.Getenv = func(k string) string {
		if k == "ANDROID_AVD_HOME" {
			return alt
		}
		return ""
	}
	cands := collect(t, e)
	if len(cands) != 1 || cands[0].Suffix != "Custom_One" {
		t.Fatalf("got %+v", cands)
	}
}

func TestAVDsMissingDir(t *testing.T) {
	e, _ := newEnv(t, "")
	_, err := NewAVDs().Collect(context.Background(), e)
	if !errors.Is(err, audit.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestAVDDropWarnings(t *testing.T) {
	e, root := newEnv(t, "")
	file := filepath.Join(root, "afile")
	write(t, file, "x")
	write(t, filepath.Join(root, "NotDir.ini"), "path="+file+"\n")
	write(t, filepath.Join(root, "Out.ini"), "path=/tmp/elsewhere.avd\n")
	write(t, filepath.Join(root, "Gone.ini"), "path="+filepath.Join(root, "gone.avd")+"\n")
	var warns []string
	e = audit.WithWarn(e, func(r string) { warns = append(warns, r) })
	if cands := collect(t, e); len(cands) != 0 {
		t.Fatalf("got %+v", cands)
	}
	want := map[string]bool{
		"dropped " + file + " (not a directory)":            true,
		"dropped /tmp/elsewhere.avd (outside " + root + ")": true,
	}
	if len(warns) != 2 || !want[warns[0]] || !want[warns[1]] {
		t.Fatalf("warns %v", warns)
	}
}

func TestAVDLstatErrorWarned(t *testing.T) {
	e, root := newEnv(t, "")
	locked := filepath.Join(root, "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(locked, "X.avd")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "X.ini"), "path="+dir+"\n")
	if err := os.Chmod(locked, 0); err != nil {
		t.Skip("chmod unavailable")
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if _, err := os.Lstat(dir); err == nil {
		t.Skip("running as a user that ignores permissions")
	}
	var warns []string
	e = audit.WithWarn(e, func(r string) { warns = append(warns, r) })
	if cands := collect(t, e); len(cands) != 0 {
		t.Fatalf("got %+v", cands)
	}
	if len(warns) != 1 || !strings.HasPrefix(warns[0], "dropped "+dir+" (") || !strings.Contains(warns[0], "permission denied") {
		t.Fatalf("warns %v", warns)
	}
}

func TestAVDScopeAndRecheck(t *testing.T) {
	e, root := newEnv(t, "")
	custom := filepath.Join(t.TempDir(), "avdhome")
	avd(t, custom, "Pixel_9", "")
	e.Getenv = func(k string) string {
		if k == "ANDROID_AVD_HOME" {
			return custom
		}
		return ""
	}
	_ = root
	cands := collect(t, e)
	if len(cands) != 1 || cands[0].Scope != custom {
		t.Fatalf("%+v", cands)
	}
	p := NewAVDs().(audit.Rechecker)
	it := audit.Item{ID: "android-avds/Pixel_9"}
	got, err := p.Recheck(context.Background(), e, it)
	if err != nil || got.Busy {
		t.Fatalf("%+v %v", got, err)
	}
	e.Runner.(*execx.FakeRunner).Out[psKey] = []byte("/sdk/emulator/qemu -avd Pixel_9\n")
	got, err = p.Recheck(context.Background(), e, it)
	if err != nil || !got.Busy {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := p.Recheck(context.Background(), e, audit.Item{ID: "android-avds/none"}); !errors.Is(err, audit.ErrGone) {
		t.Fatalf("got %v", err)
	}
}
