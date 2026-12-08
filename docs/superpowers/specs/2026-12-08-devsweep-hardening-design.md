# devsweep — hardening before clean (plan 3a)

Date: 2026-12-08. Builds on `2026-11-30-devsweep-design.md` (the "design
spec") and the follow-ups in
`docs/superpowers/followups/2026-11-30-readonly-core-followups.md`.

## Intent and the why

Plan 3b adds the first code that deletes things (`clean --yes`, trash, log).
Everything `clean` will act on comes from `audit`: the paths it resolved, the
busy state it computed, the IDs it assigned, the sizes it measured. Today
several of those can be wrong in ways that are harmless while devsweep only
reads, and dangerous once it deletes. The final reviews of plans 1 and 2 put
them on a "must fix before the clean/trash plan" list.

3a fixes that list so `audit` output can be trusted by a deleter. It adds no
command and no delete code. Audit output changes only where it was wrong.

## Goals

1. One path check, used for every path a rule or provider proposes, so that no
   item can ever point at `/`, home, a folder above home, or anything in cloud
   storage, whether the path came from YAML, an environment variable, a glob,
   a command's output or a provider.
2. Busy checks that answer "busy" whenever they cannot tell.
3. Item IDs that are unique and stable: the same machine state always gives
   the same IDs, and two items never share one.
4. Sizes that do not depend on the order rules are processed in.
5. Rule and config files where a typo is an error, not a silent change of
   meaning.
6. Stale-project detection that counts uncommitted work as activity.
7. Measurement that stops when the user presses Ctrl-C.

## Non-goals

- Any deleting, trashing, restoring or logging (plan 3b).
- Clean-time re-checks (re-running Collect, resolving symlinks before each
  delete). They belong with the code that deletes and are listed under 3b
  below.
- The "Later / polish" follow-ups, except the two absorbed below because they
  sit in code this plan rewrites anyway.
- New rules, new providers, new output formats.

## Anti-goals (failure even if it "works")

- A check that errs toward "not busy" or "safe path" when it cannot decide.
  Every new check in this plan fails closed: when unsure, the item is shown
  but greyed out, or the path is skipped with a reason.
- A user who can't see why something disappeared. Every path or item dropped
  by a new check leaves a skip reason that `audit` (skipped list, `--json`)
  and `inspect` show.
- IDs that change because of unrelated things on disk. An ID may depend only
  on the rule or provider declaration and the item itself.

## Constraints

- Go 1.27.4, existing packages and test style (`execx.FakeRunner`, temp-dir
  fake homes). No new dependencies.
- macOS primary, Linux supported. macOS temp dirs live under `/var`, which is
  a symlink to `/private/var`; path tests must pass there.
- Read-only: nothing in this plan may modify a user file. Config creation on
  first run is unchanged.

## Approaches considered

| Approach | Trade-off | Verdict |
| --- | --- | --- |
| **Central guard + per-package fixes** (chosen) | One function in `internal/paths` decides whether a path may be a target; rules, providers and later `clean` all call it. Each other fix stays in the package that owns the code. | Chosen: one place to review and test, and `clean` reuses it unchanged. |
| Guards inside each consumer | Each of rules, audit, providers keeps its own checks. | Rejected: this is how the cloud list ended up copied in four places and the rule path had no home/root check at all. |
| A separate "safety" package wrapping audit | A post-pass that filters audit's items. | Rejected: too late. Rules would already have run commands and measured unsafe paths. |

Shipped as one branch (`feat/hardening`) and one PR, in tasks grouped by
package.

## Decided by the owner

- **Busy matching stays a whole-command-line search.** The follow-ups file says
  to match the process basename or `argv[0]`. The owner rejected that: on the
  owner's machine the claude-mem worker runs as
  `bun …/worker-service.cjs` (the executable is `bun`), and VS Code's helpers
  are `Code Helper (Renderer)`, `Code Helper (GPU)` and so on. Exact names would
  miss these, which errs toward deleting under a running tool. A whole-line
  search errs toward greying out an item, which is safe. Instead: loose
  patterns are tightened and every failure to check counts as busy. The
  follow-ups file must be updated so a later reviewer doesn't reverse this.
- **Stale projects use the combined activity signal:** last activity is the
  newest of (a) the last commit time, (b) the mtime of `.git/index` and
  `.git/HEAD`, and (c) the newest file mtime outside build folders. This
  replaces design spec §"Resolved after builder review" item 4 ("last git
  commit date if it's a repo, else newest mtime"). Uncommitted edits and
  recent checkouts now count as activity.

## Design

### 1. Path guard (`internal/paths`)

- `paths.CloudDirs(home)` returns the cloud-storage folders
  (`~/Library/CloudStorage`, `~/Library/Mobile Documents`), both as written
  and with symlinks resolved. audit, scan and stale-projects use it; their
  three copies go away.
- `paths.CheckTarget(p, home)` returns nil or a short reason. It rejects:
  empty, relative, `/`, home itself, any ancestor of home, and anything equal
  to or under a cloud folder. It checks the cleaned path as written **and**
  the symlink-resolved path (when it resolves), each against home and the
  cloud folders in both forms. A path fails if either form fails. This
  handles `/var` vs `/private/var` and a link that points into cloud storage.
- *(Builder's call.)* "Both forms" applies to home as well: home is compared
  as written and symlink-resolved (for example `/home` → `/var/home` on some
  Linux systems), so every combination of path form and home form is
  checked. A home or cloud folder that does not resolve (missing) is compared
  in its cleaned form only. Tests cover all four path/home combinations.
- `audit`'s `safeProviderPath` is replaced by `CheckTarget`.
- Where it runs: every path `rules.Resolve` returns (static, glob match,
  command output), every each_child parent, and every provider candidate path.
  A rejected path is dropped and recorded as the skip reason
  `unsafe path: <path> (<reason>)`.
- `scan` is not a target and is not guarded (`devsweep scan ~` stays valid);
  it only uses `CloudDirs` to skip cloud folders.

### 2. Variable expansion (`internal/paths.Expand`)

- `Expand` reports an error when a `$VAR`/`${VAR}` it expands is unset or
  empty, instead of producing `/foo` from `$X/foo`.
- Variables are expanded before `~`, so a `$` inside the home path is never
  re-expanded (absorbs the polish item "Expand re-expands `$` in HOME").
- Rules: a path spec with an unset variable is skipped; if the rule ends up
  with no paths, its skip reason is `unset variable $X` instead of
  `not found`. No built-in rule uses variables today.
- Config `ignore`: an unset variable is a config error (dropping an ignore
  entry would expose what the user hid). Config `project_roots`: the entry is
  skipped (fewer roots is the safe direction), with a warning in `doctor`.

### 3. Busy checks (`internal/busy` and providers)

- Matching stays a substring search over each line of `ps -A -o args=`.
- **Fail closed**, for rules that declare `processes` or `ports`:
  - `ps` not found, or `ps` returns any error (including timeout or
    cancellation): busy, reason `could not check running processes: <err>`.
  - `lsof` not found: busy, reason `could not check port N: lsof not found`.
  - `lsof` exit 0 with output: busy (as today).
  - `lsof` non-zero exit with **empty** output: not busy. Verified on macOS:
    `lsof -nP -iTCP:1 -sTCP:LISTEN -t` exits 1 with no output when nothing
    listens, so treating every non-zero exit as busy would grey out every
    port rule forever.
  - `lsof` non-zero exit with output, or a timeout or cancellation: busy.
- **Tighter built-in patterns.** Each built-in pattern is reviewed for
  matches that are too broad. Known case: VS Code's `"/code"` matches any
  `~/code/...` argument. It becomes install-path fragments that keep both
  platforms covered: `"Visual Studio Code.app"` (macOS main app and all
  helpers) and `"/share/code/code"` (Linux deb, rpm and snap installs). Each
  built-in rule gets a test with a realistic `ps` line that must match and
  one that must not.
- **Providers fail closed too:**
  - Android AVDs: if `ps` fails, every AVD is busy with
    `could not check running emulators`.
  - Xcode simulators: any state other than `Shutdown` is busy
    (`simulator is <state>`), which covers `Booted`, `Booting` and
    `Shutting Down`.

### 4. Stable, unique item IDs

- **each_child rules with more than one path** must give each path spec a
  `key` (new optional field, lowercase `[a-z0-9-]`). Child IDs become
  `<rule>/<key>/<child>`; with one path they stay `<rule>/<child>`.
  `Validate` rejects an each_child rule with several paths and a missing or
  duplicate key, and rejects glob characters in each_child paths (a glob
  could produce several parents with the same child names).
- `xcode-device-support` gets keys `ios` and `watchos`, so its IDs change
  from `xcode-device-support/16.0` to `xcode-device-support/ios/16.0`. This
  is a visible change in `inspect` and `--json`; it ships before anyone can
  have stored IDs for clean.
- **Engine backstop:** if two items still end up with the same ID (for
  example, a provider bug), audit keeps the first and records
  `duplicate id <id>` for the rest. A future `clean <id>` can then never hit
  the wrong item.

### 5. Accounting order (`internal/audit`)

- A child dropped by `min_age_days` must not claim its path in the ownership
  map or its inodes in the shared hard-link set. Today it does both before
  the age check, so totals depend on target order.
- Requirement: the age decision is made before a target claims anything,
  and the same inputs in any target order give the same items and totals.
- *(Builder's call.)* `min_age_days` is a filter on its own rule only. An
  age-dropped child is treated as if its rule never proposed it: it is
  removed from the target list before ownership and exclusions are computed,
  so a target whose path contains it measures it normally. Deleting that
  parent would delete the child too, so counting the child's bytes there is
  the true size.
  How the age is computed first is the builder's call; the result is
  covered by a test that swaps target order.

### 6. Cancellation (`internal/size`)

- `size.Measure` takes a `context.Context`. Workers stop picking up
  directories once it is done, and `Measure` returns `ctx.Err()`. `audit`
  and `scan` pass their context through.
- The CLI's root command uses a context cancelled by Ctrl-C (SIGINT/SIGTERM).
- *(Builder's call.)* A cancelled run prints no report, not even a partial
  one, and exits 130. `audit.Run` returns an error when its context is
  cancelled, instead of recording the cut-short paths as unreadable. A
  half-measured report would otherwise look complete, with 0-byte items, and
  plan 3b's `clean` must never act on one. `scan` behaves the same way.

### 7. Rule files (`internal/rules`)

- **Strict fields.** Verified: yaml.v3's `Decoder.KnownFields` does not reach
  values decoded through `yaml.Node.Decode` (which `parse` uses) or through a
  custom `UnmarshalYAML` (which `PathSpec` has), and `Node.Decode` has no
  strict mode. So devsweep checks keys itself: before decoding a rule, it
  walks the rule's mapping node and compares keys with the known fields of
  the rule, each `paths` item (when it is a mapping), `clean` and `busy`.
  An unknown key skips that rule with
  `rule "<id>": unknown field "<key>" (line N)`.
- **Per-rule decoding.** A file with a list of rules is decoded one element
  at a time, so one bad rule skips only itself (absorbs the polish item "one
  bad list element drops a whole rule file").
- **Duplicate IDs among user rules** (two user files define the same ID):
  warning naming both files. The file that sorts last wins, so the result is
  deterministic. A user rule replacing a built-in one stays silent, as today.
- **Built-in rule tests:** every built-in rule decodes strictly, validates,
  has a valid risk, and has a clean command that is either empty (devsweep
  deletes the paths itself) or starts with a tool on an explicit allowlist
  in the test. A shell, `rm`, `sudo` or similar fails the test.

### 8. Config (`internal/config`)

- Negative `trash_retention_days` or `stale_days`: config error naming the
  field. Zero still means the default.
- Unknown keys in `config.yaml`: config error naming the key. A typo such as
  `ignored:` would otherwise silently drop the user's ignore list. Config has
  no custom unmarshalers, so `Decoder.KnownFields(true)` works here.

### 9. Providers

**Xcode simulators**
- `dataPath` must be absolute. Its device folder must be a direct child of
  `~/Library/Developer/CoreSimulator/Devices`; anything else is dropped.
  Negative tests: relative path, `..`, the root itself, a nested path, a path
  outside the root.
- The "Simulators on removed runtimes" group's clean command lists the
  in-scope UDIDs explicitly (`xcrun simctl delete <udid> <udid> …`; simctl
  accepts several devices) instead of `simctl delete unavailable`, which
  would also delete unavailable devices outside the scope devsweep measured.

**Android AVDs**
- The AVD folder is checked with `os.Lstat`; a symlinked AVD folder is
  skipped.
- `ps` failure marks every AVD busy (section 3).

**Docker**
- "Stopped containers" counts only `exited`, `created` and `dead` containers.
  `paused`, `restarting` and `removing` are not stopped, and
  `docker container prune` does not remove them.

**Stale projects**
- Combined activity signal (owner's decision above), checked cheapest first
  with early exit: commit time (when git is usable), then the mtime of
  `.git/index` and `.git/HEAD`, then the file walk. As soon as one signal is
  newer than the threshold, the project is fresh. `.git` can be a file
  (worktrees, submodules); stat failures there are ignored, and the file
  walk still runs.
- Project discovery and the activity walk never cross into another
  filesystem (`st_dev` differs from the root's).
- Marker files must be regular files and artifact folders must be real
  folders (`Lstat`); a symlinked `node_modules` or `package.json` does not
  count.
- A folder that can't be read during discovery is reported as the skip
  reason `not readable: <path>`. This needs a way for a provider to report
  warnings alongside its candidates; the shape is the builder's call.

**All providers (engine)**
- A candidate with an invalid risk is dropped with skip reason
  `invalid risk "<x>"`.
- A nil provider in the list is ignored.

### 10. How each item is cleaned (display)

The `audit` HOW column and `inspect` say how an item would be cleaned. Today
anything without a clean command says `delete`, including backup items that
will move to the trash. New rule:

- has a clean command: the command, as today;
- backup risk with paths: `move to trash`;
- backup risk without paths (Docker volumes): `export to trash`;
- otherwise: `delete`.

The README sample and wording are updated to match.

### 11. Docs

- README: stale-projects line describes the combined activity signal;
  sample output reflects the HOW wording and the new device-support IDs; the
  install example's `v0.2.0` becomes a placeholder that can't go stale.
- Design spec: a short note under item 4 pointing to this document.
- Follow-ups file: move everything this plan resolves to a "Resolved by plan
  3a" section; record the owner's busy-matching decision so it is not
  reversed; keep the 3b list below.

## What each "Must fix" follow-up becomes

| Follow-up | Plan | Where |
| --- | --- | --- |
| Path safety guard: `/`, home, ancestors, cloud; command paths; unset `$VAR` | 3a | §1, §2 |
| Cloud folders: refuse roots *under* cloud dirs; one list | 3a | §1 |
| Busy checks fail closed | 3a | §3 (owner's decision replaces "match basename/argv[0]") |
| Stable item IDs (each_child with several parents) | 3a | §4 |
| Accounting order (min-age) | 3a | §5 |
| Rule hygiene: known fields, duplicate IDs, built-in guard test | 3a | §7 |
| Config validation: negative values | 3a | §8 |
| Cancellation in `size.Measure` | 3a | §6 |
| Simulator scope-gate negative tests and `IsAbs` | 3a | §9 |
| `simctl delete unavailable` hits out-of-scope devices | 3a | §9 |
| AVD symlink accepted (`os.Stat`) | 3a | §9 |
| Docker stopped containers: only exited/created/dead | 3a | §9 |
| stale-projects `ReadDir` errors not reported | 3a | §9 |
| Android busy check fails open | 3a | §3 |
| Staleness by commit date alone | 3a | §9 (owner's decision) |
| Scope checks are lexical; clean must re-collect and re-check | **3b** | The guard in §1 resolves symlinks for audit; the re-check right before each delete is clean's job. |
| Items with no paths and no clean command must not count as "deleted" | **3b** | Only meaningful when something is deleted. |
| `Item.Paths` keeps paths owned by another target; clean uses the measured set | **3b** | Clean-time behaviour. 3a leaves `Item.Paths` as is. |
| Simulators in Booting / Shutting Down not busy | 3a | §3 |
| Symlinked marker or artifact files | 3a | §9 |
| Validate `Candidate.Risk`; nil providers | 3a | §9 |
| Stale walk crosses filesystems | 3a | §9 |
| HOW column shows "delete" for Docker volumes | 3a | §10 |

Absorbed from "Later / polish": one bad list element drops a whole rule
file (§7); `Expand` re-expands `$` in HOME (§2). The rest of that list stays
for later.

## Testing

- Every rejected path, busy failure mode and skip reason in this document has
  a unit test that asserts the reason text.
- Path guard tests run under the real temp dir (symlinked `/var` on macOS),
  plus a symlink pointing into a fake cloud folder.
- Stale-project tests age fixture files with `os.Chtimes` (or move `env.Now`
  forward). Existing git-stale fixtures would otherwise turn fresh under the
  new signal, because their files have current mtimes.
- An order-independence test for audit totals (§5).
- `go test ./...` and `golangci-lint run` pass on macOS; CI covers Linux.
- A manual `devsweep audit` on the owner's machine before the PR, comparing
  items with the previous release: only the intended differences (IDs of
  device-support items, HOW wording, items newly busy or skipped with a
  reason).

## Left to the builder

- Function names, signatures and file layout inside each package.
- How the min-age decision is made before ownership (§5).
- How providers report unreadable folders (§9).
- The exact allowlist of clean-command tools in the built-in test (§7).
- The exact tightened pattern for each built-in rule beyond VS Code (§3),
  as long as each keeps its platforms covered and has must-match and
  must-not-match tests.
- Task order, as long as the path guard (§1) lands first.
