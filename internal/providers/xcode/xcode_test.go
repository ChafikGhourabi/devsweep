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
	if strings.Join(g.Clean, " ") != "xcrun simctl delete CCCC-3333 DDDD-4444" {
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

func TestSimulatorsScopeNegative(t *testing.T) {
	e := env(t, nil)
	paths := []string{
		"Library/Developer/CoreSimulator/Devices/GGGG/data",
		"@HOME@/Library/Developer/CoreSimulator/Devices/../../outside/EEEE/data",
		"@HOME@/Library/Developer/CoreSimulator/Devices/data",
		"@HOME@/Library/Developer/CoreSimulator/Devices/FFFF/sub/data",
	}
	var devs []string
	for i, p := range paths {
		avail := "true"
		if i%2 == 1 {
			avail = "false"
		}
		devs = append(devs, `{"udid":"U`+string(rune('A'+i))+`","name":"N","state":"Shutdown","isAvailable":`+avail+`,"dataPath":"`+p+`"}`)
	}
	body := strings.ReplaceAll(`{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-26-5":[`+strings.Join(devs, ",")+`]}}`, "@HOME@", e.Home)
	e.Runner = &execx.FakeRunner{Out: map[string][]byte{devicesKey: []byte(body)}}
	var warns []string
	e = audit.WithWarn(e, func(r string) { warns = append(warns, r) })
	cands, err := NewSimulators().Collect(context.Background(), e)
	if err != nil || len(cands) != 0 {
		t.Fatalf("got %+v %v", cands, err)
	}
	if len(warns) != 4 {
		t.Fatalf("warns %v", warns)
	}
	for _, w := range warns {
		if !strings.HasPrefix(w, "dropped ") || !strings.HasSuffix(w, " (outside "+filepath.Join(e.Home, "Library/Developer/CoreSimulator/Devices")+")") {
			t.Errorf("warn %q", w)
		}
	}
}

func TestSimulatorsBusyStates(t *testing.T) {
	e := env(t, nil)
	body := `{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-26-5":[
{"udid":"S1","name":"A","state":"Booting","isAvailable":true,"dataPath":"@HOME@/Library/Developer/CoreSimulator/Devices/S1/data"},
{"udid":"S2","name":"B","state":"Shutting Down","isAvailable":true,"dataPath":"@HOME@/Library/Developer/CoreSimulator/Devices/S2/data"}]}}`
	body = strings.ReplaceAll(body, "@HOME@", e.Home)
	e.Runner = &execx.FakeRunner{Out: map[string][]byte{devicesKey: []byte(body)}}
	cands, err := NewSimulators().Collect(context.Background(), e)
	if err != nil || len(cands) != 2 {
		t.Fatalf("got %+v %v", cands, err)
	}
	if !cands[0].Busy || cands[0].BusyReason != "simulator is booting" || !cands[1].Busy || cands[1].BusyReason != "simulator is shutting down" {
		t.Fatalf("got %+v", cands)
	}
}

func TestRuntimesBusyWhenDevicesFail(t *testing.T) {
	e := env(t, nil)
	e.Runner = &execx.FakeRunner{
		Out: map[string][]byte{runtimesKey: fixture(t, "runtimes.json", e.Home)},
		Err: map[string]error{devicesKey: errors.New("exit 1")},
	}
	cands, err := NewRuntimes().Collect(context.Background(), e)
	if err != nil || len(cands) != 1 {
		t.Fatalf("got %+v %v", cands, err)
	}
	if !cands[0].Busy || cands[0].BusyReason != "could not check running simulators" {
		t.Fatalf("got %+v", cands[0])
	}
}

func TestSimulatorsRelativeHomeDropped(t *testing.T) {
	e := audit.Env{Home: "rel", GOOS: "linux"}
	body := `{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-26-5":[
{"udid":"R1","name":"A","state":"Shutdown","isAvailable":true,"dataPath":"rel/Library/Developer/CoreSimulator/Devices/R1/data"}]}}`
	e.Runner = &execx.FakeRunner{Out: map[string][]byte{devicesKey: []byte(body)}}
	var warns []string
	e = audit.WithWarn(e, func(r string) { warns = append(warns, r) })
	cands, err := NewSimulators().Collect(context.Background(), e)
	if err != nil || len(cands) != 0 || len(warns) != 1 {
		t.Fatalf("got %+v %v %v", cands, err, warns)
	}
}

func TestSimulatorsUnavailableGroupBusy(t *testing.T) {
	e := env(t, nil)
	body := `{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-17-0":[
{"udid":"U1","name":"A","state":"Shutdown","isAvailable":false,"dataPath":"@HOME@/Library/Developer/CoreSimulator/Devices/U1/data"},
{"udid":"U2","name":"B","state":"Booted","isAvailable":false,"dataPath":"@HOME@/Library/Developer/CoreSimulator/Devices/U2/data"}]}}`
	body = strings.ReplaceAll(body, "@HOME@", e.Home)
	e.Runner = &execx.FakeRunner{Out: map[string][]byte{devicesKey: []byte(body)}}
	cands, err := NewSimulators().Collect(context.Background(), e)
	if err != nil || len(cands) != 1 {
		t.Fatalf("got %+v %v", cands, err)
	}
	if !cands[0].Busy || cands[0].BusyReason != "a simulator in this group is running" {
		t.Fatalf("got %+v", cands[0])
	}
}

func TestSimulatorsEmptyStateBusyUnknown(t *testing.T) {
	e := env(t, nil)
	body := `{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-26-5":[
{"udid":"E1","name":"A","isAvailable":true,"dataPath":"@HOME@/Library/Developer/CoreSimulator/Devices/E1/data"}]}}`
	body = strings.ReplaceAll(body, "@HOME@", e.Home)
	e.Runner = &execx.FakeRunner{Out: map[string][]byte{devicesKey: []byte(body)}}
	cands, _ := NewSimulators().Collect(context.Background(), e)
	if len(cands) != 1 || !cands[0].Busy || cands[0].BusyReason != "simulator is unknown" {
		t.Fatalf("got %+v", cands)
	}
}

func TestRuntimesBusyWhenDeviceBooting(t *testing.T) {
	e := env(t, nil)
	body := `{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-26-5":[{"udid":"B1","name":"A","state":"Booting","isAvailable":true}]}}`
	e.Runner = &execx.FakeRunner{Out: map[string][]byte{runtimesKey: fixture(t, "runtimes.json", e.Home), devicesKey: []byte(body)}}
	cands, _ := NewRuntimes().Collect(context.Background(), e)
	if len(cands) != 1 || !cands[0].Busy || cands[0].BusyReason != "a simulator on this runtime is running" {
		t.Fatalf("got %+v", cands)
	}
}

func TestSimulatorScope(t *testing.T) {
	e := env(t, nil)
	e.Runner = &execx.FakeRunner{Out: map[string][]byte{devicesKey: fixture(t, "devices.json", e.Home)}}
	cands, err := NewSimulators().Collect(context.Background(), e)
	if err != nil || len(cands) == 0 {
		t.Fatalf("%v %v", cands, err)
	}
	want := filepath.Join(e.Home, "Library/Developer/CoreSimulator/Devices")
	for _, c := range cands {
		if c.Scope != want {
			t.Errorf("%s scope %q", c.Suffix, c.Scope)
		}
	}
}

func TestSimulatorRecheckBusy(t *testing.T) {
	e := env(t, nil)
	fr := &execx.FakeRunner{Out: map[string][]byte{devicesKey: fixture(t, "devices.json", e.Home)}}
	e.Runner = fr
	p := NewSimulators()
	cands, _ := p.Collect(context.Background(), e)
	var it audit.Item
	for _, c := range cands {
		if c.Suffix == "AAAA-1111" {
			it = audit.Item{ID: "xcode-simulators/AAAA-1111"}
		}
	}
	rc := p.(audit.Rechecker)
	got, err := rc.Recheck(context.Background(), e, it)
	if err != nil || got.Busy {
		t.Fatalf("%+v %v", got, err)
	}
	fr.Out[devicesKey] = []byte(strings.ReplaceAll(string(fr.Out[devicesKey]), `"state":"Shutdown"`, `"state":"Booted"`))
	got, err = rc.Recheck(context.Background(), e, it)
	if err != nil || !got.Busy {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestRuntimeRecheckGone(t *testing.T) {
	e := env(t, nil)
	e.Runner = &execx.FakeRunner{Out: map[string][]byte{runtimesKey: fixture(t, "runtimes.json", e.Home), devicesKey: []byte(`{"devices":{}}`)}}
	rc := NewRuntimes().(audit.Rechecker)
	if _, err := rc.Recheck(context.Background(), e, audit.Item{ID: "xcode-runtimes/11111111-AAAA"}); err != nil {
		t.Fatal(err)
	}
	if _, err := rc.Recheck(context.Background(), e, audit.Item{ID: "xcode-runtimes/nope"}); !errors.Is(err, audit.ErrGone) {
		t.Fatalf("got %v", err)
	}
}
