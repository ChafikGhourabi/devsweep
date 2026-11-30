package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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
