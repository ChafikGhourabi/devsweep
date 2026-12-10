// Package docker holds the Docker provider.
package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/execx"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

type provider struct{}

// New returns the provider for Docker images, containers, volumes and build cache.
func New() audit.Provider { return provider{} }

func (provider) Info() audit.ProviderInfo {
	return audit.ProviderInfo{
		ID: "docker", Name: "Docker", Category: "docker",
		Tools: []string{"docker"},
		Notes: "Reads docker system df; clean removes the listed images and containers by ID or tag and exports unused volumes to the trash before removing them.",
	}
}

type dfLine struct {
	Type, Reclaimable string
}

type dfVerbose struct {
	Images []struct {
		Repository, Tag, ID, UniqueSize, Containers string
	}
	Containers []struct {
		ID, State, Size string
	}
	Volumes []struct {
		Name, Links, Size string
	}
}

// localEndpoint reports whether the docker CLI would talk to a local socket or
// pipe. DOCKER_HOST wins; otherwise the active context's host is used. An
// unknown endpoint counts as remote: never report or prune a host we can't see.
func localEndpoint(ctx context.Context, env audit.Env) bool {
	host := ""
	if env.Getenv != nil {
		host = env.Getenv("DOCKER_HOST")
	}
	if host == "" {
		out, err := env.Runner.Run(ctx, "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
		if err != nil {
			return false
		}
		host = strings.TrimSpace(string(out))
	}
	return strings.HasPrefix(host, "unix://") || strings.HasPrefix(host, "npipe://")
}

// Collect lists what clean may remove. Images that have a repository but no
// tag (digest-only <none> tags) are not offered.
func (provider) Collect(ctx context.Context, env audit.Env) ([]audit.Candidate, error) {
	if _, err := env.Runner.LookPath("docker"); err != nil {
		return nil, audit.ErrNotFound
	}
	if !localEndpoint(ctx, env) {
		return nil, errors.New("remote docker host")
	}
	if _, err := env.Runner.Run(ctx, "docker", "info", "--format", "{{.ServerVersion}}"); err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return nil, err
		}
		return nil, audit.ErrNotRunning
	}
	summary, err := env.Runner.Run(ctx, "docker", "system", "df", "--format", "{{json .}}")
	if err != nil {
		return nil, fmt.Errorf("docker system df: %w", err)
	}
	var cache int64
	dec := json.NewDecoder(bytes.NewReader(summary))
	for dec.More() {
		var l dfLine
		if err := dec.Decode(&l); err != nil {
			return nil, fmt.Errorf("docker system df: %w", err)
		}
		if l.Type == "Build Cache" {
			cache = sizeOrZero(l.Reclaimable)
		}
	}
	raw, err := env.Runner.Run(ctx, "docker", "system", "df", "-v", "--format", "{{json .}}")
	if err != nil {
		return nil, fmt.Errorf("docker system df -v: %w", err)
	}
	var v dfVerbose
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("docker system df -v: %w", err)
	}

	var dangling, unused, stopped int64
	var danglingIDs, unusedRefs, stoppedIDs []string
	seen := map[string]bool{}
	for _, im := range v.Images {
		if im.Containers != "0" {
			continue
		}
		if im.Repository == "<none>" {
			if im.ID == "" || seen[im.ID] {
				continue
			}
			seen[im.ID] = true
			dangling += sizeOrZero(im.UniqueSize)
			danglingIDs = append(danglingIDs, im.ID)
		} else if im.Tag != "" && im.Tag != "<none>" {
			unused += sizeOrZero(im.UniqueSize)
			unusedRefs = append(unusedRefs, im.Repository+":"+im.Tag)
		}
	}
	for _, c := range v.Containers {
		if c.ID != "" && (c.State == "exited" || c.State == "created" || c.State == "dead") {
			stopped += sizeOrZero(c.Size)
			stoppedIDs = append(stoppedIDs, c.ID)
		}
	}

	out := []audit.Candidate{
		{Suffix: "build-cache", Name: "Docker build cache", Risk: rules.Safe, Bytes: cache,
			Clean: []string{"docker", "builder", "prune", "-f"}},
		{Suffix: "dangling-images", Name: fmt.Sprintf("Docker untagged images (%d)", len(danglingIDs)), Risk: rules.Safe, Bytes: dangling,
			Clean: []string{"docker", "image", "rm"}, Targets: danglingIDs},
		{Suffix: "unused-images", Name: fmt.Sprintf("Docker unused images (%d)", len(unusedRefs)), Risk: rules.Review, Bytes: unused,
			Clean: []string{"docker", "image", "rm"}, Targets: unusedRefs, Notes: "Pulled again or rebuilt when next needed"},
		{Suffix: "stopped-containers", Name: fmt.Sprintf("Docker stopped containers (%d)", len(stoppedIDs)), Risk: rules.Review, Bytes: stopped,
			Clean: []string{"docker", "rm"}, Targets: stoppedIDs},
	}
	var vols []audit.Candidate
	for _, vol := range v.Volumes {
		if vol.Links != "0" {
			continue
		}
		if sizeOrZero(vol.Size) <= 0 {
			continue
		}
		vols = append(vols, audit.Candidate{
			Suffix: "volume/" + vol.Name, Name: "Docker volume " + vol.Name, Risk: rules.Backup,
			Bytes: sizeOrZero(vol.Size), Clean: []string{}, Targets: []string{vol.Name},
			Notes: "Not used by any container; exported to the trash before removal",
		})
	}
	sort.SliceStable(vols, func(i, j int) bool { return vols[i].Suffix < vols[j].Suffix })
	out = append(out, vols...)
	kept := out[:0]
	for _, c := range out {
		if c.Bytes > 0 && (c.Suffix == "build-cache" || len(c.Targets) > 0) {
			kept = append(kept, c)
		}
	}
	return kept, nil
}

// refLive reports whether an image reference exists and no container (running
// or not) was created from it.
func refLive(ctx context.Context, run execx.Runner, ref string) (bool, error) {
	if _, err := run.Run(ctx, "docker", "image", "inspect", ref); err != nil {
		return false, ctxErr(ctx, err)
	}
	out, err := run.Run(ctx, "docker", "ps", "-a", "--filter", "ancestor="+ref, "-q")
	if err != nil {
		return false, fmt.Errorf("docker ps: %w", err)
	}
	return len(bytes.TrimSpace(out)) == 0, nil
}

// ctxErr returns the context's error when it ended, nil otherwise: a failed
// inspect then means "absent", but an interrupted one means "unknown".
func ctxErr(ctx context.Context, _ error) error { return ctx.Err() }

func stoppedLive(ctx context.Context, run execx.Runner, id string) (bool, error) {
	out, err := run.Run(ctx, "docker", "ps", "-a", "--filter", "id="+id,
		"--filter", "status=exited", "--filter", "status=created", "--filter", "status=dead", "-q")
	if err != nil {
		return false, fmt.Errorf("docker ps: %w", err)
	}
	return len(bytes.TrimSpace(out)) > 0, nil
}

func volumeLive(ctx context.Context, run execx.Runner, name string) (bool, error) {
	if _, err := run.Run(ctx, "docker", "volume", "inspect", name); err != nil {
		return false, ctxErr(ctx, err)
	}
	out, err := run.Run(ctx, "docker", "ps", "-a", "--filter", "volume="+name, "-q")
	if err != nil {
		return false, fmt.Errorf("docker ps: %w", err)
	}
	return len(bytes.TrimSpace(out)) == 0, nil
}

// Recheck keeps the targets that still exist and are still unused, so clean
// removes only what is safe at the moment it acts.
func (provider) Recheck(ctx context.Context, env audit.Env, it audit.Item) (audit.Recheck, error) {
	suffix := strings.TrimPrefix(it.ID, "docker/")
	var live func(context.Context, execx.Runner, string) (bool, error)
	switch {
	case suffix == "build-cache":
		return audit.Recheck{}, nil
	case suffix == "dangling-images", suffix == "unused-images":
		live = refLive
	case suffix == "stopped-containers":
		live = stoppedLive
	case strings.HasPrefix(suffix, "volume/"):
		live = volumeLive
	default:
		return audit.Recheck{}, fmt.Errorf("unknown docker item %s", it.ID)
	}
	keep := []string{}
	for _, t := range it.Targets {
		ok, err := live(ctx, env.Runner, t)
		if err != nil {
			return audit.Recheck{}, err
		}
		if ok {
			keep = append(keep, t)
		}
	}
	return audit.Recheck{Targets: keep}, nil
}
