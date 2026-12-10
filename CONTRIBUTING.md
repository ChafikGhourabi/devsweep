# Contributing to devsweep

Thanks for helping. The most valuable contribution is usually a **new rule**: a
place where some developer tool leaves gigabytes behind.

## Adding a rule

Built-in rules live in `internal/rules/builtin/*.yaml`, grouped by category
(`apple`, `android`, `package-caches`, `editors`, `ai-tools`, `other`).

```yaml
- id: uv-cache                 # lowercase, digits, dashes; unique
  name: uv cache
  category: package-caches
  risk: safe                   # safe | review | backup (see below)
  paths:
    - command: [uv, cache, dir]  # ask the tool first…
    - "~/.cache/uv"              # …fall back to static paths
    - path: "~/Library/Caches/uv"
      os: [darwin]
  clean:
    command: [uv, cache, prune]  # prefer the tool's own cleaner
  busy:
    processes: ["uv "]           # substring anywhere in a running command line
  notes: Rebuilt on next install.
```

Rule files are read strictly: an unknown field (a typo such as `each_childs`)
makes devsweep skip the rule with a warning. A rule with `each_child: true` and
several paths gives each path a `key` (lowercase letters, digits and hyphens); it becomes part of the item IDs
(`<rule>/<key>/<child>`, e.g. `xcode-device-support/ios/<child>`). Busy
`processes` entries are matched anywhere in a process's command line, so use a
distinctive fragment (such as an install path), and a failure to check counts as
busy.

Choosing `risk`:

- **safe**: regenerates by itself (caches, build output).
- **review**: recoverable but costs time (emulators, old archives, unused images).
- **backup**: cannot be regenerated (databases, volumes, history). These are moved to trash, never deleted outright.

Add the rule to the fake-home test in `internal/rules/builtin_test.go` when it
needs a new fixture. You can try a rule without rebuilding by dropping it in
`~/.config/devsweep/rules/` and running `devsweep audit`.

## Writing a provider

Use a provider (Go code) instead of a rule when the data needs a real query:
a tool's JSON, a state file, a daemon. Providers live in
`internal/providers/<name>/` and implement `audit.Provider`:

```go
type Provider interface {
    Info() ProviderInfo                                   // ID, Name, Category, Platforms, Tools
    Collect(ctx context.Context, env Env) ([]Candidate, error)
}
```

- **Errors:** return `audit.ErrNotFound` (tool or folder missing),
  `audit.ErrNotRunning` (daemon down) or a plain error (shown as
  `error: <message>`). A failing provider is skipped, never fatal. Run
  external commands only through `env.Runner` (`execx.Runner`).
- **Candidate fields:** `Suffix` (item ID becomes `<provider-id>/<suffix>` and
  must be stable across runs: UDID, name, project path relative to home),
  `Name`, `Risk`, `Paths` (measured by devsweep, ownership applies) or `Bytes`
  (tool-reported size, only when there are no paths), `NewestMod`, `Clean`
  (argv, never run today), `Notes`, `Busy` and `BusyReason`.
- **Scope roots:** declare the one directory tree a provider may touch (for
  example `~/Library/Developer/CoreSimulator/Devices`). Drop every path
  outside it before returning, with a lexical check that fails closed:
  reject relative paths, `..` segments, the root itself and anything not
  strictly below it. Never measure a path you did not verify.
- **Busy:** decide from exact state fields (a device's `state`, a process's
  argv tokens), never a substring of a whole command line.
- **Fixtures:** put real tool output shapes in `testdata/`, but with
  synthetic names (no real projects, images, volumes or UDIDs from your
  machine); build file trees in `t.TempDir()` and use `execx.FakeRunner`.
- **Register:** add one line to `Builtin` in `internal/providers/registry.go`
  and update the expected IDs in `internal/providers/registry_test.go`.

## Development

```sh
go test -race ./...          # tests
golangci-lint run ./...      # lint (v2; config in .golangci.yml)
GOOS=linux go build ./...    # must also build for Linux
goreleaser release --snapshot --clean   # full release build into dist/, nothing published
```

Tests must not touch your real home directory: build fixtures in `t.TempDir()`
and inject a fake `execx.Runner` instead of calling real tools.

### Code that deletes or moves files

- `os.Remove`, `os.RemoveAll` and `os.Rename` (outside tests) may only appear in
  `internal/clean` and `internal/trash`. `TestDestructiveCallsConfined`
  (`internal/clean/confined_test.go`) fails the build otherwise. Audit, rules,
  providers, scan and the rest of the CLI only read.
- Any test that deletes or moves something must run inside a
  `testfs.NewWorld(t)` home (`internal/testfs`): it gives a fake home and state
  directory in a temp root and fails the test if its canary tree (a sibling
  temp tree) changed or if the parent directory's direct listing changed. It
  does not watch the rest of the disk. Never point a test at your real home, and never run
  `devsweep clean`, `trash restore` or `trash purge` for real while developing
  (use `clean --dry-run`).
- Fail closed: when a check cannot decide, skip the item with a reason.

## Commits and pull requests

- Use [Conventional Commits](https://www.conventionalcommits.org/): `feat: …`,
  `fix: …`, `perf: …`, `docs: …`, `ci: …`, `chore: …`, `test: …`, `refactor: …`.
  `feat` and `fix` drive the version number and the CHANGELOG, so pick them carefully.
- PRs must pass CI (tests on macOS and Linux, lint, vulnerability check) and be
  up to date with `main` before merging.

## Releases

Releases are automated with release-please and GoReleaser. After merges to
`main`, a "chore(main): release x.y.z" PR keeps the next version and CHANGELOG
up to date. Merging it tags the release, publishes binaries for macOS and Linux
(amd64 and arm64) with checksums and signed build-provenance attestations.
