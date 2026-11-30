package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/scan"
)

func TestScanCmdJSON(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a", "f"), make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	cmd := NewRootCmd(&buf)
	cmd.SetArgs([]string{"scan", root, "--json", "--depth", "1"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var rep scan.Report
	if err := json.Unmarshal(buf.Bytes(), &rep); err != nil {
		t.Fatalf("%v\n%s", err, buf.String())
	}
	if len(rep.Top) != 1 || rep.Top[0].Path != filepath.Join(root, "a") {
		t.Errorf("%+v", rep.Top)
	}
}

func TestScanJSONSnakeCase(t *testing.T) {
	root := t.TempDir()
	var buf bytes.Buffer
	cmd := NewRootCmd(&buf)
	cmd.SetArgs([]string{"scan", root, "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var m struct {
		Volume map[string]any `json:"volume"`
	}
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"path", "total", "free", "used", "container_free", "local_snapshots", "has_mac_info"} {
		if _, ok := m.Volume[k]; !ok {
			t.Errorf("missing key %q in %v", k, m.Volume)
		}
	}
	for k := range m.Volume {
		if k != strings.ToLower(k) {
			t.Errorf("non snake_case key %q", k)
		}
	}
	if _, ok := m.Volume["purgeable"]; ok {
		t.Error("purgeable must be gone")
	}
}
