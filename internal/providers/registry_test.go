package providers

import (
	"strings"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/config"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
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
