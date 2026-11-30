package cli

import (
	"io"

	"github.com/spf13/cobra"

	"github.com/ChafikGhourabi/devsweep/internal/format"
)

func newRulesCmd(out io.Writer, deps Deps) *cobra.Command {
	cmd := &cobra.Command{Use: "rules", Short: "Work with cleanup rules"}
	var all bool
	list := &cobra.Command{
		Use:   "list",
		Short: "List the rules that apply to this OS",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := deps.resolve()
			if err != nil {
				return err
			}
			warnSkipped(cmd.ErrOrStderr(), st.Warnings)
			rows := [][]string{{"ID", "CATEGORY", "RISK", "SOURCE"}}
			for _, r := range st.Rules {
				if !all && !r.AppliesTo(st.Env.GOOS) {
					continue
				}
				src := r.Source
				if src == "" {
					src = "builtin"
				}
				rows = append(rows, []string{r.ID, r.Category, string(r.Risk), tildeSource(src, st.Env.Home)})
			}
			format.Table(out, rows)
			return nil
		},
	}
	list.Flags().BoolVar(&all, "all", false, "include rules for other operating systems")
	cmd.AddCommand(list)
	return cmd
}
