//go:build !darwin

package volume

// mountPoint is only needed for the macOS tools; elsewhere it returns path.
func mountPoint(path string) string { return path }
