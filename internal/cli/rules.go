package cli

import (
	"io"
	"sort"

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
			var body [][]string
			for _, r := range st.Rules {
				if !all && !r.AppliesTo(st.Env.GOOS) {
					continue
				}
				src := r.Source
				if src == "" {
					src = "builtin"
				}
				body = append(body, []string{r.ID, r.Category, string(r.Risk), tildeSource(src, st.Env.Home)})
			}
			for _, p := range st.Env.Providers {
				info := p.Info()
				if !all && !info.AppliesTo(st.Env.GOOS) {
					continue
				}
				body = append(body, []string{info.ID, info.Category, "mixed", "provider"})
			}
			sort.SliceStable(body, func(i, j int) bool {
				if body[i][1] != body[j][1] {
					return body[i][1] < body[j][1]
				}
				return body[i][0] < body[j][0]
			})
			rows := append([][]string{{"ID", "CATEGORY", "RISK", "SOURCE"}}, body...)
			format.Table(out, rows)
			return nil
		},
	}
	list.Flags().BoolVar(&all, "all", false, "include rules for other operating systems")
	cmd.AddCommand(list)
	return cmd
}
