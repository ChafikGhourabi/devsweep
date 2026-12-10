package busy

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

func TestBusyProcessAndPort(t *testing.T) {
	f := &execx.FakeRunner{Out: map[string][]byte{
		"ps -A -o args=":                       []byte("/sbin/launchd\nbun /x/worker-service.cjs --daemon\n"),
		"lsof -nP -iTCP:37777 -sTCP:LISTEN -t": []byte("7193\n"),
		"lsof -nP -iTCP:9999 -sTCP:LISTEN -t":  []byte(""),
	}}
	c := Checker{Runner: f}
	ctx := context.Background()

	b, reason := c.Check(ctx, rules.BusySpec{Processes: []string{"worker-service"}})
	if !b || !strings.Contains(reason, "worker-service") {
		t.Fatalf("process: %v %q", b, reason)
	}
	if b, _ := c.Check(ctx, rules.BusySpec{Processes: []string{"Worker-Service"}}); b {
		t.Fatal("match must be case-sensitive")
	}
	b, reason = c.Check(ctx, rules.BusySpec{Ports: []int{9999, 37777}})
	if !b || reason != "port 37777 is in use" {
		t.Fatalf("port: %v %q", b, reason)
	}
	if b, _ := c.Check(ctx, rules.BusySpec{Ports: []int{9999}}); b {
		t.Fatal("empty lsof output is not busy")
	}

	f.Missing = map[string]bool{"ps": true}
	b, reason = c.Check(ctx, rules.BusySpec{Processes: []string{"worker-service"}})
	if !b || reason != "could not check running processes: ps not found" {
		t.Fatalf("missing ps: %v %q", b, reason)
	}
	f.Missing = map[string]bool{"lsof": true}
	b, reason = c.Check(ctx, rules.BusySpec{Ports: []int{37777}})
	if !b || reason != "could not check port 37777: lsof not found" {
		t.Fatalf("missing lsof: %v %q", b, reason)
	}
}

func TestBusyFailClosed(t *testing.T) {
	ctx := context.Background()
	const lsofKey = "lsof -nP -iTCP:37777 -sTCP:LISTEN -t"
	port := rules.BusySpec{Ports: []int{37777}}

	f := &execx.FakeRunner{Err: map[string]error{"ps -A -o args=": errors.New("boom")}}
	b, reason := Checker{Runner: f}.Check(ctx, rules.BusySpec{Processes: []string{"x"}})
	if !b || !strings.HasPrefix(reason, "could not check running processes:") {
		t.Fatalf("ps error: %v %q", b, reason)
	}

	exit1 := &exec.ExitError{}
	f = &execx.FakeRunner{Out: map[string][]byte{lsofKey: []byte("")}, Err: map[string]error{lsofKey: exit1}}
	if b, reason := (Checker{Runner: f}).Check(ctx, port); b {
		t.Fatalf("exit 1 with empty output is not busy: %q", reason)
	}

	f = &execx.FakeRunner{Out: map[string][]byte{lsofKey: []byte("123\n")}, Err: map[string]error{lsofKey: exit1}}
	b, reason = Checker{Runner: f}.Check(ctx, port)
	if !b || !strings.HasPrefix(reason, "could not check port 37777:") {
		t.Fatalf("error with output: %v %q", b, reason)
	}

	for _, e := range []error{errors.New("fork/exec lsof: permission denied"), errors.New("exit status 1")} {
		f = &execx.FakeRunner{Out: map[string][]byte{lsofKey: []byte("")}, Err: map[string]error{lsofKey: e}}
		b, reason = Checker{Runner: f}.Check(ctx, port)
		if !b || !strings.HasPrefix(reason, "could not check port 37777:") {
			t.Fatalf("non-ExitError %v: %v %q", e, b, reason)
		}
	}

	f = &execx.FakeRunner{Out: map[string][]byte{"ps -A -o args=": []byte("  \n")}}
	b, reason = Checker{Runner: f}.Check(ctx, rules.BusySpec{Processes: []string{"x"}})
	if !b || reason != "could not check running processes: empty output" {
		t.Fatalf("empty ps: %v %q", b, reason)
	}

	for _, e := range []error{context.DeadlineExceeded, context.Canceled} {
		f = &execx.FakeRunner{Out: map[string][]byte{lsofKey: []byte("")}, Err: map[string]error{lsofKey: fmt.Errorf("x: %w", e)}}
		b, reason = Checker{Runner: f}.Check(ctx, port)
		if !b || !strings.HasPrefix(reason, "could not check port 37777:") {
			t.Fatalf("%v: %v %q", e, b, reason)
		}
	}
}
