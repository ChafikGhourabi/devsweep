package busy

import (
	"context"
	"os/exec"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

func TestBuiltinBusyPatterns(t *testing.T) {
	cases := []struct {
		rule  string
		line  string
		match bool
	}{
		{"claude-mem", "/Users/u/.bun/bin/bun --no-install /Users/u/.claude/plugins/cache/x/claude-mem/1.0.0/scripts/worker-service.cjs --daemon", true},
		{"claude-mem", "/usr/bin/vim /Users/u/notes/service-worker.md", false},
		{"claude-desktop-vm", "/Applications/Claude.app/Contents/MacOS/Claude", true},
		{"claude-desktop-vm", "/Users/u/Library/Application Support/Other/claude.app/Contents/MacOS/claude --verbose", false},
		{"vscode-cache", "/Applications/Visual Studio Code.app/Contents/Frameworks/Code Helper (Renderer).app/Contents/MacOS/Code Helper (Renderer) --type=renderer", true},
		{"vscode-cache", "/usr/share/code/code --type=zygote", true},
		{"vscode-cache", "/opt/visual-studio-code/code --type=renderer", true},
		{"vscode-cache", "/home/u/VSCode-linux-x64/code --type=zygote", true},
		{"vscode-cache", "/usr/share/code/code --no-sandbox", true},
		{"vscode-cache", "node /Users/u/code/app/server.js", false},
		{"cursor-cache", "/Applications/Cursor.app/Contents/Frameworks/Cursor Helper (Renderer).app/Contents/MacOS/Cursor Helper (Renderer) --type=renderer", true},
		{"cursor-cache", "/usr/bin/less /Users/u/cursor-notes.txt", false},
		{"uv-cache", "/opt/homebrew/bin/uv tool uvx --from some-mcp some-mcp", true},
		{"uv-cache", "/usr/bin/python3 -m venv .venv", false},
	}
	rs, err := rules.LoadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]rules.Rule{}
	for _, r := range rs {
		byID[r.ID] = r
	}
	for _, tc := range cases {
		r, ok := byID[tc.rule]
		if !ok {
			t.Fatalf("no builtin rule %q", tc.rule)
		}
		f := &execx.FakeRunner{
			Out: map[string][]byte{
				"ps -A -o args=":                       []byte(tc.line + "\n"),
				"lsof -nP -iTCP:37777 -sTCP:LISTEN -t": []byte(""),
			},
			Err: map[string]error{"lsof -nP -iTCP:37777 -sTCP:LISTEN -t": &exec.ExitError{}},
		}
		busy, reason := Checker{Runner: f}.Check(context.Background(), r.Busy)
		if busy != tc.match {
			t.Errorf("%s on %q: busy=%v (%s), want %v", tc.rule, tc.line, busy, reason, tc.match)
		}
	}
}
