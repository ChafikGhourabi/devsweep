// Package format renders sizes and ages for human output.
package format

import (
	"fmt"
	"io"
	"text/tabwriter"
	"time"
)

var units = []string{"B", "kB", "MB", "GB", "TB", "PB", "EB"}

func human(n float64) string {
	i := 0
	for n >= 1000 && i < len(units)-1 {
		n /= 1000
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f %s", n, units[i])
	}
	return fmt.Sprintf("%.1f %s", n, units[i])
}

// Bytes formats an approximate size with decimal units and a "~" prefix.
func Bytes(n int64) string {
	if n < 0 {
		n = 0
	}
	return "~" + human(float64(n))
}

// ExactBytes formats an exact size (e.g. from statfs) without the "~" prefix.
func ExactBytes(n uint64) string { return human(float64(n)) }

// Age formats a duration as "3d", "5mo" or "2y"; under one day is "today".
func Age(d time.Duration) string {
	days := int(d.Hours() / 24)
	switch {
	case days < 1:
		return "today"
	case days < 30:
		return fmt.Sprintf("%dd", days)
	case days < 365:
		return fmt.Sprintf("%dmo", days/30)
	default:
		return fmt.Sprintf("%dy", days/365)
	}
}

// Table writes rows as left-aligned columns separated by two spaces.
func Table(w io.Writer, rows [][]string) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, r := range rows {
		for i, c := range r {
			if i > 0 {
				fmt.Fprint(tw, "\t")
			}
			fmt.Fprint(tw, c)
		}
		fmt.Fprintln(tw)
	}
	tw.Flush()
}
