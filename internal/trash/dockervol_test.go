package trash

import (
	"archive/tar"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
	"github.com/ChafikGhourabi/devsweep/internal/testfs"
)

const (
	volInspect = "docker volume inspect --format {{json .}} vol1"
	volExists  = "docker volume inspect vol1"
	volRm      = "docker volume rm vol1"
)

// tarRunner wraps a FakeRunner and writes a tar into the entry directory when
// the export's docker run is called.
type tarRunner struct {
	*execx.FakeRunner
	mode        string // ok, none, empty, truncated
	cancel      context.CancelFunc
	cancelAfter bool // cancel after writing the tar, return success
	runCalled   bool
	runErr      error // docker run fails with this
	cancelFail  bool  // cancel and fail before the tar is written
	entryDir    string
	atRm        string // manifest state seen when docker volume rm ran
	ctxSeen     map[string]ctxInfo
}

type ctxInfo struct {
	err         error
	hasDeadline bool
}

func (r *tarRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	key := strings.Join(append([]string{name}, args...), " ")
	if r.ctxSeen == nil {
		r.ctxSeen = map[string]ctxInfo{}
	}
	_, dl := ctx.Deadline()
	r.ctxSeen[key] = ctxInfo{ctx.Err(), dl}
	if name == "docker" && len(args) > 0 && args[0] == "volume" && len(args) > 1 && args[1] == "rm" {
		if b, err := os.ReadFile(filepath.Join(r.entryDir, "manifest.json")); err == nil {
			r.atRm = string(b)
		}
	}
	if name == "docker" && len(args) > 0 && args[0] == "run" && strings.Contains(key, "tar -C /v -cf") {
		r.Calls = append(r.Calls, key)
		r.runCalled = true
		for _, a := range args {
			if strings.HasSuffix(a, ":/out") {
				r.entryDir = strings.TrimSuffix(a, ":/out")
			}
		}
		if r.cancelFail {
			r.cancel()
			return nil, context.Canceled
		}
		if r.runErr != nil {
			return nil, r.runErr
		}
		if err := r.write(); err != nil {
			return nil, err
		}
		if r.cancelAfter {
			r.cancel()
		}
		return nil, r.Err[key]
	}
	return r.FakeRunner.Run(ctx, name, args...)
}

func (r *tarRunner) write() error {
	p := filepath.Join(r.entryDir, "volume.tar")
	switch r.mode {
	case "none":
		return nil
	case "empty":
		return os.WriteFile(p, nil, 0o600)
	case "noentries", "dotonly":
		f, err := os.Create(p)
		if err != nil {
			return err
		}
		tw := tar.NewWriter(f)
		if r.mode == "dotonly" {
			if err := tw.WriteHeader(&tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
				return err
			}
		}
		if err := tw.Close(); err != nil {
			return err
		}
		return f.Close()
	}
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(f)
	body := strings.Repeat("x", 4000)
	if err := tw.WriteHeader(&tar.Header{Name: "a.txt", Mode: 0o644, Size: int64(len(body))}); err != nil {
		return err
	}
	if _, err := tw.Write([]byte(body)); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if r.mode == "truncated" {
		return os.Truncate(p, 700)
	}
	return nil
}

func volItem() audit.Item {
	return audit.Item{ID: "docker/volume/vol1", RuleID: "docker", Name: "Docker volume vol1", Risk: rules.Backup, Bytes: 1000, Targets: []string{"vol1"}}
}

func newVolEnv(t *testing.T, free uint64) (*Store, *tarRunner, *testfs.World) {
	t.Helper()
	w := testfs.NewWorld(t)
	s := newStore(w)
	fr := &execx.FakeRunner{
		Out: map[string][]byte{
			"docker image inspect busybox": nil,
			volInspect:                     []byte(`{"Driver":"local","Labels":{"b":"2","a":"1"},"Name":"vol1"}`),
			volRm:                          []byte("vol1\n"),
		},
		Err: map[string]error{},
	}
	r := &tarRunner{FakeRunner: fr, mode: "ok"}
	s.Runner = r
	s.freeSpace = func(string) (uint64, error) {
		fr.Calls = append(fr.Calls, "freespace")
		return free, nil
	}
	return s, r, w
}

func calls(r *tarRunner) string { return strings.Join(r.Calls, "\n") }

func TestExportDockerVolumeOK(t *testing.T) {
	s, r, w := newVolEnv(t, 1<<30)
	id, err := s.ExportDockerVolume(context.Background(), r, volItem())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(w.State, "trash", id)
	want := strings.Join([]string{
		"freespace",
		"docker image inspect busybox",
		volInspect,
		"docker run --rm --pull never --network none --name devsweep-export-" + id + " -v vol1:/v:ro -v " + dir + ":/out busybox tar -C /v -cf /out/volume.tar .",
		volRm,
	}, "\n")
	if calls(r) != want {
		t.Fatalf("calls:\n%s\nwant:\n%s", calls(r), want)
	}
	if !strings.Contains(r.atRm, `"complete"`) {
		t.Errorf("manifest at rm time not complete: %q", r.atRm)
	}
	m, err := s.Manifest(id)
	if err != nil {
		t.Fatal(err)
	}
	if m.Kind != KindDocker || m.Docker == nil || m.Docker.Name != "vol1" || m.Docker.Driver != "local" ||
		m.Docker.Labels["a"] != "1" || m.Docker.Labels["b"] != "2" || m.State != stateComplete || m.Bytes != 1000 {
		t.Fatalf("manifest %+v", m)
	}
	if !exists(filepath.Join(dir, "volume.tar")) {
		t.Error("tar missing")
	}
}

func TestExportNeedsHelperImage(t *testing.T) {
	s, r, _ := newVolEnv(t, 1<<30)
	r.Err["docker image inspect busybox"] = errors.New("no such image")
	r.Err["docker image inspect alpine"] = errors.New("no such image")
	r.Out["docker image inspect alpine"] = nil
	_, err := s.ExportDockerVolume(context.Background(), r, volItem())
	wantErr(t, err, "needs a local busybox or alpine image; run: docker pull busybox")
	for _, c := range r.Calls {
		if strings.Contains(c, "docker pull") || strings.HasPrefix(c, "docker run") {
			t.Errorf("unexpected call %s", c)
		}
	}
	// alpine present is used.
	s, r, w := newVolEnv(t, 1<<30)
	r.Err["docker image inspect busybox"] = errors.New("no such image")
	r.Out["docker image inspect alpine"] = nil
	id, err := s.ExportDockerVolume(context.Background(), r, volItem())
	if err != nil {
		t.Fatal(err)
	}
	want := "docker run --rm --pull never --network none --name devsweep-export-" + id + " -v vol1:/v:ro -v " + filepath.Join(w.State, "trash", id) + ":/out alpine tar -C /v -cf /out/volume.tar ."
	if !strings.Contains(calls(r), want) {
		t.Fatalf("calls: %s", calls(r))
	}
}

func TestExportNotEnoughSpace(t *testing.T) {
	s, r, _ := newVolEnv(t, 1050) // needs 1100
	_, err := s.ExportDockerVolume(context.Background(), r, volItem())
	wantErr(t, err, "not enough free space to export vol1")
	if strings.Contains(calls(r), "docker run") || strings.Contains(calls(r), volRm) {
		t.Fatalf("calls: %s", calls(r))
	}
}

func TestExportVerifyFails(t *testing.T) {
	for _, mode := range []string{"none", "empty", "truncated", "noentries", "dotonly"} {
		s, r, w := newVolEnv(t, 1<<30)
		r.mode = mode
		_, err := s.ExportDockerVolume(context.Background(), r, volItem())
		wantErr(t, err, "the Docker VM may not share "+r.entryDir)
		if !strings.HasSuffix(err.Error(), "the Docker VM may not share "+r.entryDir) {
			t.Errorf("%s: error does not end with the hint: %v", mode, err)
		}
		if strings.Contains(calls(r), volRm) {
			t.Errorf("%s: volume removed", mode)
		}
		if exists(r.entryDir) {
			t.Errorf("%s: entry kept", mode)
		}
		if ents, _ := os.ReadDir(filepath.Join(w.State, "trash")); len(ents) != 0 {
			t.Errorf("%s: trash not empty: %v", mode, ents)
		}
	}
}

func TestExportEmptyArchiveRejected(t *testing.T) {
	s, r, _ := newVolEnv(t, 1<<30)
	r.mode = "noentries"
	_, err := s.ExportDockerVolume(context.Background(), r, volItem())
	wantErr(t, err, "export could not be verified: empty archive")
	if strings.Contains(calls(r), volRm) || exists(r.entryDir) {
		t.Fatalf("calls %s", calls(r))
	}
	// A zero-byte item may legitimately export an empty archive.
	s, r, _ = newVolEnv(t, 1<<30)
	r.mode = "noentries"
	it := volItem()
	it.Bytes = 0
	if _, err := s.ExportDockerVolume(context.Background(), r, it); err != nil {
		t.Fatal(err)
	}
}

func TestExportRunFailureRemovesContainer(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		s, r, _ := newVolEnv(t, 1<<30)
		ctx, c := context.WithCancel(context.Background())
		if cancel {
			r.cancel, r.cancelFail = c, true
		} else {
			r.runErr = errors.New("boom")
		}
		_, err := s.ExportDockerVolume(ctx, r, volItem())
		c()
		if err == nil {
			t.Fatal("expected error")
		}
		name := "devsweep-export-" + filepath.Base(r.entryDir)
		rm := "docker rm -f " + name
		if !strings.Contains(calls(r), rm) {
			t.Errorf("cancel=%v: no %q in %s", cancel, rm, calls(r))
		}
		if info := r.ctxSeen[rm]; info.err != nil {
			t.Errorf("cancel=%v: container removal ran on a cancelled ctx", cancel)
		}
		if exists(r.entryDir) {
			t.Error("entry kept")
		}
	}
}

func TestExportDockerVolumeRmFails(t *testing.T) {
	s, r, _ := newVolEnv(t, 1<<30)
	r.Err[volRm] = errors.New("volume is in use")
	r.Out[volExists] = nil
	id, err := s.ExportDockerVolume(context.Background(), r, volItem())
	if err == nil {
		t.Fatal("expected error")
	}
	if id != "" || exists(r.entryDir) {
		t.Errorf("entry kept: %q", id)
	}
	if !strings.Contains(calls(r), volExists) {
		t.Errorf("volume not re-inspected: %s", calls(r))
	}
}

func TestExportRmFailsVolumeGone(t *testing.T) {
	s, r, _ := newVolEnv(t, 1<<30)
	r.Err[volRm] = errors.New("context deadline exceeded")
	r.Err[volExists] = errors.New("no such volume")
	id, err := s.ExportDockerVolume(context.Background(), r, volItem())
	if err == nil || err.Error() != "exported; volume removal could not be confirmed" {
		t.Fatalf("got %v", err)
	}
	if !exists(filepath.Join(r.entryDir, "volume.tar")) {
		t.Error("tar deleted")
	}
	list, lerr := s.List(context.Background())
	if lerr != nil || len(list) != 1 || list[0].ID != id || list[0].Pending {
		t.Fatalf("list %+v %v", list, lerr)
	}
}

func TestExportSurvivesCancel(t *testing.T) {
	s, r, _ := newVolEnv(t, 1<<30)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.cancel, r.cancelAfter = cancel, true
	id, err := s.ExportDockerVolume(ctx, r, volItem())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(calls(r), volRm) {
		t.Errorf("volume not removed: %s", calls(r))
	}
	if ci := r.ctxSeen[volRm]; ci.err != nil || !ci.hasDeadline {
		t.Errorf("volume rm ctx: %+v", ci)
	}
	if m, err := s.Manifest(id); err != nil || m.State != stateComplete {
		t.Fatalf("manifest %+v %v", m, err)
	}

	s, r, _ = newVolEnv(t, 1<<30)
	ctx, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	r.cancel, r.cancelFail = cancel2, true
	_, err = s.ExportDockerVolume(ctx, r, volItem())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(calls(r), volRm) || exists(r.entryDir) {
		t.Errorf("calls %s entry kept %v", calls(r), exists(r.entryDir))
	}
}

func TestExportInspectAfterRmSurvivesCancel(t *testing.T) {
	s, r, _ := newVolEnv(t, 1<<30)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.cancel, r.cancelAfter = cancel, true
	r.Err[volRm] = errors.New("busy")
	r.Out[volExists] = nil
	if _, err := s.ExportDockerVolume(ctx, r, volItem()); err == nil {
		t.Fatal("expected error")
	}
	if ci := r.ctxSeen[volExists]; ci.err != nil || !ci.hasDeadline {
		t.Errorf("post-rm inspect ctx: %+v", ci)
	}
}

func TestExportRefusesBadTargets(t *testing.T) {
	s, r, _ := newVolEnv(t, 1<<30)
	for _, tg := range [][]string{nil, {"a", "b"}, {"-v"}, {"x:y"}} {
		it := volItem()
		it.Targets = tg
		if _, err := s.ExportDockerVolume(context.Background(), r, it); err == nil {
			t.Errorf("targets %v accepted", tg)
		}
	}
	if len(r.Calls) != 0 {
		t.Fatalf("calls %v", r.Calls)
	}
}

func exportedEntry(t *testing.T) (*Store, *tarRunner, string, string) {
	t.Helper()
	s, r, w := newVolEnv(t, 1<<30)
	id, err := s.ExportDockerVolume(context.Background(), r, volItem())
	if err != nil {
		t.Fatal(err)
	}
	r.Calls = nil
	return s, r, id, filepath.Join(w.State, "trash", id)
}

func restoreSetup(r *tarRunner, id, dir string, labelled bool) (create, untar string) {
	r.Err[volExists] = errors.New("no such volume")
	create = "docker volume create --driver local --label a=1 --label b=2 --label devsweep.restore=" + id + " vol1"
	untar = "docker run --rm --pull never --network none --name devsweep-restore-" + id + " -v vol1:/v -v " + dir + ":/out:ro busybox tar -C /v -xf /out/volume.tar"
	r.Out[create] = nil
	r.Out[untar] = nil
	labels := `{"Driver":"local","Labels":{"a":"1"}}`
	if labelled {
		labels = `{"Driver":"local","Labels":{"a":"1","devsweep.restore":"` + id + `"}}`
	}
	r.Out[volInspect] = []byte(labels)
	return create, untar
}

func TestRestoreVolume(t *testing.T) {
	s, r, id, dir := exportedEntry(t)
	restoreSetup(r, id, dir, true)
	m, err := s.RestoreDockerVolume(context.Background(), r, id)
	if err != nil {
		t.Fatal(err)
	}
	if m.Docker == nil || m.Docker.Name != "vol1" {
		t.Fatalf("manifest %+v", m)
	}
	if strings.Contains(calls(r), "volume rm") {
		t.Errorf("calls: %s", calls(r))
	}
	if exists(dir) {
		t.Error("entry kept")
	}
	// Store.Restore dispatches here too.
	s2, r2, id2, dir2 := exportedEntry(t)
	restoreSetup(r2, id2, dir2, true)
	if _, err := s2.Restore(context.Background(), id2); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreVolumeExists(t *testing.T) {
	s, r, id, dir := exportedEntry(t)
	r.Out[volExists] = nil
	_, err := s.RestoreDockerVolume(context.Background(), r, id)
	wantErr(t, err, "docker volume exists: vol1")
	if strings.Contains(calls(r), "volume create") || !exists(dir) {
		t.Fatalf("calls %s", calls(r))
	}
}

func TestRestoreDoesNotAdoptRacedVolume(t *testing.T) {
	s, r, id, dir := exportedEntry(t)
	restoreSetup(r, id, dir, false) // create "succeeded" but the volume has no devsweep label
	_, err := s.RestoreDockerVolume(context.Background(), r, id)
	wantErr(t, err, "volume already exists: vol1")
	c := calls(r)
	if strings.Contains(c, "-xf") || strings.Contains(c, volRm) || !exists(dir) {
		t.Fatalf("calls %s", c)
	}
}

func TestRestoreUntarFails(t *testing.T) {
	s, r, id, dir := exportedEntry(t)
	_, untar := restoreSetup(r, id, dir, true)
	delete(r.Out, untar)
	r.Err[untar] = errors.New("tar failed")
	r.Out[volRm] = nil
	if _, err := s.RestoreDockerVolume(context.Background(), r, id); err == nil {
		t.Fatal("expected error")
	}
	c := calls(r)
	if !strings.Contains(c, volRm) || !strings.Contains(c, "docker rm -f devsweep-restore-"+id) || !exists(filepath.Join(dir, "volume.tar")) {
		t.Fatalf("calls %s", c)
	}
}

func TestRestoreNeedsDocker(t *testing.T) {
	s, _, id, _ := exportedEntry(t)
	s.Runner = nil
	_, err := s.Restore(context.Background(), id)
	wantErr(t, err, "docker is not available")
}
