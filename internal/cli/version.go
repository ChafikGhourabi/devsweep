package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

// Build metadata, overridden at build time via -ldflags (see .goreleaser.yaml).
var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

func versionString() string {
	s := "devsweep " + Version
	if Commit != "" {
		s += " (commit " + Commit
		if Date != "" {
			s += ", built " + Date
		}
		s += ")"
	}
	return s
}

func newVersionCmd(out io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the devsweep version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintln(out, versionString())
		},
	}
}
