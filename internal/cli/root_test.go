package cli

import (
	"bytes"
	"testing"
)

func TestVersionCommand(t *testing.T) {
	var out bytes.Buffer
	cmd := NewRootCmd(&out)
	cmd.SetArgs([]string{"version"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("version command failed: %v", err)
	}
	if got, want := out.String(), "devsweep dev\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestVersionStringWithBuildInfo(t *testing.T) {
	oldV, oldC, oldD := Version, Commit, Date
	t.Cleanup(func() { Version, Commit, Date = oldV, oldC, oldD })
	Version, Commit, Date = "0.2.0", "abc1234", "2026-12-01T10:00:00Z"
	if got, want := versionString(), "devsweep 0.2.0 (commit abc1234, built 2026-12-01T10:00:00Z)"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
