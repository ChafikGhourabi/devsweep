package busy

import (
	"context"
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

	f.Missing = map[string]bool{"lsof": true, "ps": true}
	if b, _ := c.Check(ctx, rules.BusySpec{Processes: []string{"worker-service"}, Ports: []int{37777}}); b {
		t.Fatal("missing tools must not be busy")
	}
}
