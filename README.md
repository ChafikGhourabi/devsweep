# devsweep

A developer-focused, open-source disk cleaner for macOS and Linux, in the terminal.

Scan, audit, inspect, and safely clean the space eaten by simulators, emulators, package caches, Docker, build artifacts, and AI-tool data.

> Work in progress: the read-only core (scan, audit, inspect) is here; cleaning is not implemented yet.

## Install

### Prebuilt binary (macOS, Linux)

Download the archive for your platform from the [latest release](https://github.com/ChafikGhourabi/devsweep/releases/latest), then verify and unpack it. With the GitHub CLI (replace the version and platform: `darwin_arm64`, `darwin_amd64`, `linux_amd64`, `linux_arm64`):

```sh
gh release download v0.2.0 -R ChafikGhourabi/devsweep -p '*darwin_arm64.tar.gz' -p checksums.txt
shasum -a 256 -c checksums.txt --ignore-missing
gh attestation verify devsweep_*_darwin_arm64.tar.gz -R ChafikGhourabi/devsweep
tar xzf devsweep_*_darwin_arm64.tar.gz && ./devsweep version
```

`gh attestation verify` proves the archive was built by this repository's release workflow. If you downloaded with a browser on macOS, clear the quarantine flag first: `xattr -d com.apple.quarantine devsweep`.

### From source (Go 1.27.4+)

```sh
go install github.com/ChafikGhourabi/devsweep/cmd/devsweep@latest
```

## Commands

| Command | What it does |
| --- | --- |
| `devsweep scan [path]` | Largest folders under a path (default: home), plus volume free space. |
| `devsweep audit [--category C] [--json]` | Reclaimable items grouped by category, with risk, size, age and how to clean them. |
| `devsweep inspect <id\|category>` | Everything known about one item, rule or category: paths, size, busy state, rule source. |
| `devsweep rules list [--all]` | Rules that apply to this OS (all with `--all`) and where they come from. |
| `devsweep doctor` | OS, config and state locations, loaded rules (and skipped invalid ones), external tools found. |

devsweep never modifies anything you own (it only creates its own config file at `~/.config/devsweep/config.yaml`). It reads sizes, runs only read-only helper commands, and does not need Full Disk Access (protected folders are skipped).

## Sample `audit` output

```text
android
  RISK  NAME           SIZE      AGE  HOW
  safe  Gradle caches  ~4.2 GB   2d   delete

package-caches
  RISK  NAME           SIZE      AGE  HOW
  safe  uv cache       ~1.1 GB   5d   uv cache prune

safe ~5.3 GB · review ~0 B · backup ~0 B (backup items move to trash; they free space only when purged)
```

Risk levels: `safe` (regenerated automatically), `review` (check first), `backup` (may hold data you want; moves to trash and frees space only when purged).

## Adding a rule

Drop a YAML file in `~/.config/devsweep/rules/` (or `$XDG_CONFIG_HOME/devsweep/rules/`, or the `rules_dir` set in `config.yaml`). A user rule with the same `id` as a built-in one replaces it. Invalid files are skipped with a warning; see `devsweep doctor`.

```yaml
- id: my-tool-cache
  name: my-tool cache
  category: package-caches
  risk: safe
  platforms: [darwin, linux]
  paths:
    - path: "~/.cache/my-tool"
  clean:
    command: [my-tool, cache, clear]
  busy:
    processes: ["my-tool "]
  notes: Rebuilt on next run.
```

## License

MIT
