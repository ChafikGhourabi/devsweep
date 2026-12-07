package execx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOSRunnerTimeout(t *testing.T) {
	start := time.Now()
	_, err := OSRunner{Timeout: 100 * time.Millisecond}.Run(context.Background(), "sleep", "2")
	if err == nil {
		t.Fatal("expected error")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("took too long: %v", time.Since(start))
	}
}

func TestOSRunnerTimeoutIsDeadlineExceeded(t *testing.T) {
	_, err := OSRunner{Timeout: 100 * time.Millisecond}.Run(context.Background(), "sleep", "2")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
}

func TestFakeRunner(t *testing.T) {
	f := &FakeRunner{Out: map[string][]byte{"a b": []byte("x")}, Missing: map[string]bool{"zz": true}}
	out, err := f.Run(context.Background(), "a", "b")
	if err != nil || string(out) != "x" {
		t.Fatalf("got %q %v", out, err)
	}
	if _, err := f.Run(context.Background(), "c"); err == nil || err.Error() != "fake: no output for c" {
		t.Fatalf("got %v", err)
	}
	if _, err := f.LookPath("zz"); err == nil {
		t.Fatal("expected missing")
	}
	if _, err := f.LookPath("a"); err != nil {
		t.Fatal(err)
	}
	if len(f.Calls) != 2 {
		t.Fatalf("calls %v", f.Calls)
	}
}

func TestOSRunnerIsolatesCwdAndEnv(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	out, err := OSRunner{}.Run(context.Background(), "pwd")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
	want, _ := filepath.EvalSymlinks(wd)
	if got == want {
		t.Fatalf("command ran in the caller's cwd %s", got)
	}
	out, err = OSRunner{}.Run(context.Background(), "sh", "-c", "echo $GOTOOLCHAIN")
	if err != nil || strings.TrimSpace(string(out)) != "local" {
		t.Fatalf("GOTOOLCHAIN=%q %v", out, err)
	}
}
