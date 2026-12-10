# devsweep

A developer-focused, open-source disk cleaner for macOS and Linux, in the terminal.

Scan, audit, inspect, and safely clean the space eaten by simulators, emulators, package caches, Docker, build artifacts, and AI-tool data.

> Work in progress: the read-only core (scan, audit, inspect) is here; cleaning is not implemented yet.

## Install

### Prebuilt binary (macOS, Linux)

Download the archive for your platform from the [latest release](https://github.com/ChafikGhourabi/devsweep/releases/latest), then verify and unpack it. With the GitHub CLI (replace the platform: `darwin_arm64`, `darwin_amd64`, `linux_amd64`, `linux_arm64`):

```sh
gh release download -R ChafikGhourabi/devsweep -p '*darwin_arm64.tar.gz' -p checksums.txt
shasum -a 256 -c checksums.txt --ignore-missing
gh attestation verify devsweep_*_darwin_arm64.tar.gz -R ChafikGhourabi/devsweep
tar xzf devsweep_*_darwin_arm64.tar.gz && ./devsweep version
```

`gh attestation verify` proves the archive was built by this repository's release workflow. If you downloaded with a browser on macOS, clear the quarantine flag first: `xattr -d com.apple.quarantine devsweep`.

### From source (Go 1.27.4+)

```sh
go install github.com/ChafikGhourabi/devsweep/cmd/devsweep@latest
```

## What devsweep looks at

Rules (YAML, in `internal/rules/builtin/`) cover places a path and a tool command can describe, grouped by category:

- `apple`: Xcode DerivedData, archives, device support, simulator caches
- `android`: Gradle caches and wrapper distributions, SDK system images
- `package-caches`: npm, pnpm, yarn, pip, uv, Homebrew and similar caches
- `editors`: editor and IDE caches
- `ai-tools`: AI coding tool data: Claude Code session transcripts, claude-mem memory store, Claude desktop VM bundle
- `other`: unrecognised tool caches under `~/.cache` (review before deleting)

Providers (Go code, in `internal/providers/`) cover tools whose state needs a real query. Each one is skipped (and counted as not applicable) when its tool or folder is missing, or when the tool isn't usable (for example Docker not running, or a remote Docker host):

- `xcode-simulators`: one item per Xcode simulator device, sized on disk, with `simctl delete` as the cleaner (macOS only)
- `xcode-runtimes`: one item per installed, deletable simulator runtime, with the size Xcode reports (macOS only)
- `android-avds`: one item per Android Virtual Device, with `avdmanager delete avd`
- `docker`: build cache, untagged images, unused images and stopped containers as totals, plus one `backup` item per unused volume (from `docker system df -v`); shows `not running` when the daemon is down
- `stale-projects`: build folders (`node_modules`, `.next`, `target`, ...) in project directories untouched for `stale_days` (set `project_roots` and `stale_days` in `config.yaml`). Last activity is the newest of the last commit, the git index or HEAD, and any file outside build folders, so uncommitted edits and recent checkouts count

## Commands

| Command | What it does |
| --- | --- |
| `devsweep scan [path]` | Largest folders under a path (default: home), plus volume free space. |
| `devsweep audit [--category C] [--json]` | Reclaimable items grouped by category, with risk, size, age and how to clean them. |
| `devsweep inspect <id\|category>` | Everything known about one item, rule, provider or category: paths, size, busy state, source. Provider items have IDs like `xcode-simulators/<udid>`. |
| `devsweep rules list [--all]` | Rules that apply to this OS (all with `--all`) and where they come from. |
| `devsweep doctor` | OS, config and state locations, loaded rules (and skipped invalid ones), providers and the tools they use, external tools found. |

Press Ctrl-C to stop a run: devsweep prints nothing, exits with code 130, and a second Ctrl-C kills it at once.

`config.yaml` is read strictly. An unknown key, a negative value, or an unset `$VAR` in `ignore` is a hard error for every command, including `doctor`; fix your config after upgrading.

devsweep never modifies anything you own (it only creates its own config file at `~/.config/devsweep/config.yaml`). It reads sizes, runs only read-only helper commands, and does not need Full Disk Access (protected folders are skipped).

## Sample `audit` output

```text
ai-tools
  RISK    NAME                                   SIZE       AGE  HOW
  backup  Claude Code transcripts: -home-me-app  ~12.3 kB   5mo  move to trash

android
  RISK  NAME           SIZE     AGE  HOW
  safe  Gradle caches  ~4.2 GB  2d   delete

apple
  RISK    NAME                                                  SIZE     AGE  HOW
  review  Simulator: iPhone 16 (iOS 26.5)                       ~6.1 GB  12d  xcrun simctl delete 0A1B2C3D-0000-4000-8000-000000000001
  review  Xcode device support: ios iPhone99,9 26.5 (23F77)     ~2.3 GB  40d  delete

package-caches
  RISK  NAME           SIZE      AGE  HOW
  safe  uv cache       ~1.1 GB   5d   uv cache prune

projects
  RISK    NAME                                                SIZE      AGE  HOW
  review  Stale project ~/code/old-app (node_modules, .next)  ~1.8 GB   9mo  delete

safe ~5.3 GB · review ~7.9 GB · backup ~12.3 kB (backup items move to trash; they free space only when purged)

not running: docker
```

Risk levels: `safe` (regenerated automatically), `review` (check first), `backup` (may hold data you want; moves to trash and frees space only when purged).

### Skip reasons

Anything devsweep drops leaves a reason, shown by `audit` and `inspect` (and in `--json` under `skipped`). Items can appear next to skips. The reasons are:

- `not found`, `not running`, `empty`, `ignored`, `ignored: <path>`
- `not readable: <path>`: a folder could not be read, so its size or age is unknown
- `newer than N days`: an `each_child` folder is too recent for `min_age_days`
- `could not check age: <path>`: the age could not be read, so the folder is kept out
- `owned by <id>`: another rule already owns the path
- `duplicate id <id>`, `conflicts with provider <id>`
- `invalid risk "<value>"`
- `unset variable $NAME`: a path or ignore entry uses a variable that is not set
- `unsafe path: <path> (<why>)`: the path is empty, relative, the filesystem root, your home folder, contains your home folder, is in cloud storage, or contains cloud storage
- `partly excluded: <id> (<path>)`: a candidate with a clean command lost a path to `ignore` or the safety check, so none of it is offered
- `error: <message>` from a provider

## Adding a rule

Drop a YAML file in `~/.config/devsweep/rules/` (or `$XDG_CONFIG_HOME/devsweep/rules/`, or the `rules_dir` set in `config.yaml`). A user rule with the same `id` as a built-in one replaces it. Invalid files are skipped with a warning; see `devsweep doctor`. Unknown fields (a typo such as `each_childs`) make devsweep skip the rule with a warning.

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

A rule with `each_child: true` and several paths gives each path a `key` (lowercase letters, digits and hyphens), which becomes part of the item IDs (`<rule>/<key>/<child>`), for example `xcode-device-support/ios/<child>`. Busy `processes` entries are matched anywhere in a process's command line, so use a distinctive fragment such as an install path. If devsweep cannot check for running processes, the item is shown as busy.

## License

MIT
