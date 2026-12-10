# devsweep — design

Date: 2026-11-30
Status: reviewed, awaiting owner approval

## Intent and the why

Developers' disks fill up with things their tools create and never clean:
simulators, emulators, package caches, Docker layers, build output, and
AI-tool data. In two manual cleanup sessions (Nov 3 and Nov 30, 2026) on one
MacBook (460 GB), roughly 150 GB was found in exactly these places:

| Source | Size found | How it was cleaned |
|---|---|---|
| Xcode simulators (`~/Library/Developer/CoreSimulator/Devices`) | 52 GB | `xcrun simctl delete` by hand-copied UUID (one typo failed) |
| claude-mem DB + observer sessions | 48 GB | stopped worker, moved to quarantine folder |
| uv cache | 29 → 2.7 GB | `uv cache prune` |
| Gradle caches | 15 GB | `rm -rf ~/.gradle/caches` |
| Android AVDs + SDK | 19 + 15 GB | looked at only |
| npm / pnpm | 12 + 10 GB | not yet |
| Docker build cache + 100+ dangling images + orphan volumes | 10 GB+ | not yet |

Free space still went from 73 GB to 51 GB between the sessions. The problem
recurs, and each time it is solved by retyping fragile shell commands
(`du -sh ~/.[!.]*` breaks in zsh; UUIDs get mistyped; `rm -rf` is used where
a tool's own cleaner is safer).

devsweep turns that session into a repeatable tool: **check → audit →
inspect → clean → compare over time**, safe by default, and shareable with
teammates and anyone else with the same problem. It is open source from day
one (public repo: github.com/ChafikGhourabi/devsweep).

## Audience

Developers first. Users are assumed to understand what "Docker build cache"
or "DerivedData" is and to make their own call on review items. General
consumer cleanup (mail attachments, photos, app leftovers) is out of scope.

## Goals

1. One command shows where disk space went (`scan`), and one shows what
   devsweep knows how to reclaim and how risky each item is (`audit`).
2. Interactive cleanup in a full-screen terminal UI (`clean`), plus a
   non-interactive mode for scripts.
3. Deletion is safe by risk level (below) and always reports the space
   actually freed.
4. Every run is recorded, so `history` can show what grew since last time.
5. Rules are data, so contributors can add a tool without writing Go in the
   common case.
6. macOS is the primary platform; Linux works for every rule that applies
   there.

## Non-goals (v1)

- Anything needing `sudo` or touching system/root-owned files.
- App uninstaller, duplicate finder, photo/mail/browser cleanup.
- "RAM optimization", malware scanning, background daemon, scheduled runs.
- Windows.
- Telemetry of any kind.

## Anti-goals (failure even if it "works")

- Deleting data that cannot be regenerated without keeping a recoverable copy.
- Deleting anything outside the paths a rule declares.
- Triggering downloads of cloud-only files (iCloud Drive, Dropbox, Google
  Drive File Provider folders) by walking them.
- Deleting files that a running process is using (e.g. a live database).
- Reporting "freed 25 GB" when the disk did not actually gain 25 GB.

## Constraints

- Single static binary, no runtime dependencies. External tools (`xcrun`,
  `docker`, `uv`, …) are used only when present; a missing tool means its
  rules are skipped, not an error.
- Works without Full Disk Access; folders macOS protects (Mail, Messages,
  Safari…) are reported as "not readable", never as errors that stop a scan.
- Fast enough to scan a 500 GB home directory in well under a minute on an
  SSD (parallel walk).
- Size accounting must handle APFS clones and hard links (pnpm and uv use
  them heavily): count allocated blocks, count each inode once.

## Approaches considered

| Approach | Trade-offs | Verdict |
|---|---|---|
| **Go + Bubble Tea** (cobra, bubbletea/bubbles/lipgloss, yaml.v3) | Single binary for macOS (arm64/amd64) and Linux; mature TUI stack (lazygit-class); easy for contributors; a bit verbose | **Chosen** (builder's pick, accepted by owner) |
| Rust + Ratatui | Same distribution story, marginally faster; slower to write and harder for teammates to contribute; the bottleneck is disk I/O, not CPU | Rejected |
| Bash + gum/fzf | Fastest first draft; needs extra tools installed, and BSD/GNU differences are exactly what the tool should hide; unmaintainable once history/trash/rules exist | Rejected |

## Design decisions (made with the owner)

### Commands

```
devsweep scan [path] [--depth N] [--json]   # disk overview + largest folders
devsweep audit [--category C] [--json]      # known reclaimable items, size, risk
devsweep inspect <rule-id|category>         # drill into one rule/category
devsweep clean                              # full-screen picker (TUI)
devsweep clean --yes --level safe [--dry-run] [--category C]   # non-interactive
devsweep history [--diff]                   # past runs; what grew since last
devsweep trash list | restore <id> | purge [--older-than 30d]
devsweep rules list                         # which rules exist / apply here
devsweep doctor                             # tools found, permissions, config
```

`scan` output: volume total/used/free (and APFS container free + purgeable on
macOS), local Time Machine snapshot count (they can hold deleted space), then
the largest folders under `$HOME` to a default depth, staying on one
filesystem and skipping cloud-storage folders.

`audit` output: grouped by category, one line per item: name, size, risk,
how it would be cleaned, last-modified age. Totals per risk level.

### Risk levels (owner chose "based on risk")

Each rule declares one:

- **safe** — regenerates on its own (package caches, Docker build cache,
  dangling images, DerivedData, simulators on removed runtimes). Deleted
  immediately, via the tool's own command when one exists. Pre-selected in
  the TUI; the only level `--yes` cleans by default.
- **review** — recoverable but costs time (Android AVDs, unused Docker
  images, old Xcode archives / DeviceSupport, simulator runtimes,
  `node_modules`/build dirs in projects untouched for 90+ days, unknown
  `~/.cache/*` children). Deleted immediately, never pre-selected.
- **backup** — cannot be regenerated (Docker volumes, local databases,
  AI-tool history such as claude-mem and `~/.claude/projects` transcripts).
  Moved to the trash folder with a manifest; restorable; purged after 30
  days (configurable) or by `devsweep trash purge`. The UI must say clearly
  that backup-level items free space only when purged.

Guards on every level:
- **Busy check** before deleting: rule-declared process names / ports /
  "in use" state (e.g. booted simulator, Docker volume with containers,
  claude-mem worker on port 37777). Busy items are shown but not selectable,
  with the reason.
- **Measured result:** free space (statfs) before and after; report actual
  bytes gained next to the estimate.
- **Scope guard:** a delete target must resolve (after symlink resolution) to
  a path under one of the rule's declared roots; never `$HOME`, `/`, or a
  root itself unless the rule says so explicitly. Symlinks are never followed
  out of scope.
- **Audit log:** every action appended to a JSONL log.

### Clean UI (owner chose full-screen picker)

```
┌ devsweep clean ──── frees ~59.2 GB now · 25 GB trash ┐
│ [x] safe    uv cache                      26.3 GB    │
│ [x] safe    Simulators (removed runtimes) 21.0 GB    │
│ [ ] review  Android AVD Medium_Phone       9.9 GB    │
│ [ ] backup  claude-mem database           25.0 GB    │
│ ↑↓ move  space toggle  enter inspect  d clean  q quit│
└──────────────────────────────────────────────────────┘
```

Grouped by category, collapsible; `enter` opens an inspect pane (paths,
command that will run, why it's that risk level); `d` shows a confirmation
summary (total per level, what goes to trash) before running; progress and
final measured result are shown after.

### Rules

Two kinds:

1. **Declarative YAML rules** for path-based items — the common case and the
   contributor path. Embedded in the binary; users can add/override rules in
   the config dir. Sketch (field names are the builder's call):

   ```yaml
   id: uv-cache
   name: uv cache
   category: package-caches
   platforms: [darwin, linux]
   risk: safe
   requires: uv                # skip rule if binary absent (optional)
   paths:
     - command: [uv, cache, dir]   # resolve path from the tool, or
     - "~/.cache/uv"               # static path with ~ and env expansion
   clean:
     command: [uv, cache, prune]   # preferred; else delete the paths
   busy: { processes: [uv] }
   notes: Rebuilt on next install.
   ```

2. **Built-in providers (Go)** for tools with structured state that yield
   many items: Xcode simulators/runtimes (`xcrun simctl list -j`), Docker
   (`docker system df -v`, images, volumes, build cache), Android AVDs
   (`~/.android/avd/*.ini`), and a stale-project finder (`node_modules`,
   `target`, `build`, `.gradle` in project roots, by last-modified age).

### Initial rule set (v1)

From the two real sessions plus the obvious neighbours:

- **Apple:** simulators on unavailable runtimes (safe, `simctl delete
  unavailable`), individual simulators (review), simulator runtimes (review),
  DerivedData (safe), Xcode Archives (review), iOS/watchOS DeviceSupport
  (review), CoreSimulator caches (safe).
- **Android:** AVDs (review, busy if emulator running), Gradle caches (safe),
  Gradle wrapper dists (safe), SDK system images (review).
- **Package caches:** uv, pip, npm (`npm cache clean --force`), pnpm store
  (`pnpm store prune`), yarn, bun, Homebrew (`brew cleanup -s`), Cargo
  registry, Go module/build cache (`go clean -cache -modcache`), CocoaPods,
  conda.
- **Docker:** build cache (safe, `docker builder prune -f`), dangling images
  (safe, `docker image prune -f`), unused images (review), unused volumes
  (backup — exported via a throwaway container tar into the trash, then
  removed), stopped containers (review).
- **Editors/tools:** VS Code / Cursor / JetBrains caches and logs (safe),
  `~/.cache/*` children without a specific rule (review, "unknown cache").
- **AI tools:** claude-mem DB and observer sessions (backup, busy on worker
  process / port 37777), `~/.claude/projects` transcripts older than N days
  (backup), Claude desktop VM bundle (review).
- **Projects:** stale `node_modules`/build output under configured project
  roots (review).

### State, config, history

- Config: `~/.config/devsweep/config.yaml` (project roots, trash retention,
  extra rules dir, ignored paths). Created on first run with comments.
- State: `~/.local/state/devsweep/` on both OSes:
  - `history/<timestamp>.json` — per-run snapshot: volume stats, per-item
    sizes, top folders.
  - `trash/<timestamp>/` — backup-level items + `manifest.json` (original
    path, size, rule, how to restore).
  - `log.jsonl` — audit log of every clean/restore/purge action.
- Trash must be on the same volume as the source so the move is a rename. If
  a source is on another volume, the trash for it lives at
  `<volume root>/.devsweep-trash/`.
- `history --diff` compares the latest run with the previous one (or a chosen
  one) and lists the biggest growth per item and per top folder.

### Platform and distribution

- v1 release targets macOS (arm64 + amd64) as primary; Linux (amd64 + arm64)
  builds and runs every rule whose `platforms` includes linux. CI runs tests
  on both.
- Releases via GoReleaser to GitHub Releases; Homebrew tap
  (`ChafikGhourabi/homebrew-tap`); `install.sh` for curl installs.
- License: MIT (builder's call).
- Go module path: `github.com/ChafikGhourabi/devsweep`.

### Testing

- Unit tests for size accounting (hard links, clones, permission errors,
  symlink loops), scope guard, trash/restore round-trip.
- Rule tests against a fake `$HOME` built in a temp dir.
- Providers use a command-runner interface; tests replay recorded
  `simctl`/`docker` JSON output (fixtures from real machines).
- `--dry-run` everywhere prints exactly what would run.

## Resolved after builder review (builder's calls unless noted)

1. **Three kinds of bytes.** Every item carries an *estimate*. Totals and the
   TUI header split it: "frees now" (safe + review selected) and "moves to
   trash" (backup selected, frees nothing until purged). The measured
   statfs delta is reported as "actually freed" and never includes trash.
   `trash purge` reports its own measured delta. Header example:
   `frees ~59.2 GB now · 25.0 GB to trash`.
2. **Docker volumes** — see "Decided by owner after review" below.
3. **Busy checks run twice:** at audit time (to grey out items) and again
   immediately before each item is deleted, for every risk level. devsweep
   never stops or kills processes; a busy item says what holds it and how to
   stop it (e.g. "claude-mem worker on :37777 — run `npx claude-mem
   stop`"). Moving a DB while its owner has it open is therefore impossible.
4. **Stale projects.** Default project roots = whichever of `~/Desktop`,
   `~/Documents`, `~/Projects`, `~/projects`, `~/code`, `~/dev`, `~/src`,
   `~/workspace`, `~/Developer` exist; overridable in config. Searched to
   depth 5, skipping `Library`, hidden dirs and cloud folders. A project is a
   dir with a marker (`package.json`, `Cargo.toml`, `build.gradle*`,
   `pyproject.toml`, `go.mod`, `*.xcodeproj`, `pubspec.yaml`). Last activity
   = last git commit date if it's a repo, else newest mtime of files outside
   artifact dirs. Stale = 90 days (configurable). Targets are only the
   known artifact dir names directly in that project (`node_modules`,
   `target`, `build`, `dist`, `.gradle`, `.venv`, `Pods`, `.next`); the scope
   guard checks the target is exactly `<project>/<artifact-name>`.
   Superseded for last activity by 2026-12-08-devsweep-hardening-design.md (combined activity signal).
5. **Command-based cleans** (e.g. `docker builder prune -f`, `go clean
   -modcache`, `simctl delete unavailable`) trust the tool: the scope guard
   applies only to deletes devsweep performs itself. Dry-run prints the
   exact command. The estimate comes from the rule's declared paths (or the
   tool's own report, for Docker/simctl); the measured delta is the truth.
6. **Overlap.** Each path is owned by the most specific rule (longest
   matching path); parents exclude owned children from their size, so no
   byte is counted twice. "Unknown cache" covers only `~/.cache/*` children
   no rule owns. AVDs and SDK system images are separate paths, no overlap.
   `~/.claude/projects` threshold: transcripts untouched for 30 days.
7. **Sizing.** Allocated blocks, hard links counted once per inode. APFS
   clone sharing is not detected in v1, so estimates for clone-heavy dirs
   may overstate; sizes are shown with `~` and the measured delta is the
   truth. Private-size detection (`ATTR_CMNEXT_PRIVATESIZE`) is a later
   improvement.
8. **Non-interactive levels.** `--yes` accepts `--level safe` (default) or
   `--level review` (cleans safe + review). Backup-level items are never
   cleaned non-interactively in v1. Exit codes: 0 all done, 1 error before
   any change, 2 partial (some items failed or were busy), with a summary.
9. **Distribution.** The GitHub repo exists; the Homebrew tap repo will be
   created at release time. No Apple notarization in v1: Homebrew formulas
   and `curl | sh` installs aren't quarantined by Gatekeeper; README covers
   the manual-download case (`xattr -d com.apple.quarantine`).

## Decided by owner after review

- **Docker volumes: export, then remove.** Only volumes with no containers
  attached are offered. Cleaning one runs a throwaway helper container
  (a local `busybox`/`alpine` image if present, else pulled) that tars the
  volume into the trash folder. The tar is verified (exit code, non-empty,
  readable listing) before `docker volume rm`; any failure leaves the volume
  untouched and deletes the partial tar. Before export, devsweep checks free
  space ≥ volume size + 10% margin and refuses with a clear message if not.
  The manifest records volume name, driver, labels and tar path; `restore`
  runs `docker volume create` with those, then untars into it.

## Left to the builder

- Internal package layout, YAML field names, concurrency limits.
- TUI styling and key bindings beyond those shown.
- Exact default depth/width of `scan`, and number formatting.
- Order in which rules/providers are implemented, as long as `scan` and
  `audit` land before `clean`.

## Delivery order (proposed)

1. Skeleton: CLI, config, size engine, `scan`, `doctor`.
2. Rules engine + YAML rules + `audit` + `inspect` (read-only — tested on the
   owner's machine before any delete code exists).
3. Providers: simulators, Docker, AVDs, stale projects.
4. `clean` (non-interactive first, then TUI), trash, restore, purge, log.
5. `history` and `--diff`.
6. Linux pass, CI, GoReleaser, Homebrew tap, README with screenshots,
   CONTRIBUTING (how to add a rule).
