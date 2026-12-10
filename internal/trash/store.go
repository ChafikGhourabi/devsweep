// Package trash is the trash store: backup data moves here by rename only and
// can be listed, restored (never over an existing path) or purged.
package trash

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
	"github.com/ChafikGhourabi/devsweep/internal/size"
	"github.com/ChafikGhourabi/devsweep/internal/volume"
)

// Store is the trash under <state>/trash plus per-volume .devsweep-trash roots.
//
// Locking: addVolume (volumes.json) and entry-id creation assume the caller
// holds <state>/lock, so only one devsweep process writes the trash at a time.
type Store struct {
	stateDir, home, version string
	now                     func() time.Time

	device    func(string) (uint64, bool)
	mountRoot func(string) string
	rename    func(oldp, newp string) error
	freeSpace func(path string) (uint64, error)

	// Test seams: afterCheck runs between the existence check and the rename
	// of a no-clobber move; beforeComplete runs after the renames of Move and
	// before the manifest is completed (an error simulates a crash there);
	// writeManifest writes a manifest.
	afterCheck     func()
	beforeComplete func() error
	writeManifest  func(dir string, m Manifest) error

	Runner execx.Runner // used by the Docker export (Task 10)
}

// NewStore returns a Store for the state directory and home folder.
func NewStore(stateDir, home, version string) *Store {
	s := &Store{stateDir: stateDir, home: home, version: version, now: time.Now, rename: renameNoReplace, writeManifest: writeManifest}
	s.device = func(p string) (uint64, bool) {
		fi, err := os.Lstat(p)
		if err != nil {
			return 0, false
		}
		return size.Device(fi)
	}
	s.mountRoot = s.defaultMountRoot
	s.freeSpace = func(p string) (uint64, error) {
		ps, err := volume.Sample([]string{p})
		if err != nil {
			return 0, err
		}
		if len(ps) == 0 {
			return 0, errors.New("no free-space sample for " + p)
		}
		return ps[0].Free, nil
	}
	return s
}

func (s *Store) trashRoot() string { return filepath.Join(s.stateDir, "trash") }

// defaultMountRoot returns the highest ancestor of path (or path itself) that
// is still on path's device: the mount point, "/" at worst.
func (s *Store) defaultMountRoot(path string) string {
	dev, ok := s.device(path)
	if !ok {
		return path
	}
	cur := filepath.Clean(path)
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur
		}
		pd, ok := s.device(parent)
		if !ok || pd != dev {
			return cur
		}
		cur = parent
	}
}

func (s *Store) volumesFile() string { return filepath.Join(s.trashRoot(), volumesName) }

func (s *Store) readVolumes() ([]string, error) {
	b, err := os.ReadFile(s.volumesFile())
	if isNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []string
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("bad %s: %w", s.volumesFile(), err)
	}
	return list, nil
}

// Roots returns <state>/trash plus every root recorded in volumes.json. A
// missing volumes.json is fine; an unreadable, corrupt or malformed one is an
// error (fail closed: a dropped root would hide entries and let purge skip them).
func (s *Store) Roots() ([]string, error) {
	roots := []string{s.trashRoot()}
	list, err := s.readVolumes()
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		if !filepath.IsAbs(r) || filepath.Base(r) != volumeDir || filepath.Clean(r) != r {
			return nil, fmt.Errorf("bad %s: invalid trash root %q", s.volumesFile(), r)
		}
		roots = append(roots, r)
	}
	return roots, nil
}

func unsafeRoot(root string) error {
	return fmt.Errorf("cannot trash on this volume: %s (unsafe trash directory)", root)
}

// checkRoot accepts a missing root, or a real directory (not a symlink) owned
// by the current user with no group or other access.
func checkRoot(root string) error {
	fi, err := os.Lstat(root)
	if isNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || !ok || int(st.Uid) != os.Getuid() || fi.Mode().Perm()&0o077 != 0 {
		return unsafeRoot(root)
	}
	return nil
}

// safeRoots is Roots with every existing root checked by checkRoot.
func (s *Store) safeRoots() ([]string, error) {
	roots, err := s.Roots()
	if err != nil {
		return nil, err
	}
	for _, r := range roots {
		if err := checkRoot(r); err != nil {
			return nil, err
		}
	}
	return roots, nil
}

func (s *Store) addVolume(root string) error {
	list, err := s.readVolumes()
	if err != nil {
		return err
	}
	for _, r := range list {
		if r == root {
			return nil
		}
	}
	b, err := json.Marshal(append(list, root))
	if err != nil {
		return err
	}
	tmp := s.volumesFile() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.volumesFile())
}

func (s *Store) underHome(p string) error {
	if rel, ok := paths.Under(p, s.home); !ok || rel == "." {
		return errors.New("path outside the home folder: " + p)
	}
	return nil
}

// nearestDevice returns the device of the nearest existing ancestor of p.
func (s *Store) nearestDevice(p string) (uint64, bool) {
	for {
		if _, err := os.Lstat(p); err == nil {
			return s.device(p)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return 0, false
		}
		p = parent
	}
}

// pickRoot chooses (and creates) the trash root for the resolved paths.
func (s *Store) pickRoot(resolved []string) (string, error) {
	var dev uint64
	for i, p := range resolved {
		d, ok := s.device(p)
		if !ok {
			return "", errors.New("cannot trash on this volume")
		}
		if i > 0 && d != dev {
			return "", errors.New("paths are on different volumes")
		}
		dev = d
	}
	primary, ok := s.nearestDevice(s.trashRoot())
	if !ok {
		return "", errors.New("cannot trash on this volume")
	}
	if dev == primary {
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
	mr := filepath.Clean(s.mountRoot(resolved[0]))
	for _, p := range resolved {
		if _, ok := paths.Under(mr, p); ok { // the root would sit inside an item
			return "", errors.New("cannot trash on this volume")
		}
	}
	root := filepath.Join(mr, volumeDir)
	if d, ok := s.device(mr); !ok || d != dev {
		return "", errors.New("cannot trash on this volume")
	}
	if err := os.Mkdir(root, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", errors.New("cannot trash on this volume")
	}
	if err := checkRoot(root); err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.trashRoot(), 0o700); err != nil {
		return "", err
	}
	if err := s.addVolume(root); err != nil {
		return "", err
	}
	return root, nil
}

// newEntry creates the entry directory under root with a fresh id.
func (s *Store) newEntry(root string) (id, dir string, err error) {
	stamp := s.now().UTC().Format("20060102-150405")
	roots, err := s.safeRoots()
	if err != nil {
		return "", "", err
	}
next:
	for n := 1; n < 100000; n++ {
		id = fmt.Sprintf("%s-%d", stamp, n)
		for _, r := range roots {
			if _, err := os.Lstat(filepath.Join(r, id)); err == nil {
				continue next
			}
		}
		dir = filepath.Join(root, id)
		err = os.Mkdir(dir, 0o700)
		if err == nil {
			return id, dir, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", "", err
		}
	}
	return "", "", errors.New("no free trash entry id")
}

// moveNoClobber renames old to new, never replacing new: an Lstat check for
// the exact error text, then the kernel no-clobber rename (see renameNoReplace).
func (s *Store) moveNoClobber(oldp, newp string) error {
	exists := errors.New("original path exists: " + newp)
	if _, err := os.Lstat(newp); err == nil {
		return exists
	} else if !isNotExist(err) {
		return err
	}
	if s.afterCheck != nil {
		s.afterCheck()
	}
	err := s.rename(oldp, newp)
	if errors.Is(err, syscall.EEXIST) {
		return exists
	}
	return err
}

// guardState refuses a source that equals, lies inside or contains the state
// directory or a trash root.
func guardState(p string, protected []string) error {
	for _, d := range protected {
		_, in := paths.Under(p, d)
		_, has := paths.Under(d, p)
		if in || has {
			return errors.New("unsafe path: " + p + " (devsweep state)")
		}
	}
	return nil
}

// Move renames the resolved paths of it into a new trash entry. It never
// copies: a failed rename (EXDEV included) fails the item and rolls back.
// The manifest is written first (state pending), so a crash mid-move leaves a
// listable, restorable entry; it is completed after the renames.
func (s *Store) Move(_ context.Context, it audit.Item, resolved []string) (string, error) {
	if len(resolved) == 0 {
		return "", errors.New("nothing to move")
	}
	roots, err := s.safeRoots()
	if err != nil {
		return "", err
	}
	protected := append([]string{s.stateDir}, roots...)
	clean := make([]string, len(resolved))
	for i, p := range resolved {
		clean[i] = filepath.Clean(p)
		if err := s.underHome(clean[i]); err != nil {
			return "", err
		}
		if err := guardState(clean[i], protected); err != nil {
			return "", err
		}
	}
	root, err := s.pickRoot(clean)
	if err != nil {
		return "", err
	}
	id, dir, err := s.newEntry(root)
	if err != nil {
		return "", err
	}
	m := Manifest{
		ID: id, ItemID: it.ID, RuleID: it.RuleID, Name: it.Name, Risk: it.Risk,
		Kind: KindPaths, Bytes: it.Bytes, Created: s.now().UTC(), Version: s.version, State: statePending,
	}
	for i, p := range clean {
		m.Paths = append(m.Paths, Moved{Original: p, Stored: fmt.Sprintf("%d-%s", i, filepath.Base(p))})
	}
	dropEntry := func() error {
		for _, n := range []string{manifestName, manifestTmp} {
			if err := os.Remove(filepath.Join(dir, n)); err != nil && !isNotExist(err) {
				return err
			}
		}
		return os.Remove(dir)
	}
	if err := s.writeManifest(dir, m); err != nil {
		_ = dropEntry()
		return "", err
	}
	var done []Moved
	rollback := func(cause error) (string, error) {
		for i := len(done) - 1; i >= 0; i-- {
			if err := s.moveNoClobber(filepath.Join(dir, done[i].Stored), done[i].Original); err != nil {
				return "", fmt.Errorf("%w (rollback failed, data kept in %s: %w)", cause, dir, err)
			}
		}
		_ = dropEntry()
		return "", cause
	}
	for i, p := range clean {
		if err := s.moveNoClobber(p, filepath.Join(dir, m.Paths[i].Stored)); err != nil {
			return rollback(err)
		}
		done = append(done, m.Paths[i])
	}
	if s.beforeComplete != nil {
		if err := s.beforeComplete(); err != nil {
			return id, err
		}
	}
	m.State = stateComplete
	if err := s.writeManifest(dir, m); err != nil {
		return rollback(err)
	}
	return id, nil
}

// findEntry locates the entry directory for id in the known roots.
func (s *Store) findEntry(id string) (dir, root string, err error) {
	if !idPattern.MatchString(id) {
		return "", "", noEntry(id)
	}
	roots, err := s.safeRoots()
	if err != nil {
		return "", "", err
	}
	for _, r := range roots {
		d := filepath.Join(r, id)
		if realDir(d) == nil {
			return d, r, nil
		}
	}
	return "", "", noEntry(id)
}

// Manifest returns the manifest of entry id.
func (s *Store) Manifest(id string) (Manifest, error) {
	dir, _, err := s.findEntry(id)
	if err != nil {
		return Manifest{}, err
	}
	return readManifest(dir, id)
}

// entries returns every readable entry with its directory, newest first.
func (s *Store) entries() ([]Info, error) {
	out, _, err := s.scan()
	return out, err
}

// Unreadable returns how many entry directories are skipped by List and the
// purge functions because their manifest cannot be read or they are not real
// directories.
func (s *Store) Unreadable() (int, error) {
	_, n, err := s.scan()
	return n, err
}

func (s *Store) scan() ([]Info, int, error) {
	skipped := 0
	roots, err := s.safeRoots()
	if err != nil {
		return nil, 0, err
	}
	var out []Info
	for _, r := range roots {
		ents, err := os.ReadDir(r)
		if isNotExist(err) {
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		for _, e := range ents {
			if !idPattern.MatchString(e.Name()) {
				continue
			}
			d := filepath.Join(r, e.Name())
			if realDir(d) != nil {
				skipped++
				continue
			}
			m, err := readManifest(d, e.Name())
			if err != nil {
				skipped++
				continue
			}
			out = append(out, Info{Manifest: m, Dir: d, Pending: m.State == statePending})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Created.Equal(out[j].Created) {
			return out[i].Created.After(out[j].Created)
		}
		return out[i].ID > out[j].ID
	})
	return out, skipped, nil
}

// List returns every entry, newest first, with its current size.
func (s *Store) List(ctx context.Context) ([]Info, error) {
	out, err := s.entries()
	if err != nil {
		return nil, err
	}
	for i := range out {
		res, err := size.Measure(ctx, out[i].Dir, size.Options{})
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		out[i].SizeNow = res.Bytes
	}
	return out, nil
}

// Restore renames the entry's paths back to where they were. It never
// overwrites: an existing original path (a dangling symlink included) fails
// the restore before anything moves. For a pending entry (an interrupted
// move) it restores the stored items that exist and reports the missing ones.
func (s *Store) Restore(ctx context.Context, id string) (Manifest, error) {
	dir, _, err := s.findEntry(id)
	if err != nil {
		return Manifest{}, err
	}
	m, err := readManifest(dir, id)
	if err != nil {
		return Manifest{}, err
	}
	if m.Kind == KindDocker {
		if s.Runner == nil {
			return Manifest{}, errors.New("docker is not available")
		}
		return s.RestoreDockerVolume(ctx, s.Runner, id)
	}
	if m.Kind != KindPaths {
		return Manifest{}, fmt.Errorf("cannot restore entry of kind %q here", m.Kind)
	}
	pending := m.State == statePending
	var todo []Moved
	var missing []string
	for _, mv := range m.Paths {
		o := mv.Original
		if !filepath.IsAbs(o) || filepath.Clean(o) != o {
			return Manifest{}, errors.New("unsafe path: " + o)
		}
		if err := s.underHome(o); err != nil {
			return Manifest{}, err
		}
		if err := paths.CheckTarget(o, s.home); err != nil {
			return Manifest{}, fmt.Errorf("unsafe path: %s (%w)", o, err)
		}
		if mv.Stored == "" || mv.Stored != filepath.Base(mv.Stored) || mv.Stored == ".." || mv.Stored == "." || mv.Stored == manifestName || mv.Stored == manifestTmp {
			return Manifest{}, errors.New("bad stored name: " + mv.Stored)
		}
		if _, err := os.Lstat(filepath.Join(dir, mv.Stored)); err != nil {
			if pending && isNotExist(err) {
				missing = append(missing, mv.Stored)
				continue
			}
			return Manifest{}, err
		}
		if _, err := os.Lstat(o); err == nil {
			return Manifest{}, errors.New("original path exists: " + o)
		} else if !isNotExist(err) {
			return Manifest{}, err
		}
		todo = append(todo, mv)
	}
	var done []Moved
	for _, mv := range todo {
		err := os.MkdirAll(filepath.Dir(mv.Original), 0o755)
		if err == nil {
			err = s.moveNoClobber(filepath.Join(dir, mv.Stored), mv.Original)
		}
		if err != nil {
			for i := len(done) - 1; i >= 0; i-- {
				if rerr := s.moveNoClobber(done[i].Original, filepath.Join(dir, done[i].Stored)); rerr != nil {
					return Manifest{}, fmt.Errorf("%w (rollback failed: %w)", err, rerr)
				}
			}
			return Manifest{}, err
		}
		done = append(done, mv)
	}
	for _, n := range []string{manifestName, manifestTmp} {
		if err := os.Remove(filepath.Join(dir, n)); err != nil && !isNotExist(err) {
			return m, fmt.Errorf("restored, but could not remove entry %s: %w", id, err)
		}
	}
	if err := os.Remove(dir); err != nil {
		return m, fmt.Errorf("restored, but could not remove entry %s: %w", id, err)
	}
	if len(missing) > 0 {
		return m, fmt.Errorf("restored %d of %d; missing: %s", len(done), len(m.Paths), strings.Join(missing, ", "))
	}
	return m, nil
}
