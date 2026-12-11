# devsweep

A developer-focused, open-source disk cleaner for macOS and Linux, in the terminal.

Scan, audit, inspect, and safely clean the space eaten by simulators, emulators, package caches, Docker, build artifacts, and AI-tool data.

> Early release: scan, audit and inspect only read. `clean` and `trash` delete and move files; read the Clean section first and start with `--dry-run`.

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

### From source (Go 1.27.5+)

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
| `devsweep clean [ID...] [--level safe\|review] [--dry-run] [--yes \| -i] [--json]` | Print a plan, ask once, then clean. See [Clean](#clean). |
| `devsweep trash list\|restore\|purge` | See what `clean` moved to the trash, put it back, or delete it for good. See [Trash](#trash). |
| `devsweep doctor` | OS, config and state locations, loaded rules (and skipped invalid ones), providers and the tools they use, external tools found. |

Press Ctrl-C to stop a read-only run: devsweep prints nothing, exits with code 130, and a second Ctrl-C kills it at once.

`config.yaml` is read strictly. An unknown key, a negative value, or an unset `$VAR` in `ignore` is a hard error for every command, including `doctor`; fix your config after upgrading.

`audit`, `inspect`, `scan`, `doctor`, `rules` and `trash list` never modify anything you own: they read sizes, run only read-only helper commands, and write nothing except the config directory and the default `config.yaml` on first run. They do not need Full Disk Access (protected folders are skipped). Only `devsweep clean`, `devsweep trash restore` and `devsweep trash purge` delete or move files.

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

## Clean

```sh
devsweep clean --dry-run          # print the plan, change nothing, write nothing (not even the state dir)
devsweep clean                    # plan, then one question: Clean N items, ~X GB? [y/N]
devsweep clean -i                 # ask once per item: Clean <name> (~X GB, <how>)? [y/N/q]
devsweep clean --yes              # no question (needed when stdin is not a terminal)
devsweep clean --level review     # also the `review` items
devsweep clean uv-cache xcode-simulators/<udid>   # named items or whole rules/providers
```

How it works:

- Every run starts with a fresh audit; stored output is never trusted. Each item is re-checked right before it is touched: the path guard runs again, symlinks are resolved, busy state is checked again. An item whose live targets cannot be re-checked is skipped (`could not re-check ...`), never acted on from the audit's list.
- Without names, `clean` selects `safe` items (`--level review` adds `review`). Naming an ID ignores `--level`, but the item still passes every check. `backup` items are only cleaned when you name them, and only with a prompt: `--yes` refuses them.
- Busy items, items with unreadable folders and items with nothing to run are shown in the plan as not selected, with the reason.
- The `HOW` column shows exactly what will happen: `delete`, `move to trash`, `export to trash`, or the tool's own command (for example `uv cache prune`, with ` (N)` after it when the command acts on N explicit targets).
- Deleting removes only what the audit measured. Paths you put in `ignore`, or that another item owns, are never removed. The remover never follows symlinks, never crosses into another mount, refuses an item that is itself a mount point, and restores the permissions of any folder it keeps.
- devsweep's own state directory and trash folders are never offered or removed, even if a rule or `project_roots` covers them.
- Ctrl-C at the plan or at the single `[y/N]` question: nothing is printed except `interrupted`, nothing is touched, exit 130. Ctrl-C mid-run (or at an `-i` question): the item in progress finishes or rolls back, nothing more starts, the summary prints, then `interrupted`, exit 130.

Exit codes: `0` every selected item was done; `1` an error before any change (bad flags, no terminal and no `--yes`/`--dry-run`, unknown ID, refused `backup`, another run holds the lock); `2` partial (an item was skipped at re-check, failed, or a named item was excluded at plan time); `130` interrupted.

`--json` is only allowed with `--dry-run` or `--yes`. Keys:

- `--dry-run --json`: `dry_run`, `items` (`id`, `name`, `risk`, `bytes`, `how`, `action`), `excluded` (`id`, `name`, `reason`), `missing`, `backup_not_named`, `frees_now`, `to_trash`.
- `--yes --json`: `run_id`, `items` (`id`, `name`, `action`, `status`, `reason`, `bytes`, `entry`), `excluded` (`id`, `name`, `reason`, `named`), `freed_error`, `done`, `partial`, `skipped`, `failed`, `declined`, `estimated`, `freed`, `to_trash`, `interrupted`.

### What `backup` means

A `backup` item may hold data you cannot regenerate (Claude Code transcripts, Docker volumes). `clean` never destroys one: it moves it to the trash (a rename on the same volume, never copy-then-delete) or skips it. A trash move frees no space; the summary reports it as `moved to trash`. Space is called freed only when the free-space on the disk really grew; Docker space may not return to the host disk until Docker compacts its disk image, so the "actually freed" number can be smaller than the estimate. It is measured, not estimated.

### Docker

devsweep never pulls anything. A Docker volume is exported to the trash through a small helper container: every `docker run` uses `--pull never --network none`, so you need an image on your machine first (run `docker pull busybox` yourself; `alpine` also works). The export is verified (and must contain entries) before the volume is removed. Restoring never adopts an existing volume: it fails with `volume already exists: <name>`.

### Config

In `~/.config/devsweep/config.yaml`:

```yaml
trash_retention_days: 30   # days before a trash entry may be purged
auto_purge: true           # purge expired entries when clean runs (not with --dry-run)
clean_timeout: 30m         # longest any one external command may run, Docker exports included
```

### Where things live

State is in `~/.local/state/devsweep` (or `$XDG_STATE_HOME/devsweep`), created with mode `0700` the first time devsweep writes there:

- `log.jsonl`: one line before each action (`result: started`) and one after (`result`: `ok`, `partial`, `error` or `declined`; `action`: `clean`, `trash`, `restore`, `purge`, `skip` or `fail`), so a run that stops halfway leaves a record.
- `trash/`: entries moved from your home volume. Items on another volume go to a `.devsweep-trash` folder on that volume (the move is a rename and cannot cross volumes); `volumes.json` lets `trash list` find them.
- `lock`: only one `clean`, `trash restore` or `trash purge` runs at a time. `--dry-run` takes no lock.

## Trash

```sh
devsweep trash list [--json]                 # ID, NAME, KIND, SIZE, AGE, EXPIRES (in days); writes nothing
devsweep trash restore <entry-id>
devsweep trash purge [--older-than <N>d] [--yes]
```

- A move writes a manifest first. If it was interrupted, `trash list` shows the entry as `(incomplete)` and it can still be restored; if some paths are missing, restore says `restored N of M; missing: ...` and exits 2.
- Restore never overwrites: if the original path exists it stops with `original path exists: <path>`.
- Entries that cannot be read are reported (`N unreadable trash entries skipped`) and are never listed, restored or purged.
- `trash purge` asks before deleting everything. `--older-than <N>d` takes a number of days such as `30d` (N must be at least 1) and purges entry by entry without asking.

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
