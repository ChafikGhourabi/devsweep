package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"
)

// NewRootCmd builds the devsweep root command, writing command output to out.
func NewRootCmd(out io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:          "devsweep",
		Short:        "Audit and safely clean developer disk usage",
		SilenceUsage: true,
	}
	root.SetOut(out)
	root.AddCommand(newVersionCmd(out))
	root.AddCommand(newScanCmd(out))
	return root
}

// Execute runs the devsweep CLI and returns the process exit code.
func Execute() int {
	if err := NewRootCmd(os.Stdout).Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
