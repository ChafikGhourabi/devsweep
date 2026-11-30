package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/format"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
	"github.com/ChafikGhourabi/devsweep/internal/scan"
	"github.com/ChafikGhourabi/devsweep/internal/volume"
)

func newScanCmd(out io.Writer) *cobra.Command {
	var depth, limit int
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "scan [path]",
		Short: "Show the largest folders under a path (default: home)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dirs, err := paths.DefaultDirs(os.Getenv)
			if err != nil {
				return err
			}
			root := dirs.Home
			if len(args) == 1 {
				root = args[0]
			}
			if root, err = filepath.Abs(root); err != nil {
				return err
			}
			rep, err := scan.Run(cmd.Context(), scan.Options{
				Root: root, Depth: depth, Limit: limit,
				Skip:   scan.DefaultSkip(dirs.Home),
				Runner: execx.OSRunner{Timeout: 10 * time.Second},
				GOOS:   runtime.GOOS,
			})
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(rep)
			}
			printScan(out, rep, dirs.Home)
			return nil
		},
	}
	cmd.Flags().IntVar(&depth, "depth", 2, "how many levels to descend")
	cmd.Flags().IntVar(&limit, "limit", 15, "largest entries kept per level")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func tilde(p, home string) string {
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}

func volumeLine(v volume.Stats, home string) string {
	parts := []string{
		format.ExactBytes(v.Total) + " total",
		format.ExactBytes(v.Free) + " free",
	}
	if v.HasMacInfo {
		if v.ContainerFree > 0 {
			parts = append(parts, "container free "+format.ExactBytes(v.ContainerFree))
		}
		word := "local snapshots"
		if v.LocalSnapshots == 1 {
			word = "local snapshot"
		}
		parts = append(parts, fmt.Sprintf("%d %s", v.LocalSnapshots, word))
	}
	return tilde(v.Path, home) + "  " + strings.Join(parts, " · ")
}

func printScan(out io.Writer, r scan.Report, home string) {
	fmt.Fprintln(out, volumeLine(r.Volume, home))
	fmt.Fprintln(out)
	for _, e := range r.Top {
		fmt.Fprintf(out, "%s%10s  %s\n", strings.Repeat("  ", e.Depth), format.Bytes(e.Bytes), tilde(e.Path, home))
	}
	if n := len(r.Unreadable); n > 0 {
		fmt.Fprintf(out, "\nNot readable: %d folders (run with --json to list)\n", n)
	}
}
