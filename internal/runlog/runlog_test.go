package runlog

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

func readLines(t *testing.T, p string) []map[string]any {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("bad line %q: %v", sc.Text(), err)
		}
		out = append(out, m)
	}
	return out
}

func TestLogAppendLines(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state", "log.jsonl")
	l, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 12, 10, 12, 0, 0, 0, time.FixedZone("x", 3600))
	if err := l.Append(Entry{Time: ts, Run: "r", Action: ActionTrash, Item: "a", Paths: []string{"/p"}, Bytes: 5, Result: ResultOK}); err != nil {
		t.Fatal(err)
	}
	if err := l.Append(Entry{Run: "r", Action: ActionSkip, Result: ResultDeclined, Error: "why"}); err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	ls := readLines(t, p)
	if len(ls) != 2 {
		t.Fatalf("lines = %d", len(ls))
	}
	if ls[0]["time"] != "2026-12-10T11:00:00Z" {
		t.Errorf("time = %v", ls[0]["time"])
	}
	for _, k := range []string{"run", "action", "item", "paths", "bytes", "result"} {
		if _, ok := ls[0][k]; !ok {
			t.Errorf("missing key %s", k)
		}
	}
	if _, ok := ls[1]["time"]; !ok || ls[1]["error"] != "why" {
		t.Errorf("second line: %v", ls[1])
	}
}

func TestLogAppendOnly(t *testing.T) {
	p := filepath.Join(t.TempDir(), "log.jsonl")
	for i := 0; i < 2; i++ {
		l, err := Open(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Append(Entry{Run: "r", Action: ActionClean, Result: ResultStarted}); err != nil {
			t.Fatal(err)
		}
		_ = l.Close()
	}
	if n := len(readLines(t, p)); n != 2 {
		t.Fatalf("lines = %d, want 2", n)
	}
}

func TestLogModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	p := filepath.Join(dir, "log.jsonl")
	l, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	di, _ := os.Stat(dir)
	fi, _ := os.Stat(p)
	if di.Mode().Perm() != 0o700 || fi.Mode().Perm() != 0o600 {
		t.Errorf("modes dir %v file %v", di.Mode().Perm(), fi.Mode().Perm())
	}
}

func TestLogWriteFailure(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	if err := l.Append(Entry{Run: "r", Action: ActionFail, Result: ResultError}); err == nil {
		t.Fatal("Append on closed log must fail")
	}
}

func TestNewRunID(t *testing.T) {
	id := NewRunID(time.Date(2026, 12, 10, 1, 2, 3, 0, time.UTC))
	if !regexp.MustCompile(`^20261210-010203-[0-9a-f]{4}$`).MatchString(id) {
		t.Errorf("id = %q", id)
	}
}
