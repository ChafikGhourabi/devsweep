package trash

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
)

const restoreLabel = "devsweep.restore"

const (
	volumeTar    = "volume.tar"
	finishBudget = 2 * time.Minute
)

// helperImages are the local images used to run tar; devsweep never pulls.
var helperImages = []string{"busybox", "alpine"}

var volumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

func needsHelper() error {
	return errors.New("needs a local busybox or alpine image; run: docker pull busybox")
}

// helperImage returns the first helper image present locally.
func helperImage(ctx context.Context, run execx.Runner) (string, error) {
	for _, img := range helperImages {
		if _, err := run.Run(ctx, "docker", "image", "inspect", img); err == nil {
			return img, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	return "", needsHelper()
}

// primaryRoot returns (creating it) the trash under the state directory: a
// Docker volume has no path, so it never uses a per-volume root.
func (s *Store) primaryRoot() (string, error) {
	if _, err := s.safeRoots(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.stateDir, 0o700); err != nil {
		return "", err
	}
	if err := os.Mkdir(s.trashRoot(), 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if err := checkRoot(s.trashRoot()); err != nil {
		return "", err
	}
	return s.trashRoot(), nil
}

// removeContainer force-removes a helper container that may be left behind
// after an interrupted or failed docker run. It runs on a context that
// cancellation cannot stop; "no such container" and other errors are ignored.
func removeContainer(parent context.Context, run execx.Runner, name string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), finishBudget)
	defer cancel()
	_, _ = run.Run(ctx, "docker", "rm", "-f", name)
}

// dropDir removes the files devsweep or Docker put in an entry directory and
// the directory itself.
func dropDir(dir string) error {
	ents, err := os.ReadDir(dir)
	if isNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range ents {
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !isNotExist(err) {
			return err
		}
	}
	return os.Remove(dir)
}

// verifyTar checks that the file is a complete tar archive: it exists, is not
// empty, every entry reads through, and it ends with the zero blocks. When
// wantEntries is set it must hold at least one entry besides "." and "./".
func verifyTar(p string, wantEntries bool) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.Size() < 1024 {
		return errors.New("tar is empty or too short")
	}
	tr := tar.NewReader(f)
	entries := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if path.Clean(h.Name) != "." {
			entries++
		}
		if _, err := io.Copy(io.Discard, tr); err != nil {
			return err
		}
	}
	if wantEntries && entries == 0 {
		return errors.New("empty archive")
	}
	end := make([]byte, 512)
	if _, err := f.ReadAt(end, fi.Size()-512); err != nil {
		return err
	}
	if !bytes.Equal(end, make([]byte, 512)) {
		return errors.New("tar has no end marker")
	}
	return nil
}

type volumeDoc struct {
	Driver string
	Labels map[string]string
}

// ExportDockerVolume writes the volume to a tar in a new trash entry, verifies
// it, and only then removes the volume. The helper-image check, the free-space
// check and the tar run on ctx; once the tar exists the rest runs on a
// context that ctx's cancellation cannot interrupt (2 minute limit).
func (s *Store) ExportDockerVolume(ctx context.Context, run execx.Runner, it audit.Item) (string, error) {
	if len(it.Targets) != 1 || !volumeName.MatchString(it.Targets[0]) {
		return "", errors.New("not a single valid Docker volume name")
	}
	name := it.Targets[0]
	root, err := s.primaryRoot()
	if err != nil {
		return "", err
	}
	free, err := s.freeSpace(root)
	if err != nil {
		return "", err
	}
	if need := uint64(it.Bytes) + uint64(it.Bytes)/10; free < need {
		return "", fmt.Errorf("not enough free space to export %s", name)
	}
	img, err := helperImage(ctx, run)
	if err != nil {
		return "", err
	}
	raw, err := run.Run(ctx, "docker", "volume", "inspect", "--format", "{{json .}}", name)
	if err != nil {
		return "", fmt.Errorf("docker volume inspect %s: %w", name, err)
	}
	var doc volumeDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", fmt.Errorf("docker volume inspect %s: %w", name, err)
	}

	id, dir, err := s.newEntry(root)
	if err != nil {
		return "", err
	}
	m := Manifest{
		ID: id, ItemID: it.ID, RuleID: it.RuleID, Name: it.Name, Risk: it.Risk, Kind: KindDocker,
		Paths: []Moved{{Stored: volumeTar}}, Bytes: it.Bytes, Created: s.now().UTC(), Version: s.version,
		Docker: &DockerInfo{Name: name, Driver: doc.Driver, Labels: doc.Labels}, State: statePending,
	}
	fail := func(cause error) (string, error) {
		if err := dropDir(dir); err != nil {
			return "", fmt.Errorf("%w (could not remove %s: %w)", cause, dir, err)
		}
		return "", cause
	}
	if err := s.writeManifest(dir, m); err != nil {
		return fail(err)
	}
	cname := "devsweep-export-" + id
	if _, err := run.Run(ctx, "docker", "run", "--rm", "--pull", "never", "--network", "none", "--name", cname,
		"-v", name+":/v:ro", "-v", dir+":/out", img, "tar", "-C", "/v", "-cf", "/out/"+volumeTar, "."); err != nil {
		removeContainer(ctx, run, cname)
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		return fail(fmt.Errorf("docker run tar: %w", err))
	}

	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishBudget)
	defer cancel()
	if err := verifyTar(filepath.Join(dir, volumeTar), it.Bytes > 0); err != nil {
		return fail(fmt.Errorf("export could not be verified: %w; the Docker VM may not share %s", err, dir))
	}
	m.State = stateComplete
	if err := s.writeManifest(dir, m); err != nil {
		return fail(err)
	}
	if _, rmErr := run.Run(dctx, "docker", "volume", "rm", name); rmErr != nil {
		if _, err := run.Run(dctx, "docker", "volume", "inspect", name); err == nil {
			// Still there: nothing was removed, so the export is not needed.
			_, ferr := fail(fmt.Errorf("docker volume rm %s: %w", name, rmErr))
			return "", ferr
		}
		return id, errors.New("exported; volume removal could not be confirmed")
	}
	return id, nil
}

// RestoreDockerVolume recreates (driver options are not preserved, only the
// driver name and labels) the volume of entry id from its tar. It never
// touches an existing volume; if the untar fails the volume it created is
// removed again and the entry is kept.
func (s *Store) RestoreDockerVolume(ctx context.Context, run execx.Runner, id string) (Manifest, error) {
	dir, _, err := s.findEntry(id)
	if err != nil {
		return Manifest{}, err
	}
	m, err := readManifest(dir, id)
	if err != nil {
		return Manifest{}, err
	}
	if m.Kind != KindDocker || m.Docker == nil || !volumeName.MatchString(m.Docker.Name) {
		return Manifest{}, fmt.Errorf("cannot restore entry %s as a Docker volume", id)
	}
	if m.State == statePending {
		return Manifest{}, errors.New("entry is incomplete (the export did not finish); purge it")
	}
	name := m.Docker.Name
	if _, err := os.Lstat(filepath.Join(dir, volumeTar)); err != nil {
		return Manifest{}, err
	}
	if _, err := run.Run(ctx, "docker", "volume", "inspect", name); err == nil {
		return Manifest{}, errors.New("docker volume exists: " + name)
	} else if ctx.Err() != nil {
		return Manifest{}, ctx.Err()
	}
	img, err := helperImage(ctx, run)
	if err != nil {
		return Manifest{}, err
	}
	driver := m.Docker.Driver
	if driver == "" {
		driver = "local"
	}
	// The volume is labelled so a volume that appeared meanwhile (create is
	// idempotent in Docker) is never adopted.
	labels := map[string]string{restoreLabel: id}
	for k, v := range m.Docker.Labels {
		if k != restoreLabel {
			labels[k] = v
		}
	}
	args := []string{"volume", "create", "--driver", driver}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--label", k+"="+labels[k])
	}
	if _, err := run.Run(ctx, "docker", append(args, name)...); err != nil {
		return Manifest{}, fmt.Errorf("docker volume create %s: %w", name, err)
	}
	raw, err := run.Run(ctx, "docker", "volume", "inspect", "--format", "{{json .}}", name)
	if err != nil {
		return Manifest{}, fmt.Errorf("docker volume inspect %s: %w", name, err)
	}
	var doc volumeDoc
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Labels[restoreLabel] != id {
		return Manifest{}, errors.New("volume already exists: " + name)
	}
	cname := "devsweep-restore-" + id
	if _, err := run.Run(ctx, "docker", "run", "--rm", "--pull", "never", "--network", "none", "--name", cname,
		"-v", name+":/v", "-v", dir+":/out:ro", img, "tar", "-C", "/v", "-xf", "/out/"+volumeTar); err != nil {
		removeContainer(ctx, run, cname)
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishBudget)
		defer cancel()
		if _, rerr := run.Run(cctx, "docker", "volume", "rm", name); rerr != nil {
			return Manifest{}, fmt.Errorf("restore failed: %w (and could not remove the new volume %s: %w)", err, name, rerr)
		}
		return Manifest{}, fmt.Errorf("restore failed: %w", err)
	}
	if err := dropDir(dir); err != nil {
		return m, fmt.Errorf("restored, but could not remove entry %s: %w", id, err)
	}
	return m, nil
}
