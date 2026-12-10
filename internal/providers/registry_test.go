package providers

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/config"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
	"github.com/ChafikGhourabi/devsweep/internal/providers/android"
	"github.com/ChafikGhourabi/devsweep/internal/providers/docker"
	"github.com/ChafikGhourabi/devsweep/internal/providers/xcode"
)

func TestBuiltinRegistersProviders(t *testing.T) {
	got, _ := Builtin(config.Config{}, paths.Dirs{})
	var ids []string
	for _, p := range got {
		ids = append(ids, p.Info().ID)
	}
	if strings.Join(ids, ",") != "xcode-simulators,xcode-runtimes,android-avds,docker,stale-projects" {
		t.Fatalf("got %v", ids)
	}
}

func TestBuiltinSkipsUnsetRoot(t *testing.T) {
	_, warns := Builtin(config.Config{ProjectRoots: []string{"$NOPE/code"}}, paths.Dirs{Home: "/h"})
	want := `project_roots entry "$NOPE/code" skipped: unset variable $NOPE`
	if len(warns) != 1 || warns[0] != want {
		t.Fatalf("got %v", warns)
	}
}

// commandReasons says, for every provider candidate command, why it acts only
// on the measured set. Keys are command prefixes (the target IDs follow).
var commandReasons = map[string]string{
	"xcrun simctl delete":         "names each simulator UDID that was measured; never 'all' or 'unavailable' wildcards",
	"xcrun simctl runtime delete": "names the one runtime identifier that was measured",
	"avdmanager delete avd -n":    "names the one AVD that was measured",
	"docker builder prune -f":     "the build cache is the measured item and has no per-object IDs",
	"docker image rm":             "removes only the listed repo:tag refs or image IDs, never forced, never prune",
	"docker rm":                   "removes only the listed stopped container IDs, never forced",
	"(volume export)":             "volumes have no command: the store exports one named volume to the trash and then removes it",
}

func reasonFor(clean []string) (string, bool) {
	if len(clean) == 0 {
		return commandReasons["(volume export)"], true
	}
	for prefix, why := range commandReasons {
		words := strings.Fields(prefix)
		if len(clean) >= len(words) && slices.Equal(clean[:len(words)], words) {
			return why, true
		}
	}
	return "", false
}

func TestProviderCommandsScoped(t *testing.T) {
	read := func(p string) []byte {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	home := t.TempDir()
	xr := &execx.FakeRunner{Out: map[string][]byte{
		"xcrun simctl list -j devices":                               []byte(strings.ReplaceAll(string(read("xcode/testdata/devices.json")), "@HOME@", home)),
		"xcrun simctl runtime list -j":                               []byte(strings.ReplaceAll(string(read("xcode/testdata/runtimes.json")), "@HOME@", home)),
		"ps -A -o args=":                                             nil,
		"docker context inspect --format {{.Endpoints.docker.Host}}": []byte("unix:///var/run/docker.sock"),
		"docker info --format {{.ServerVersion}}":                    []byte("29.0.0"),
		"docker system df --format {{json .}}":                       read("docker/testdata/df.jsonl"),
		"docker system df -v --format {{json .}}":                    read("docker/testdata/df_v.json"),
	}}
	avdRoot := filepath.Join(home, ".android/avd")
	avdDir := filepath.Join(avdRoot, "Pixel_9.avd")
	if err := os.MkdirAll(avdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(avdRoot, "Pixel_9.ini"), []byte("path="+avdDir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := audit.Env{Home: home, GOOS: "linux", Runner: xr, Getenv: func(string) string { return "" }}
	seen := 0
	for _, p := range []audit.Provider{xcode.NewSimulators(), xcode.NewRuntimes(), android.NewAVDs(), docker.New()} {
		cands, err := p.Collect(context.Background(), env)
		if err != nil {
			t.Fatalf("%s: %v", p.Info().ID, err)
		}
		for _, c := range cands {
			seen++
			if _, ok := reasonFor(c.Clean); !ok {
				t.Errorf("%s/%s: command %q has no scoping reason in commandReasons", p.Info().ID, c.Suffix, strings.Join(c.Clean, " "))
			}
		}
	}
	if seen < 8 {
		t.Fatalf("only %d candidates exercised", seen)
	}
}
