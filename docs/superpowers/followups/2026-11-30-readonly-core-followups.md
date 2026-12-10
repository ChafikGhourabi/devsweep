# Follow-ups from the read-only core (plan 1)

From the final whole-branch review of `feat/readonly-core`. Carry the first
list into the next plans' Global Constraints or first task.

## Resolved by plan 2 (providers)

- **Busy detection for providers** uses exact state/argv matches, not
  substrings of a whole command line.
- **Stable item IDs for provider items:** `<provider>/<suffix>` (UDID, runtime
  identifier, AVD name, volume name, project path relative to home).
- **Cloud folders** are skipped for project roots (stale-projects).
- **Symlinked project roots** are resolved before the cloud check.
- **Home is never a project** (nor any ancestor of it).
- **Docker is local-only:** remote `DOCKER_HOST` or context endpoints are skipped.
- **The engine rejects unsafe provider paths** (empty, relative, `/`, home, ancestors of home).
- **No Command Line Tools dialog from audit:** xcrun and git are not run on
  macOS until `xcode-select -p` succeeds.
- **Rule/provider ID collisions** are skipped (`conflicts with provider <id>`).

## Resolved by plan 3a (hardening)

- **Path guard:** one guard (`paths.CheckTarget`, `paths.CloudDirs(home)`)
  rejects `/`, `$HOME`, ancestors of home and anything under cloud folders,
  including roots under them, for command-derived and static rule paths and
  for provider paths. `Expand` is strict: an unset `$VAR` drops the path with
  an `unset variable` skip reason, and HOME is no longer re-expanded.
- **Stable item IDs:** each_child rules with several paths use a `key`
  (`<rule>/<key>/<child>`, e.g. `xcode-device-support/ios/<child>`); duplicate
  IDs are skipped with `duplicate id`.
- **Accounting order:** the age filter runs before ownership, so dropped items
  no longer consume inodes or order-dependent `measured` entries; a failure to
  read the age gives `could not check age`.
- **Rule hygiene:** rule and config files are decoded strictly (unknown fields
  skip the rule with a warning); invalid `risk` values are skipped; one bad
  list element no longer drops a whole file.
- **Config validation:** negative `trash_retention_days` / `stale_days` are rejected.
- **Cancellation:** Ctrl-C stops measuring, prints `interrupted` only and exits 130.
- **Busy checks fail closed:** `ps` errors, a missing `lsof`, and non-zero
  `lsof` with output all count as busy, with the reason. Provider busy checks
  (Android, simulators incl. Booting / Shutting Down) fail closed as well.
- **Busy matching decision (owner, do not reverse):** rule busy matching stays
  a substring search over each line of `ps -A -o args=`. An earlier follow-up
  said to match the process basename or `argv[0]`; the owner rejected that,
  because exact names miss interpreter-run tools (the claude-mem worker runs as
  `bun …/worker-service.cjs`, VS Code helpers are `Code Helper (Renderer)`).
  Exact names would err toward deleting under a running tool; a whole-line
  search errs toward greying the item out. Loose patterns were tightened
  instead (e.g. the VS Code pattern) and every failure to check counts as busy.
  Provider state checks (simctl state, `-avd <name>`) stay exact.
- **Provider items:** simulator scope gate with an `IsAbs` guard and negative
  tests; `simctl delete unavailable` scoped; AVD directory symlinks rejected
  (`Lstat`); Docker stopped containers limited to `exited`/`created`/`dead`;
  stale-projects `ReadDir` errors reported as unreadable; symlinked marker and
  artifact files ignored; `Candidate.Risk` validated and nil providers guarded;
  the stale walk stays on one filesystem; provider warnings are race-free.
- **Stale projects:** last activity is the newest of the last commit, the mtime
  of `.git/index` / `.git/HEAD`, and the newest file outside build folders
  (owner's decision; supersedes design spec "Resolved after builder review" item 4).
- **HOW column:** backup items read `move to trash`, items with no paths and no
  command (Docker volumes) read `export to trash`.

## Must fix in plan 3b (clean)

- **Re-collect and re-check after symlink resolution.** Scope checks are
  lexical; clean must re-run Collect and re-check, and never trust stored audit JSON.
- **No-paths / no-clean items never count as deleted** (Docker volumes).
- **Clean only the measured set.** `Item.Paths` keeps paths owned by another target.
- **Clean-time `paths.CheckTarget` re-check (TOCTOU):** re-run the guard
  immediately before acting, not only at audit time.
- **Dangling symlinks in the partial-resolution walk:** a link inside a path
  pointing at a missing cloud target is not followed by the walk.
- **AVD intermediate symlinks:** `Lstat` checks only the last component and
  `within` is lexical; resolve and re-check before acting.
- **VS Code Linux AUR pattern:** the busy pattern misses
  `/opt/visual-studio-code/code`, so that install fails open; add it.
- **Backup item with a clean command:** the HOW column shows only the command
  (no trash mention); pin the precedence with a test and decide the wording
  before clean acts on it. A non-backup item with no paths and no command reads
  "delete"; decide whether that state should be rejected.
- **Case-insensitive APFS:** `/users` vs `/Users` is not normalised by the guard.
- **Config warnings** (`project_roots` drops) show only in `doctor`; check
  against "every drop leaves a skip reason".
- **Slow cancel / second Ctrl-C:** `ctx` is not checked inside the ReadDir
  batch loop, and a second Ctrl-C is swallowed (`stop()` not called on Done).
- **Rule files ignore a second YAML document** (safer, but inconsistent).
- **Stale-projects time:** a symlink or non-dir root returns zero time (looks
  old); decide before clean uses it.

## Later / polish

- Providers run sequentially with no overall deadline (worst case about 50 s).
- `--category` still runs every provider.
- No test of real-run `resolve()` precedence.
- `inspect` re-runs the full audit (~14 s); resolve only matching rules.
- `scan` ignores `Deps` (not injectable) and config `ignore`.
- Symlinked rule roots are counted as the link only.
- `OSRunner` uses `os.TempDir()` as cwd; fall back to `/tmp` if `$TMPDIR` is missing.
- Many `empty: <id>` lines on real machines — consider collapsing or `--verbose`.
- Document skip reasons (`not found`, `not readable`, `ignored`, `empty`,
  `newer than N days`, `owned by <id>`) in the README's JSON section.
- `go.mod` could drop to `go 1.26.0` (dependency floor) to widen support.
- Linux busy patterns for Cursor (AppImage, deb) are missing.
- A user rules file using YAML merge keys (`<<:`) is rejected by strict fields.
- Over-broad but fail-closed busy patterns (`uv `, `worker-service`); the
  lsof-missing reason names only `Ports[0]`.
- Test coverage: Resolve-level tests for unsafe cloud paths and unsafe glob
  matches, a missing path yielding no reason, `LoadBuiltin` unknown-field
  failure; a mid-walk cancel test and scan/Execute cancel tests; warn + items
  together; busy precedence in HOW; `TestGitFileWorktree` asserting git is
  consulted; a device-boundary test; early-exit assertions in the stale walk.
- The backstop builds a partial `rules.Rule` for `addSkip`; `Resolve` can return
  duplicate reasons (deduped later); two rules tests assert only counts or
  prefixes; stale-projects can emit a duplicate unreadable warning (deduped by
  `addSkip`).
- Minor cleanups: stale-projects walks twice (Newest + Measure); the risk set
  is a switch (use a helper); the `done` flag is not deferred (panic path);
  `yamlKeys` splits on commas manually.
- Smaller items: timeout errors not distinguishable; literal `[` in paths is
  globbed; table cells not sanitised; volume `HasMacInfo` true when
  `APFSContainerFree` missing; scan table shows `~0 B` noise.
