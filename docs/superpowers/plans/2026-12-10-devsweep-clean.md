# devsweep clean, trash and log (plan 3b) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add the first code that deletes: `devsweep clean`, a trash with `trash list|restore|purge`, and an append-only action log, with every safety follow-up from plan 3a's list closed first.

**Architecture:** Safety prerequisites land first (path guard, strict rules and config, `audit.Item` gains `Exclude`, `Targets`, `Scope`). Then `internal/clean` owns selection, re-check and every delete or command; `internal/trash` owns every move, restore, purge and Docker export; the CLI only parses flags, asks questions and prints. The engine takes the trash, the log and the runner as interfaces, so its tests run with fakes and real files in temp homes.

**Tech Stack:** Go (go.mod `go 1.27.4`), standard library (`archive/tar`, `os`, `syscall` via `golang.org/x/sys/unix`, already a dependency), `gopkg.in/yaml.v3`, cobra. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-10-devsweep-clean-design.md` (the "design"). Background: `docs/superpowers/specs/2026-11-30-devsweep-design.md`, `docs/superpowers/specs/2026-12-08-devsweep-hardening-design.md`, `docs/superpowers/followups/2026-11-30-readonly-core-followups.md`.

## Global Constraints

Plans 1, 2 and 3a's Global Constraints still hold (`docs/superpowers/plans/2026-11-30-devsweep-readonly-core.md`, `2026-12-07-devsweep-providers.md`, `2026-12-08-devsweep-hardening.md`), except where this list replaces them:

- **The read-only constraint is replaced.** Only `devsweep clean`, `devsweep trash restore` and `devsweep trash purge` may delete or move files, and only inside the user's home and a volume's `.devsweep-trash`. Every `os.Remove*` and `os.Rename` outside tests lives in `internal/clean` or `internal/trash` (Task 13 enforces it). `audit`, `inspect`, `scan`, `doctor`, `rules`, `trash list` and `clean --dry-run` write nothing, not even state directories.
- No new dependencies. External commands only through `execx.Runner`. Go 1.27.4.
- **Fail closed.** If a check cannot decide, the item is skipped with a reason and nothing of it is touched. Every skip, failure and action leaves a reason on screen and a line in `log.jsonl`.
- **Never act on stored output.** `clean` always runs a fresh `audit.Run`, then re-checks each item immediately before acting on it.
- **Delete the measured set only.** Paths in `Item.Exclude` are never removed; a `backup` item that has exclusions is never moved.
- **Move = rename.** Never copy-then-delete. `backup` items are never destroyed: they go to the trash or are skipped.
- **Estimate vs reality.** Space is "freed" only as measured by free-space deltas (statfs); trash moves are `moved to trash`, never freed.
- State: `<state>/lock`, `<state>/log.jsonl`, `<state>/trash/`, created `0700` (directories) and `0600` (files) the first time devsweep writes state. Trash entry directories are `0700`.
- Exit codes for `clean`: 0 every selected item done; 1 error before any change; 2 partial; 130 interrupted.
- JSON output keys are snake_case; `--json` only with `--dry-run` or `--yes`.
- Tests that delete or move anything run only inside `t.TempDir()` fake homes through the `testfs.World` helper (Task 6), which fails the test if anything outside the temp root changed. Tests pass on macOS (`/var` is a symlink to `/private/var`) and Linux CI. Fixtures are synthetic: no real names from the owner's machine (public repo).
- Every task ends with `go test ./...` and `golangci-lint run` passing.

## Review Focus

1. **Interrupted runs:** Ctrl-C mid-run lets the item in progress finish, starts no further item, prints the summary and exits 130; a hard kill mid-item leaves a `started` line in the log with no completion line. Tests in Task 8 and Task 12.
2. **A path that changes between plan and action:** a folder swapped for a symlink, an intermediate folder swapped for a symlink, or a path that now resolves to home or cloud storage is skipped with a reason and nothing is touched, and the symlink's target is untouched. Tests in Task 7 and Task 8.
3. **A cross-filesystem trash:** a path on another volume goes to `<mount root>/.devsweep-trash/<entry>/` by rename, is found again by `trash list` and `restore`, and is skipped (`cannot trash on this volume`) when that folder cannot be made; nothing is ever copied. Tests in Task 9.
4. **Restore conflicts:** an original path that exists (even as a dangling symlink) refuses the whole restore with nothing moved; a failure on the second of several paths puts the first back; missing parent folders are recreated. Tests in Task 9.
5. **A lock left by a crashed run:** a leftover `lock` file with no live holder is acquired normally (flock dies with the process); a live holder gives exit 1 `another devsweep clean is running` and touches nothing. Tests in Task 6 and Task 12.

---

## File structure

```
internal/paths/paths.go              firmlink parents, dangling symlinks, Ignored          Task 1
internal/rules/{rule,load,resolve}.go, builtin/packages.yaml                               Task 2
internal/config/config.go            auto_purge, clean_timeout, ignore validation          Task 2
internal/size/size.go                Newest: symlink / non-dir root is incomplete          Task 3
internal/audit/{audit,provider}.go   Item.Exclude/Targets/Scope, owned paths, Rechecker    Task 3
internal/providers/{xcode,android,projects}   Scope, Recheck, git-tracked check            Task 4
internal/clean/plan.go               Engine, Options, Plan, How (new)                      Task 5
internal/lock, internal/runlog, internal/volume/free.go, internal/testfs (new)             Task 6
internal/clean/{guard,remove}.go     re-check + measured-set removal (new)                 Task 7
internal/clean/run.go                Run, Result, ExitCode (new)                           Task 8
internal/trash/{store,manifest,purge}.go   Store, move/restore/purge/list (new)            Task 9
internal/trash/dockervol.go, providers/docker/docker.go   targets, Recheck, export        Task 10
internal/cli/{clean,exit,env,root,audit}.go   clean command, prompts, exit codes          Task 11
internal/cli/trash.go                trash list/restore/purge                              Task 12
README.md, CONTRIBUTING.md, docs/…, internal/clean/confined_test.go                        Task 13
```

Task 5 needs only the `runlog.Entry` type from Task 6; an implementer may do Task 6 first.

---

### Task 1: Path guard, follow-ups 1, 6 and 12

**Files:**
- Modify: `internal/paths/paths.go`, `internal/paths/paths_test.go`

**Interfaces:**
- Produces:
  - `CheckTarget(p, home string) error` (same signature and error texts) now also rejects (`contains the home folder`) any existing directory that is, by file identity, an ancestor of home's firmlinked form, and follows the link text of a dangling symlink component.
  - `func Ignored(p string, ignore []string) bool`: true when any form of `p` (cleaned, resolved, partially resolved) equals or lies under any form of any `ignore` entry. Entries are absolute, already expanded.
  - Unexported `var firmlinkRoot = "/System/Volumes/Data"` on darwin, `""` elsewhere; tests override it.

- [ ] **Step 1: Write the failing tests** in `internal/paths/paths_test.go`
  - `TestCheckTargetFirmlinkParents`: set `firmlinkRoot` to a temp dir `D`; `mkdir -p D+home` (a stand-in for the firmlinked home); `CheckTarget(D, home)`, `CheckTarget(D+filepath.Dir(home), home)` and `CheckTarget(D+home, home)` return `contains the home folder`, `contains the home folder`, `home folder`; `CheckTarget(D+"/other", home)` (created) is nil. Restore the variable with `t.Cleanup`.
  - `TestCheckTargetDanglingSymlink`: `home/gone-cloud` is a symlink to `home/Library/CloudStorage/missing` (target absent) → `in cloud storage`; a two-hop case `a -> b`, `b -> <home>/Library/CloudStorage/x` (absent) → `in cloud storage`; a symlink to `<parent of home>/missing` is allowed (nil); a loop of 50 symlinks terminates without panic.
  - `TestIgnored`: entry `<home>/.cache/x`; `Ignored` true for `<home>/.cache/x`, `<home>/.cache/x/y`, the same path spelled through a symlinked home (`TestCheckTargetSymlinkedHome` setup) and a not-yet-existing child; false for `<home>/.cache/xy` and `<home>/.cache`.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/paths/`
Expected: FAIL (`firmlinkRoot`, `Ignored` undefined)

- [ ] **Step 3: Implement in `internal/paths/paths.go`**
  - `forms(p)`: when `EvalSymlinks` fails on a component that `Lstat` shows is a symlink, replace it by `Readlink` text (joined to its parent when relative, cleaned) and continue, at most 40 hops.
  - `CheckTarget`: when `firmlinkRoot != ""`, add `firmlinkRoot + h` for every home form `h` to the home forms used for the identity ancestors check (so `/System/Volumes/Data` and each ancestor of `firmlinkRoot+home` count as ancestors of home).
  - `Ignored`: compare `forms(p)` with `forms(entry)` lexically (equal or `under`).

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/paths
git commit -m "fix(paths): reject firmlink parents, follow dangling symlinks, match ignores in every form"
```

---

### Task 2: Rules and config

**Files:**
- Modify: `internal/rules/rule.go`, `internal/rules/load.go`, `internal/rules/resolve.go`, `internal/rules/rules_test.go`, `internal/rules/builtin_test.go`, `internal/rules/builtin/packages.yaml`
- Modify: `internal/config/config.go`, `internal/config/config_test.go`, `internal/cli/env.go`

**Interfaces:**
- Consumes: `paths.Ignored` (Task 1) is used in Task 3, not here.
- Produces:
  - `Rule.Validate()` error `backup rules cannot have a clean command` for `risk: backup` with a non-empty `clean.command`.
  - `config.Config` gains `AutoPurge bool` (default `true`) and `CleanTimeout time.Duration` (default 30 minutes), from yaml keys `auto_purge` and `clean_timeout` (a Go duration string, `"30m"`; empty or absent means the default; invalid or `<= 0` is an error `<file>: clean_timeout: <reason>`). `trash_retention_days: 0` keeps meaning "default 30".
  - `config.Load` errors on an `ignore` entry containing `*`, `?` or `[` (`<file>: ignore entry "<e>": glob characters are not allowed`) or whose text does not start with `/`, `~`, or `$` (`<file>: ignore entry "<e>": must be an absolute path`). `cli/env.go` resolve additionally rejects an expanded entry that is not absolute with `config: ignore entry "<e>": must be an absolute path`.
  - The default config file text documents `auto_purge: true` and `clean_timeout: 30m`.

- [ ] **Step 1: Write the failing tests**
  - `rules_test.go`:
    - `TestValidateBackupWithCleanRejected`: `risk: backup` plus `clean.command: [x]` → error `backup rules cannot have a clean command`; backup without a command, safe with a command → nil.
    - `TestRuleFileSecondDocumentRejected` (user dir through `LoadDir`): a file with a rule, then `---`, then another rule → a `LoadWarning` whose `Err` is `only one YAML document is allowed`; a trailing `---` with nothing after is fine.
    - `TestResolveDedupesByIdentity`: a rule with `~/Cache` and `~/cache` on a case-sensitive FS is skipped via `t.Skip` unless `os.SameFile` says the two are one; otherwise use a hard-linked-free case: two specs resolving to the same directory through a symlinked parent spelling (`home/real/x` and `home/link/x`, `link -> real`) → one `Resolved`.
  - `builtin_test.go`:
    - `TestBuiltinCleanCommandsScoped`: a `map[string]string` from rule ID to the reason its clean command only touches the measured folders, for every built-in rule that has a command (`uv-cache`, `pip-cache`, `npm-cache`, `pnpm-store`, `yarn-cache`, `bun-cache`, `go-build-cache`, `go-mod-cache`, `cocoapods-cache`, `conda-pkgs`, and any other found by the test); the test fails for a command with no entry and for an entry with no command. `homebrew-cache` must have no command (it deletes the cache folder; `brew cleanup -s` also removes old formula versions).
    - `TestBuiltinBackupRulesHaveNoCommand` and `TestClaudeProjectsPolicy`: `claude-projects` has `min_age_days: 30` and no busy spec; `claude-mem` keeps `processes: [worker-service]` and `ports: [37777]`.
  - `config_test.go`: `TestConfigCleanKeys` (defaults true and 30m on empty, comment-only and old-style files; `auto_purge: false`, `clean_timeout: 45m` honoured; `clean_timeout: nope`, `0s`, `-1m` rejected); `TestConfigIgnoreRejectsGlobAndRelative` with `*.log`, `foo/bar`, `~/x/*`, `[a]`; `~/x`, `$HOME/x`, `/abs/x` accepted; `TestConfigRetentionZeroMeansDefault`.
  - `cli/audit_test.go`: `TestIgnoreExpandedMustBeAbsolute`: env `X=rel` and `ignore: ["$X/p"]` → error `config: ignore entry "$X/p": must be an absolute path`.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/rules/ ./internal/config/ ./internal/cli/`
Expected: FAIL

- [ ] **Step 3: Implement**
  - `Rule.Validate`: the backup check. `parse` in `load.go`: decode with a `yaml.Decoder`, take the first document, then loop on further documents exactly like `config.Load` (copy its `emptyDoc` helper); a non-empty extra document is a file-level error `only one YAML document is allowed`.
  - `Resolve`: de-duplicate with `os.Lstat` + `os.SameFile` in addition to the cleaned-path set; the first spec keeps it.
  - `packages.yaml`: delete the `clean:` block of `homebrew-cache`.
  - `config.Load`: pre-set `AutoPurge: true` before decoding so absent keys keep it; parse `clean_timeout` from a string field; validation above.

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal
git commit -m "fix(rules,config): reject backup commands and extra documents; add auto_purge and clean_timeout"
```

---

### Task 3: Audit engine: what `clean` may act on

**Files:**
- Modify: `internal/audit/audit.go`, `internal/audit/provider.go`, `internal/audit/audit_test.go`, `internal/audit/provider_test.go`, `internal/size/size.go`, `internal/size/size_test.go`, `internal/cli/audit_test.go`

**Interfaces:**
- Consumes: `paths.Ignored` (Task 1).
- Produces:
  - `audit.Item` gains `Exclude []string` (`json:"exclude"`), `Targets []string` (`json:"targets"`), `Scope string` (`json:"scope"`). `audit.Candidate` gains `Targets []string` and `Scope string`. All three are never nil in JSON (`[]`; `Scope` is `""` for rules, meaning home).
  - `type Recheck struct{ Busy bool; BusyReason string; Targets []string }`.
  - `type Rechecker interface{ Recheck(ctx context.Context, env Env, it Item) (Recheck, error) }`, optional on a `Provider`. Returning `ErrGone` (`errors.New("no longer present")`) means the item no longer exists.
  - `func RecheckByCollect(ctx context.Context, env Env, p Provider, it Item) (Recheck, error)`: runs `p.Collect(ctx, env)`, finds the candidate with ID `Info().ID + "/" + Suffix == it.ID`, returns its `Busy`/`BusyReason` and `it.Targets ∩ candidate.Targets` (all of `it.Targets` order kept); `ErrGone` when absent.
  - `Item.Exclude`: for each of the item's paths, every ignore entry, every other target's path and every cloud directory (`paths.CloudDirs`) that is a strict descendant of that path, de-duplicated and sorted.
  - `Item.Paths` holds only the paths this item measured (a path already owned by an earlier target is not in a later item's `Paths`).
  - New skip reasons: `nothing to clean` (a non-backup candidate with no paths and no clean command), `invalid: backup with a clean command` (the candidate is dropped).
  - `size.Newest` returns `ErrIncomplete` when `root` is a symlink or not a directory or regular file.

- [ ] **Step 1: Write the failing tests**
  - `audit_test.go`:
    - `TestItemExcludeLists`: rule A owns `home/a`; rule B owns `home/a/b`; ignore `home/a/skip`; a directory symlinked/cloud at `home/a/Library/CloudStorage` inside A's path (use `home/a/Library/CloudStorage/x` file) → A's `Exclude` equals the sorted `[home/a/Library/CloudStorage, home/a/b, home/a/skip]`, B's is `[]`.
    - `TestItemPathsOnlyOwned`: two rules both list `home/shared`; the second rule also owns `home/own`; the second item's `Paths == [home/own]`.
    - `TestItemJSONHasNewFields`: `exclude`, `targets`, `scope` keys present and arrays, in the snake_case contract test too (`internal/cli/audit_test.go` `TestJSONContractSnakeCase`).
    - `TestAuditNewestSymlinkRoot`: an `each_child` rule with `min_age_days` whose child is a symlink to a directory → skip `could not check age: <path>`.
  - `provider_test.go`:
    - `TestProviderNothingToClean`: candidate with `Paths` nil, `Clean` empty, `Risk: review`, `Bytes: 10` → no item; skip `nothing to clean`. The same with `Risk: backup` is kept (a Docker volume).
    - `TestProviderBackupWithCleanDropped`: backup candidate with `Clean: ["x"]` → no item; skip `invalid: backup with a clean command`.
    - `TestProviderTargetsAndScopeCarried`: a reported candidate with `Targets` and a path candidate with `Scope` show them on the items.
    - `TestRecheckByCollect`: fake provider whose second `Collect` flips `Busy` → `Recheck.Busy` true with reason; a candidate removed → `ErrGone`; targets `[a b c]` with the fresh candidate holding `[b c d]` → `[b c]`.
  - `size_test.go`: `TestNewestSymlinkRootIncomplete` → `errors.Is(err, ErrIncomplete)`.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/audit/ ./internal/size/ ./internal/cli/`
Expected: FAIL

- [ ] **Step 3: Implement**
  - `audit.Run` target loop: build `owned []string` while measuring (skip paths whose `measuredBy` already had an owner), set `it.Paths = owned`, `it.Exclude` from the `excl` slices already built plus cloud dirs (`cloud` variable) that are strict descendants, `it.Scope` from the target.
  - `target` gains `targets []string`, `scope string`; `collectProviders` copies `Targets` and `Scope`, applies the two new drops, and uses `paths.Ignored` where it called `ignored`. Replace `ignored()` in `audit.go` with `paths.Ignored`.
  - `size.Newest`: non-dir, non-regular root returns `time.Time{}, fmt.Errorf("%s: %w", abs, ErrIncomplete)`; a regular-file root keeps returning its mtime. `audit.Run` already maps `ErrIncomplete` to `could not check age`.

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal
git commit -m "feat(audit): record exclusions, targets and scope; drop unowned and uncleanable candidates"
```

---

### Task 4: Providers: scope, re-check, git-tracked build folders

**Files:**
- Modify: `internal/providers/xcode/simulators.go`, `internal/providers/xcode/runtimes.go`, `internal/providers/android/avds.go`, `internal/providers/projects/stale.go` and the matching `_test.go` files

**Interfaces:**
- Consumes: `audit.Candidate.Scope`, `audit.Rechecker`, `audit.RecheckByCollect` (Task 3).
- Produces:
  - `Scope`: simulators = `<home>/Library/Developer/CoreSimulator/Devices`; AVDs = `scopeRoot(env)`; stale projects = the project directory.
  - `Recheck` (via `audit.RecheckByCollect`) on the three xcode/android providers; stale projects has none (no busy state).
  - Stale-projects skip reason `could not check git: <artifact path>`.

- [ ] **Step 1: Write the failing tests**
  - `xcode_test.go`: `TestSimulatorScope` (every path candidate's `Scope` is the Devices root); `TestSimulatorRecheckBusy` (item re-collected after the fake `simctl` output flips a device to `Booted` → `Recheck.Busy` true); `TestRuntimeRecheckGone`.
  - `avds_test.go`: `TestAVDScopeAndRecheck` (Scope equals `ANDROID_AVD_HOME` when set; a `ps` listing `-avd <name>` after the first collect → busy on re-check).
  - `stale_test.go`:
    - `TestStaleScopeIsProject`.
    - `TestStaleOffersGitIgnoredBuildFolder`: project inside a git repo (a `.git` directory exists), FakeRunner answers `git -C <project> ls-files -- node_modules` with empty output → offered.
    - `TestStaleSkipsTrackedBuildFolder`: same call prints `build/x.go` → `build` not offered, other artifacts still are.
    - `TestStaleGitFailureNotOffered`: the call errors → artifact not offered; `env.Warn` reason `could not check git: <path>`; a project with no `.git` in it or any ancestor is offered without calling git; git unavailable (`DevToolsAvailable` false) inside a repo → not offered with the same reason.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/providers/...`
Expected: FAIL

- [ ] **Step 3: Implement**
  - Set `Scope` in the three providers; add `func (p provider) Recheck(ctx, env, it) (audit.Recheck, error) { return audit.RecheckByCollect(ctx, env, p, it) }` on `simulators`, `runtimes` and `avds`.
  - `stale.Collect`: a project is "in a repo" when `.git` exists (file or dir) in it or any ancestor up to the filesystem root; then each artifact is kept only when `git -C <project> ls-files -- <artifact>` succeeds with empty output. A project not in a repo skips the check.

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/providers
git commit -m "feat(providers): scope roots, re-check, and git-tracked build folder guard"
```

---

### Task 5: Clean engine: select and plan

**Files:**
- Create: `internal/clean/plan.go`, `internal/clean/plan_test.go`

**Interfaces:**
- Consumes: `audit.Run`, `audit.Item`, `rules.Rule`, `rules.Risk`, `execx.Runner`, `format`.
- Produces (package `clean`):

```go
type Action string
const (ActionDelete Action = "delete"; ActionCommand Action = "command"; ActionTrash Action = "trash"; ActionExport Action = "export")

type Logger interface{ Append(runlog.Entry) error }            // runlog from Task 6
type Trasher interface {
	Move(ctx context.Context, it audit.Item, resolved []string) (entry string, err error)
	ExportDockerVolume(ctx context.Context, run execx.Runner, it audit.Item) (entry string, err error)
	PurgeExpired(ctx context.Context, retentionDays int) (entries int, freed int64, err error)
}
type Engine struct {
	Rules  []rules.Rule
	Env    audit.Env      // the same env audit uses (Providers, Busy, Ignore, Home)
	Runner execx.Runner   // runs clean commands and docker; carries clean_timeout
	Trash  Trasher
	Log    Logger
	RunID  string
	Now    func() time.Time
}
type Options struct{ IDs []string; Level rules.Risk }          // Level: rules.Safe (default) or rules.Review
type Planned struct{ Item audit.Item; Action Action; How string }
type Excluded struct{ Item audit.Item; Reason string }
type Plan struct {
	Items          []Planned
	Excluded       []Excluded
	Missing        []string  // named rule/provider IDs that matched no item
	BackupNotNamed int
	FreesNow       int64     // bytes of delete and command items
	ToTrash        int64     // bytes of trash and export items
}
func (e *Engine) Plan(ctx context.Context, opt Options) (Plan, error)
func How(it audit.Item) string
func ErrUnknownID(id string) error     // text: unknown id: <id>
```

  Because Task 6 creates `runlog`, this task defines `Logger` against `runlog.Entry`; create `internal/runlog/runlog.go` with just the `Entry` struct here if Task 6 has not run (Task 6 then adds the rest). Execute Task 6 first if that is simpler for the implementer; both orders compile.

- [ ] **Step 1: Write the failing tests** in `plan_test.go` (a table of `audit.Item` through a fake provider and rules in a `testfs.World` is overkill; build `Engine` with a fake `audit.Provider` returning candidates and a `Rules` slice, home = temp dir)
  - `TestPlanDefaultLevelSafeOnly`: safe, review and backup items → only the safe one in `Items`; the backup one counted in `BackupNotNamed`.
  - `TestPlanLevelReview`: `Level: review` → safe and review in `Items`.
  - `TestPlanNamedIgnoresLevelAndNamedBackupSelected`: `IDs: ["review-id"]` selects a review item at default level; naming a backup item (by item ID, and separately by rule ID) selects it with `Action: trash` (paths) or `export` (Docker volume: backup, no paths, one target, rule `docker`); `BackupNotNamed` stays 0.
  - `TestPlanExclusionReasons`: busy item → reason `in use: <BusyReason>`; item with `Unreadable` → `has unreadable folders`; a non-backup item with no paths and no clean → `nothing to clean`; a backup item with a clean command → `invalid: backup with a clean command`; a backup item with no paths that is not a docker volume → `nothing to clean`. Named versions of these appear in `Excluded` too, and unnamed ones outside the level do not.
  - `TestPlanActions`: item with `Clean` → `command` (HOW = `strings.Join(Clean, " ")`, plus ` (N)` when `Targets` has N entries), paths without clean → `delete` (HOW `delete`), backup → HOW `move to trash` / `export to trash`.
  - `TestPlanUnknownID`: `IDs: ["nope"]` → `errors.Is`-style error with text `unknown id: nope`, and no item was touched (the fake runner recorded no calls); a rule ID with no items goes into `Missing`.
  - `TestPlanTotals`: `FreesNow` and `ToTrash` sums; a busy item adds to neither.
  - `TestPlanCancelled`: cancelled ctx → `ctx.Err()`.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/clean/`
Expected: FAIL (package does not exist)

- [ ] **Step 3: Implement `Engine.Plan` and `How`**
  - Run `audit.Run(ctx, e.Rules, e.Env)`. An ID is known when it equals an item ID, a rule ID in `e.Rules`, or a provider ID in `e.Env.Providers`; otherwise `ErrUnknownID`. An item is named when `IDs` contains its `ID` or `RuleID`.
  - Per item, unnamed: level filter first (items above the level are silently not selected), then backup-not-named count, then busy, unreadable, nothing-to-run. Named items skip the level and backup-not-named checks but not the others.
  - Action: backup with paths → `trash`; backup with no paths, `RuleID == "docker"` and `len(Targets) == 1` → `export`; non-backup with `Clean` → `command`; non-backup with paths → `delete`.

- [ ] **Step 4: Run the tests and make sure they pass**

Run: `go test ./internal/clean/ && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/clean internal/runlog
git commit -m "feat(clean): select and plan items by level or id"
```

---

### Task 6: State primitives: lock, log, free space, test world

**Files:**
- Create: `internal/lock/lock.go`, `internal/lock/lock_test.go`, `internal/runlog/runlog.go`, `internal/runlog/runlog_test.go`, `internal/volume/free.go`, `internal/volume/free_test.go`, `internal/testfs/testfs.go`, `internal/testfs/testfs_test.go`

**Interfaces:**
- Produces:
  - `lock`: `var ErrHeld = errors.New("held")`; `func Acquire(path string) (*Lock, error)` (creates the parent `0700` and the file `0600`, takes `flock(LOCK_EX|LOCK_NB)`, returns `ErrHeld` when another process or descriptor holds it); `func (l *Lock) Release() error`.
  - `runlog`: `type Entry struct{ Time time.Time \`json:"time"\`; Run string \`json:"run"\`; Action string \`json:"action"\`; Entry string \`json:"entry,omitempty"\`; Item string \`json:"item,omitempty"\`; Rule string \`json:"rule,omitempty"\`; Paths []string \`json:"paths,omitempty"\`; Command []string \`json:"command,omitempty"\`; Bytes int64 \`json:"bytes"\`; Result string \`json:"result"\`; Error string \`json:"error,omitempty"\` }`. Actions: `clean`, `trash`, `restore`, `purge`, `skip`, `fail`. Results: `started`, `ok`, `partial`, `error`, `declined`. `func Open(path string) (*Log, error)` (parent `0700`, file `0600`, append); `func (l *Log) Append(e Entry) error` (stamps `Time` in UTC when zero, writes one JSON line, `Sync`s); `func (l *Log) Close() error`; `func NewRunID(now time.Time) string` (`yyyymmdd-hhmmss-<4 hex>`).
  - `volume`: `type Probe struct{ Path string; Dev uint64; Free uint64 }`; `func Sample(ps []string) ([]Probe, error)` (one probe per distinct device; a missing path uses its nearest existing ancestor); `func Freed(before, after []Probe) int64` (sum over devices present in both of `after.Free - before.Free`, never negative overall).
  - `testfs`: `type World struct{ Root, Home, State, Canary string }`; `func NewWorld(t *testing.T) *World`; `func (w *World) WriteFile(rel string, size int) string` (under `Home`, returns the path); `func (w *World) Symlink(target, link string)`; `func (w *World) Tree(path string) []string` (sorted relative listing, symlinks not followed).

- [ ] **Step 1: Write the failing tests**
  - `TestAcquireTwiceHeld`: second `Acquire` on the same path → `ErrHeld`; after `Release` it succeeds. `TestAcquireStaleFile` (Review Focus 5): a lock file already present with mode `0644` and no holder is acquired; a subprocess is not needed because the file merely existing proves nothing holds it. `TestLockModes`: directory `0700`, file `0600`.
  - `TestLogAppendLines`: two entries → two valid JSON lines with snake_case keys, `time` in UTC; `TestLogAppendOnly` (reopen appends); `TestLogModes`; `TestLogWriteFailure` (closed log → error from `Append`).
  - `TestSampleDistinctDevices` (two temp dirs on one device → one probe; a missing child path resolves to the temp dir); `TestFreedSumsDeltas` with hand-built probes, including a negative delta overall → 0.
  - `TestWorldDetectsOutsideChange` (using a stub `testing.TB`-like recorder, or by calling the unexported compare function directly): modifying, deleting or adding a file in `Canary` is reported; changes under `Root` are not; mtime-only changes are reported.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/lock/ ./internal/runlog/ ./internal/volume/ ./internal/testfs/`
Expected: FAIL

- [ ] **Step 3: Implement**
  - `lock` with `unix.Flock`. `volume.Sample` with `Lstat` + `size.Device` for the device and the existing `statfs` for free bytes.
  - `testfs.NewWorld`: `Root := t.TempDir()` with `home` and `state` subfolders; `Canary := t.TempDir()` holding a canary file and a canary directory with a nested file; `t.Setenv("HOME", w.Home)` and `XDG_STATE_HOME`/`XDG_CONFIG_HOME` under `Root`. It snapshots `filepath.Dir(w.Root)` excluding the `Root` subtree (path, mode, size, mtime, link target, content hash for regular files) and a `t.Cleanup` re-snapshots and fails the test with a diff when anything differs.

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal
git commit -m "feat: lock, action log, free-space sampling and temp-world test helper"
```

---

### Task 7: Clean engine: re-check and measured-set removal

**Files:**
- Create: `internal/clean/guard.go`, `internal/clean/guard_test.go`, `internal/clean/remove.go`, `internal/clean/remove_test.go`

**Interfaces:**
- Consumes: `paths.CheckTarget`, `size.Device`, `audit.Item` (`Paths`, `Exclude`, `Scope`), `testfs.World`.
- Produces:

```go
type Checked struct {
	Path     string   // as audited
	Resolved string   // symlink-resolved; the only path actions use
	Exclude  []string // Item.Exclude entries under Path, rebased onto Resolved
	Gone     bool     // path no longer exists: "already removed"
}
func CheckPaths(it audit.Item, home string) ([]Checked, error) // the error text is the skip reason
type RemoveOptions struct{ Device func(fs.FileInfo) (uint64, bool) } // nil: size.Device
type RemoveResult struct{ Removed, Kept int; Err error }          // Err: first remove error
func Remove(c Checked, opt RemoveOptions) RemoveResult
```

  Skip-reason texts (exact): `is a symlink: <path>`, `path goes through a symlink: <path>`, `unsafe path: <resolved> (<CheckTarget error>)`. Scope is `it.Scope`, or `home` when empty. A path not under its scope has only its final component checked.

- [ ] **Step 1: Write the failing tests** (each in a `testfs.World`)
  - `guard_test.go`:
    - `TestCheckPathsOK`: plain directory under home → one `Checked`, `Resolved` equals `EvalSymlinks(path)`, works when `home` is the unresolved macOS `/var/...` spelling.
    - `TestCheckPathsFinalSymlink` (Review Focus 2): `home/cache` replaced by a symlink to `Canary` → error starts `is a symlink:`; nothing under `Canary` changed.
    - `TestCheckPathsIntermediateSymlink` (Review Focus 2): provider item with `Scope = home/avd`, path `home/avd/x/data` where `x` is a symlink → `path goes through a symlink:`.
    - `TestCheckPathsNowUnsafe`: path replaced so it equals home, a parent of home, or lies in `Library/CloudStorage` → `unsafe path:` with the `CheckTarget` text.
    - `TestCheckPathsGone`: missing path → `Gone` true, no error; a path outside its scope checks only the final component.
    - `TestCheckPathsRebasesExclude`: home reached through a symlinked spelling; the `Exclude` entries come back under `Resolved`.
  - `remove_test.go`:
    - `TestRemoveWholeTree`: no exclusions → path gone, siblings untouched.
    - `TestRemoveKeepsExcludedAndAncestors`: exclusion `a/b/keep` → `a/b/keep` and `a`, `a/b` remain, everything else under the path is gone; `Kept >= 1`.
    - `TestRemoveDoesNotFollowSymlinks`: a symlink inside the tree to a `Canary` directory is removed as a link; the target survives (the World cleanup asserts it).
    - `TestRemoveStopsAtMountPoint`: with `RemoveOptions.Device` reporting a different device for one subdirectory, that subtree and its ancestors are kept.
    - `TestRemoveReadOnlyDirs`: a `0555` directory with files inside (the Go module cache shape) is removed (chmod `0700` once, retry).
    - `TestRemovePartialError`: one undeletable entry (parent made `0555` with `t.Cleanup` restoring `0700`; skip when running as root) → other entries still removed, `Err` holds the first error, `Kept` counts it.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/clean/`
Expected: FAIL

- [ ] **Step 3: Implement**
  - `CheckPaths`: for each path run `paths.CheckTarget(path, home)`; `Lstat` the path (`ErrNotExist` → `Gone`); a symlink → `is a symlink`; `Lstat` every component strictly below scope up to the parent (a symlink → `path goes through a symlink`); `filepath.EvalSymlinks` for `Resolved` and `CheckTarget(Resolved, home)`; rebase `Exclude` by replacing the `Path` prefix with `Resolved`. The first failure fails the whole item (return its text, never a partial list).
  - `Remove`: one walker for every case (never `os.RemoveAll`, which would cross mount points): depth-first, `Lstat` each entry, keep entries equal to an exclusion or on a different device, keep the ancestors of kept entries, `os.Remove` the rest, remove a directory after its children only when nothing in it was kept. On `EACCES` removing inside a directory, `chmod 0700` that directory once and retry. Keep going after an error, remembering the first.

- [ ] **Step 4: Run the tests and make sure they pass**

Run: `go test ./internal/clean/ && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/clean
git commit -m "feat(clean): re-check paths and remove only the measured set"
```

---

### Task 8: Clean engine: run, log, interrupt, freed space

**Files:**
- Create: `internal/clean/run.go`, `internal/clean/run_test.go`

**Interfaces:**
- Consumes: Tasks 3, 5, 6, 7.
- Produces:

```go
type Decision int
const (Yes Decision = iota; No; Quit)
type Approver func(p Planned) Decision
type Status string // "done","partial","skipped","failed","declined"
type ItemResult struct{ ID, Name string; Action Action; Status Status; Reason string; Bytes int64; Entry string }
type Result struct {
	RunID                string
	Items                []ItemResult
	Interrupted, Quit    bool
	LogErr               error
	Estimated, Freed, ToTrash int64
}
func (e *Engine) Run(ctx context.Context, plan Plan, approve Approver) Result
func (r Result) ExitCode() int
```

  Exit code rules (`ExitCode`): 130 when `Interrupted`; 2 when any item is `skipped`, `failed` or `partial`, when `Missing` named ids exist in the plan, or `LogErr != nil`; else 0 (`declined` items and `Quit` after only successes are 0). `Plan.Missing` is copied into the result as skipped items with reason `nothing found for <id>`; `Plan.Excluded` entries that were named are copied as skipped items with their reason (add `Named bool` to `Excluded` in this task and set it in `Plan`).
  Result texts (exact): `already removed`, `contains excluded paths`, `<binary> not found` (command item with no paths), `nothing left to remove` (all targets gone or used), `could not re-check: <err>`, `no longer present`, `interrupted`.

- [ ] **Step 1: Write the failing tests** (a `testfs.World`, a fake `Logger` recording entries, a fake `Trasher`, `execx.FakeRunner`, a fake `audit.Provider` for provider items; the engine's `Env.Busy` is a stub)
  - `TestRunDeletesPaths`: a delete item removes its folder, logs `clean`/`started` then `clean`/`ok` with paths and bytes, `Result.Items[0].Status == done`, `Estimated` equals the item's bytes.
  - `TestRunCommandItem`: `FakeRunner` sees exactly `Clean` argv; a `Targets` item runs `Clean + live targets` (Recheck returns a subset, in chunks of 50); none live → `skipped: nothing left to remove`.
  - `TestRunCommandBinaryMissing`: `Missing[binary]` with paths → falls back to deleting the paths; without paths → `skipped: <binary> not found`.
  - `TestRunCommandFailureNoFallback`: runner returns an error → `failed`, the paths are untouched; a timeout error (`context.DeadlineExceeded` joined) → `failed` with reason containing `timed out`.
  - `TestRunBackupMovesToTrash`: the fake `Trasher.Move` receives the resolved paths and the engine deletes nothing itself; `ToTrash` counted, `Freed` untouched, `Entry` set; an item with `Exclude` → `skipped: contains excluded paths` and `Move` never called; `Move` error → `failed`.
  - `TestRunExportItem`: `ExportDockerVolume` called with the runner; error → `failed`.
  - `TestRunRecheckBusy`: item idle at plan time, busy at action time (rule busy via stub `Busy`; provider via `Recheck`) → `skipped` with `in use: <reason>`; `Recheck` error → `skipped: could not re-check: <err>`; `ErrGone` → `skipped: no longer present`.
  - `TestRunPathChangedAfterPlan` (Review Focus 2): between `Plan` and `Run` the folder is replaced by a symlink to `Canary` → `skipped: is a symlink: <path>`, canary intact, a `skip` log line; same for a swapped intermediate directory and for a path replaced by `Home`.
  - `TestRunAlreadyRemoved`: path deleted after the plan → `done` with reason `already removed`, bytes 0.
  - `TestRunPartialRemove`: an undeletable entry → `partial`, reason holds the first error, log result `partial`.
  - `TestRunDeclinedAndQuit`: approver `No` on item 2 → `declined` (log `skip`/`declined`), items 1 and 3 run; `Quit` on item 2 → item 3 never starts and is not in `Items`; `ExitCode` 0 when everything attempted succeeded, 2 if an attempted one failed.
  - `TestRunInterrupted` (Review Focus 1): ctx cancelled by the fake runner while item 1 runs → item 1 reports `failed: interrupted` (commands are killed), no later item starts, `Interrupted` true, `ExitCode() == 130`; ctx cancelled while a delete item is in progress (cancel from the approver) → that item still completes fully and the next is not started.
  - `TestRunKilledMidItemLeavesStartedLine` (Review Focus 1): the fake `Trasher.Move` panics via `runtime.Goexit` after the `started` line was written (use a recover wrapper) → the log's last line is the `started` line with no completion line.
  - `TestRunLogFailureStopsBeforeNextItem`: the logger fails on the second item's `started` line → that item is not acted on (folder intact), `LogErr` set, `ExitCode() == 2`.
  - `TestRunFreedSpace`: with injected `Sample`/`Freed` functions (fields `Engine.sample func([]string)([]volume.Probe, error)` unexported, defaulting to `volume.Sample`) the engine samples the planned paths plus home before the first action and again after the last; `Freed` equals `volume.Freed`; trash moves are excluded from `Freed`.
  - `TestRunNeverTouchesOutside`: all tests run in `testfs.World`, whose cleanup is the assertion.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/clean/`
Expected: FAIL

- [ ] **Step 3: Implement `Engine.Run`**
  - Per item in plan order: check ctx; `approve` (nil approver means yes); re-check in this order: busy (rule: `Env.Busy.Check` with the rule's `BusySpec` from `Rules`; provider: `Rechecker` when the provider implements it, found by `Info().ID == it.RuleID`), live targets, `CheckPaths`; any failure → `skip` log line and `skipped` result with the reason.
  - Log an `Entry{Action, Result: "started"}` before the action and the completion line after (`ok`, `partial`; failures are logged with action `fail`, `Result: "error"`); a log error aborts before the action and stops the run (`LogErr`).
  - Deletes and trash moves run on `context.WithoutCancel(ctx)` so an interrupt lets the item finish; commands and Docker run on `ctx`. After every item re-check `ctx.Err()` and stop with `Interrupted`.
  - Sampling: collect every planned path, plus `Env.Home`, into one list for `volume.Sample` before the first action and again at the end; `Freed = max(0, volume.Freed(before, after))`.

- [ ] **Step 4: Run the tests and make sure they pass**

Run: `go test ./internal/clean/ && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/clean
git commit -m "feat(clean): run planned items with re-checks, logging and interrupt handling"
```

---

### Task 9: Trash store: move, list, restore, purge

**Files:**
- Create: `internal/trash/store.go`, `internal/trash/manifest.go`, `internal/trash/purge.go`, `internal/trash/store_test.go`, `internal/trash/purge_test.go`

**Interfaces:**
- Consumes: `audit.Item`, `paths.CheckTarget`, `size.Measure`, `size.Device`, `volume.Sample`/`Freed`, `runlog.Entry`.
- Produces (package `trash`):

```go
type Kind string // "paths", "docker-volume"
type Moved struct{ Original, Stored string }          // Stored: name inside the entry directory
type DockerInfo struct{ Name, Driver string; Labels map[string]string }
type Manifest struct {
	ID, ItemID, RuleID, Name string
	Risk                     rules.Risk
	Kind                     Kind
	Paths                    []Moved
	Docker                   *DockerInfo
	Bytes                    int64
	Created                  time.Time
	Version                  string
}
type Info struct{ Manifest; Dir string; SizeNow int64 }
type Store struct { /* state dir, home, now func() time.Time, version string,
	unexported hooks: device func(string) (uint64, bool), mountRoot func(string) string */ }
func NewStore(stateDir, home, version string) *Store
func (s *Store) Move(ctx context.Context, it audit.Item, resolved []string) (entry string, err error)
func (s *Store) List(ctx context.Context) ([]Info, error)              // newest first; measures size
func (s *Store) Restore(ctx context.Context, id string) (Manifest, error)
func (s *Store) Purge(ctx context.Context, ids []string) (entries int, freed int64, err error)
func (s *Store) PurgeOlderThan(ctx context.Context, days int) (entries int, freed int64, err error)
func (s *Store) PurgeExpired(ctx context.Context, retentionDays int) (entries int, freed int64, err error) // = PurgeOlderThan
func (s *Store) Manifest(id string) (Manifest, error)
```

  Entry id: `<UTC yyyymmdd-hhmmss>-<n>`, n counting up from 1 until the directory can be created (`os.Mkdir`, `0700`, never `MkdirAll`) and the id is unused in every known root. Stored names: `<index>-<basename>`. Roots: `<state>/trash/` plus every volume root recorded in `<state>/trash/volumes.json` (`0600`, a JSON list of absolute `…/.devsweep-trash` paths, appended when a volume root is first created). Error and skip texts (exact): `cannot trash on this volume`, `paths are on different volumes`, `original path exists: <p>`, `no such trash entry: <id>`.

- [ ] **Step 1: Write the failing tests** (`testfs.World`; the cross-volume cases inject `device`/`mountRoot` so a sibling directory counts as another volume while the rename still works)
  - `TestMoveRenames`: one path → moved under `<state>/trash/<id>/0-<name>`, original gone, `manifest.json` `0600` with every field (kind `paths`, risk, original paths, bytes from `it.Bytes`, created, version), entry dir `0700`, trash root `0700`; returned id matches `^\d{8}-\d{6}-\d+$`; inodes preserved (`os.SameFile` before/after).
  - `TestMoveRollsBackOnPartialFailure` (Review Focus 4): two paths where the second rename fails (destination name made unavailable) → the first is renamed back, entry directory removed, error returned, nothing lost.
  - `TestMoveCrossVolumeUsesMountRootTrash` (Review Focus 3): injected device says `World.Canary`-independent fake volume dir `Root/vol2` is device 2 → entry created in `Root/vol2/.devsweep-trash/<id>/`, the path is renamed (same inode), `volumes.json` lists the root; `List` finds it; `Restore` brings it back and removes the empty entry.
  - `TestMoveCrossVolumeCannotCreateTrash` (Review Focus 3): mount root not writable → error text `cannot trash on this volume`, nothing moved; paths on two volumes → `paths are on different volumes`.
  - `TestMoveRefusesNonRename` (Review Focus 3): when `os.Rename` returns `EXDEV` (injected via a `rename` hook) the item fails with that error and the source is untouched; no copy is attempted.
  - `TestListEntries`: two entries, newest first, with name, kind, current size, created.
  - `TestRestoreOK`: renames back, entry directory removed, manifest returned.
  - `TestRestoreConflict` (Review Focus 4): an original path exists → error `original path exists: <p>` and the entry is untouched; also when the original is a dangling symlink.
  - `TestRestoreRollsBackPartial` (Review Focus 4): two paths, second restore rename fails → the first goes back into the entry.
  - `TestRestoreRecreatesParents` and `TestRestoreRefusesUnsafeOriginal`: a manifest edited to hold home, `/`, or a cloud path → refused via `paths.CheckTarget` before anything moves; unknown id → `no such trash entry: <id>`; an id containing `/` or `..` is refused the same way.
  - `purge_test.go`:
    - `TestPurgeDeletesEntry`: entry gone, `freed` reflects the measured size, returned count 1.
    - `TestPurgeIdentity`: a symlink placed inside the trash root named like an entry and pointing at `Canary` is not followed or deleted (the link is skipped with an error); a directory named like an entry with no readable manifest is skipped, not deleted; the root itself and `..` ids are refused.
    - `TestPurgeOlderThan`: entries created 31, 29 days ago (injected `now`) → only the 31-day one goes at 30; `days = 0` is rejected by the caller, not here.
    - `TestPurgeNeverTouchesOutside`: the World cleanup.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/trash/`
Expected: FAIL

- [ ] **Step 3: Implement**
  - `Move`: all paths must be on one filesystem (`device`); if it differs from the primary root's device use `mountRoot(path)/.devsweep-trash` (`Mkdir 0700`; failure → `cannot trash on this volume`) and record it in `volumes.json`; `os.Rename` (through the injectable `rename` hook) each path into the entry, write `manifest.json` last-but-before-return, rolling back on any failure.
  - `Restore`: load the manifest; `CheckTarget` each original against `home`; `Lstat` each original (exists → conflict); `MkdirAll` missing parents `0755`; rename back in order, rolling back on failure; remove `manifest.json` then the entry directory.
  - `Purge*`: an entry may be deleted only if it is a direct child of a known root (compare the parent by `os.SameFile`), `Lstat` shows a real directory (not a symlink), its name matches the id pattern and its manifest parses; deletion removes the tree with a walker that never follows symlinks (reuse nothing from `internal/clean`; a small local helper). Freed bytes come from `volume.Sample`/`Freed` over the entries' roots.

- [ ] **Step 4: Run the tests and make sure they pass**

Run: `go test ./internal/trash/ ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/trash
git commit -m "feat(trash): move, list, restore and purge with rollback and per-volume roots"
```

---

### Task 10: Docker: explicit targets and volume export/restore

**Files:**
- Modify: `internal/providers/docker/docker.go`, `internal/providers/docker/docker_test.go`, `internal/providers/docker/testdata/df_v.json`
- Create: `internal/trash/dockervol.go`, `internal/trash/dockervol_test.go`
- Modify: `internal/providers/registry_test.go`

**Interfaces:**
- Consumes: `audit.Candidate.Targets`, `audit.Rechecker`, `execx.Runner`/`FakeRunner`, `trash.Store`, `volume.Sample`.
- Produces:
  - Docker candidates: `dangling-images` Targets = image IDs (`docker image rm`), `unused-images` Targets = `repository:tag` per tagged image (an image with several tags is removed tag by tag, never forced), `stopped-containers` Targets = container IDs (`docker rm`), `build-cache` unchanged (`docker builder prune -f`, no targets), each volume candidate Targets = `[<name>]` with `Clean: []string{}`. A candidate with no targets is not emitted (except build cache). `df_v.json` fixture gains `ID` for containers.
  - `func (provider) Recheck(ctx, env, it) (audit.Recheck, error)`: images: target live when `docker image inspect <t>` succeeds and ``docker ps -a --filter ancestor=<t> -q`` is empty; containers: live when ``docker ps -a --filter id=<id> --filter status=exited --filter status=created --filter status=dead -q`` is non-empty; volumes: live when `docker volume inspect <name>` succeeds and ``docker ps -a --filter volume=<name> -q`` is empty; build cache: never busy.
  - `func (s *Store) ExportDockerVolume(ctx context.Context, run execx.Runner, it audit.Item) (entry string, err error)` and `func (s *Store) RestoreDockerVolume(ctx context.Context, run execx.Runner, id string) (Manifest, error)`. `Store` gains a `Runner execx.Runner` field; `Store.Restore` on a `docker-volume` entry calls `RestoreDockerVolume` with it, and with a nil `Runner` returns `docker is not available`.
  - Error texts (exact): `not enough free space to export <name>`, `needs a local busybox or alpine image; run: docker pull busybox`, `the Docker VM may not share <dir>` (appended to verify failures), `docker volume exists: <name>`.

- [ ] **Step 1: Write the failing tests**
  - `docker_test.go`: `TestDockerTargets` (dangling → `[sha256:dddd sha256:eeee]`; unused → `[example/app:latest example/web:1.0]`; stopped containers → their IDs; volume candidate `Targets == [demo_db_data]`, `Clean` empty); `TestDockerRecheckImages` (one ref `inspect` fails, one has a container → only the third stays live); `TestDockerRecheckContainerStarted`; `TestDockerRecheckVolumeInUse`. All with `FakeRunner` keyed exactly as the commands above.
  - `registry_test.go`: `TestProviderCommandsScoped`: table over every provider candidate command (xcode simulators `xcrun simctl delete <udid…>`, runtimes `xcrun simctl runtime delete <id>`, avds `avdmanager delete avd -n <name>`, docker commands) with the reason each acts only on the measured set; the test fails when a candidate's command is missing from the table.
  - `dockervol_test.go` (`testfs.World`; `FakeRunner`; a fake that also writes a real tar file into the entry directory when `docker run … tar -cf` is called, through a `Runner` wrapper):
    - `TestExportDockerVolumeOK`: order of calls exactly: free-space check (injected), `docker image inspect busybox` (ok), `docker volume inspect --format {{json .}} <vol>` (driver and labels), `docker run --rm -v <vol>:/v:ro -v <entryDir>:/out busybox tar -C /v -cf /out/volume.tar .`, tar verified with `archive/tar`, manifest written (kind `docker-volume`, name, driver, labels), then `docker volume rm <vol>`. Returns the entry id.
    - `TestExportNeedsHelperImage`: `busybox` and `alpine` both missing → error `needs a local busybox or alpine image; run: docker pull busybox`; no `docker pull` call ever appears in `FakeRunner.Calls`; `alpine` present is used.
    - `TestExportNotEnoughSpace`: free space below size + 10% → `not enough free space to export <name>`, no `docker run`.
    - `TestExportVerifyFails`: tar missing, empty file or truncated tar → entry removed, volume not removed (`docker volume rm` never called), error ends with `the Docker VM may not share <entryDir>`.
    - `TestExportDockerVolumeRmFails`: `docker volume rm` fails (container started meanwhile) → the tar and entry are deleted, error returned, volume untouched.
    - `TestRestoreVolume`: volume absent → `docker volume create --driver local --label k=v <name>` (labels sorted), then `docker run --rm -v <name>:/v -v <entryDir>:/out:ro busybox tar -C /v -xf /out/volume.tar`, entry removed. Volume exists (`docker volume inspect` ok) → `docker volume exists: <name>`, nothing created. Untar failure → `docker volume rm <name>` runs, entry kept.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/providers/... ./internal/trash/`
Expected: FAIL

- [ ] **Step 3: Implement**
  - Provider: read `ID` from `df -v` images/containers; emit candidates and `Recheck` per the interface block. Clean argv of the target items is the base command only (`docker image rm`, `docker rm`); the engine appends live targets (Task 8).
  - Export: size check with `volume.Sample` on the trash root and the item's `Bytes`; helper image order `busybox` then `alpine`; the manifest is written after verification and before `docker volume rm`; every failure path removes the partial tar and the entry directory. Restore creates the volume, untars, and on failure removes the volume it created.

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal
git commit -m "feat(docker): remove by explicit target and export volumes to the trash"
```

---

### Task 11: CLI: `devsweep clean`

**Files:**
- Create: `internal/cli/clean.go`, `internal/cli/clean_test.go`, `internal/cli/exit.go`
- Modify: `internal/cli/root.go`, `internal/cli/env.go`, `internal/cli/audit.go`, `internal/cli/audit_test.go`

**Interfaces:**
- Consumes: Tasks 2 to 10.
- Produces:
  - `Deps` gains `Stdin io.Reader` (nil: `os.Stdin`) and `StdinIsTerminal *bool` (nil: `os.Stdin` has `ModeCharDevice`).
  - `type ExitError struct{ Code int; Err error }` (`Error()` is `Err.Error()` or `""`); `exitCode(err)` returns `Code` via `errors.As`, then the existing mapping. `Execute` prints the error text only when non-empty (code 2 prints nothing extra; 130 prints `interrupted`).
  - `cmd clean [ID…] [--level safe|review] [--dry-run] [--yes | -i/--interactive] [--json]`, registered in `NewRootCmdWith`.
  - Flag and prompt texts (exact, from the design): confirmation `Clean N items, ~X GB? [y/N]` (X is the sum of `Bytes` of all selected items, formatted with `format.Bytes`, which already adds the `~`: so `Clean %d items, %s? [y/N]`); per item `Clean <name> (~X GB, <how>)? [y/N/q]` (`Clean %s (%s, %s)? [y/N/q]`); no terminal and neither `--yes` nor `--dry-run` → exit 1 `clean needs a terminal to confirm; use --yes or --dry-run`; lock held → exit 1 `another devsweep clean is running`; `N` at the confirmation → prints `nothing cleaned`, exit 0; plan totals line `frees %s now · %s to trash`.
  - Texts not given by the design (decided here): `--yes and --interactive cannot be used together`; `--json needs --dry-run or --yes`; `invalid level "<x>" (use safe or review)`; `unknown id: <id>` (from the engine); backup-not-selected line `N backup items not selected (name one to move it to the trash)`; an excluded item line `not selected: <name> (<reason>)`; a run containing a backup item with `--yes` (named, no prompt) or no terminal refuses before touching anything with `refusing to move <name> to the trash without a prompt; run without --yes` and exit 1; per-item result lines `done <name>  frees ~X`, `trashed <name>  entry <id>`, `skipped <name>: <reason>`, `failed <name>: <err>`, summary `done N · skipped N · failed N` then `estimated ~X · actually freed Y · moved to trash Z`; `purged N expired trash entries (freed Y)` before the plan when auto-purge removed something.
  - JSON: `--dry-run --json` prints `{"dry_run":true,"items":[{"id","name","risk","bytes","how","action"}],"excluded":[{"id","name","reason"}],"missing":[...],"backup_not_named":N,"frees_now":N,"to_trash":N}`; `--yes --json` prints `{"run_id","items":[{"id","name","action","status","reason","bytes","entry"}],"done":N,"skipped":N,"failed":N,"estimated":N,"freed":N,"to_trash":N,"interrupted":bool}`.
  - `cli.cleanHow` delegates to `clean.How`.

- [ ] **Step 1: Write the failing tests** (`clean_test.go`, built on the existing `fixture`, `run` helpers and `testfs.World`; every test that executes a clean uses real files in the World's home and a real `trash.Store`)
  - Flag handling: `TestCleanFlagConflicts` (`--yes -i`, `--json` alone, `--json -i`, `--level x`), `TestCleanUnknownIDExit1` (nothing changed), `TestCleanNoTerminalExit1` (exact text), `TestCleanDryRunPrintsPlanAndChangesNothing` (World cleanup; no `state` directory created; no lock file), `TestCleanDryRunJSON` (keys exactly as above).
  - `TestCleanConfirmYes` (`y\n` on stdin): plan printed, files deleted, summary, exit 0; `TestCleanConfirmNo` (`n\n`, and empty stdin): `nothing cleaned`, exit 0, files intact; the prompt text matches `Clean <N> items, ~<size>? [y/N]` with N and size computed from the fixture.
  - `TestCleanInteractive`: input `y\nn\nq\n` over three items → first cleaned, second declined, third untouched; prompt lines exact; exit 0 when what ran succeeded; with a failing first item and `q` → exit 2.
  - `TestCleanYesSkipsQuestion`; `TestCleanYesWithNamedBackupRefuses` and `TestCleanNoTerminalNamedBackupRefuses` (exit 1, nothing touched, exact text); `TestCleanNamedBackupGoesToTrash` (confirm `y`): original gone, `trash/<entry>/manifest.json` exists, summary shows `moved to trash`, `Freed` unaffected.
  - `TestCleanExitCodes`: all done 0; one item swapped for a symlink after planning (use a hook: `Deps` field `AfterPlan func()` documented test-only) → 2 and its reason on screen; all items skipped → 2; named busy item → 2; Ctrl-C (cancelled `cmd.Context()`) → 130 and the summary still printed.
  - `TestCleanLockHeld` (Review Focus 5): a live `lock.Acquire` on `<state>/lock` → exit 1 `another devsweep clean is running`, nothing deleted; a stale lock file left by a "crashed" run (file exists, nobody holds it) → the run proceeds.
  - `TestCleanAutoPurge`: an entry older than `trash_retention_days` is purged first and reported (`purged 1 expired trash entries (freed ~…)`); `auto_purge: false` keeps it; `--dry-run` purges nothing.
  - `TestCleanWritesLog`: after a run `log.jsonl` holds `started` and `ok` lines for each item with run id, paths and bytes; file mode `0600`.
  - `TestCleanPrintsConfigWarnings` and `TestAuditPrintsConfigWarnings`: a skipped `project_roots` entry prints `warning: <w>` on stderr for both commands.
  - `TestCleanHowMatchesAudit`: `cli.cleanHow` equals `clean.How` for a command item with targets.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/cli/`
Expected: FAIL

- [ ] **Step 3: Implement `newCleanCmd`**
  - Order: validate flags → `deps.resolve()` → print rule and config warnings on stderr → (not dry-run) `lock.Acquire(<state>/lock)` → open the log → `Trash.PurgeExpired(st.Cfg.TrashRetentionDays)` when `AutoPurge` and not dry-run → `Engine.Plan` → print plan → dry-run stops → refuse unprompted backups → prompt → `Engine.Run` → print summary → map `Result.ExitCode()` to `ExitError`.
  - The engine's `Runner` is `execx.OSRunner{Timeout: st.Cfg.CleanTimeout}` on a real run, or the injected `st.Env.Runner` in tests. The prompt reads one line at a time from `Deps.Stdin`; `y`/`yes` (any case) means yes; anything else or EOF means no (and `q`/`quit` quits in `-i`).
  - `clean.Result.ExitCode` is the single source for the exit code; the CLI adds only 1-class errors.

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/cli
git commit -m "feat(cli): add devsweep clean with plan, prompts, lock, log and exit codes"
```

---

### Task 12: CLI: `devsweep trash list|restore|purge`

**Files:**
- Create: `internal/cli/trash.go`, `internal/cli/trash_test.go`
- Modify: `internal/cli/root.go`

**Interfaces:**
- Consumes: `trash.Store` (Task 9, 10), `lock`, `runlog`, `format`.
- Produces: `cmd trash` with `list [--json]`, `restore <entry-id>`, `purge [--older-than <N>d] [--yes]`.
  - Texts (decided here, the design gives none): list columns `ID  NAME  KIND  SIZE  AGE  EXPIRES` (expiry = created + `trash_retention_days`, shown with `format.Age`-style `in 12d`), empty trash prints `trash is empty`; restore prints `restored <name> (<N> paths)` or `restored docker volume <name>`; conflicts print the store's error (`original path exists: <p>`, `docker volume exists: <name>`, `no such trash entry: <id>`) with exit 1; `purge` without `--older-than` and without `--yes` asks `Purge N entries, ~X GB? [y/N]` (no terminal → exit 1 `purge needs a terminal to confirm; use --yes`); `--older-than 30d` purges without a question (the policy is the confirmation); bad value → `invalid --older-than "<x>" (use <N>d, for example 30d)`, exit 1; result `purged N entries (freed ~X)`; `restore` and `purge` take the same lock as `clean` and fail with `another devsweep clean, restore or purge is running` (exit 1); a purge that removes some entries and fails on others exits 2; Ctrl-C exits 130; `list` writes nothing and creates no state.
  - Each restore and purge writes `restore` or `purge` log lines (`started`, then `ok` or `error`), with the entry id in `entry`.

- [ ] **Step 1: Write the failing tests** (real `trash.Store` in a `testfs.World`)
  - `TestTrashListEmptyAndEntries` (text and `--json` with keys `id`, `name`, `kind`, `bytes`, `created`, `expires`, `paths`); `TestTrashListNoStateCreated`.
  - `TestTrashRestoreRoundTrip`: clean a named backup item (Task 11 path), then `trash restore <id>` → original files back with the same content, entry gone, log has `restore`/`ok`.
  - `TestTrashRestoreConflict` (Review Focus 4): recreate the original path first → exit 1, `original path exists: <p>`, entry still listed and intact.
  - `TestTrashRestoreUnknownID`; `TestTrashPurgeAll` (confirm `y`, then `--yes`); `TestTrashPurgeDeclined`; `TestTrashPurgeOlderThan` (only the old entry goes, no prompt); `TestTrashPurgeBadDuration`; `TestTrashPurgeNoTerminal`.
  - `TestTrashLockHeld` for restore and purge; `TestTrashPurgeInterrupted` (cancelled context between entries → exit 130, finished entries gone, log lines for them).

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/cli/`
Expected: FAIL

- [ ] **Step 3: Implement `newTrashCmd`** with the three subcommands wired to `trash.Store` (`NewStore(st.Dirs.State, st.Dirs.Home, versionString())`, `Runner` set from `st.Env.Runner` for Docker entries). `list` and `restore` for Docker entries use the same helpers as Task 10.

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/cli
git commit -m "feat(cli): add devsweep trash list, restore and purge"
```

---

### Task 13: Docs, guard test and real-machine check

**Files:**
- Create: `internal/clean/confined_test.go`
- Modify: `README.md`, `CONTRIBUTING.md`, `docs/superpowers/followups/2026-11-30-readonly-core-followups.md`

**Interfaces:**
- Consumes: everything above.
- Produces: `TestDestructiveCallsConfined` in `internal/clean`: walks `../../**/*.go` (non-test), parses with `go/parser`, and fails when `os.Remove`, `os.RemoveAll` or `os.Rename` is called in a package other than `internal/clean` and `internal/trash` (`config.Load`'s default-file write is a write, not a remove, and is allowed).

- [ ] **Step 1: Write the failing test** `TestDestructiveCallsConfined`; add a temporary call to `os.Remove` in `internal/scan` to see it fail, then remove it.

- [ ] **Step 2: Run it**

Run: `go test ./internal/clean/ -run Confined -v`
Expected: PASS without the temporary call, FAIL with it

- [ ] **Step 3: Update the docs**
  - `README.md`: usage for `clean`, `trash`, levels, `--dry-run`/`--yes`/`-i`, exit codes, `auto_purge`, `clean_timeout`, the Docker helper image rule (`docker pull busybox` is yours to run), what `backup` means, where the log and trash live, and that Docker space may not return to the host disk until Docker compacts its disk image (measured, not estimated).
  - `CONTRIBUTING.md`: delete and move code only in `internal/clean` and `internal/trash`; use `testfs.World` for any test that deletes.
  - Follow-ups file: mark each of the 15 rows of the design's §9 as closed with the task number that closed it.

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run && go build ./... && go vet ./...`
Expected: PASS

- [ ] **Step 5: Real-machine check with the owner present** (nothing here runs without the owner's yes; an agent never picks the item)
  - `devsweep clean --dry-run` on the owner's Mac: read the plan with the owner; expected: items, HOW column, totals line, no state directory created (`ls ~/.local/state/devsweep` unchanged).
  - The owner picks one `safe` item; run `devsweep clean <that-id>` and answer `y`; expected: one `done` line, summary with an estimate and an actually-freed number, one `started` and one `ok` line in `~/.local/state/devsweep/log.jsonl`.
  - Trash round trip on a temp folder: create `~/devsweep-trash-check/f.txt`, a user rule file in the rules dir (`id: trash-check`, `category: other`, `risk: backup`, `paths: ["~/devsweep-trash-check"]`); `devsweep clean trash-check` → `y`; `devsweep trash list` shows it; `devsweep trash restore <id>` → file back; run clean again, then `devsweep trash purge --yes`; remove the rule file. Expected at each step as written.
  - Ctrl-C test: start `devsweep clean --yes <a safe item>` on a large safe cache and press Ctrl-C; expected: summary printed, exit 130, a `started` log line for any item that did not finish.

- [ ] **Step 6: Commit**

```bash
git add internal/clean/confined_test.go README.md CONTRIBUTING.md docs/superpowers/followups
git commit -m "docs: document clean, trash and log; confine destructive calls"
```

---

## Self-review

**Spec coverage.** Goals 1 to 6 → Tasks 5, 7, 8, 9, 11, 12 (levels, IDs, prompts), 8 and 11 (re-check, freed space, log), 3 and 9 (backup trash), 8 (measurement), 2 and 3 (follow-ups). §1 flags and exit codes → Tasks 11, 12 (`ExitCode` Task 8). §2 steps 1 to 7 → Task 11 order. §3 actions and no-backup-command → Tasks 2, 3, 5, 8; command scoping → Tasks 2 and 10 tests. §4 → Task 7 and Task 3 (`Exclude`). §5 → Task 9. §6 → Task 10. §7 config and state → Tasks 2, 6, 11. §8 → Tasks 6, 8. §9's 15 follow-ups: firmlink parents (1), re-collect (8, 11), no-paths/no-clean (3, 5), measured set (3, 7), clean-time CheckTarget (7), dangling symlinks (1), AVD intermediate symlinks (4, 7), backup+clean (2, 3, 5), config warnings (11), second YAML document (2), `Newest` zero time (3), ignore forms and glob/relative (1, 2, 3), stale git-tracked (4), tool commands scoped (2, 10), `Resolve` identity dedupe (2). Settled 1 to 6: 1 (Task 10 error text), 2 (Tasks 3, 10, 8), 3 (Task 8), 4 (Tasks 8, 11), 5 (Task 2), 6 (Tasks 3, 8 `already removed`).

**Design gaps and the resolutions this plan takes.**
- `Item.Scope`: §4 needs a provider scope root the design never puts on the item; added with `Exclude` and `Targets`.
- Exclusions must also cover cloud directories (the audit skips them when measuring) and an item's `Paths` must hold only paths it owns, else a later item would delete what an earlier one counted (Task 3).
- `os.RemoveAll` would descend into mount points, so §4's "no exclusions → RemoveAll" is replaced by one walker for every case (Task 7).
- Unused tagged images are removed by `repository:tag`, not ID: an image with several tags cannot be removed by ID without force (Task 10).
- A log line is written before each action (`started`), the only way to meet "no unrecorded actions" and "no halfway run without a record".
- `volumes.json` lets `trash list` find per-volume trash roots; an item whose paths span volumes is skipped.
- Exit 2 also covers named items excluded at plan time; dry-run takes no lock and creates no state; `restore` and `purge` take the clean lock.
- `--older-than` purges without a question; plain `purge` asks.
- Read-only directory trees (Go module cache) need a one-time `chmod` during removal.
- The plan's confirmation prompt uses the sum of all selected bytes, including trash moves.

**Step scan, types and proportion.** Names used across tasks match their Interfaces blocks: `Engine`, `Plan`, `Planned`, `Excluded` (gains `Named` in Task 8), `Result`, `ItemResult`, `Trasher` (matched by `trash.Store` methods), `Logger`/`runlog.Entry`, `Checked`/`CheckPaths`/`Remove`, `audit.Rechecker`/`RecheckByCollect`, `volume.Sample`/`Freed`, `testfs.World`. Task order note: Task 5 needs only the `runlog.Entry` type from Task 6; the plan says so in Task 5.
