package providers

import (
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/config"
	"github.com/ChafikGhourabi/devsweep/internal/paths"
)

func TestBuiltinEmptyForNow(t *testing.T) {
	got := Builtin(config.Config{}, paths.Dirs{})
	if got == nil || len(got) != 0 {
		t.Fatalf("want non-nil empty slice, got %#v", got)
	}
}
