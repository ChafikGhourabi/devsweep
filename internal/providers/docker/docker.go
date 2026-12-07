// Package docker holds the Docker provider.
package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/ChafikGhourabi/devsweep/internal/audit"
	"github.com/ChafikGhourabi/devsweep/internal/rules"
)

type provider struct{}

// New returns the provider for Docker images, containers, volumes and build cache.
func New() audit.Provider { return provider{} }

func (provider) Info() audit.ProviderInfo {
	return audit.ProviderInfo{
		ID: "docker", Name: "Docker", Category: "docker",
		Tools: []string{"docker"},
		Notes: "Reads docker system df; nothing is deleted.",
	}
}

type dfLine struct {
	Type, Reclaimable string
}

type dfVerbose struct {
	Images []struct {
		Repository, UniqueSize, Containers string
	}
	Containers []struct {
		State, Size string
	}
	Volumes []struct {
		Name, Links, Size string
	}
}

func (provider) Collect(ctx context.Context, env audit.Env) ([]audit.Candidate, error) {
	if _, err := env.Runner.LookPath("docker"); err != nil {
		return nil, audit.ErrNotFound
	}
	if _, err := env.Runner.Run(ctx, "docker", "info", "--format", "{{.ServerVersion}}"); err != nil {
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
	var nDangling, nUnused, nStopped int
	for _, im := range v.Images {
		if im.Containers != "0" {
			continue
		}
		if im.Repository == "<none>" {
			dangling += sizeOrZero(im.UniqueSize)
			nDangling++
		} else {
			unused += sizeOrZero(im.UniqueSize)
			nUnused++
		}
	}
	for _, c := range v.Containers {
		if c.State != "running" {
			stopped += sizeOrZero(c.Size)
			nStopped++
		}
	}

	out := []audit.Candidate{
		{Suffix: "build-cache", Name: "Docker build cache", Risk: rules.Safe, Bytes: cache,
			Clean: []string{"docker", "builder", "prune", "-f"}},
		{Suffix: "dangling-images", Name: fmt.Sprintf("Docker untagged images (%d)", nDangling), Risk: rules.Safe, Bytes: dangling,
			Clean: []string{"docker", "image", "prune", "-f"}},
		{Suffix: "unused-images", Name: fmt.Sprintf("Docker unused images (%d)", nUnused), Risk: rules.Review, Bytes: unused,
			Clean: []string{"docker", "image", "prune", "-a", "-f"}, Notes: "Pulled again or rebuilt when next needed"},
		{Suffix: "stopped-containers", Name: fmt.Sprintf("Docker stopped containers (%d)", nStopped), Risk: rules.Review, Bytes: stopped,
			Clean: []string{"docker", "container", "prune", "-f"}},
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
			Bytes: sizeOrZero(vol.Size), Clean: []string{},
			Notes: "Not used by any container; exported to the trash before removal",
		})
	}
	sort.SliceStable(vols, func(i, j int) bool { return vols[i].Suffix < vols[j].Suffix })
	out = append(out, vols...)
	kept := out[:0]
	for _, c := range out {
		if c.Bytes > 0 {
			kept = append(kept, c)
		}
	}
	return kept, nil
}
