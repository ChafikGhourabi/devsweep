package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

// Version is the devsweep version. It is overridden at build time via -ldflags.
var Version = "dev"

func newVersionCmd(out io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the devsweep version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintf(out, "devsweep %s\n", Version)
		},
	}
}
