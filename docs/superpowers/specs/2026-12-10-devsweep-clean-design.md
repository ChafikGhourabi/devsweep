# devsweep — clean, trash and log (plan 3b)

Date: 2026-12-10. Builds on `2026-11-30-devsweep-design.md` (the "design
spec"), `2026-12-08-devsweep-hardening-design.md` (plan 3a) and the
"Must fix in plan 3b" list in
`docs/superpowers/followups/2026-11-30-readonly-core-followups.md`.

## Intent and the why

`audit` shows where the space went; nothing frees it yet. Plan 3b adds the
first code that deletes: `devsweep clean`, a trash for data that can't be
regenerated, `restore`, `purge`, and a log of every action. It is for the
owner and teammates who today free space by retyping shell commands, and it
must never lose something that matters.

The full-screen picker (screen A) is plan 4 and reuses this engine unchanged.
`history` is plan 5.

## Goals

1. `devsweep clean` frees the space `audit` reports, choosing items by risk
   level or by ID, with one confirmation (default), one question per item
   (`-i`) or none (`--yes`).
2. Every action re-checks the item right before it runs, from a fresh audit,
   never from stored output.
3. `backup` items are never destroyed by `clean`: they move to a trash with a
   record that `devsweep trash restore` can undo.
4. The space actually freed is measured and reported next to the estimate.
5. Every clean, trash move, restore, purge, skip and failure is logged.
6. The "Must fix in plan 3b" follow-ups are closed (§9).

## Non-goals

- The full-screen picker (plan 4), history and `--diff` (plan 5).
- `sudo`, system files, anything outside the user's own files.
- Cleaning on a schedule or in the background.
- Network access by devsweep itself (see §6, Docker).

## Anti-goals (failure even if it "works")

- Deleting or moving anything the fresh audit and the re-check did not both
  approve, including paths the audit excluded inside an item (§4).
- Deleting a `backup` item instead of moving it to the trash.
- Reporting space as freed that the disk did not gain.
- A run that stops halfway and leaves no record of what it already did.
- Following a symlink to delete something outside the item.

## Constraints

- Go 1.27.4, no new dependencies, existing packages and test style
  (`execx.FakeRunner`, temp-dir fake homes, synthetic fixtures).
- macOS primary, Linux supported. Plans 1–3a Global Constraints hold, except
  that `clean`, `trash restore` and `trash purge` may now delete and move
  files inside the user's home (and a volume's `.devsweep-trash`).
- Tests never delete or move anything outside `t.TempDir()`.

## Approaches considered

| Approach | Trade-off | Verdict |
| --- | --- | --- |
| **New `internal/clean` engine + `internal/trash`** (chosen) | One place owns every destructive action and its checks; the CLI only handles flags, prompts and printing; plan 4's picker reuses the engine. | Chosen. |
| Delete logic inside each rule/provider | The most dangerous code spread across a dozen places, each needing its own checks. | Rejected. |
| Only run the tools' own cleaners | Most items (Gradle, DerivedData, stale projects, trash) have no cleaner; devsweep must delete folders anyway. | Rejected. |

## Decided by the owner

- **Choosing (option A):** `devsweep clean` prints the full plan, then asks
  once: `Clean N items, ~X GB? [y/N]`.
- **Per-item prompts:** `-i` / `--interactive` asks
  `Clean <name> (~X GB, <how>)? [y/N/q]` per item; `q` stops (nothing more is
  touched) and the summary still prints. Not combinable with `--yes`.
- **Levels:** `safe` by default; `--level review` adds review items. `backup`
  items are never selected by level, only by naming them, and always go to the
  trash.
- **`--yes`** skips the question for `safe`/`review` items only; a run that
  includes a `backup` item without a prompt (`--yes` or no terminal) refuses
  before touching anything (exit 1).
- **Missing cleaner tool:** a `safe`/`review` item whose clean command's
  binary is missing falls back to deleting its measured paths (if it has any).
- **Docker helper image:** devsweep never runs `docker pull`; without a local
  `busybox` or `alpine` image the volume is skipped with the pull command to run.
- **Trash purge at the start of each `clean`:** entries older than
  `trash_retention_days` (default 30) are purged first and reported. New config
  key `auto_purge` (default `true`) turns it off; `trash_retention_days: 0`
  keeps its existing meaning ("use the default").

## Design

### 1. Commands and flags

```
devsweep clean [ID…] [--level safe|review] [--dry-run] [--yes | -i] [--json]
devsweep trash list [--json]
devsweep trash restore <entry-id>
devsweep trash purge [--older-than <N>d] [--yes]
```

- `ID…`: item IDs (`uv-cache`, `xcode-simulators/<udid>`) or rule/provider IDs
  (all of that rule's items). An unknown ID → exit 1 before any change.
  Named IDs ignore `--level` (naming is the choice) but still pass every check.
- `--dry-run`: print the plan and stop. `--json`: allowed only with
  `--dry-run` or `--yes`; prints the plan or the result as JSON.
- No terminal on stdin and no `--yes`/`--dry-run` → exit 1
  (`clean needs a terminal to confirm; use --yes or --dry-run`).
- Exit codes: 0 every selected item done; 1 error before any change (bad
  flags, unknown ID, refused backup without prompt, lock held); 2 partial
  (some items skipped at re-check or failed); 130 interrupted.

### 2. The run

1. Take an exclusive lock (`<state>/lock`, `flock`); if held → exit 1
   (`another devsweep clean is running`).
2. Fresh `audit.Run` (same rules, providers, config, ignore).
3. Select: by IDs, else by level. Exclude, with a reason shown in the plan:
   busy items, items with unreadable paths (`has unreadable folders`), items
   with nothing to run (§3), `backup` items not named.
4. Checks that exit 1: unknown ID, a named `backup` item with `--yes` or
   without a terminal (refused). All of them run before anything is purged or
   touched.
5. Auto-purge expired trash (§7) unless `auto_purge: false` or `--dry-run`;
   every purged entry is logged (`purge`).
6. Print the plan (each item: risk, name, estimate, HOW) and the totals
   (`frees ~X now · Y to trash`), then confirm (A, `-i` or `--yes`).
7. For each confirmed item, in plan order: **re-check** (§4), then run its one
   action (§3), log it, print one result line.
8. Measure free space after; print the summary (done / partial / skipped /
   failed, estimated vs actually freed, moved to trash).

Ctrl-C: the item in progress finishes or rolls back (§5), no further item
starts, the summary prints, exit 130.

### 3. One action per item

| Item | Action |
| --- | --- |
| `backup` with paths | move to trash (§5) |
| `backup`, Docker volume (no paths) | export → verify → remove (§6) |
| `safe`/`review` with a clean command | run the command (binary missing → delete paths, if any) |
| `safe`/`review` with paths, no command | delete the measured paths (§4) |
| anything else | not selectable: `nothing to clean` |

- A `backup` item never runs a clean command. `rules.Validate` rejects
  `risk: backup` with a `clean` command (`backup rules cannot have a clean
  command`); the engine also refuses a provider candidate that has both
  (`invalid: backup with a clean command`). HOW shows `move to trash` /
  `export to trash` for every backup item.
- Clean commands run through `execx.Runner` with their own timeout
  (`clean_timeout`, default 30 minutes), neutral cwd and the existing locked
  environment.
- **Commands must act only on the measured set.** Built-in commands are
  reviewed: `brew cleanup -s` also deletes old formula versions, so
  `homebrew-cache` drops its command and deletes the cache folder instead.
  Simulator and runtime commands name explicit UDIDs / identifiers. Docker
  prune commands act on what the fresh audit measured moments before; their
  freed space is whatever the measurement shows. A test lists every built-in
  command with the reason it is scoped.

### 4. Re-check and delete

Immediately before each action (not at plan time):

- Re-check busy (rule busy spec or provider state).
- For every path: `paths.CheckTarget` again; resolve symlinks; the action
  uses the **resolved** path, which must also pass `CheckTarget`; the path
  itself must not be a symlink (`is a symlink`); every component below the
  item's scope (home for rules, the provider's scope root for providers) is
  checked with `Lstat` — an intermediate symlink → `path goes through a
  symlink`.
- Any failure → the item is skipped with the reason; nothing of it is touched.

**Delete the measured set only.** `audit.Item` gains `Exclude []string`
(JSON `exclude`): the paths inside the item's paths that the audit did not
count (owned by another item, ignored, cloud). Delete:
- no exclusions under a path → remove the whole path with the same walker
  (never `os.RemoveAll`, which would descend into mount points; symlinks are
  removed as links and never followed);
- exclusions under it → walk it, remove everything that is not an excluded
  path or an ancestor of one; keep the excluded subtrees and their ancestor
  directories;
- never descend into another filesystem (mount point) — keep it;
- a remove error on one entry → keep going, report the item as partial with
  the first error.

### 5. Trash

- Root: `<state>/trash/` (`~/.local/state/devsweep/trash/`). An entry is a
  directory `<UTC yyyymmdd-hhmmss>-<n>/` holding the moved data and
  `manifest.json` (entry id, item id, rule id, name, risk, kind `paths` or
  `docker-volume`, original paths, stored names, estimated bytes, created
  time, devsweep version). Entry directories are `0700`.
- **Move = rename.** Paths on another filesystem than the trash root use
  `<mount root>/.devsweep-trash/<entry>/` instead; if that can't be created →
  skip (`cannot trash on this volume`). Never copy-then-delete.
- A `backup` item whose paths contain exclusions → skipped
  (`contains excluded paths`); moving the tree would move what the audit left
  out.
- If a rename fails partway (several paths), the already-moved paths are
  renamed back and the item is reported failed.
- **Restore:** only when every original path is free (else
  `original path exists: <p>`, nothing moved); renames back; deletes the empty
  entry; logged. Docker entries: §6.
- **List:** entries with name, kind, size, age, expiry.
- **Purge:** deletes entries (all with `--yes`/confirmation, or
  `--older-than`); measured freed space reported. Every path purge deletes
  must be inside a trash root by identity (never follows symlinks).

### 6. Docker volumes

Export (as decided earlier, with one open point below):
1. Free space on the trash volume ≥ volume size + 10% (`not enough free space
   to export <name>`).
2. Helper image: a local `busybox` or `alpine` image (`docker image inspect`).
   If neither exists locally, the volume is skipped with
   `needs a local busybox or alpine image; run: docker pull busybox`.
   devsweep never pulls images itself (owner's decision, 2026-12-10; replaces
   the earlier "pulled if absent").
3. `docker run --rm -v <vol>:/v:ro -v <entry>:/out <image> tar -C /v -cf /out/volume.tar .`
4. Verify: exit 0, `volume.tar` exists, reads fully with Go `archive/tar`.
5. `docker volume rm <vol>` (fails if a container started using it → delete
   the tar, item failed, volume untouched).
6. Manifest records name, driver, labels.
Restore: refuse if a volume with that name exists; `docker volume create`
with the recorded driver and labels; untar into it with the same helper.
Any failure removes the partial tar / new volume.

### 7. Config and state

- New config keys: `auto_purge` (bool, default true), `clean_timeout`
  (duration string, default `30m`). Strict like the rest.
- State: `<state>/lock`, `<state>/log.jsonl`, `<state>/trash/`. Created `0700`
  / `0600` on first use (the first time devsweep writes state).
- Log line (JSON): time, run id, action (`clean`, `trash`, `restore`,
  `purge`, `skip`, `fail`), item id, rule id, paths, command, estimated bytes,
  result, error. Append-only; a log write failure stops the run before the
  next item (no unrecorded actions).

### 8. Measuring freed space

Free space (statfs) is read before the first action and after the last, per
filesystem touched; "actually freed" is the sum of the deltas. Shown next to
the estimate. Trash moves count as `moved to trash`, never as freed.

### 9. Follow-ups closed by this plan

| Follow-up | Resolution |
| --- | --- |
| Firmlink parents of home (`/System/Volumes/Data`) | `CheckTarget` also rejects any existing directory that is, by identity, an ancestor of home's firmlinked form (on darwin: `/System/Volumes/Data` + each ancestor of home). |
| Re-collect, never trust stored JSON | §2 step 3. |
| No-paths/no-clean never counted | §3 `nothing to clean`; audit drops such non-backup candidates with that reason too. |
| Clean only the measured set | §4 `Exclude`. |
| Clean-time CheckTarget re-check | §4. |
| Dangling symlinks in the partial-resolution walk | `CheckTarget` also checks the link target text of a dangling symlink component (`os.Readlink`, joined and cleaned). |
| AVD intermediate symlinks | §4 component `Lstat` check against the provider scope root. |
| Backup item with a clean command | §3 (Validate + engine refuse; HOW always trash). |
| Config warnings only in `doctor` | Printed on stderr by `audit` and `clean` too. |
| Rule files ignore a second YAML document | Rejected like config (`only one YAML document is allowed`), empty trailing documents allowed. |
| `size.Newest` zero time for symlink/non-dir root | Treated as incomplete → `could not check age`. |
| Ignore matching every form; reject glob/relative | `ignore` entries matched against the cleaned, resolved and partially-resolved forms (same as `CheckTarget`); glob characters or relative entries are a config error. |
| stale-projects git-tracked build folders | An artifact folder inside a git repo is offered only if `git ls-files -- <dir>` lists nothing; git failure → not offered (`could not check git`). |
| Tool commands act on the measured set | §3 review + test. |
| `Resolve` dedupes by cleaned path only | Dedupe by file identity too. |

## Settled after builder review (builder's calls)

1. **Docker export bind mounts:** if the VM can't mount the trash entry as
   `/out` (custom `XDG_STATE_HOME`, external-volume trash), the export fails
   at verify; the message names the likely cause (`the Docker VM may not share
   <dir>`). No up-front detection.
2. **Docker prune race:** dangling images and stopped containers are removed
   **by explicit ID** (`docker image rm <ids>`, `docker rm <ids>`); unused
   images are removed **by `repository:tag`** (an image with several tags
   cannot be removed by ID without force), so nothing created after the audit is touched. The
   Docker provider's candidates carry those IDs (a `Targets []string` field on
   `audit.Candidate`/`audit.Item`, JSON `targets`), and the re-check confirms
   each ID still exists and is still unused (gone or now used → dropped from
   the command; none left → item skipped). Build cache has no per-ID removal:
   `docker builder prune -f` stays, documented as acting on the cache as it is
   at clean time (regenerable, `safe`).
3. **A failing clean command** (non-zero exit or timeout) fails the item; no
   fallback to deleting paths (fallback only when the binary is missing). A
   command that cleans less than estimated is fine: the measured delta is the
   truth.
4. **Exit codes for choices:** answering `N` at the confirmation → exit 0,
   `nothing cleaned`; `q` in `-i` → 0 if every item attempted succeeded, else
   2; all items skipped at re-check → 2; Ctrl-C → 130.
5. **Live backup data:** `claude-mem` keeps its busy spec. `claude-projects`
   gets no busy spec: it only ever offers transcript folders untouched for 30+
   days (`min_age_days`), and a `claude` process check would keep it busy
   forever for anyone who uses Claude Code. Restore undoes a mistake.
6. **Nested items are disjoint:** a parent item's `Exclude` contains every
   path owned by another item, so each item is acted on separately and order
   doesn't matter. The engine still re-checks existence: a path already gone
   is `already removed`, not an error.

## Testing

- All deletion tests run in `t.TempDir()` fake homes; a helper asserts no path
  outside the temp root was touched (snapshot of the parent before/after).
- Engine tests per action kind, per re-check failure, Ctrl-C mid-run, lock
  held, partial rename rollback, restore conflicts, purge identity checks.
- Docker export/restore with `FakeRunner` plus real `archive/tar` files.
- CLI tests: plan text, A / `-i` / `--yes` / no-terminal paths, exit codes,
  `--json` shape.
- Real-machine check at the end: `--dry-run` on the owner's Mac, then one
  real `clean` of a single safe item the owner chooses, and a trash
  round-trip on a temp folder.

## Left to the builder

Package layout inside `internal/clean` and `internal/trash`, exact plan and
summary formatting (within the wording above), log field names, how the
interactive prompt reads input (must be testable), entry id format beyond the
given shape.
