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
)

// Deps lets tests inject the environment; nil fields use the real ones.
type Deps struct {
	Env       *audit.Env
	Rules     []rules.Rule
	Dirs      *paths.Dirs
	Providers []audit.Provider // nil: built-in providers on a real run, none when Env is injected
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
		runner := execx.OSRunner{Timeout: 10 * time.Second}
		st.Env = audit.Env{
			Home: st.Dirs.Home, GOOS: runtime.GOOS, Getenv: os.Getenv,
			Runner: runner, Busy: busy.Checker{Runner: runner}, Now: time.Now(),
		}
	}
	switch {
	case d.Providers != nil:
		st.Env.Providers = d.Providers
	case d.Env == nil:
		st.Env.Providers, st.ConfigWarnings = providers.Builtin(cfg, st.Dirs)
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
	return st, nil
}

func warnSkipped(w io.Writer, ws []rules.LoadWarning) {
	for _, x := range ws {
		fmt.Fprintf(w, "warning: %s: %s\n", x.File, x.Err)
	}
}
