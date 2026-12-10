package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/busy"
	"github.com/ChafikGhourabi/devsweep/internal/config"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
	"github.com/ChafikGhourabi/devsweep/internal/providers"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
	"github.com/ChafikGhourabi/devsweep/internal/trash"
)

// Deps lets tests inject the environment; nil fields use the real ones.
type Deps struct {
	Env       *audit.Env
	Rules     []rules.Rule
	Dirs      *paths.Dirs
	Providers []audit.Provider // nil: built-in providers on a real run, none when Env is injected
	// Stdin is where clean reads its answers; nil means os.Stdin.
	Stdin io.Reader
	// StdinIsTerminal says whether Stdin is a terminal; nil checks os.Stdin.
	StdinIsTerminal *bool
	// AfterPlan is a test-only hook called after clean built its plan and
	// before the first confirmation. It is nil in production.
	AfterPlan func()
	// AfterPurgeEntry is a test-only hook called after trash purge finished
	// one entry (and logged it). It is nil in production.
	AfterPurgeEntry func(id string)
}

// state is everything a command needs, resolved from deps and the real OS.
type state struct {
	Dirs     paths.Dirs
	Cfg      config.Config
	Env      audit.Env
	Rules    []rules.Rule // merged
	Builtin  int
	User     int
	Warnings []rules.LoadWarning
	// ConfigWarnings are config entries that were skipped.
	ConfigWarnings []string
	// RealEnv is true when Env was built here (not injected by a test).
	RealEnv bool
	// Trash is the trash store; Protected is devsweep's state directory and
	// every trash root (both spellings when symlinks differ).
	Trash     *trash.Store
	Protected []string
	// RootsErr is the error from reading the trash roots; clean fails closed
	// on it.
	RootsErr error
}

func (d Deps) dirs() (paths.Dirs, error) {
	if d.Dirs != nil {
		return *d.Dirs, nil
	}
	return paths.DefaultDirs(os.Getenv)
}

func (d Deps) resolve() (state, error) {
	var st state
	dirs, err := d.dirs()
	if err != nil {
		return st, err
	}
	st.Dirs = dirs
	cfg, err := config.Load(st.Dirs)
	if err != nil {
		return st, err
	}
	st.Cfg = cfg

	if d.Rules != nil {
		st.Rules = d.Rules
	} else {
		builtin, err := rules.LoadBuiltin()
		if err != nil {
			return st, err
		}
		user, warns, err := rules.LoadDir(cfg.EffectiveRulesDir(st.Dirs))
		if err != nil {
			return st, err
		}
		st.Builtin, st.User, st.Warnings = len(builtin), len(user), warns
		st.Rules = rules.Merge(builtin, user)
	}

	if d.Env != nil {
		st.Env = *d.Env
	} else {
		st.RealEnv = true
		runner := execx.OSRunner{Timeout: 10 * time.Second}
		st.Env = audit.Env{
			Home: st.Dirs.Home, GOOS: runtime.GOOS, Getenv: os.Getenv,
			Runner: runner, Busy: busy.Checker{Runner: runner}, Now: time.Now(),
		}
	}
	builtin, warns := providers.Builtin(cfg, st.Dirs)
	st.ConfigWarnings = warns
	switch {
	case d.Providers != nil:
		st.Env.Providers = d.Providers
	case d.Env == nil:
		st.Env.Providers = builtin
	}
	st.Env.Providers = slices.DeleteFunc(slices.Clone(st.Env.Providers), func(p audit.Provider) bool { return p == nil })
	if st.Env.Getenv == nil {
		st.Env.Getenv = os.Getenv
	}
	for _, ig := range cfg.Ignore {
		p, err := paths.Expand(ig, st.Env.Home, st.Env.Getenv)
		if err != nil {
			return st, fmt.Errorf("config: ignore entry %q: %w", ig, err)
		}
		if !filepath.IsAbs(p) {
			return st, fmt.Errorf("config: ignore entry %q: must be an absolute path", ig)
		}
		st.Env.Ignore = append(st.Env.Ignore, p)
	}

	st.Trash = trash.NewStore(st.Dirs.State, st.Env.Home, Version)
	own := []string{st.Dirs.State}
	roots, rerr := st.Trash.Roots()
	st.RootsErr = rerr
	own = append(own, roots...)
	for _, p := range own {
		for _, form := range spellings(p) {
			if !slices.Contains(st.Protected, form) {
				st.Protected = append(st.Protected, form)
			}
		}
	}
	st.Env.Ignore = append(st.Env.Ignore, st.Protected...)
	return st, nil
}

// spellings returns p and, when different, its symlink-resolved form (the
// deepest existing ancestor resolved).
func spellings(p string) []string {
	out := []string{filepath.Clean(p)}
	cur, rest := out[0], ""
	for {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			if f := filepath.Join(real, rest); f != out[0] {
				out = append(out, f)
			}
			return out
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return out
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

func warnSkipped(w io.Writer, ws []rules.LoadWarning) {
	for _, x := range ws {
		fmt.Fprintf(w, "warning: %s: %s\n", x.File, x.Err)
	}
}

func warnConfig(w io.Writer, ws []string) {
	for _, x := range ws {
		fmt.Fprintf(w, "warning: %s\n", x)
	}
}
