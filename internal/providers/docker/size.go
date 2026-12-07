package docker

import (
	"fmt"
	"strconv"
	"strings"
)

var units = map[string]float64{
	"B": 1, "kB": 1e3, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12,
}

// ParseSize converts a Docker size string such as "1.297GB" or
// "19.05GB (62%)" to bytes. Units are decimal, as Docker prints them.
func ParseSize(s string) (int64, error) {
	t := strings.TrimSpace(s)
	if i := strings.Index(t, " ("); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	i := 0
	for i < len(t) && (t[i] >= '0' && t[i] <= '9' || t[i] == '.') {
		i++
	}
	mult, ok := units[t[i:]]
	if !ok || i == 0 {
		return 0, fmt.Errorf("docker: unparseable size %q", s)
	}
	n, err := strconv.ParseFloat(t[:i], 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("docker: unparseable size %q", s)
	}
	return int64(n*mult + 0.5), nil
}

// sizeOrZero parses s, counting an unparseable size as 0.
func sizeOrZero(s string) int64 {
	n, err := ParseSize(s)
	if err != nil {
		return 0
	}
	return n
}
