// Package providers holds the built-in providers: Go code for tools with
// structured state that path rules cannot describe.
package providers

import (
	"os"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/config"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
	"github.com/ChafikGhourabi/devsweep/internal/providers/android"
	"github.com/ChafikGhourabi/devsweep/internal/providers/docker"
	"github.com/ChafikGhourabi/devsweep/internal/providers/projects"
	"github.com/ChafikGhourabi/devsweep/internal/providers/xcode"
)

// Builtin returns every built-in provider. Later tasks append new providers
// to the returned slice here, one line each.
func Builtin(cfg config.Config, dirs paths.Dirs) []audit.Provider {
	var roots []string
	for _, r := range cfg.ProjectRoots {
		roots = append(roots, paths.Expand(r, dirs.Home, os.Getenv))
	}
	return []audit.Provider{
		xcode.NewSimulators(),
		xcode.NewRuntimes(),
		android.NewAVDs(),
		docker.New(),
		projects.NewStale(roots, cfg.StaleDays),
	}
}
