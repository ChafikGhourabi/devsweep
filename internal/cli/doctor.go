package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
)

var doctorTools = []string{"xcrun", "docker", "uv", "pip3", "npm", "pnpm", "yarn", "bun", "brew", "go", "pod", "conda", "ps", "lsof", "diskutil", "tmutil"}

func newDoctorCmd(out io.Writer, deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check the environment, configuration, rules and external tools",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			dirs, err := deps.dirs()
			if err != nil {
				return err
			}
			cfgFile := filepath.Join(dirs.Config, "config.yaml")
			_, statErr := os.Stat(cfgFile)
			st, err := deps.resolve()
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "system:  %s/%s\n", runtime.GOOS, runtime.GOARCH)
			state := "exists"
			if statErr != nil {
				state = "not found, created with defaults"
			}
			fmt.Fprintf(out, "config:  %s (%s)\n", tilde(cfgFile, st.Dirs.Home), state)
			for _, w := range st.ConfigWarnings {
				fmt.Fprintf(out, "  warning: %s\n", w)
			}
			fmt.Fprintf(out, "state:   %s\n", tilde(st.Dirs.State, st.Dirs.Home))
			fmt.Fprintf(out, "rules:   %d builtin, %d user (%s)\n", st.Builtin, st.User, tilde(st.Cfg.EffectiveRulesDir(st.Dirs), st.Dirs.Home))
			for _, w := range st.Warnings {
				fmt.Fprintf(out, "  warning: %s: %s\n", w.File, w.Err)
			}
			var runner execx.Runner = execx.OSRunner{}
			if st.Env.Runner != nil {
				runner = st.Env.Runner
			}
			tools := slices.Clone(doctorTools)
			for _, p := range st.Env.Providers {
				for _, t := range p.Info().Tools {
					if !slices.Contains(tools, t) {
						tools = append(tools, t)
					}
				}
			}
			fmt.Fprintln(out, "tools:")
			for _, t := range tools {
				if p, err := runner.LookPath(t); err == nil {
					fmt.Fprintf(out, "  %-9s %s\n", t, p)
				} else {
					fmt.Fprintf(out, "  %-9s not found\n", t)
				}
			}
			fmt.Fprintln(out, "providers:")
			for _, p := range st.Env.Providers {
				info := p.Info()
				if !info.AppliesTo(st.Env.GOOS) {
					continue
				}
				var ts []string
				for _, t := range info.Tools {
					mark := "✓"
					if _, err := runner.LookPath(t); err != nil {
						mark = "✗"
					}
					ts = append(ts, t+" "+mark)
				}
				list := "none"
				if len(ts) > 0 {
					list = strings.Join(ts, ", ")
				}
				fmt.Fprintf(out, "  %s  tools: %s\n", info.ID, list)
			}
			fmt.Fprintln(out, "Full Disk Access: not required; protected folders are skipped")
			return nil
		},
	}
}
