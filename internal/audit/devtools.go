package audit

import "context"

// DevToolsAvailable reports whether it is safe to run developer tools such as
// xcrun and git. On macOS /usr/bin/xcrun and /usr/bin/git are shims that pop
// the Command Line Tools install dialog when the tools are missing, so
// `xcode-select -p` is checked first. Always true elsewhere.
func DevToolsAvailable(ctx context.Context, env Env) bool {
	if env.GOOS != "darwin" {
		return true
	}
	if _, err := env.Runner.LookPath("xcode-select"); err != nil {
		return false
	}
	_, err := env.Runner.Run(ctx, "xcode-select", "-p")
	return err == nil
}
