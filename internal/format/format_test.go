package format

import (
	"strings"
	"testing"
	"time"
)

func TestFormatBytes(t *testing.T) {
	cases := map[int64]string{26_300_000_000: "~26.3 GB", 0: "~0 B", 999: "~999 B", 1_500: "~1.5 kB"}
	for in, want := range cases {
		if got := Bytes(in); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", in, got, want)
		}
	}
	if got := ExactBytes(460_000_000_000); got != "460.0 GB" {
		t.Errorf("ExactBytes = %q", got)
	}
}

func TestFormatAge(t *testing.T) {
	day := 24 * time.Hour
	cases := map[time.Duration]string{
		time.Hour: "today", 3 * day: "3d", 150 * day: "5mo", 800 * day: "2y",
	}
	for in, want := range cases {
		if got := Age(in); got != want {
			t.Errorf("Age(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestTable(t *testing.T) {
	var b strings.Builder
	Table(&b, [][]string{{"A", "BBB"}, {"AAAA", "B"}})
	if want := "A     BBB\nAAAA  B\n"; b.String() != want {
		t.Fatalf("%q", b.String())
	}
}
