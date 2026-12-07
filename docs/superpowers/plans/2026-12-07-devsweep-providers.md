# devsweep providers (simulators, runtimes, Android emulators, Docker, stale projects) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make `devsweep audit` / `inspect` show the space held by tools with structured state (Xcode simulators and runtimes, Android emulators, Docker, stale project build folders), still without deleting anything.

**Architecture:** A `Provider` interface in `internal/audit` returns *candidates*. Candidates with paths join the existing audit targets, so path ownership, ignore, hard-link dedupe and unreadable reporting apply unchanged. Candidates without local paths (Docker, simulator runtimes) carry the size the tool reports. Each provider lives in its own package under `internal/providers/` and talks to tools only through `execx.Runner`, so every provider is tested from recorded JSON fixtures.

**Tech Stack:** Go (go.mod `go 1.27.4`), standard library, existing internal packages. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-11-30-devsweep-design.md`: "Rules → Built-in providers", "Initial rule set (v1)", "Resolved after builder review" items 4–7. Follow-ups that touch this plan: `docs/superpowers/followups/2026-11-30-readonly-core-followups.md` (cloud-folder scope, busy matching, stable item IDs).

## Global Constraints

Everything in plan 1's Global Constraints still holds (`docs/superpowers/plans/2026-11-30-devsweep-readonly-core.md`). In particular: nothing is deleted or moved; no network; a missing or failing tool skips its provider and is never fatal; unreadable folders are reported; never walk `~/Library/CloudStorage` or `~/Library/Mobile Documents`; external commands only through `execx.Runner` (10 s timeout, neutral cwd).

New for this plan:
- Provider IDs exactly: `xcode-simulators`, `xcode-runtimes`, `android-avds`, `docker`, `stale-projects`. Every candidate ID is `<provider-id>/<suffix>`; suffixes are stable across runs (UDIDs, runtime identifiers, AVD names, Docker volume names, project paths relative to home).
- Categories: simulators and runtimes `apple`; AVDs `android`; Docker `docker`; stale projects `projects`.
- darwin-only providers: `xcode-simulators`, `xcode-runtimes`. The others run on darwin and linux.
- A path candidate's every path must be inside the provider's declared scope root (listed per task). Anything outside it is dropped, never measured.
- Busy detection inside providers uses exact matches (state fields, exact argv tokens), never a substring of a whole command line.
- Test fixtures are synthetic: no real project, container, image or volume names from the owner's machine (public repo).
- Skip reasons a provider can produce: `not found` (tool or folder missing; counted in "N rules not applicable here"), `not running` (Docker daemon down), `error: <short message>`, `empty`.

## Review Focus

1. **Tool present but unusable:** `xcrun` exists with only Command Line Tools (no Xcode, so `simctl` fails), or the `docker` CLI exists but the daemon is stopped (the case on the owner's Mac today). Expect a clean skip (`not found` / `not running`), never an error exit. Tested in Tasks 3 and 5.
2. **Tool prints JSON in an unexpected shape:** missing keys, empty maps, sizes like `0B` or `1.297GB`. Expect a skip with `error: …` or zero-sized entries dropped, never a panic. Tested in Tasks 3, 4 and 5.
3. **Paths outside scope:** a simulator `dataPath` or AVD `path=` pointing outside its scope root (symlinked or edited `.ini`). Expect the candidate to be dropped. Tested in Tasks 3 and 4.
4. **Big or odd project trees:** symlink loops, very deep `node_modules`, monorepos with nested `package.json`, folders inside cloud storage. Expect a bounded walk with no symlink following, nested projects reported once, and cloud folders untouched. Tested in Task 6.
5. **Provider and rule overlap:** a stale project's `node_modules` that a user rule also covers, or an ignored path inside a provider candidate. Expect it counted once and ignore honoured. Tested in Task 1.

---

## File structure

```
internal/audit/provider.go            Provider, ProviderInfo, Candidate, ErrNotFound, ErrNotRunning
internal/audit/audit.go               Run gains provider handling (modify)
internal/providers/xcode/simulators.go    xcode-simulators provider
internal/providers/xcode/runtimes.go      xcode-runtimes provider
internal/providers/xcode/testdata/*.json  synthetic simctl output
internal/providers/android/avds.go        android-avds provider
internal/providers/docker/docker.go       docker provider
internal/providers/docker/size.go         ParseSize for Docker's "1.297GB"-style strings
internal/providers/docker/testdata/*.json synthetic docker output
internal/providers/projects/stale.go      stale-projects provider
internal/providers/registry.go            Builtin(cfg, dirs) []audit.Provider
internal/cli/*.go                         wiring, rules list, inspect, doctor (modify)
```

---

### Task 1: Provider interface in the audit engine

**Files:**
- Create: `internal/audit/provider.go`, `internal/audit/provider_test.go`
- Modify: `internal/audit/audit.go`

**Interfaces:**
- Consumes: existing `audit.Run`, `audit.Env`, `rules.Risk`, `size.Measure`.
- Produces:
  ```go
  type ProviderInfo struct {
      ID, Name, Category string
      Platforms []string // empty = all
      Tools     []string // external commands it uses, for doctor
      Notes     string
  }
  type Candidate struct {
      Suffix     string     // item ID = Info.ID + "/" + Suffix
      Name       string
      Risk       rules.Risk
      Paths      []string   // measured by Run (ownership applies) when non-empty
      Bytes      int64      // tool-reported size, used only when Paths is empty
      NewestMod  time.Time  // optional, for reported items
      Clean      []string
      Notes      string
      Busy       bool
      BusyReason string
  }
  type Provider interface {
      Info() ProviderInfo
      Collect(ctx context.Context, env Env) ([]Candidate, error)
  }
  var ErrNotFound = errors.New("not found")
  var ErrNotRunning = errors.New("not running")
  func (i ProviderInfo) AppliesTo(goos string) bool
  ```
  `Env` gains `Providers []Provider`.

Behaviour of `Run` with providers. This is the part the tests don't fully pin down:
1. Providers are collected after rules are resolved and before targets are measured. Skip providers whose `Info().AppliesTo(env.GOOS)` is false, silently.
2. A `Collect` error becomes `Skip{RuleID: info.ID, Category: info.Category, Reason: r}` with `r` = `not found` for `ErrNotFound`, `not running` for `ErrNotRunning`, else `error: ` + `err.Error()`. No candidates and no error gives `empty`.
3. Path candidates: drop paths under `env.Ignore`. If none are left, drop the candidate. Otherwise append a target whose synthetic rule has `ID = info.ID`, `Category = info.Category`, `Risk = c.Risk`, `Clean.Command = c.Clean`, `Notes = c.Notes`; target `id = info.ID+"/"+c.Suffix`, `name = c.Name`. Carry `Busy`/`BusyReason` onto the item. Ownership exclusion, first-wins same-path, ignore-subpath exclusion and the `files == 0` drop apply exactly as for rules.
4. Reported candidates (no Paths): append directly as items when `Bytes > 0`, with `Paths: []`, `Unreadable: []`.
5. A provider whose candidates all end up dropped records `empty`, the same as a rule.
6. Totals, sorting and the item JSON shape are unchanged.

- [ ] **Step 1: Write the failing tests** with a `fakeProvider` (in the test file):
  - `TestProviderPathCandidateMeasured`: a candidate with one 1 MiB dir → an item with ID `fake/one`, category and risk from Info/candidate, Bytes ≈ 1 MiB.
  - `TestProviderReportedCandidate`: no Paths, `Bytes: 5<<20` → an item with that Bytes, `Paths` `[]`, counted in Totals.
  - `TestProviderOwnershipWithRule`: a rule owns `~/proj/node_modules/.cache`, and a provider candidate has `~/proj/node_modules` → the candidate excludes the rule's part, Totals equals the dir size.
  - `TestProviderIgnoreHonoured`: candidate path inside `Env.Ignore` → no item; ignored subpath → excluded from Bytes.
  - `TestProviderErrorsBecomeSkips`: table of `ErrNotFound` → `not found`, `ErrNotRunning` → `not running`, `errors.New("boom")` → `error: boom`, no candidates → `empty`.
  - `TestProviderOtherOSSilent`: `Platforms: []string{"linux"}` on darwin → no item, no skip.
  - `TestProviderBusyCarried`: `Busy: true, BusyReason: "booted"` → item busy with that reason.
- [ ] **Step 2: Run** `go test ./internal/audit` → FAIL.
- [ ] **Step 3: Implement** `provider.go` and the `Run` changes. Refactor `target` to carry its own busy fields rather than special-casing providers in the busy loop.
- [ ] **Step 4: Run** `go test -race ./internal/audit` → PASS, then the full gate.
- [ ] **Step 5: Commit** `feat(audit): add provider interface for tools with structured state`.

### Task 2: CLI awareness of providers

**Files:**
- Create: `internal/providers/registry.go`, `internal/providers/registry_test.go`
- Modify: `internal/cli/env.go`, `internal/cli/rules.go`, `internal/cli/inspect.go`, `internal/cli/doctor.go`, `internal/cli/audit_test.go`

**Interfaces:**
- Consumes: `audit.Provider`, `config.Config`, `paths.Dirs`.
- Produces:
  - `providers.Builtin(cfg config.Config, dirs paths.Dirs) []audit.Provider`. In this task it returns an empty slice. Tasks 3–6 append to it.
  - `cli.Deps` gains `Providers []audit.Provider` (nil → `providers.Builtin(...)`; tests pass an empty non-nil slice or fakes). When `Deps.Env` is injected, its `Providers` field is overwritten by the resolved providers.
  - The `state` struct gains `Config config.Config`.

Behaviour:
- `rules list` also lists providers applying to this OS (all with `--all`), with `RISK` = `mixed` and `SOURCE` = `provider`, sorted with rules by category then ID.
- `inspect <provider-id>` lists that provider's items (already works through `RuleID`). If it produced none, print `Name (id)`, category, `provider`, notes, then its skip reasons, exit 0 (extend `printSkipped`).
- `doctor` prints a `providers:` section: one line per provider, `id  tools: xcrun ✓, git ✗`, using `LookPath` through the runner. Append every provider's `Tools` to the tool list, de-duplicated.

- [ ] **Step 1: Write failing tests**: `TestRulesListShowsProviders` (fake provider → row with `provider`); `TestInspectProviderSkipped` (provider returning `ErrNotRunning` → output has `not running`, exit 0); `TestDoctorListsProviders`; `TestBuiltinEmptyForNow` (registry returns a non-nil empty slice).
- [ ] **Step 2: Run** `go test ./internal/cli ./internal/providers` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS, then the full gate.
- [ ] **Step 5: Commit** `feat(cli): list, inspect and doctor providers`.

### Task 3: Xcode simulators and runtimes (darwin)

**Files:**
- Create: `internal/providers/xcode/simulators.go`, `internal/providers/xcode/runtimes.go`, `internal/providers/xcode/xcode_test.go`, `internal/providers/xcode/testdata/devices.json`, `internal/providers/xcode/testdata/runtimes.json`
- Modify: `internal/providers/registry.go` (append both providers)

**Interfaces:**
- Consumes: `audit.Provider`, `audit.Env` (Runner, Home), `rules.Safe/Review`.
- Produces: `xcode.NewSimulators() audit.Provider` (ID `xcode-simulators`, Tools `["xcrun"]`, Platforms `["darwin"]`) and `xcode.NewRuntimes() audit.Provider` (ID `xcode-runtimes`, same tools and platform).

Data (exact shapes on Xcode 26, from the owner's Mac; build the fixtures synthetically from these):
- `xcrun simctl list -j devices` → `{"devices": {"<runtime-id>": [ {"udid","name","state","isAvailable","dataPath","dataPathSize","logPath","deviceTypeIdentifier", "availabilityError"?} ]}}`. Runtime keys look like `com.apple.CoreSimulator.SimRuntime.iOS-26-5`.
- `xcrun simctl runtime list -j` → `{"<uuid>": {"identifier","runtimeIdentifier","version","build","platformIdentifier","sizeBytes","deletable","lastUsedAt","state","path",…}}`.

Simulators behaviour:
- Scope root: `~/Library/Developer/CoreSimulator/Devices`. A device's path is `filepath.Dir(dataPath)` and must be a direct child of the scope root, else it is dropped.
- All devices with `isAvailable == false` → ONE candidate, suffix `unavailable`, name `Simulators on removed runtimes (N)`, risk `safe`, Paths = their device dirs, Clean `["xcrun","simctl","delete","unavailable"]`, notes `Their runtime is gone; they can never boot again`.
- Each available device → candidate suffix = UDID, name `Simulator: <name> (<runtime label>)` where the runtime key `…SimRuntime.iOS-26-5` becomes `iOS 26.5`, risk `review`, Clean `["xcrun","simctl","delete","<udid>"]`, notes `Apps and data installed on this simulator are lost`, Busy when `state == "Booted"` (reason `simulator is booted`).
- `xcrun` missing (LookPath) → `ErrNotFound`; `simctl` exits non-zero → `ErrNotFound` (Command Line Tools without Xcode); bad JSON → error.

Runtimes behaviour:
- One reported candidate per runtime with `deletable == true` and `sizeBytes > 0`. Suffix = `identifier`; name `Simulator runtime <platform> <version>`, where platform is from `runtimeIdentifier` (`…SimRuntime.iOS-26-5` → `iOS`); Bytes = `sizeBytes`; risk `review`; Clean `["xcrun","simctl","runtime","delete","<identifier>"]`; notes `Re-download from Xcode › Settings › Components`.
- Busy when any device from the devices list on the same runtime key is `Booted`: run `simctl list -j devices` too, and if that fails, assume not busy.

- [ ] **Step 1: Write failing tests** (FakeRunner + fake home with matching device dirs):
  - `TestSimulatorsUnavailableGrouped` (2 unavailable → one `xcode-simulators/unavailable` candidate with 2 paths, risk safe).
  - `TestSimulatorsAvailablePerDevice` (name label `iOS 26.5`, booted → busy).
  - `TestSimulatorsOutOfScopeDropped` (dataPath under `/tmp/x` → no candidate).
  - `TestSimulatorsNoXcode` (LookPath missing → ErrNotFound; simctl error → ErrNotFound).
  - `TestSimulatorsBadJSON` (→ non-sentinel error).
  - `TestRuntimesReported` (deletable only, Bytes from sizeBytes, label `Simulator runtime iOS 26.5`).
  - `TestRuntimesBusyWhenDeviceBooted`.
- [ ] **Step 2: Run** `go test ./internal/providers/xcode` → FAIL.
- [ ] **Step 3: Implement**, and append both providers in `registry.go`.
- [ ] **Step 4: Run** → PASS, then the full gate.
- [ ] **Step 5: Commit** `feat(providers): add Xcode simulators and runtimes`.

### Task 4: Android emulators

**Files:**
- Create: `internal/providers/android/avds.go`, `internal/providers/android/avds_test.go`
- Modify: `internal/providers/registry.go`

**Interfaces:**
- Produces: `android.NewAVDs() audit.Provider` (ID `android-avds`, category `android`, Tools `["ps"]`, all platforms).

Behaviour:
- Scope root: `~/.android/avd` (or `$ANDROID_AVD_HOME` when set, via `env.Getenv`). Missing → `ErrNotFound`.
- For each `<Name>.ini` in the scope root, read `path=` (fallback: `path.rel=` joined to `~/.android`). The AVD dir must exist and be inside the scope root, else it is dropped. Candidate suffix = `<Name>`, name `Android emulator <Name> (<target>)` using `target=` from the ini (omit the parentheses when absent), risk `review`, Paths = `[avd dir]`, Clean `["avdmanager","delete","avd","-n","<Name>"]`, notes `Snapshots and installed apps are lost; recreate it in Device Manager`.
- Busy: run `ps -A -o args=` once; an AVD is busy when some line's whitespace-split fields contain `-avd` immediately followed by exactly `<Name>` (reason `emulator is running`). `ps` failing → not busy.

- [ ] **Step 1: Write failing tests**: `TestAVDsFromIni` (two AVDs, names and targets); `TestAVDOutOfScopeDropped` (`path=/tmp/elsewhere.avd`); `TestAVDBusyExactName` (`-avd Pixel_9` running → `Pixel_9` busy, `Pixel_9_Pro` not busy); `TestAVDHomeOverride`; `TestAVDsMissingDir` → ErrNotFound.
- [ ] **Step 2: Run** `go test ./internal/providers/android` → FAIL.
- [ ] **Step 3: Implement**, and register.
- [ ] **Step 4: Run** → PASS, then the full gate.
- [ ] **Step 5: Commit** `feat(providers): add Android emulators`.

### Task 5: Docker

**Files:**
- Create: `internal/providers/docker/docker.go`, `internal/providers/docker/size.go`, `internal/providers/docker/docker_test.go`, `internal/providers/docker/testdata/df.jsonl`, `internal/providers/docker/testdata/df_v.json`
- Modify: `internal/providers/registry.go`

**Interfaces:**
- Produces: `docker.New() audit.Provider` (ID `docker`, category `docker`, Tools `["docker"]`, all platforms); `docker.ParseSize(s string) (int64, error)`.

Data (exact shapes from Docker 29 via OrbStack on the owner's Mac; build synthetic fixtures from these):
- `docker system df --format '{{json .}}'` → one JSON object per line: `{"Type":"Images"|"Containers"|"Local Volumes"|"Build Cache","TotalCount":"194","Active":"36","Size":"30.27GB","Reclaimable":"19.05GB (62%)"}`.
- `docker system df -v --format '{{json .}}'` → one object `{"Images":[{"Repository","Tag","ID","Size","SharedSize","UniqueSize","Containers":"0",…}], "Containers":[{"Names","Image","State":"exited"|"running"|…,"Size",…}], "Volumes":[{"Name","Links":"0","Size","Driver",…}], "BuildCache":[…]}`. All counts and sizes are strings.

`ParseSize`: decimal units as Docker prints them: `B`, `kB`, `MB`, `GB`, `TB` (×1000). A trailing ` (62%)` is ignored. `0B` → 0. Anything else → error.

Behaviour:
- `docker` missing → `ErrNotFound`. `docker info --format '{{.ServerVersion}}'` failing → `ErrNotRunning`.
- Reported candidates (all `Paths` empty), each emitted only when Bytes > 0:
  - `build-cache`: Bytes = the Reclaimable of the `Build Cache` line; risk `safe`; Clean `["docker","builder","prune","-f"]`; name `Docker build cache`.
  - `dangling-images`: Bytes = sum of `UniqueSize` over images with `Repository == "<none>"` and `Containers == "0"`; risk `safe`; Clean `["docker","image","prune","-f"]`; name `Docker untagged images (N)`.
  - `unused-images`: same sum over tagged images with `Containers == "0"`; risk `review`; Clean `["docker","image","prune","-a","-f"]`; name `Docker unused images (N)`; notes `Pulled again or rebuilt when next needed`.
  - `stopped-containers`: Bytes = sum of `Size` over containers whose `State != "running"`; risk `review`; Clean `["docker","container","prune","-f"]`; name `Docker stopped containers (N)`.
  - `volume/<Name>` for each volume with `Links == "0"`: Bytes = Size; risk `backup`; Clean `[]`; name `Docker volume <Name>`; notes `Not used by any container; exported to the trash before removal`.
- A size string that won't parse makes that entry count 0 and is never fatal. Invalid JSON for a whole command → `error: …`.

- [ ] **Step 1: Write failing tests**: `TestParseSize` (`"0B"`, `"10.32kB"`=10320, `"1.297GB"`=1297000000, `"19.05GB (62%)"`, `"3.49kB"`, bad `"12 parsecs"` → error); `TestDockerCandidates` (fixtures → the five kinds with exact Bytes); `TestDockerNotRunning` (`docker info` error → ErrNotRunning); `TestDockerMissing`; `TestDockerZeroOmitted`; `TestDockerBadJSON`.
- [ ] **Step 2: Run** `go test ./internal/providers/docker` → FAIL.
- [ ] **Step 3: Implement**, and register.
- [ ] **Step 4: Run** → PASS, then the full gate.
- [ ] **Step 5: Commit** `feat(providers): add Docker`.

### Task 6: Stale project build folders

**Files:**
- Create: `internal/providers/projects/stale.go`, `internal/providers/projects/stale_test.go`
- Modify: `internal/providers/registry.go`

**Interfaces:**
- Consumes: `config.Config.ProjectRoots`, `config.Config.StaleDays`, `paths.Expand`.
- Produces: `projects.NewStale(roots []string, staleDays int) audit.Provider` (ID `stale-projects`, category `projects`, Tools `["git"]`). `roots` are already expanded. Empty `roots` means use the defaults.

Behaviour (spec, "Resolved after builder review", item 4):
- Default roots, when `roots` is empty: whichever of `~/Desktop`, `~/Documents`, `~/Projects`, `~/projects`, `~/code`, `~/dev`, `~/src`, `~/workspace`, `~/Developer` exist. None → `ErrNotFound`.
- Walk each root to depth 5 with `os.ReadDir`. Never follow symlinks, never enter hidden dirs, `Library`, artifact dirs, or anything under the two cloud folders. De-duplicate roots that contain each other.
- A project is a dir containing one of: `package.json`, `Cargo.toml`, `build.gradle`, `build.gradle.kts`, `pyproject.toml`, `go.mod`, `pubspec.yaml`, or a `*.xcodeproj` entry. Keep descending inside a project (for monorepos), but not into its artifact dirs.
- Artifact dirs, checked only as direct children of a project: `node_modules`, `target`, `build`, `dist`, `.gradle`, `.venv`, `Pods`, `.next`. Only dirs, never symlinks.
- Last activity: if `<project>/.git` exists, `git -C <project> log -1 --format=%ct` (via Runner). On failure or empty output, use the newest mtime of regular files under the project outside artifact and hidden dirs, stopping early as soon as a file newer than the threshold is found.
- Stale = last activity older than `now - staleDays` days (use `env.Now`, falling back to `time.Now()`). Each stale project with at least one artifact dir → candidate suffix = project path relative to home (or absolute if outside home), name `Stale project ~/<rel> (node_modules, build)` listing its artifact names, risk `review`, Paths = artifact dirs, Clean `[]`, notes `Untouched for N days; reinstall or rebuild to restore`.
- Nested projects: a nested project's artifacts belong only to the nested project. A parent project never lists a child's artifact dirs (direct children only already guarantees this).

- [ ] **Step 1: Write failing tests** (fake home, FakeRunner, `env.Now` fixed):
  - `TestStaleNodeProject` (old mtimes → candidate with `node_modules`).
  - `TestFreshProjectSkipped`.
  - `TestGitDateWins` (files new, git says 200 days ago → stale).
  - `TestMonorepoNested` (root + `packages/a` both projects → two candidates, no overlap).
  - `TestSymlinkLoopAndSymlinkedArtifact` (a loop terminates; a symlinked `node_modules` is ignored).
  - `TestCloudAndHiddenSkipped`.
  - `TestDefaultRootsMissing` → ErrNotFound.
  - `TestDepthLimit` (project at depth 6 not found).
- [ ] **Step 2: Run** `go test ./internal/providers/projects` → FAIL.
- [ ] **Step 3: Implement.** Register it in `registry.go` with `cfg.ProjectRoots` (each expanded with `paths.Expand` and `dirs.Home`) and `cfg.StaleDays`.
- [ ] **Step 4: Run** → PASS, then the full gate.
- [ ] **Step 5: Commit** `feat(providers): add stale project build folders`.

### Task 7: Real-machine check and docs

**Files:**
- Modify: `README.md` (commands, sample output with synthetic provider rows, a "What devsweep looks at" list), `CONTRIBUTING.md` (a "Writing a provider" section: interface, scope roots, fixtures from real shapes, synthetic names), `docs/superpowers/followups/2026-11-30-readonly-core-followups.md` (mark what this plan resolved: busy exact matching for providers, stable IDs for provider items)

- [ ] **Step 1: Run on the owner's Mac** (scratch build): `devsweep audit`, `devsweep inspect xcode-simulators`, `devsweep inspect docker`, `devsweep rules list`, `devsweep doctor`. Record timings and item counts per provider, sanitized with no project or volume names, in the report. Expected: audit still under 60 s; Docker shows `not running` when OrbStack is stopped; simulator sizes within ~5% of `du -sk` on 2 device dirs; `git status` clean; nothing written outside `~/.config/devsweep`.
- [ ] **Step 2: Update docs** as listed.
- [ ] **Step 3: Full gate**, plus `golangci-lint run ./...` and `GOOS=linux golangci-lint run ./...`.
- [ ] **Step 4: Commit** `docs: document providers`.
