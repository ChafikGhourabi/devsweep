package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
)

// NewRootCmd builds the devsweep root command, writing command output to out.
func NewRootCmd(out io.Writer) *cobra.Command { return NewRootCmdWith(out, Deps{}) }

// NewRootCmdWith is NewRootCmd with injectable dependencies; nil fields use
// the real OS, config and rules.
func NewRootCmdWith(out io.Writer, deps Deps) *cobra.Command {
	root := &cobra.Command{
		Use:           "devsweep",
		Short:         "Audit and safely clean developer disk usage",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(out)
	root.AddCommand(newVersionCmd(out))
	root.AddCommand(newScanCmd(out))
	root.AddCommand(newAuditCmd(out, deps))
	root.AddCommand(newCleanCmd(out, deps))
	root.AddCommand(newTrashCmd(out, deps))
	root.AddCommand(newInspectCmd(out, deps))
	root.AddCommand(newRulesCmd(out, deps))
	root.AddCommand(newDoctorCmd(out, deps))
	return root
}

// Execute runs the devsweep CLI and returns the process exit code.
func Execute() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Restore default signal handling as soon as the first Ctrl-C cancels the
	// context, so a second Ctrl-C kills the process even if a walk is slow.
	context.AfterFunc(ctx, stop)
	err := NewRootCmd(os.Stdout).ExecuteContext(ctx)
	code := exitCode(err)
	switch code {
	case 0:
	case 130:
		fmt.Fprintln(os.Stderr, "interrupted")
	default:
		if msg := err.Error(); msg != "" {
			fmt.Fprintln(os.Stderr, msg)
		}
	}
	return code
}
