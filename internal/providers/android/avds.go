// Package android holds the Android emulator provider.
package android

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

type avds struct{}

// NewAVDs returns the provider for Android Virtual Devices.
func NewAVDs() audit.Provider { return avds{} }

func (avds) Info() audit.ProviderInfo {
	return audit.ProviderInfo{
		ID: "android-avds", Name: "Android emulators", Category: "android",
		Tools: []string{"ps"},
		Notes: "Reads AVD .ini files; nothing is deleted.",
	}
}

// scopeRoot is $ANDROID_AVD_HOME when absolute, else ~/.android/avd.
func scopeRoot(env audit.Env) string {
	if env.Getenv != nil {
		if v := env.Getenv("ANDROID_AVD_HOME"); filepath.IsAbs(v) {
			return filepath.Clean(v)
		}
	}
	return filepath.Join(env.Home, ".android/avd")
}

// within reports whether dir is a strict descendant of root, lexically.
func within(root, dir string) bool {
	if !filepath.IsAbs(root) || !filepath.IsAbs(dir) {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(dir))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func readIni(p string) (map[string]string, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	m := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		m[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return m, sc.Err()
}

// runningAVDs returns the names passed as `-avd <name>` in the process list.
func runningAVDs(ctx context.Context, env audit.Env) map[string]bool {
	out, err := env.Runner.Run(ctx, "ps", "-A", "-o", "args=")
	if err != nil {
		return nil
	}
	busy := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		for i := 0; i+1 < len(f); i++ {
			if f[i] == "-avd" {
				busy[f[i+1]] = true
			}
		}
	}
	return busy
}

func (avds) Collect(ctx context.Context, env audit.Env) ([]audit.Candidate, error) {
	root := scopeRoot(env)
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, audit.ErrNotFound
		}
		return nil, fmt.Errorf("read %s: %w", root, err)
	}
	busy := runningAVDs(ctx, env)
	var out []audit.Candidate
	for _, e := range entries {
		fn := e.Name()
		if e.IsDir() || !strings.HasSuffix(fn, ".ini") {
			continue
		}
		name := strings.TrimSuffix(fn, ".ini")
		ini, err := readIni(filepath.Join(root, fn))
		if err != nil {
			continue
		}
		dir := ini["path"]
		if dir == "" && ini["path.rel"] != "" {
			dir = filepath.Join(filepath.Dir(root), ini["path.rel"])
		}
		if dir == "" || !within(root, dir) {
			continue
		}
		dir = filepath.Clean(dir)
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			continue
		}
		label := "Android emulator " + name
		if t := ini["target"]; t != "" {
			label += " (" + t + ")"
		}
		c := audit.Candidate{
			Suffix: name, Name: label, Risk: rules.Review,
			Paths: []string{dir},
			Clean: []string{"avdmanager", "delete", "avd", "-n", name},
			Notes: "Snapshots and installed apps are lost; recreate it in Device Manager",
		}
		if busy[name] {
			c.Busy, c.BusyReason = true, "emulator is running"
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Suffix < out[j].Suffix })
	return out, nil
}
