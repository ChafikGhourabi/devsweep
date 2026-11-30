# devsweep read-only core (scan, audit, inspect) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ship a `devsweep` binary that reports where disk space went (`scan`) and what known developer junk it could reclaim (`audit`, `inspect`, `rules list`, `doctor`) — without deleting anything.

**Architecture:** A cobra CLI over small internal packages: a command runner (so external tools are fakeable), path/config handling, a parallel size engine, volume stats, a scanner, a YAML rules engine with embedded built-in rules, a busy checker, and an audit engine that resolves rules into sized, de-duplicated items. Output is a plain-text table or JSON. No package in this plan deletes, moves or writes anything except devsweep's own config file.

**Tech Stack:** Go (latest stable from Homebrew), `github.com/spf13/cobra`, `gopkg.in/yaml.v3`, `golang.org/x/sys/unix`, standard `testing`.

**Spec:** `docs/superpowers/specs/2026-11-30-devsweep-design.md` (phases 1–2 of its "Delivery order"). Later plans: providers (simulators, Docker, AVDs, stale projects) → clean/TUI/trash → history → release.

## Global Constraints

- Module path: `github.com/ChafikGhourabi/devsweep`. Binary: `devsweep`, entry `cmd/devsweep/main.go`.
- Single static binary; `CGO_ENABLED=0` must build. No runtime dependencies.
- Platforms: `darwin` (primary) and `linux`; both must compile (`GOOS=linux go build ./...`).
- A missing external tool skips what needs it; it is never a fatal error.
- Unreadable folders are reported as "not readable", never stop a scan or audit.
- Never walk cloud-storage folders: `~/Library/CloudStorage`, `~/Library/Mobile Documents`.
- Size = allocated blocks (`st_blocks * 512`), each inode counted once, symlinks never followed, never cross into another filesystem.
- Sizes print with decimal units and a `~` prefix (`~26.3 GB`).
- Config: `$XDG_CONFIG_HOME/devsweep/config.yaml` else `~/.config/devsweep/config.yaml`. State dir: `$XDG_STATE_HOME/devsweep` else `~/.local/state/devsweep` (only resolved in this plan, not written).
- Config defaults: `trash_retention_days: 30`, `stale_days: 90`, `project_roots: []` (empty = built-in defaults, used by a later plan), `rules_dir: ""` (empty = `<config dir>/rules`), `ignore: []`.
- Risk values exactly: `safe`, `review`, `backup`.
- External commands time out after 10 s; on timeout or error the rule falls back to its static paths.
- No telemetry, no network access.
- License MIT.

## Review Focus

1. **Folders macOS protects (TCC) or chmod 000 dirs** → scan/audit finish and list them as not readable. Tested in Task 3 (`TestMeasureUnreadable`) and Task 5.
2. **Symlink loops and symlinks pointing outside a rule's path** → not followed, not counted. Tested in Task 3 (`TestMeasureSymlinks`).
3. **Hard-linked stores (pnpm, uv)** → bytes counted once, even across two items in the same audit. Tested in Task 3 (`TestMeasureHardLinks`) and Task 7 (`TestAuditSharedInodes`).
4. **A tool that errors, hangs or prints junk** (e.g. `xcodebuild` writing an error bundle path, slow `brew --cache`) → rule falls back to static paths; audit still completes. Tested in Task 6 (`TestResolveCommandFailureFallsBack`).
5. **Paths with spaces and missing paths** (`Application Support`, `iOS DeviceSupport`, tools never installed) → handled; missing paths silently produce no item. Tested in Task 6 (`TestResolveSpacesAndMissing`) and Task 8.

---

## File structure

```
cmd/devsweep/main.go            entry point → cli.Execute()
internal/execx/runner.go        Runner interface, OSRunner (timeout), FakeRunner
internal/paths/paths.go         Dirs, DefaultDirs, Expand
internal/config/config.go       Config, Load (creates commented default)
internal/size/size.go           Measure, Options, Result, InodeSet
internal/volume/volume.go       Stats, Get (statfs + macOS diskutil/tmutil)
internal/scan/scan.go           Options, Entry, Report, Run
internal/rules/rule.go          Rule, PathSpec, CleanSpec, BusySpec, Risk, Validate
internal/rules/load.go          LoadBuiltin, LoadDir, Merge (embed builtin/*.yaml)
internal/rules/resolve.go       Resolve
internal/rules/builtin/*.yaml   built-in rule set
internal/busy/busy.go           Checker, Check
internal/audit/audit.go         Env, Item, Report, Run (ownership + sizing)
internal/format/format.go       Bytes, Age, tables
internal/cli/*.go               root, version, scan, audit, inspect, rules, doctor
```

---

### Task 1: Toolchain, module and CLI root

**Files:**
- Create: `go.mod`, `cmd/devsweep/main.go`, `internal/cli/root.go`, `internal/cli/version.go`, `internal/cli/root_test.go`, `LICENSE` (MIT, "Chafik Ghourabi"), `.gitignore` (`/devsweep`, `/dist`)

**Interfaces:**
- Produces: `cli.Execute() int`; `cli.NewRootCmd(out io.Writer) *cobra.Command`; package var `cli.Version = "dev"` (set by `-ldflags` later).

- [ ] **Step 1: Install Go** — `brew install go`, then `go version` prints a version.
- [ ] **Step 2: Init module** — `go mod init github.com/ChafikGhourabi/devsweep`; `go get github.com/spf13/cobra gopkg.in/yaml.v3 golang.org/x/sys`.
- [ ] **Step 3: Write the failing test** `TestVersionCommand`: run root with args `["version"]` into a buffer; assert output == `"devsweep dev\n"`.
- [ ] **Step 4: Run** `go test ./internal/cli/ -run TestVersionCommand` → FAIL (undefined).
- [ ] **Step 5: Implement** root command (`Use: "devsweep"`, `SilenceUsage: true`) and `version` subcommand; `main` calls `os.Exit(cli.Execute())`.
- [ ] **Step 6: Run** `go test ./... && go build ./cmd/devsweep && GOOS=linux go build ./...` → PASS, both builds succeed.
- [ ] **Step 7: Commit** `chore: scaffold Go module and CLI root`.

### Task 2: Command runner, paths and config

**Files:**
- Create: `internal/execx/runner.go`, `internal/execx/runner_test.go`, `internal/paths/paths.go`, `internal/paths/paths_test.go`, `internal/config/config.go`, `internal/config/config_test.go`

**Interfaces:**
- Produces:
  - `type execx.Runner interface { Run(ctx context.Context, name string, args ...string) ([]byte, error); LookPath(name string) (string, error) }`
  - `type execx.OSRunner struct{ Timeout time.Duration }` (zero → 10 s); returns stdout only.
  - `type execx.FakeRunner struct { Out map[string][]byte; Err map[string]error; Missing map[string]bool; Calls []string }` — key is `name + " " + strings.Join(args, " ")`; unknown key → error `"fake: no output for <key>"`.
  - `type paths.Dirs struct{ Home, Config, State string }`; `paths.DefaultDirs(getenv func(string) string) (paths.Dirs, error)`; `paths.Expand(p, home string, getenv func(string) string) string` — expands leading `~/` and `$VAR`/`${VAR}`.
  - `type config.Config struct { ProjectRoots []string \`yaml:"project_roots"\`; TrashRetentionDays int \`yaml:"trash_retention_days"\`; StaleDays int \`yaml:"stale_days"\`; RulesDir string \`yaml:"rules_dir"\`; Ignore []string \`yaml:"ignore"\` }`; `config.Load(d paths.Dirs) (config.Config, error)`; `func (c config.Config) EffectiveRulesDir(d paths.Dirs) string`.

- [ ] **Step 1: Write failing tests**
  - `TestOSRunnerTimeout`: `OSRunner{Timeout: 100*time.Millisecond}.Run(ctx, "sleep", "2")` returns an error within 1 s.
  - `TestDefaultDirsXDG`: getenv with `HOME=/h`, `XDG_CONFIG_HOME=/x/c` → `Config == "/x/c/devsweep"`, `State == "/h/.local/state/devsweep"`.
  - `TestExpand`: `Expand("~/a b/$FOO", "/h", env{FOO:"z"}) == "/h/a b/z"`; `Expand("/abs", …) == "/abs"`.
  - `TestLoadCreatesDefault`: temp dirs; `Load` creates `config.yaml`; returned config has `TrashRetentionDays==30`, `StaleDays==90`; file contains the comment line `# devsweep configuration`.
  - `TestLoadReadsExisting`: file with `stale_days: 10` → `StaleDays==10`, `TrashRetentionDays==30` (defaults fill zero values).
- [ ] **Step 2: Run** `go test ./internal/execx ./internal/paths ./internal/config` → FAIL.
- [ ] **Step 3: Implement** the three packages per the interfaces. The default file is a commented YAML documenting every field and its default.
- [ ] **Step 4: Run** same command → PASS.
- [ ] **Step 5: Commit** `feat: add command runner, paths and config`.

### Task 3: Size engine

**Files:**
- Create: `internal/size/size.go`, `internal/size/size_unix.go` (stat helpers via `syscall.Stat_t`), `internal/size/size_test.go`

**Interfaces:**
- Produces:
  - `type size.InodeSet struct` (mutex-guarded set of `{dev, ino}`); `size.NewInodeSet() *size.InodeSet`.
  - `type size.Options struct { Exclude []string; Skip []string; Seen *InodeSet; Workers int }` — `Exclude`: absolute paths whose subtrees are not counted (used for ownership); `Skip`: absolute paths never entered (cloud dirs); `Seen` nil → private set; `Workers` 0 → `runtime.NumCPU()*2`.
  - `type size.Result struct { Bytes int64; Files int64; NewestMod time.Time; Unreadable []string }`
  - `size.Measure(root string, opt size.Options) (size.Result, error)` — error only if `root` itself can't be stat'ed; a missing root returns `os.ErrNotExist`.

Rules: `Lstat` everything; symlinks contribute their own blocks only; directories on a different `st_dev` than root are not entered; a file whose `{dev,ino}` is already in `Seen` adds 0 bytes; `NewestMod` = max mtime of regular files.

- [ ] **Step 1: Write failing tests** (fixtures in `t.TempDir()`):
  - `TestMeasureCountsAllocated`: one 1 MiB file → `Bytes >= 1<<20` and `Files == 1`.
  - `TestMeasureHardLinks`: file + hard link to it → `Bytes` equals the single-file result.
  - `TestMeasureSymlinks`: dir containing a symlink to its own parent (loop) and a symlink to a 1 MiB file outside root → returns, `Bytes < 1<<20`.
  - `TestMeasureUnreadable`: subdir chmod 000 (skip test when running as root) → no error, `Unreadable` contains that subdir path.
  - `TestMeasureExclude`: `Exclude` = one subdir holding 1 MiB → `Bytes < 1<<20`.
  - `TestMeasureSharedSeen`: two roots sharing a hard-linked file and one `Seen` set → second result's `Bytes` excludes the shared file.
  - `TestMeasureMissing`: `errors.Is(err, os.ErrNotExist)`.
- [ ] **Step 2: Run** `go test ./internal/size` → FAIL.
- [ ] **Step 3: Implement** a bounded worker-pool directory walk per the rules above.
- [ ] **Step 4: Run** `go test -race ./internal/size` → PASS.
- [ ] **Step 5: Commit** `feat: add parallel size engine with inode dedupe`.

### Task 4: Volume stats

**Files:**
- Create: `internal/volume/volume.go`, `internal/volume/statfs.go`, `internal/volume/volume_test.go`, `internal/volume/testdata/diskutil_info.plist` (capture from `diskutil info -plist /` on the owner's Mac)

**Interfaces:**
- Consumes: `execx.Runner`.
- Produces: `type volume.Stats struct { Path string; Total, Free, Used uint64; ContainerFree, Purgeable uint64; LocalSnapshots int; HasMacInfo bool }`; `volume.Get(ctx context.Context, r execx.Runner, goos, path string) (volume.Stats, error)`.

`Total/Free/Used` from `unix.Statfs` (`Free = Bavail*Bsize`). On `darwin` only: parse `APFSContainerFree` (→ `ContainerFree`) and, if present, a purgeable-space key (→ `Purgeable`, else 0) from `diskutil info -plist <path>` (use `howett.net/plist` **or** a minimal `encoding/xml` reader — implementer's choice, no cgo), and count lines starting with `com.apple.TimeMachine` in `tmutil listlocalsnapshots <path>`. Any failure of those two commands leaves `HasMacInfo=false`, never an error.

- [ ] **Step 1: Write failing tests**: `TestGetStatfs` (`Get(ctx, FakeRunner{}, "linux", t.TempDir())` → `Total > 0`, `HasMacInfo == false`); `TestGetMacInfo` (FakeRunner returns the plist fixture and two snapshot lines → `HasMacInfo`, `ContainerFree > 0`, `LocalSnapshots == 2`); `TestGetMacInfoToolFails` (FakeRunner errors → no error, `HasMacInfo == false`).
- [ ] **Step 2: Run** `go test ./internal/volume` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat: add volume stats`.

### Task 5: `scan` command

**Files:**
- Create: `internal/scan/scan.go`, `internal/scan/scan_test.go`, `internal/format/format.go`, `internal/format/format_test.go`, `internal/cli/scan.go`, `internal/cli/scan_test.go`

**Interfaces:**
- Consumes: `size.Measure`, `volume.Get`, `paths.Dirs`.
- Produces:
  - `type scan.Options struct { Root string; Depth int; Limit int; Skip []string; Runner execx.Runner; GOOS string }` (defaults: `Depth 2`, `Limit 15`).
  - `type scan.Entry struct { Path string \`json:"path"\`; Bytes int64 \`json:"bytes"\`; Depth int \`json:"depth"\` }`
  - `type scan.Report struct { Volume volume.Stats \`json:"volume"\`; Top []scan.Entry \`json:"top"\`; Unreadable []string \`json:"unreadable"\` }`
  - `scan.Run(ctx context.Context, o scan.Options) (scan.Report, error)` — measures each child of `Root` (hidden dirs included), keeps the `Limit` largest, then recurses into each kept dir until `Depth`; `Top` is ordered depth-first, largest first; one shared `InodeSet` across the whole scan.
  - `scan.DefaultSkip(home string) []string` → the two cloud-storage paths from Global Constraints.
  - `format.Bytes(n int64) string` (`26_300_000_000 → "~26.3 GB"`, `0 → "~0 B"`, `999 → "~999 B"`, `1_500 → "~1.5 kB"`); `format.Age(d time.Duration) string` (`"3d"`, `"5mo"`, `"2y"`; < 1 day → `"today"`).
- CLI: `devsweep scan [path] [--depth N] [--limit N] [--json]`; default path = home. Text output: a volume line (`Macintosh HD  460.0 GB total · 51.0 GB free · container free 54.4 GB · 1 local snapshot`), then an indented table of `Top`, then `Not readable: N folders (run with --json to list)` when non-empty.

- [ ] **Step 1: Write failing tests**: `TestFormatBytes`, `TestFormatAge` (values above); `TestScanOrdersAndLimits` (fixture with dirs of 3/2/1 MiB, `Limit 2`, `Depth 1` → two entries, 3 MiB first); `TestScanSkipsCloud` (fixture `Library/CloudStorage/big` 2 MiB, `Skip` from `DefaultSkip` → path absent from `Top`); `TestScanDotfiles` (`.cache` dir appears — the zsh `~/.[!.]*` failure); `TestScanCmdJSON` (`scan <fixture> --json` output unmarshals into `scan.Report`).
- [ ] **Step 2: Run** `go test ./internal/scan ./internal/format ./internal/cli` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS; then manually `go run ./cmd/devsweep scan` on the owner's Mac and compare the top 3 sizes with `du -sh` on those paths (within ~5%).
- [ ] **Step 5: Commit** `feat: add scan command`.

### Task 6: Rules model, loading and path resolution

**Files:**
- Create: `internal/rules/rule.go`, `internal/rules/load.go`, `internal/rules/resolve.go`, `internal/rules/rules_test.go`, `internal/rules/builtin/.keep`

**Interfaces:**
- Consumes: `execx.Runner`, `paths.Expand`.
- Produces:
  - `type rules.Risk string` with consts `Safe = "safe"`, `Review = "review"`, `Backup = "backup"`.
  - `type rules.PathSpec struct { Path string; Command []string; OS []string }` — YAML accepts either a plain string (`"~/.cache/uv"`) or a map `{path: …, command: [...], os: [darwin]}`.
  - `type rules.CleanSpec struct { Command []string \`yaml:"command"\` }`
  - `type rules.BusySpec struct { Processes []string \`yaml:"processes"\`; Ports []int \`yaml:"ports"\` }`
  - `type rules.Rule struct { ID, Name, Category string; Platforms []string; Risk Risk; Paths []PathSpec; EachChild bool \`yaml:"each_child"\`; MinAgeDays int \`yaml:"min_age_days"\`; Clean CleanSpec; Busy BusySpec; Notes string; Source string \`yaml:"-"\` }` (yaml keys lower-case of field names).
  - `func (r rules.Rule) Validate() error` — non-empty `ID` matching `^[a-z0-9][a-z0-9-]*$`, `Name`, `Category`, ≥1 path, `Risk` one of the three, platforms ⊆ {darwin, linux}.
  - `func (r rules.Rule) AppliesTo(goos string) bool`
  - `rules.LoadBuiltin() ([]rules.Rule, error)` (`//go:embed builtin/*.yaml`; a file may hold several rules as a YAML list), `rules.LoadDir(dir string) ([]rules.Rule, error)` (missing dir → nil, nil), `rules.Merge(builtin, user []rules.Rule) []rules.Rule` (user replaces builtin with the same ID; result sorted by Category then ID). `Source` = `"builtin"` or the user file path.
  - `rules.Resolve(ctx context.Context, r rules.Rule, run execx.Runner, goos, home string, getenv func(string) string) []string` — for each `PathSpec` applying to `goos`: if `Command` set and its binary is found, run it, take the first non-empty trimmed line, accept it only if it is an absolute path that exists; otherwise use `Path` (expanded, then `filepath.Glob`). Return existing absolute paths, de-duplicated, in order.

- [ ] **Step 1: Write failing tests**
  - `TestPathSpecYAML`: list mixing a string and a map unmarshals into two `PathSpec`s.
  - `TestValidate`: table — valid rule passes; bad ID `"UV cache"`, risk `"maybe"`, platform `"windows"`, zero paths each fail.
  - `TestMergeOverrides`: user rule with builtin's ID replaces it; `Source` is the user file.
  - `TestResolveCommandPath`: FakeRunner `uv cache dir` → existing temp dir → returned.
  - `TestResolveCommandFailureFallsBack`: FakeRunner error (and, separately, output `"Writing error result bundle to /var/…"`) → static path returned.
  - `TestResolveSpacesAndMissing`: static `"~/Library/Application Support/X"` existing in fake home → returned; a missing path → not returned; glob `"~/.claude/projects/*observer-sessions"` matches.
  - `TestResolveOSFilter`: PathSpec with `os: [linux]` ignored for `darwin`.
- [ ] **Step 2: Run** `go test ./internal/rules` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat: add rules model, loader and resolver`.

### Task 7: Busy checker and audit engine

**Files:**
- Create: `internal/busy/busy.go`, `internal/busy/busy_test.go`, `internal/audit/audit.go`, `internal/audit/audit_test.go`

**Interfaces:**
- Consumes: `rules.*`, `size.Measure`, `size.InodeSet`, `execx.Runner`.
- Produces:
  - `type busy.Checker struct{ Runner execx.Runner }`; `func (c busy.Checker) Check(ctx context.Context, s rules.BusySpec) (busy bool, reason string)` — process match = case-sensitive substring of any line of `ps -A -o args=`; port match = non-empty output of `lsof -nP -iTCP:<port> -sTCP:LISTEN -t`; reason like `"process matching \"worker-service\" is running"` / `"port 37777 is in use"`; missing `lsof`/`ps` → not busy.
  - `type audit.Env struct { Home, GOOS string; Getenv func(string) string; Runner execx.Runner; Busy interface{ Check(context.Context, rules.BusySpec) (bool, string) }; Now time.Time; Ignore []string }`
  - `type audit.Item struct { ID, RuleID, Name, Category string; Risk rules.Risk; Paths []string; Bytes int64; NewestMod time.Time; Clean []string; Busy bool; BusyReason string; Notes string; Unreadable []string }` (JSON tags snake_case)
  - `type audit.Skip struct { RuleID, Reason string }`
  - `type audit.Report struct { Items []audit.Item; Totals map[rules.Risk]int64; Skipped []audit.Skip }`
  - `audit.Run(ctx context.Context, rs []rules.Rule, env audit.Env) audit.Report`

Algorithm (the part the tests don't fully determine):
1. For each rule applying to `env.GOOS`, `Resolve` its paths; none → `Skip{reason: "not found"}`. Paths under any `Ignore` entry are dropped.
2. Targets: a normal rule gives one item over all its paths (ID = rule ID). An `each_child` rule gives one item per immediate child directory of each path (ID = `ruleID + "/" + childName`, Name = `Name + ": " + childName`).
3. Ownership: a path is owned by the target whose path is the longest prefix-at-separator match; every target's measurement excludes descendants owned by other targets; an each_child child exactly equal to another target's path is dropped.
4. Measure all targets with one shared `InodeSet`, largest-path-first order irrelevant (dedupe makes first-come win; acceptable).
5. Drop each_child items with `MinAgeDays > 0` whose `NewestMod` is newer than `Now - MinAgeDays`; drop items of 0 bytes.
6. Busy check once per rule; copy to its items.
7. Sort items by Category, then Bytes desc; `Totals` sums `Bytes` per risk.

- [ ] **Step 1: Write failing tests** (fake home in temp dir, FakeRunner, stub busy):
  - `TestBusyProcessAndPort`: FakeRunner `ps -A -o args=` contains `bun …/worker-service.cjs --daemon` → busy with reason mentioning `worker-service`; `lsof … :37777 …` returns `"7193\n"` → busy for port; missing `lsof` → not busy.
  - `TestAuditOwnershipNoDoubleCount`: rule A path `~/.gradle` (2 MiB total), rule B path `~/.gradle/caches` (1.5 MiB) → A.Bytes ≈ 0.5 MiB, B ≈ 1.5 MiB, Totals equal the dir size (± block rounding).
  - `TestAuditEachChildExcludesOwned`: each_child rule on `~/.cache` with children `uv`, `codacy`; separate rule owns `~/.cache/uv` → each_child items contain only `…/codacy`.
  - `TestAuditMinAge`: each_child rule `min_age_days: 30`; child A mtime 40 days ago, child B today → only A.
  - `TestAuditSharedInodes`: two rules whose dirs hard-link the same 1 MiB file → sum of Bytes ≈ 1 MiB.
  - `TestAuditSkipsMissingAndOtherOS`: rule with missing path → in `Skipped` with `"not found"`; rule with `platforms: [linux]` on darwin → absent.
  - `TestAuditBusyCopied`: stub busy returns true → item has `Busy` and reason.
- [ ] **Step 2: Run** `go test ./internal/busy ./internal/audit` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/busy ./internal/audit` → PASS.
- [ ] **Step 5: Commit** `feat: add busy checker and audit engine`.

### Task 8: Built-in rule set

**Files:**
- Create: `internal/rules/builtin/apple.yaml`, `android.yaml`, `packages.yaml`, `editors.yaml`, `ai-tools.yaml`, `generic.yaml`; `internal/rules/builtin_test.go`

**Interfaces:**
- Consumes: rule schema from Task 6.
- Produces: the rules below, loaded by `LoadBuiltin()`. Categories exactly: `apple`, `android`, `package-caches`, `editors`, `ai-tools`, `other`.

| id | risk | paths (darwin / linux) | clean | busy / notes |
|---|---|---|---|---|
| xcode-derived-data | safe | `~/Library/Developer/Xcode/DerivedData` (darwin) | — | Rebuilt on next build |
| xcode-archives | review | `~/Library/Developer/Xcode/Archives` (darwin) | — | Needed to re-symbolicate old releases |
| xcode-device-support | review, each_child | `~/Library/Developer/Xcode/iOS DeviceSupport`, `~/Library/Developer/Xcode/watchOS DeviceSupport` (darwin) | — | Re-created when that device connects |
| coresimulator-caches | safe | `~/Library/Developer/CoreSimulator/Caches` (darwin) | — | |
| gradle-caches | safe | `~/.gradle/caches` | — | Re-downloaded on next build |
| gradle-wrapper-dists | safe | `~/.gradle/wrapper/dists` | — | |
| android-system-images | review | `~/Library/Android/sdk/system-images` (darwin), `~/Android/Sdk/system-images` (linux) | — | Emulators using them stop booting |
| uv-cache | safe | cmd `uv cache dir`; `~/.cache/uv`; `~/Library/Caches/uv` (darwin) | `uv cache prune` | proc `uv ` |
| pip-cache | safe | cmd `pip3 cache dir`; `~/Library/Caches/pip` (darwin); `~/.cache/pip` (linux) | `pip3 cache purge` | |
| npm-cache | safe | `~/.npm/_cacache` | `npm cache clean --force` | |
| pnpm-store | safe | cmd `pnpm store path`; `~/Library/pnpm/store` (darwin); `~/.local/share/pnpm/store` (linux) | `pnpm store prune` | |
| yarn-cache | safe | cmd `yarn cache dir`; `~/Library/Caches/Yarn` (darwin); `~/.cache/yarn` (linux) | `yarn cache clean` | |
| bun-cache | safe | `~/.bun/install/cache` | `bun pm cache rm` | |
| homebrew-cache | safe | cmd `brew --cache`; `~/Library/Caches/Homebrew` (darwin); `~/.cache/Homebrew` (linux) | `brew cleanup -s` | |
| cargo-registry | safe | `~/.cargo/registry/cache`, `~/.cargo/registry/src` | — | |
| go-build-cache | safe | cmd `go env GOCACHE`; `~/Library/Caches/go-build` (darwin); `~/.cache/go-build` (linux) | `go clean -cache` | |
| go-mod-cache | safe | cmd `go env GOMODCACHE`; `~/go/pkg/mod` | `go clean -modcache` | |
| cocoapods-cache | safe | `~/Library/Caches/CocoaPods` (darwin) | `pod cache clean --all` | |
| conda-pkgs | safe | `~/miniconda3/pkgs`, `~/anaconda3/pkgs`, `~/opt/miniconda3/pkgs` | `conda clean -a -y` | |
| vscode-cache | safe | `~/Library/Application Support/Code/{Cache,CachedData,CachedExtensionVSIXs,logs}` (darwin, 4 entries); `~/.config/Code/…` same 4 (linux) | — | proc `Code Helper` (darwin), `/code` (linux) |
| cursor-cache | safe | as vscode with `Cursor` | — | proc `Cursor Helper` |
| jetbrains-cache | safe | `~/Library/Caches/JetBrains`, `~/Library/Logs/JetBrains` (darwin); `~/.cache/JetBrains` (linux) | — | |
| claude-mem | backup | `~/.claude-mem`, `~/.claude/projects/*claude-mem-observer-sessions` | — | proc `worker-service`, port 37777; notes "Stop it first: npx claude-mem stop" |
| claude-projects | backup, each_child, min_age_days 30 | `~/.claude/projects` | — | Claude Code session transcripts |
| claude-desktop-vm | review | `~/Library/Application Support/Claude/vm_bundles` (darwin) | — | proc `Claude.app`; re-downloaded when needed |
| unknown-cache | review, each_child | `~/.cache` | — | Unknown tool cache — check before deleting |

- [ ] **Step 1: Write failing tests**: `TestBuiltinValid` (every builtin rule `Validate()`s, IDs unique, categories in the allowed set); `TestBuiltinFakeHome` (fake home with `.cache/uv`, `.cache/codacy`, `.gradle/caches`, `.claude-mem`, `.claude/projects/-Users-x--claude-mem-observer-sessions`, `.claude/projects/old-proj` (mtime 40 days ago); FakeRunner with every command binary `Missing`; `audit.Run` on darwin → items with IDs `uv-cache`, `unknown-cache/codacy`, `gradle-caches`, `claude-mem`, `claude-projects/old-proj`; no item for the observer dir under `claude-projects`).
- [ ] **Step 2: Run** `go test ./internal/rules` → FAIL.
- [ ] **Step 3: Write the YAML files** per the table.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat: add built-in rule set`.

### Task 9: `audit`, `inspect`, `rules list` and `doctor` commands

**Files:**
- Create: `internal/cli/env.go` (builds `audit.Env` and merged rules from real OS + config), `internal/cli/audit.go`, `internal/cli/inspect.go`, `internal/cli/rules.go`, `internal/cli/doctor.go`, `internal/cli/audit_test.go`; Modify: `internal/format/format.go` (table helper), `README.md`

**Interfaces:**
- Consumes: `config.Load`, `rules.LoadBuiltin/LoadDir/Merge`, `audit.Run`, `busy.Checker`, `format.*`.
- Produces: `cli.NewRootCmd` gains an internal option for tests to inject `audit.Env` and rules: `cli.NewRootCmdWith(out io.Writer, deps cli.Deps) *cobra.Command` where `type cli.Deps struct { Env *audit.Env; Rules []rules.Rule; Dirs *paths.Dirs }` (nil fields → real ones).

Behaviour:
- `audit [--category C] [--json]`: grouped by category heading; columns `RISK  NAME  SIZE  AGE  HOW`; `HOW` = clean command joined, or `delete` when none, or `in use: <reason>` when busy; footer `safe ~X · review ~Y · backup ~Z (backup items move to trash; they free space only when purged)`. JSON = `audit.Report`.
- `inspect <id|category>`: for a matching item ID, rule ID (all its items) or category — print name, risk, why (Notes), every path, size, newest modification, clean method, busy state, unreadable paths, rule source. Unknown → exit code 1 and `no rule, item or category "<x>"; see devsweep rules list`.
- `rules list [--all]`: rules applying to this OS (all with `--all`): `ID  CATEGORY  RISK  SOURCE`.
- `doctor`: OS + arch, config path (and whether it exists), state dir, rules loaded (builtin/user counts, any validation errors from user rules — invalid user rules are skipped with a warning, never fatal), and for each external tool used by rules (`xcrun`, `docker`, `uv`, `pip3`, `npm`, `pnpm`, `yarn`, `bun`, `brew`, `go`, `pod`, `conda`, `ps`, `lsof`, `diskutil`, `tmutil`): found path or "not found". Notes "Full Disk Access: not required; protected folders are skipped".

- [ ] **Step 1: Write failing tests** using `NewRootCmdWith` and a fake home: `TestAuditText` (output contains `package-caches` heading, `uv cache`, `uv cache prune`, and the footer prefix `safe ~`); `TestAuditJSON` (unmarshals to `audit.Report` with ≥1 item); `TestAuditCategoryFilter`; `TestInspectByID` (contains every resolved path); `TestInspectUnknownExit1`; `TestRulesList` (contains `uv-cache` and `builtin`); `TestDoctorInvalidUserRule` (user rules dir with a rule of risk `maybe` → doctor output contains `skipped` and the file name, exit 0).
- [ ] **Step 2: Run** `go test ./internal/cli` → FAIL.
- [ ] **Step 3: Implement**; update `README.md` with install-from-source (`go install github.com/ChafikGhourabi/devsweep/cmd/devsweep@latest`), the five commands, a sample `audit` output, and a "Adding a rule" section showing one YAML rule and where user rules live.
- [ ] **Step 4: Run** `go vet ./... && go test -race ./... && CGO_ENABLED=0 go build ./cmd/devsweep && GOOS=linux go build ./...` → all PASS.
- [ ] **Step 5: Real-machine check** on the owner's Mac: `./devsweep doctor`, `./devsweep scan`, `./devsweep audit`, `./devsweep inspect uv-cache`. Expected: completes in under a minute, no panics, `uv-cache` and `gradle-caches` sizes within ~5% of `du -sh` on the same paths, nothing on disk changed (`git status` clean, no files outside `~/.config/devsweep`).
- [ ] **Step 6: Commit** `feat: add audit, inspect, rules and doctor commands` and push `main`.
