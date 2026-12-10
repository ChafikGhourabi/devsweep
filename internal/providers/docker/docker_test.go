package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

const (
	ctxKey  = "docker context inspect --format {{.Endpoints.docker.Host}}"
	infoKey = "docker info --format {{.ServerVersion}}"
	dfKey   = "docker system df --format {{json .}}"
	dfvKey  = "docker system df -v --format {{json .}}"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newEnv(t *testing.T) (audit.Env, *execx.FakeRunner) {
	t.Helper()
	r := &execx.FakeRunner{Out: map[string][]byte{
		ctxKey:  []byte("unix:///var/run/docker.sock\n"),
		infoKey: []byte("29.0.0\n"),
		dfKey:   fixture(t, "df.jsonl"),
		dfvKey:  fixture(t, "df_v.json"),
	}}
	return audit.Env{Home: t.TempDir(), GOOS: "linux", Runner: r, Getenv: func(string) string { return "" }}, r
}

func TestParseSize(t *testing.T) {
	good := map[string]int64{
		"0B": 0, "10.32kB": 10320, "1.297GB": 1297000000, "19.05GB (62%)": 19050000000,
		"3.49kB": 3490, " 5MB ": 5000000, "1KB": 1000, "2TB": 2000000000000,
		"0B (virtual 110MB)": 0,
	}
	for in, want := range good {
		got, err := ParseSize(in)
		if err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"12 parsecs", "", "GB", "-5MB", "5mb", "1.2.3GB", "5"} {
		if _, err := ParseSize(in); err == nil {
			t.Errorf("ParseSize(%q) expected error", in)
		}
	}
}

func TestDockerCandidates(t *testing.T) {
	env, _ := newEnv(t)
	cands, err := New().Collect(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	type want struct {
		suffix, name string
		risk         rules.Risk
		bytes        int64
		clean        string
	}
	exp := []want{
		{"build-cache", "Docker build cache", rules.Safe, 2500000000, "docker builder prune -f"},
		{"dangling-images", "Docker untagged images (2)", rules.Safe, 150000000, "docker image prune -f"},
		{"unused-images", "Docker unused images (2)", rules.Review, 1500000000, "docker image prune -a -f"},
		{"stopped-containers", "Docker stopped containers (2)", rules.Review, 3500, "docker container prune -f"},
		{"volume/a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90",
			"Docker volume a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90", rules.Backup, 20000000, ""},
		{"volume/demo_db_data", "Docker volume demo_db_data", rules.Backup, 100000000, ""},
	}
	if len(cands) != len(exp) {
		t.Fatalf("got %+v", cands)
	}
	for i, w := range exp {
		c := cands[i]
		if c.Suffix != w.suffix || c.Name != w.name || c.Risk != w.risk || c.Bytes != w.bytes ||
			len(c.Paths) != 0 || strings.Join(c.Clean, " ") != w.clean || c.Clean == nil {
			t.Errorf("%d: got %+v want %+v", i, c, w)
		}
	}
	if cands[2].Notes != "Pulled again or rebuilt when next needed" ||
		cands[4].Notes != "Not used by any container; exported to the trash before removal" {
		t.Errorf("notes: %+v", cands)
	}
	info := New().Info()
	if info.ID != "docker" || info.Category != "docker" || len(info.Platforms) != 0 || strings.Join(info.Tools, ",") != "docker" {
		t.Fatalf("info %+v", info)
	}
}

func TestDockerNotRunning(t *testing.T) {
	env, r := newEnv(t)
	r.Err = map[string]error{infoKey: errors.New("cannot connect")}
	if _, err := New().Collect(context.Background(), env); !errors.Is(err, audit.ErrNotRunning) {
		t.Fatalf("got %v", err)
	}
}

func TestDockerMissing(t *testing.T) {
	env, r := newEnv(t)
	r.Missing = map[string]bool{"docker": true}
	if _, err := New().Collect(context.Background(), env); !errors.Is(err, audit.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestDockerZeroOmitted(t *testing.T) {
	env, r := newEnv(t)
	r.Out[dfKey] = []byte(`{"Type":"Build Cache","TotalCount":"0","Active":"0","Size":"0B","Reclaimable":"0B"}` + "\n")
	r.Out[dfvKey] = []byte(`{"Images":[],"Containers":[],"Volumes":[{"Name":"v","Links":"0","Size":"0B"},{"Name":"w","Links":"0","Size":"oops"}],"BuildCache":[]}`)
	cands, err := New().Collect(context.Background(), env)
	if err != nil || len(cands) != 0 {
		t.Fatalf("got %+v %v", cands, err)
	}
}

func TestDockerBadJSON(t *testing.T) {
	for _, key := range []string{dfKey, dfvKey} {
		env, r := newEnv(t)
		r.Out[key] = []byte("not json")
		_, err := New().Collect(context.Background(), env)
		if err == nil || errors.Is(err, audit.ErrNotRunning) || errors.Is(err, audit.ErrNotFound) {
			t.Fatalf("%s: got %v", key, err)
		}
	}
	env, r := newEnv(t)
	r.Err = map[string]error{dfvKey: errors.New("boom")}
	if _, err := New().Collect(context.Background(), env); err == nil || errors.Is(err, audit.ErrNotRunning) {
		t.Fatalf("got %v", err)
	}
}

func TestDockerRemoteHostEnvSkipped(t *testing.T) {
	env, r := newEnv(t)
	env.Getenv = func(k string) string {
		if k == "DOCKER_HOST" {
			return "tcp://203.0.113.5:2376"
		}
		return ""
	}
	_, err := New().Collect(context.Background(), env)
	if err == nil || err.Error() != "remote docker host" || errors.Is(err, audit.ErrNotRunning) || errors.Is(err, audit.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	for _, c := range r.Calls {
		if strings.HasPrefix(c, "docker info") || strings.HasPrefix(c, "docker system") {
			t.Errorf("remote host was queried: %s", c)
		}
	}
}

func TestDockerLocalHostEnvProceeds(t *testing.T) {
	env, r := newEnv(t)
	r.Out[ctxKey] = []byte("tcp://203.0.113.5:2376")
	env.Getenv = func(k string) string {
		if k == "DOCKER_HOST" {
			return "unix:///run/user/1000/docker.sock"
		}
		return ""
	}
	if _, err := New().Collect(context.Background(), env); err != nil {
		t.Fatal(err)
	}
}

func TestDockerRemoteContextSkipped(t *testing.T) {
	for name, setup := range map[string]func(r *execx.FakeRunner){
		"tcp":     func(r *execx.FakeRunner) { r.Out[ctxKey] = []byte("tcp://203.0.113.5:2376\n") },
		"ssh":     func(r *execx.FakeRunner) { r.Out[ctxKey] = []byte("ssh://user@host\n") },
		"unknown": func(r *execx.FakeRunner) { r.Err = map[string]error{ctxKey: errors.New("no context")} },
		"empty":   func(r *execx.FakeRunner) { r.Out[ctxKey] = []byte("\n") },
	} {
		env, r := newEnv(t)
		setup(r)
		_, err := New().Collect(context.Background(), env)
		if err == nil || err.Error() != "remote docker host" {
			t.Errorf("%s: got %v", name, err)
		}
		for _, c := range r.Calls {
			if strings.HasPrefix(c, "docker info") || strings.HasPrefix(c, "docker system") {
				t.Errorf("%s: queried %s", name, c)
			}
		}
	}
}

func TestDockerLocalContextProceeds(t *testing.T) {
	for _, host := range []string{"unix:///var/run/docker.sock", "npipe:////./pipe/docker_engine"} {
		env, r := newEnv(t)
		r.Out[ctxKey] = []byte(host + "\n")
		cands, err := New().Collect(context.Background(), env)
		if err != nil || len(cands) == 0 {
			t.Fatalf("%s: %v %v", host, cands, err)
		}
	}
}

func TestDockerInfoTimeoutIsError(t *testing.T) {
	for _, e := range []error{context.DeadlineExceeded, context.Canceled, fmt.Errorf("run: %w", context.DeadlineExceeded)} {
		env, r := newEnv(t)
		r.Err = map[string]error{infoKey: e}
		_, err := New().Collect(context.Background(), env)
		if !errors.Is(err, e) || errors.Is(err, audit.ErrNotRunning) {
			t.Errorf("%v: got %v", e, err)
		}
	}
}

func TestDockerStoppedStates(t *testing.T) {
	env, r := newEnv(t)
	r.Out[dfvKey] = []byte(`{"Images":[],"Volumes":[],"Containers":[
{"State":"exited","Size":"1MB"},{"State":"created","Size":"2MB"},{"State":"dead","Size":"4MB"},
{"State":"paused","Size":"8MB"},{"State":"restarting","Size":"16MB"},{"State":"running","Size":"32MB"}]}`)
	cands, err := New().Collect(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cands {
		if c.Suffix == "stopped-containers" {
			if c.Name != "Docker stopped containers (3)" || c.Bytes != 7000000 {
				t.Fatalf("got %+v", c)
			}
			return
		}
	}
	t.Fatalf("no stopped-containers candidate: %+v", cands)
}
