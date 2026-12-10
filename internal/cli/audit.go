package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/format"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

func newAuditCmd(out io.Writer, deps Deps) *cobra.Command {
	var category string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "List reclaimable items by category, with size, age and how to clean them",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := deps.resolve()
			if err != nil {
				return err
			}
			warnSkipped(cmd.ErrOrStderr(), st.Warnings)
			rep, err := audit.Run(cmd.Context(), st.Rules, st.Env)
			if err != nil {
				return err
			}
			if category != "" {
				rep = filterCategory(rep, category)
			}
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(rep)
			}
			printAudit(out, rep, st.Env.Now)
			return nil
		},
	}
	cmd.Flags().StringVar(&category, "category", "", "only show this category")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func filterCategory(rep audit.Report, cat string) audit.Report {
	out := audit.Report{
		Items: []audit.Item{}, Skipped: []audit.Skip{},
		Totals: map[rules.Risk]int64{rules.Safe: 0, rules.Review: 0, rules.Backup: 0},
	}
	for _, it := range rep.Items {
		if it.Category == cat {
			out.Items = append(out.Items, it)
			out.Totals[it.Risk] += it.Bytes
		}
	}
	for _, sk := range rep.Skipped {
		if sk.Category == cat {
			out.Skipped = append(out.Skipped, sk)
		}
	}
	return out
}

func how(it audit.Item) string {
	if it.Busy {
		return "in use: " + it.BusyReason
	}
	return cleanHow(it)
}

// cleanHow says how an item is cleaned: its clean command, a move or export
// to trash for backup items, otherwise a plain delete.
func cleanHow(it audit.Item) string {
	switch {
	case len(it.Clean) > 0:
		return strings.Join(it.Clean, " ")
	case it.Risk == rules.Backup && len(it.Paths) > 0:
		return "move to trash"
	case it.Risk == rules.Backup:
		return "export to trash"
	}
	return "delete"
}

func age(it audit.Item, now time.Time) string {
	if it.NewestMod.IsZero() {
		return "-"
	}
	if now.IsZero() {
		now = time.Now()
	}
	return format.Age(now.Sub(it.NewestMod))
}

func printAudit(out io.Writer, rep audit.Report, now time.Time) {
	var cat string
	var rows [][]string
	flush := func() {
		if len(rows) > 0 {
			format.Table(out, rows)
			fmt.Fprintln(out)
		}
		rows = nil
	}
	for _, it := range rep.Items {
		if it.Category != cat {
			flush()
			cat = it.Category
			fmt.Fprintln(out, cat)
			rows = [][]string{{"  RISK", "NAME", "SIZE", "AGE", "HOW"}}
		}
		rows = append(rows, []string{"  " + string(it.Risk), it.Name, format.Bytes(it.Bytes), age(it, now), how(it)})
	}
	flush()
	fmt.Fprintf(out, "safe %s · review %s · backup %s (backup items move to trash; they free space only when purged)\n",
		format.Bytes(rep.Totals[rules.Safe]), format.Bytes(rep.Totals[rules.Review]), format.Bytes(rep.Totals[rules.Backup]))
	notFound := 0
	for _, sk := range rep.Skipped {
		switch {
		case strings.HasPrefix(sk.Reason, "not readable"):
			fmt.Fprintf(out, "not readable: %s %s\n", sk.RuleID, strings.TrimPrefix(sk.Reason, "not readable: "))
		case sk.Reason == "not found":
			notFound++
		default:
			fmt.Fprintf(out, "%s: %s\n", sk.Reason, sk.RuleID)
		}
	}
	if notFound > 0 {
		fmt.Fprintf(out, "%d rules not applicable here (tool or folder not found)\n", notFound)
	}
}
