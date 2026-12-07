package xcode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

const (
	devicesKey  = "xcrun simctl list -j devices"
	runtimesKey = "xcrun simctl runtime list -j"
)

func fixture(t *testing.T, name, home string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return []byte(strings.ReplaceAll(string(b), "@HOME@", home))
}

// env uses GOOS linux so the macOS-only Command Line Tools check is not in play;
// TestXcodeProvidersSkipWithoutCommandLineTools covers it.
func env(t *testing.T, r *execx.FakeRunner) audit.Env {
	return audit.Env{Home: t.TempDir(), GOOS: "linux", Runner: r}
}

func TestSimulatorsUnavailableGrouped(t *testing.T) {
	e := env(t, nil)
	e.Runner = &execx.FakeRunner{Out: map[string][]byte{devicesKey: fixture(t, "devices.json", e.Home)}}
	cands, err := NewSimulators().Collect(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	g := cands[0]
	if g.Suffix != "unavailable" || g.Risk != rules.Safe || len(g.Paths) != 2 || g.Name != "Simulators on removed runtimes (2)" {
		t.Fatalf("got %+v", g)
	}
	if strings.Join(g.Clean, " ") != "xcrun simctl delete unavailable" {
		t.Fatalf("clean %v", g.Clean)
	}
	if len(cands) != 3 {
		t.Fatalf("want group + 2 devices, got %d", len(cands))
	}
}

func TestSimulatorsAvailablePerDevice(t *testing.T) {
	e := env(t, nil)
	e.Runner = &execx.FakeRunner{Out: map[string][]byte{devicesKey: fixture(t, "devices.json", e.Home)}}
	cands, _ := NewSimulators().Collect(context.Background(), e)
	a, b := cands[1], cands[2]
	if a.Suffix != "AAAA-1111" || a.Name != "Simulator: Test Phone A (iOS 26.5)" || a.Risk != rules.Review || a.Busy {
		t.Fatalf("got %+v", a)
	}
	if !b.Busy || b.BusyReason != "simulator is booted" {
		t.Fatalf("got %+v", b)
	}
	if strings.Join(a.Clean, " ") != "xcrun simctl delete AAAA-1111" {
		t.Fatalf("clean %v", a.Clean)
	}
}

func TestSimulatorsOutOfScopeDropped(t *testing.T) {
	e := env(t, nil)
	body := strings.ReplaceAll(string(fixture(t, "devices.json", e.Home)), e.Home, "/tmp/x")
	e.Runner = &execx.FakeRunner{Out: map[string][]byte{devicesKey: []byte(body)}}
	cands, err := NewSimulators().Collect(context.Background(), e)
	if err != nil || len(cands) != 0 {
		t.Fatalf("got %v %v", cands, err)
	}
}

func TestSimulatorsNoXcode(t *testing.T) {
	e := env(t, &execx.FakeRunner{Missing: map[string]bool{"xcrun": true}})
	if _, err := NewSimulators().Collect(context.Background(), e); !errors.Is(err, audit.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	e = env(t, &execx.FakeRunner{Err: map[string]error{devicesKey: errors.New("exit 1")}})
	if _, err := NewSimulators().Collect(context.Background(), e); !errors.Is(err, audit.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestSimulatorsBadJSON(t *testing.T) {
	e := env(t, &execx.FakeRunner{Out: map[string][]byte{devicesKey: []byte("{nope")}})
	_, err := NewSimulators().Collect(context.Background(), e)
	if err == nil || errors.Is(err, audit.ErrNotFound) || errors.Is(err, audit.ErrNotRunning) {
		t.Fatalf("got %v", err)
	}
}

func TestRuntimeLabel(t *testing.T) {
	for in, want := range map[string]string{
		"com.apple.CoreSimulator.SimRuntime.iOS-26-5":     "iOS 26.5",
		"com.apple.CoreSimulator.SimRuntime.watchOS-26-0": "watchOS 26.0",
		"weird": "weird",
	} {
		if got := runtimeLabel(in); got != want {
			t.Errorf("%s: got %q want %q", in, got, want)
		}
	}
}

func TestRuntimesReported(t *testing.T) {
	e := env(t, nil)
	e.Runner = &execx.FakeRunner{
		Out: map[string][]byte{runtimesKey: fixture(t, "runtimes.json", e.Home), devicesKey: fixture(t, "devices.json", e.Home)},
	}
	// Make the devices list report nothing booted.
	e.Runner.(*execx.FakeRunner).Out[devicesKey] = []byte(`{"devices":{}}`)
	cands, err := NewRuntimes().Collect(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 {
		t.Fatalf("got %+v", cands)
	}
	c := cands[0]
	if c.Suffix != "11111111-AAAA" || c.Name != "Simulator runtime iOS 26.5" || c.Bytes != 8000000000 || c.Risk != rules.Review || c.Busy {
		t.Fatalf("got %+v", c)
	}
	if strings.Join(c.Clean, " ") != "xcrun simctl runtime delete 11111111-AAAA" {
		t.Fatalf("clean %v", c.Clean)
	}
}

func TestRuntimesBusyWhenDeviceBooted(t *testing.T) {
	e := env(t, nil)
	e.Runner = &execx.FakeRunner{
		Out: map[string][]byte{runtimesKey: fixture(t, "runtimes.json", e.Home), devicesKey: fixture(t, "devices.json", e.Home)},
	}
	cands, _ := NewRuntimes().Collect(context.Background(), e)
	if len(cands) != 1 || !cands[0].Busy {
		t.Fatalf("got %+v", cands)
	}
}

func TestRuntimesNotFound(t *testing.T) {
	e := env(t, &execx.FakeRunner{Err: map[string]error{runtimesKey: errors.New("exit 1")}})
	if _, err := NewRuntimes().Collect(context.Background(), e); !errors.Is(err, audit.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestXcodeProvidersSkipWithoutCommandLineTools(t *testing.T) {
	for name, p := range map[string]audit.Provider{"simulators": NewSimulators(), "runtimes": NewRuntimes()} {
		r := &execx.FakeRunner{Err: map[string]error{"xcode-select -p": errors.New("exit 2")}}
		e := audit.Env{Home: t.TempDir(), GOOS: "darwin", Runner: r}
		if _, err := p.Collect(context.Background(), e); !errors.Is(err, audit.ErrNotFound) {
			t.Errorf("%s: got %v", name, err)
		}
		for _, c := range r.Calls {
			if strings.HasPrefix(c, "xcrun") {
				t.Errorf("%s: called %s", name, c)
			}
		}
		if len(r.Calls) != 1 {
			t.Errorf("%s: calls %v", name, r.Calls)
		}
	}
}
