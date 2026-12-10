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

func writeCfg(t *testing.T, content string) paths.Dirs {
	t.Helper()
	d := dirs(t)
	if err := os.MkdirAll(d.Config, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.Config, "config.yaml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestLoadRejectsUnknownKey(t *testing.T) {
	for name, content := range map[string]string{
		"plain":           "ignored: [x]\n",
		"mergeseqanchor":  "<<: [&b {ignored: [x]}]\n",
		"mergeanchorused": "<<: &b {ignored: [x]}\nstale_days: 5\n",
		"mergeonly":       "<<: {ignored: [x]}\n",
	} {
		_, err := Load(writeCfg(t, content))
		if err == nil || !strings.Contains(err.Error(), "field ignored not found") {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}

func TestLoadRejectsSecondDocument(t *testing.T) {
	_, err := Load(writeCfg(t, "stale_days: 5\n---\nignored: [x]\n"))
	if err == nil || !strings.HasSuffix(err.Error(), "only one YAML document is allowed") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadRejectsNegative(t *testing.T) {
	for _, key := range []string{"stale_days: -1", "trash_retention_days: -5"} {
		_, err := Load(writeCfg(t, key+"\n"))
		want := strings.Split(key, ":")[0] + " must not be negative"
		if err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Fatalf("%s: err = %v", key, err)
		}
	}
}

func TestLoadEmptyFile(t *testing.T) {
	for _, content := range []string{"", "# comment\n"} {
		c, err := Load(writeCfg(t, content))
		if err != nil {
			t.Fatalf("%q: %v", content, err)
		}
		if c.TrashRetentionDays != 30 || c.StaleDays != 90 {
			t.Fatalf("%q: %+v", content, c)
		}
	}
}

func TestLoadAliasToKnownKey(t *testing.T) {
	c, err := Load(writeCfg(t, "ignore: &a [x]\nproject_roots: *a\n"))
	if err != nil || len(c.ProjectRoots) != 1 {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestLoadAllowsTrailingSeparator(t *testing.T) {
	for _, content := range []string{"stale_days: 5\n---\n", "stale_days: 5\n---\n# c\n"} {
		c, err := Load(writeCfg(t, content))
		if err != nil || c.StaleDays != 5 {
			t.Fatalf("%q: %+v %v", content, c, err)
		}
	}
}

func TestLoadRejectsSecondDocumentAfterEmpty(t *testing.T) {
	_, err := Load(writeCfg(t, "stale_days: 5\n---\n---\nignored: [x]\n"))
	if err == nil || !strings.HasSuffix(err.Error(), "only one YAML document is allowed") {
		t.Fatalf("err = %v", err)
	}
}
