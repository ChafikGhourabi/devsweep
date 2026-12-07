package providers

import (
	"strings"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/config"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
)

func TestBuiltinRegistersProviders(t *testing.T) {
	got := Builtin(config.Config{}, paths.Dirs{})
	var ids []string
	for _, p := range got {
		ids = append(ids, p.Info().ID)
	}
	if strings.Join(ids, ",") != "xcode-simulators,xcode-runtimes,android-avds,docker,stale-projects" {
		t.Fatalf("got %v", ids)
	}
}
