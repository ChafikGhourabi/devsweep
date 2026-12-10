package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/format"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

func newInspectCmd(out io.Writer, deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "inspect <id|category>",
		Short: "Show everything known about an item, rule or category",
		Args:  cobra.ExactArgs(1),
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
			x := args[0]
			var matched []audit.Item
			for _, it := range rep.Items {
				if it.ID == x || it.RuleID == x || it.Category == x {
					matched = append(matched, it)
				}
			}
			if len(matched) == 0 {
				if printSkipped(out, st.Rules, st.Env.Providers, rep.Skipped, x) {
					return nil
				}
				return fmt.Errorf("no rule, item or category %q; see devsweep rules list", x)
			}
			sources := map[string]string{}
			for _, r := range st.Rules {
				sources[r.ID] = r.Source
			}
			for _, p := range st.Env.Providers {
				sources[p.Info().ID] = "provider"
			}
			for i, it := range matched {
				if i > 0 {
					fmt.Fprintln(out)
				}
				printItem(out, it, sources[it.RuleID], st.Env.Home)
			}
			// Items do not hide what was dropped: show the skip reasons of
			// every rule or provider involved, and of the category asked for.
			involved := map[string]bool{x: true}
			for _, it := range matched {
				involved[it.RuleID] = true
			}
			var rel []audit.Skip
			for _, sk := range rep.Skipped {
				if involved[sk.RuleID] || sk.Category == x {
					rel = append(rel, sk)
				}
			}
			if len(rel) > 0 {
				fmt.Fprintln(out)
				for _, sk := range rel {
					fmt.Fprintf(out, "%s: %s\n", sk.RuleID, sk.Reason)
				}
			}
			return nil
		},
	}
}

func printItem(out io.Writer, it audit.Item, source, home string) {
	newest := "-"
	if !it.NewestMod.IsZero() {
		newest = it.NewestMod.Format("2006-01-02")
	}
	clean := cleanHow(it)
	busy := "no"
	if it.Busy {
		busy = "yes: " + it.BusyReason
	}
	if source == "" {
		source = "builtin"
	}
	fmt.Fprintf(out, "%s (%s)\n", it.Name, it.ID)
	fmt.Fprintf(out, "  category: %s\n  risk:     %s\n", it.Category, it.Risk)
	if it.Notes != "" {
		fmt.Fprintf(out, "  why:      %s\n", strings.TrimSpace(it.Notes))
	}
	fmt.Fprintln(out, "  paths:")
	for _, p := range it.Paths {
		fmt.Fprintf(out, "    %s\n", p)
	}
	fmt.Fprintf(out, "  size:     %s\n  newest:   %s\n  clean:    %s\n  busy:     %s\n", format.Bytes(it.Bytes), newest, clean, busy)
	if len(it.Unreadable) > 0 {
		fmt.Fprintln(out, "  unreadable:")
		for _, p := range it.Unreadable {
			fmt.Fprintf(out, "    %s\n", p)
		}
	}
	fmt.Fprintf(out, "  rule:     %s\n", tildeSource(source, home))
}

func tildeSource(s, home string) string {
	if s == "builtin" || s == "provider" {
		return s
	}
	return tilde(s, home)
}

// printSkipped prints the definition of a rule that produced no item, with
// the reasons it was skipped; false if x is not a known rule or provider id.
func printSkipped(out io.Writer, rs []rules.Rule, ps []audit.Provider, skips []audit.Skip, x string) bool {
	for _, p := range ps {
		info := p.Info()
		if info.ID != x {
			continue
		}
		fmt.Fprintf(out, "%s (%s)\n  category: %s\n  source:   provider\n", info.Name, info.ID, info.Category)
		if info.Notes != "" {
			fmt.Fprintf(out, "  notes:    %s\n", strings.TrimSpace(info.Notes))
		}
		printSkipReasons(out, skips, x)
		return true
	}
	for _, r := range rs {
		if r.ID != x {
			continue
		}
		fmt.Fprintf(out, "%s (%s)\n  category: %s\n  risk:     %s\n", r.Name, r.ID, r.Category, r.Risk)
		if r.Notes != "" {
			fmt.Fprintf(out, "  why:      %s\n", strings.TrimSpace(r.Notes))
		}
		fmt.Fprintln(out, "  paths:")
		for _, p := range r.Paths {
			if p.Path != "" {
				fmt.Fprintf(out, "    %s\n", p.Path)
			} else {
				fmt.Fprintf(out, "    (command) %s\n", strings.Join(p.Command, " "))
			}
		}
		printSkipReasons(out, skips, x)
		return true
	}
	return false
}

func printSkipReasons(out io.Writer, skips []audit.Skip, id string) {
	for _, sk := range skips {
		if sk.RuleID == id {
			fmt.Fprintf(out, "%s: %s\n", id, sk.Reason)
		}
	}
}
