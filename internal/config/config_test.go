package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/paths"
)

func dirs(t *testing.T) paths.Dirs {
	r := t.TempDir()
	return paths.Dirs{Home: r, Config: filepath.Join(r, "cfg", "devsweep"), State: filepath.Join(r, "state", "devsweep")}
}

func TestLoadCreatesDefault(t *testing.T) {
	d := dirs(t)
	c, err := Load(d)
	if err != nil {
		t.Fatal(err)
	}
	if c.TrashRetentionDays != 30 || c.StaleDays != 90 {
		t.Fatalf("%+v", c)
	}
	b, err := os.ReadFile(filepath.Join(d.Config, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "# devsweep configuration") {
		t.Fatal("missing header")
	}
	if _, err := os.Stat(d.State); err == nil {
		t.Fatal("state dir must not be created")
	}
	if c.EffectiveRulesDir(d) != filepath.Join(d.Config, "rules") {
		t.Fatal(c.EffectiveRulesDir(d))
	}
}

func TestLoadReadsExisting(t *testing.T) {
	d := dirs(t)
	if err := os.MkdirAll(d.Config, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.Config, "config.yaml"), []byte("stale_days: 10\nrules_dir: /r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(d)
	if err != nil {
		t.Fatal(err)
	}
	if c.StaleDays != 10 || c.TrashRetentionDays != 30 || c.EffectiveRulesDir(d) != "/r" {
		t.Fatalf("%+v", c)
	}
}
