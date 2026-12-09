// Package paths resolves devsweep directories and expands path strings.
package paths

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

// Dirs holds the resolved directories.
type Dirs struct{ Home, Config, State string }

// DefaultDirs resolves home, config and state directories using getenv.
func DefaultDirs(getenv func(string) string) (Dirs, error) {
	home := getenv("HOME")
	if home == "" {
		return Dirs{}, errors.New("HOME is not set")
	}
	cfg := getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		cfg = filepath.Join(home, ".config")
	}
	st := getenv("XDG_STATE_HOME")
	if st == "" {
		st = filepath.Join(home, ".local", "state")
	}
	return Dirs{Home: home, Config: filepath.Join(cfg, "devsweep"), State: filepath.Join(st, "devsweep")}, nil
}

// Expand expands $VAR / ${VAR} references, then a leading "~" or "~/". An
// unset or empty variable is an error naming the first such variable; a
// malformed reference (${}, an unterminated ${, a $ not followed by a name)
// is an error too. The home value is never re-expanded.
func Expand(p, home string, getenv func(string) string) (string, error) {
	var b strings.Builder
	missing := ""
	malformed := errors.New("malformed variable reference in " + p)
	for i := 0; i < len(p); i++ {
		if p[i] != '$' {
			b.WriteByte(p[i])
			continue
		}
		var name string
		if i+1 < len(p) && p[i+1] == '{' {
			end := strings.IndexByte(p[i+2:], '}')
			if end < 0 {
				return "", malformed
			}
			name = p[i+2 : i+2+end]
			if !validName(name) {
				return "", malformed
			}
			i += 2 + end
		} else {
			j := i + 1
			for j < len(p) && nameChar(p[j]) {
				j++
			}
			if j == i+1 {
				return "", malformed
			}
			name = p[i+1 : j]
			i = j - 1
		}
		v := getenv(name)
		if v == "" && missing == "" {
			missing = name
		}
		b.WriteString(v)
	}
	if missing != "" {
		return "", errors.New("unset variable $" + missing)
	}
	p = b.String()
	if p == "~" {
		p = home
	} else if strings.HasPrefix(p, "~/") {
		p = home + p[1:]
	}
	return p, nil
}

func nameChar(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func validName(n string) bool {
	if n == "" {
		return false
	}
	for i := 0; i < len(n); i++ {
		if !nameChar(n[i]) {
			return false
		}
	}
	return true
}

// forms returns the cleaned path and, when they differ, its symlink-resolved
// form and its partially resolved form (the longest existing ancestor
// resolved, the missing remainder re-appended).
func forms(p string) []string {
	c := filepath.Clean(p)
	out := []string{c}
	var rest []string
	for cur := c; ; {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			r = filepath.Join(append([]string{r}, rest...)...)
			if r != c {
				out = append(out, r)
			}
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
	return out
}

// CloudDirs returns the cloud-storage folders under home, as written and
// also symlink-resolved when that differs, de-duplicated.
func CloudDirs(home string) []string {
	var out []string
	for _, d := range []string{
		filepath.Join(home, "Library", "CloudStorage"),
		filepath.Join(home, "Library", "Mobile Documents"),
	} {
		for _, f := range forms(d) {
			if !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
	}
	return out
}

func under(p, dir string) bool {
	return strings.HasPrefix(p, dir+string(filepath.Separator))
}

// CheckTarget returns nil when p may be a cleanup target, otherwise an error
// whose text is the reason: empty path, relative path, filesystem root, home
// folder, contains the home folder, or in cloud storage. Every cleaned and
// symlink-resolved form of p is checked against every form of home and of the
// cloud folders.
func CheckTarget(p, home string) error {
	if p == "" {
		return errors.New("empty path")
	}
	if !filepath.IsAbs(p) {
		return errors.New("relative path")
	}
	if home == "" || !filepath.IsAbs(filepath.Clean(home)) {
		return errors.New("invalid home")
	}
	pf, hf := forms(p), forms(home)
	var cloud []string
	for _, h := range hf {
		for _, c := range CloudDirs(h) {
			if !slices.Contains(cloud, c) {
				cloud = append(cloud, c)
			}
		}
	}
	root := string(filepath.Separator)
	for _, x := range pf {
		if x == root {
			return errors.New("filesystem root")
		}
	}
	for _, x := range pf {
		if slices.Contains(hf, x) {
			return errors.New("home folder")
		}
	}
	for _, x := range pf {
		for _, h := range hf {
			if under(h, x) {
				return errors.New("contains the home folder")
			}
		}
	}
	for _, x := range pf {
		for _, c := range cloud {
			if x == c || under(x, c) {
				return errors.New("in cloud storage")
			}
		}
	}
	return nil
}
