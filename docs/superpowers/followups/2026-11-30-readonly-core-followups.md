# Follow-ups from the read-only core (plan 1)

From the final whole-branch review of `feat/readonly-core`. Carry the first
list into the next plans' Global Constraints or first task.

## Must fix before the clean/trash plan

- **Path safety guard:** reject `/`, `$HOME`, ancestors of home and anything
  under cloud folders, for both command-derived paths (`rules/resolve.go`) and
  `Expand` results with unset `$VAR` (`$X/foo` → `/foo`).
- **Cloud folders:** skip/refuse roots *under* `~/Library/CloudStorage` and
  `~/Library/Mobile Documents`, not only the exact paths (`size.go`). Move the
  list to one place (`paths.CloudDirs(home)`); audit and scan duplicate it today.
- **Busy checks must fail closed:** match process basename/argv[0], not a
  substring of the whole command line (`"/code"` matches any `~/code/...`
  arg); treat `ps` errors and non-zero `lsof` with output as busy.
- **Stable item IDs:** each_child rules with several parent paths can produce
  duplicate IDs (`xcode-device-support`).
- **Accounting order:** items dropped by min-age still consume inodes, and
  `measured[p]` is set before the min-age filter → order-dependent undercount.
- **Rule hygiene:** decode user rules with known-fields checking (a typo like
  `each_childs` silently changes meaning); warn on duplicate IDs; per-rule
  guard test on clean command + risk for built-ins.
- **Config validation:** reject negative `trash_retention_days` / `stale_days`.
- **Cancellation:** `size.Measure` should honour `ctx` (needed by the TUI and clean).

## Later / polish

- `inspect` re-runs the full audit (~14 s); resolve only matching rules.
- `scan` ignores `Deps` (not injectable) and config `ignore`.
- Symlinked rule roots are counted as the link only.
- `OSRunner` uses `os.TempDir()` as cwd; fall back to `/tmp` if `$TMPDIR` is missing.
- Many `empty: <id>` lines on real machines — consider collapsing or `--verbose`.
- Document skip reasons (`not found`, `not readable`, `ignored`, `empty`,
  `newer than N days`, `owned by <id>`) in the README's JSON section.
- `go.mod` could drop to `go 1.26.0` (dependency floor) to widen support.
- Smaller items: timeout errors not distinguishable; `Expand` re-expands `$` in
  HOME; one bad list element drops a whole rule file; literal `[` in paths is
  globbed; table cells not sanitised; volume `HasMacInfo` true when
  `APFSContainerFree` missing; scan table shows `~0 B` noise.
