# devsweep hardening before clean (plan 3a) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make everything `audit` reports (paths, busy state, IDs, sizes) safe for the upcoming `clean` to act on, without adding any command or delete code.

**Architecture:** One path guard in `internal/paths` (`CheckTarget`, `CloudDirs`, a strict `Expand`) is called for every rule and provider path. Every other fix stays in the package that owns the code: busy checks fail closed, rule and config files decode strictly, `size.Measure` honours cancellation, the audit engine filters by age before claiming ownership, and providers tighten scope and busy detection.

**Tech Stack:** Go (go.mod `go 1.27.4`), standard library, `gopkg.in/yaml.v3`, cobra. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-08-devsweep-hardening-design.md` (the "design"). Background: `docs/superpowers/specs/2026-11-30-devsweep-design.md` and `docs/superpowers/followups/2026-11-30-readonly-core-followups.md`.

## Global Constraints

Plans 1 and 2's Global Constraints still hold (`docs/superpowers/plans/2026-11-30-devsweep-readonly-core.md`, `docs/superpowers/plans/2026-12-07-devsweep-providers.md`), except where this list replaces them:

- Nothing is deleted, moved or modified. The only file devsweep writes is still the default `config.yaml` on first run.
- No new dependencies. External commands only through `execx.Runner`.
- **Fail closed.** When a check cannot decide, the item is greyed out (busy, with the reason) or the path is dropped with a skip reason. Never the other way.
- **Every dropped path or item leaves a skip reason** visible in `audit` (text and `--json`) and `inspect`. Exact reason texts are given per task and must match.
- **Busy matching stays a substring search over each line of `ps -A -o args=`.** This replaces plan 2's "exact matches, never a substring" line for rule busy specs (owner's decision, design "Decided by the owner"). Provider state checks (simctl state, `-avd <name>`) stay exact.
- Item IDs depend only on the rule or provider declaration and the item itself, never on what else exists on disk.
- Tests must pass in macOS temp dirs (`/var` → `/private/var`) and on Linux CI. Fixtures are synthetic: no real names from the owner's machine (public repo).
- Every task ends with `go test ./...` and `golangci-lint run` passing.

## Review Focus

1. **Symlinked home** (`/home` → `/var/home` on some Linux systems, or `$HOME` set to a symlink): home itself and every folder above it must still be rejected as targets, whichever form the path is written in. Test in Task 1.
2. **A user rule whose command prints home, `/` or a cloud-storage folder:** the path is dropped with an `unsafe path` reason and the rule is not reported as `not found`. Test in Task 2.
3. **Ctrl-C while a provider command is still running** (before any measuring starts): `audit` prints no report and exits 130. Test in Task 6.
4. **An empty or comment-only `config.yaml`:** defaults apply and there is no error, even with strict decoding. Test in Task 4.
5. **Two rules with the same ID in one user file:** the later one wins and a warning names the file. Test in Task 3.

---

## File structure

```
internal/paths/paths.go           CloudDirs, CheckTarget, Expand (strict)         Task 1
internal/rules/resolve.go         Resolve → []Resolved + skip reasons             Task 2
internal/rules/rule.go            PathSpec.Key; each_child validation             Task 2
internal/rules/strict.go          checkFields (new)                               Task 3
internal/rules/load.go            per-rule parse, duplicate user IDs              Task 3
internal/rules/builtin/apple.yaml keys for xcode-device-support                   Task 2
internal/rules/builtin/editors.yaml  tightened VS Code busy patterns              Task 5
internal/config/config.go         strict keys, negative values                    Task 4
internal/busy/busy.go             fail-closed checks                              Task 5
internal/size/size.go             Measure(ctx, …), Newest                         Tasks 6, 7
internal/size/size_unix.go        Device                                          Task 10
internal/audit/audit.go           Run → (Report, error), age filter, IDs          Tasks 2, 6, 7
internal/audit/provider.go        CheckTarget, Env.Warn, risk + nil checks        Tasks 1, 8
internal/providers/registry.go    Builtin → (providers, warnings)                 Task 1
internal/providers/xcode/*.go     scope, busy states, explicit UDIDs              Task 9
internal/providers/android/avds.go  Lstat, ps failure busy                        Task 9
internal/providers/docker/docker.go stopped-container states                      Task 9
internal/providers/projects/stale.go combined activity, st_dev, markers, warnings Task 10
internal/scan/scan.go             DefaultSkip removed (use paths.CloudDirs)       Task 1
internal/cli/*.go                 wiring, exit 130, HOW wording, doctor warnings  Tasks 1, 6, 11
README.md, CONTRIBUTING.md, docs/superpowers/…                                     Task 12
```

---

### Task 1: One path guard

**Files:**
- Modify: `internal/paths/paths.go`, `internal/paths/paths_test.go`
- Modify (callers): `internal/rules/resolve.go`, `internal/providers/registry.go`, `internal/providers/registry_test.go`, `internal/cli/env.go`, `internal/cli/doctor.go`, `internal/cli/scan.go`, `internal/scan/scan.go`, `internal/scan/scan_test.go`, `internal/audit/audit.go`, `internal/audit/provider.go`, `internal/audit/provider_test.go`, `internal/providers/projects/stale.go`

**Interfaces:**
- Produces:
  - `func CloudDirs(home string) []string`: `~/Library/CloudStorage` and `~/Library/Mobile Documents` under `home`, each as written and also symlink-resolved when that differs, de-duplicated.
  - `func CheckTarget(p, home string) error`: nil, or an error whose text is exactly one of `empty path`, `relative path`, `filesystem root`, `home folder`, `contains the home folder`, `in cloud storage`.
  - `func Expand(p, home string, getenv func(string) string) (string, error)`: error text `unset variable $NAME` for the first unset or empty variable.
  - `func Builtin(cfg config.Config, dirs paths.Dirs) ([]audit.Provider, []string)` in `internal/providers`; the strings are warnings.
  - `state.ConfigWarnings []string` in `internal/cli/env.go`.
  - Provider skip reason: `unsafe path: <path> (<CheckTarget error>)`.

- [ ] **Step 1: Write the failing tests** in `internal/paths/paths_test.go`

```go
func TestCheckTarget(t *testing.T) {
	home := t.TempDir() // unresolved on macOS: /var/... -> /private/var/...
	real, _ := filepath.EvalSymlinks(home)
	cloud := filepath.Join(home, "Library", "CloudStorage", "Dropbox")
	mustMkdir(t, cloud)
	mustMkdir(t, filepath.Join(home, ".cache", "x"))
	mustSymlink(t, cloud, filepath.Join(home, "to-cloud"))
	mustSymlink(t, filepath.Dir(real), filepath.Join(home, "up"))
	cases := map[string]string{
		"":                                    "empty path",
		"rel/x":                               "relative path",
		"/":                                   "filesystem root",
		home:                                  "home folder",
		real:                                  "home folder",
		filepath.Dir(home):                    "contains the home folder",
		filepath.Dir(real):                    "contains the home folder",
		filepath.Join(home, "Library", "CloudStorage"):                   "in cloud storage",
		cloud:                                                             "in cloud storage",
		filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs"): "in cloud storage",
		filepath.Join(home, "to-cloud"):       "in cloud storage",
		filepath.Join(home, "up"):             "contains the home folder",
		filepath.Join(home, ".cache", "x"):    "",
		filepath.Join(home, "Library", "CloudStorageX"): "",
	}
	for p, want := range cases {
		err := CheckTarget(p, home)
		if (want == "") != (err == nil) || (err != nil && err.Error() != want) {
			t.Errorf("CheckTarget(%q) = %v, want %q", p, err, want)
		}
	}
}

func TestCheckTargetSymlinkedHome(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "var", "home", "u")
	mustMkdir(t, real)
	mustMkdir(t, filepath.Join(real, "Library", "CloudStorage", "x"))
	link := filepath.Join(base, "home")
	mustSymlink(t, filepath.Join(base, "var", "home"), link)
	home := filepath.Join(link, "u") // $HOME as a symlinked path
	for p, want := range map[string]string{
		real:                  "home folder",
		filepath.Dir(real):    "contains the home folder",
		link:                  "contains the home folder",
		filepath.Join(real, "Library", "CloudStorage", "x"): "in cloud storage",
	} {
		if err := CheckTarget(p, home); err == nil || err.Error() != want {
			t.Errorf("CheckTarget(%q) = %v, want %q", p, err, want)
		}
	}
}

func TestExpandStrict(t *testing.T) {
	get := env(map[string]string{"A": "/a", "x": "BAD"})
	if got, err := Expand("$A/c", "/h", get); err != nil || got != "/a/c" {
		t.Fatal(got, err)
	}
	for _, p := range []string{"$NOPE/foo", "${NOPE}/foo"} {
		if _, err := Expand(p, "/h", get); err == nil || err.Error() != "unset variable $NOPE" {
			t.Fatalf("%s: %v", p, err)
		}
	}
	if got, err := Expand("~/a", "/h$x", get); err != nil || got != "/h$x/a" {
		t.Fatalf("home must not be re-expanded: %q %v", got, err)
	}
}
```

`mustMkdir` and `mustSymlink` are small `t.Helper()` wrappers that call `t.Fatal` on error. Update the existing `TestExpand` to the two-value signature.

- [ ] **Step 2: Run the tests and confirm they fail**

Run: `go test ./internal/paths/`
Expected: FAIL (build errors: `CheckTarget`, `CloudDirs` undefined; `Expand` returns one value)

- [ ] **Step 3: Implement `CloudDirs`, `CheckTarget` and strict `Expand` in `internal/paths/paths.go`**

`CheckTarget`: check empty, relative, then compare every form of `p` (cleaned, and resolved if `EvalSymlinks` succeeds) against every form of home (same two forms) and every entry of `CloudDirs` for both home forms. Root check comes first, then home folder, then contains home, then cloud. A form that does not resolve is used in cleaned form only.
`Expand`: expand `$VAR` with `os.Expand` first (recording the first unset or empty name), then replace a leading `~`/`~/`.

- [ ] **Step 4: Update every caller so the build is green**
  - `rules/resolve.go`: on an `Expand` error, skip that path spec (Task 2 adds the reason).
  - `providers/registry.go`: an `Expand` error skips that root and adds the warning `project_roots entry "<entry>" skipped: <err>`. `registry_test.go` gets the two-value return.
  - `cli/env.go`: an `Expand` error in `ignore` makes `resolve()` return `config: ignore entry "<entry>": <err>`. Registry warnings go into `st.ConfigWarnings`.
  - `cli/doctor.go`: print each config warning as `  warning: <w>` right after the `config:` line.
  - `scan`: delete `DefaultSkip`; `cli/scan.go` and `scan_test.go` use `paths.CloudDirs(home)`.
  - `audit/audit.go`: the `skip` list becomes `paths.CloudDirs(env.Home)`.
  - `providers/projects/stale.go`: delete `cloudDirs`; use `paths.CloudDirs(home)`.
  - `audit/provider.go`: delete `safeProviderPath`. In `collectProviders`, a path failing `paths.CheckTarget(path, env.Home)` is dropped and records `unsafe path: <path> (<err>)` on the provider via `addSkip`. Update `TestProviderUnsafePathsDropped` to assert those reasons, for example `unsafe path: / (filesystem root)`.

- [ ] **Step 5: Add tests for the new caller behaviour**
  - `internal/cli/audit_test.go` `TestIgnoreUnsetVariableIsError`: config with `ignore: ["$NOPE/x"]` → `audit` returns an error containing `config: ignore entry "$NOPE/x": unset variable $NOPE`.
  - `internal/providers/registry_test.go` `TestBuiltinSkipsUnsetRoot`: `cfg.ProjectRoots = []string{"$NOPE/code"}` → the warning is `project_roots entry "$NOPE/code" skipped: unset variable $NOPE`.

- [ ] **Step 6: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS, no lint findings

- [ ] **Step 7: Commit**

```bash
git add internal
git commit -m "fix(paths): one guard for target paths; reject unset variables"
```

---

### Task 2: Safe rule paths and stable each_child IDs

**Files:**
- Modify: `internal/rules/resolve.go`, `internal/rules/rule.go`, `internal/rules/rules_test.go`, `internal/rules/builtin/apple.yaml`, `internal/audit/audit.go`, `internal/audit/audit_test.go`, `internal/audit/provider_test.go`

**Interfaces:**
- Consumes: `paths.CheckTarget`, `paths.Expand` (Task 1).
- Produces:
  - `type Resolved struct{ Path, Key string }` in `internal/rules`.
  - `func Resolve(ctx context.Context, r Rule, run execx.Runner, goos, home string, getenv func(string) string) ([]Resolved, []string)`. The second value holds skip reasons: `unsafe path: <p> (<err>)` and `unset variable $NAME`.
  - `PathSpec.Key string \`yaml:"key"\``.
  - Child item ID: `<rule>/<key>/<child>` when the rule declares more than one path (whatever the OS filter), else `<rule>/<child>`. Child name: `<rule name>: <key> <child>` when keyed, else as today.
  - Audit skip reason `duplicate id <id>`.

- [ ] **Step 1: Write the failing tests**

`internal/rules/rules_test.go`:
- `TestResolveRejectsUnsafe`: rule with `paths: ["~"]` and a command path whose fake output is `/\n` → no paths; reasons contain `unsafe path: <home> (home folder)` and `unsafe path: / (filesystem root)`.
- `TestResolveUnsetVariable`: `Path: "$NOPE/cache"` → no paths, reasons `["unset variable $NOPE"]`.
- `TestResolveKeys`: two keyed specs → each `Resolved.Key` matches its spec.
- `TestValidateEachChild`, cases on an each_child rule:
  - two paths, no keys → error contains `each_child rules with several paths need a key`;
  - keys `ios`, `watchos` → nil;
  - keys `a`, `a` → error contains `duplicate key "a"`;
  - key `Bad Key` → error contains `need a key`;
  - path `~/x/*` → error contains `each_child paths cannot use wildcards`;
  - one darwin path and one linux path with no keys → error, because keys depend on the declaration, not the OS.

`internal/audit/audit_test.go`:
- `TestAuditEachChildKeyedIDs`: each_child rule with keyed parents `home/A` (key `ios`) and `home/B` (key `watchos`), both containing child `16.0` → items `r/ios/16.0` and `r/watchos/16.0`, names `r: ios 16.0` and `r: watchos 16.0`.
- `TestAuditUnsafeRulePathSkipped`: rule with path `~` → no item; `skipReasons(rep, id)` is exactly `["unsafe path: <home> (home folder)"]` (no `not found`).

`internal/audit/provider_test.go`:
- `TestAuditDuplicateIDBackstop`: a fake provider returns two candidates with suffix `x` and different paths → one item `p/x` (the first) and skip `duplicate id p/x`.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/rules/ ./internal/audit/`
Expected: FAIL (build errors on `Resolved`, `Key`, new `Resolve` signature)

- [ ] **Step 3: Implement**
  - `rules.Resolve`: run every path (static, glob match, command output) through `paths.CheckTarget(p, home)` and keep the spec's `Key` with each kept path.
  - `Rule.Validate` gains the each_child checks above. Keys use the existing ID pattern `^[a-z0-9][a-z0-9-]*$`.
  - `audit.Run`: record every Resolve reason with `addSkip`. Use `not found` only when there are no paths and no reasons. Build keyed child IDs and names. After provider collection, drop any target or reported item whose ID was already used, recording `duplicate id <id>`.
  - `apple.yaml`: `key: ios` on `iOS DeviceSupport`, `key: watchos` on `watchOS DeviceSupport`.

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal
git commit -m "fix(rules): guard every rule path; unique keyed IDs for each_child rules"
```

---

### Task 3: Strict rule files

**Files:**
- Create: `internal/rules/strict.go`
- Modify: `internal/rules/load.go`, `internal/rules/rules_test.go`, `internal/rules/builtin_test.go`

**Interfaces:**
- Produces:
  - `func checkFields(n *yaml.Node) error` checks one rule's mapping node: rule keys, each `paths` item that is a mapping, `clean` and `busy`. It walks keys in document order and checks a nested mapping when it reaches it, returning the first unknown key. Error text: `unknown field "<key>" (line <N>)`. Known keys come from the `yaml` struct tags of `Rule`, `PathSpec`, `CleanSpec` and `BusySpec`, read by reflection (tag `-` excluded), so new fields never need a second list.
  - `func parse(data []byte) (rs []Rule, bad []error, err error)`. `err` is file-level: a YAML syntax error, or a top level that is neither a mapping nor a sequence. Each rule is checked and decoded on its own, and a failing rule goes into `bad` as `rule "<id>": <err>`, or `rule #<n>: <err>` (1-based) when it has no `id`.
  - `LoadBuiltin` fails on any `bad` entry: `builtin/<file>: <bad[0]>`.
  - `LoadDir`: each `bad` entry becomes a `LoadWarning{File, Err}`. Validation warnings are unchanged. A duplicate ID among user rules keeps the later one (files in name order, then position in the file) and warns on the earlier one's file: `rule "<id>": replaced by duplicate in <later file path>`.

- [ ] **Step 1: Write the failing tests** in `internal/rules/rules_test.go`

```go
func TestParseUnknownFields(t *testing.T) {
	data := []byte(`- id: a
  name: A
  category: c
  risk: safe
  each_childs: true
  paths: [/tmp/x]
- id: b
  name: B
  category: c
  risk: safe
  paths: ["/tmp/y", {path: /tmp/z, os_typo: [linux]}]
- id: c
  name: C
  category: c
  risk: safe
  paths: [/tmp/w]
  clean: {commnd: [x]}
  busy: {process: [x]}
- id: d
  name: D
  category: c
  risk: safe
  paths: [/tmp/v]
`)
	rs, bad, err := parse(data)
	if err != nil || len(rs) != 1 || rs[0].ID != "d" {
		t.Fatalf("rs=%v err=%v", rs, err)
	}
	want := []string{
		`rule "a": unknown field "each_childs" (line 5)`,
		`rule "b": unknown field "os_typo" (line 11)`,
		`rule "c": unknown field "commnd" (line 17)`,
	}
	if len(bad) != 3 {
		t.Fatalf("bad=%v", bad)
	}
	for i, w := range want {
		if bad[i].Error() != w {
			t.Errorf("bad[%d] = %q, want %q", i, bad[i], w)
		}
	}
}
```

Rule `c` reports only its first unknown key (`commnd`); `process` is not reached.

Also:
- `TestParseSingleMappingUnknownField`: a single-mapping file with `typo: 1` → `rs` empty, one `bad` entry.
- `TestParseRuleWithoutID`: a list whose second element has no `id` and an unknown key → `rule #2: unknown field …`.
- `TestLoadDirDuplicateIDs`: `a.yaml` and `b.yaml` both define `dup` → one rule with `Source` `b.yaml`, and a warning with `File` `a.yaml` and text `rule "dup": replaced by duplicate in <dir>/b.yaml`.
- `TestLoadDirDuplicateIDsSameFile` (Review Focus 5): one file defines `dup` twice → the second wins; the warning names that file.

In `internal/rules/builtin_test.go`, `TestBuiltinCleanCommands`: every built-in rule's `Clean.Command` is empty or starts with one of `uv pip3 npm pnpm yarn bun brew go pod conda`. Any other first element fails with `rule %q: clean command %q is not on the allowlist`.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/rules/`
Expected: FAIL (`parse` returns two values; `checkFields` undefined)

- [ ] **Step 3: Implement `checkFields`, the new `parse`, and the duplicate handling in `LoadDir`**

To decode a rule, use `node.Decode(&r)` after `checkFields(node)` passes. `PathSpec.UnmarshalYAML` stays as it is, because `checkFields` has already checked its keys.

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/rules
git commit -m "fix(rules): reject unknown fields per rule; warn on duplicate user rule IDs"
```

---

### Task 4: Strict config

**Files:**
- Modify: `internal/config/config.go`, `internal/config/config_test.go`

**Interfaces:**
- Produces: `config.Load` errors:
  - unknown key: `parse <file>: <yaml error>` (the yaml error contains `field <key> not found`);
  - `<file>: trash_retention_days must not be negative`;
  - `<file>: stale_days must not be negative`.

- [ ] **Step 1: Write the failing tests**
  - `TestLoadRejectsUnknownKey`: file `ignored: [x]\n` → error contains `field ignored not found`.
  - `TestLoadRejectsNegative`: `stale_days: -1` → error ends with `stale_days must not be negative`; the same for `trash_retention_days: -5`.
  - `TestLoadEmptyFile` (Review Focus 4): a file that is empty, and a file holding only `# comment\n` → no error, `TrashRetentionDays == 30`, `StaleDays == 90`.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/config/`
Expected: FAIL on the unknown-key and negative tests

- [ ] **Step 3: Implement**

Decode with `yaml.NewDecoder(bytes.NewReader(b))` and `KnownFields(true)`. `io.EOF` means an empty document. Check for negatives before filling the zero-value defaults.

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/config
git commit -m "fix(config): reject unknown keys and negative day counts"
```

---

### Task 5: Busy checks fail closed

**Files:**
- Modify: `internal/busy/busy.go`, `internal/busy/busy_test.go`, `internal/rules/builtin/editors.yaml`
- Create: `internal/busy/builtin_test.go`

**Interfaces:**
- Produces: `Checker.Check` (signature unchanged) with these outcomes, in this order:

| Situation | Busy | Reason |
| --- | --- | --- |
| `ps` not on PATH | yes | `could not check running processes: ps not found` |
| `ps` returns an error | yes | `could not check running processes: <err>` |
| a line contains a pattern | yes | `process matching "<p>" is running` (unchanged) |
| `lsof` not on PATH | yes | `could not check port <N>: lsof not found` |
| `lsof` error with non-empty output, or the error wraps `context.DeadlineExceeded`/`context.Canceled` | yes | `could not check port <N>: <err>` |
| `lsof` exit 0 with output | yes | `port <N> is in use` (unchanged) |
| `lsof` error with empty output | no | that port is not busy (exit 1 = nothing listening) |

Process checks run only when `Processes` is non-empty; port checks only when `Ports` is non-empty, as today.

- [ ] **Step 1: Write the failing tests**

In `busy_test.go`, replace the final "missing tools must not be busy" block with asserts for the two `not found` reasons. Add `TestBusyFailClosed`, with a `FakeRunner`:
- `ps` error → busy, reason starts with `could not check running processes:`;
- `lsof` `Err` = `errors.New("exit status 1")` with `Out` `""` → not busy;
- `Err` = `errors.New("exit status 1")` with `Out` `"123\n"` → busy, reason starts with `could not check port 37777:`;
- `Err` = `fmt.Errorf("x: %w", context.DeadlineExceeded)` with `Out` `""` → busy.

In `builtin_test.go`, `TestBuiltinBusyPatterns` loads `rules.LoadBuiltin()`, runs `Checker.Check` for each rule with a fake `ps` output of one line, and asserts busy or not:

| Rule | Must match | Must not match |
| --- | --- | --- |
| `claude-mem` | `/Users/u/.bun/bin/bun --no-install /Users/u/.claude/plugins/cache/x/claude-mem/1.0.0/scripts/worker-service.cjs --daemon` | `/usr/bin/vim /Users/u/notes/service-worker.md` |
| `claude-desktop-vm` | `/Applications/Claude.app/Contents/MacOS/Claude` | `/Users/u/Library/Application Support/Other/claude.app/Contents/MacOS/claude --verbose` |
| `vscode-cache` | `/Applications/Visual Studio Code.app/Contents/Frameworks/Code Helper (Renderer).app/Contents/MacOS/Code Helper (Renderer) --type=renderer` and `/usr/share/code/code --type=zygote` | `node /Users/u/code/app/server.js` |
| `cursor-cache` | `/Applications/Cursor.app/Contents/Frameworks/Cursor Helper (Renderer).app/Contents/MacOS/Cursor Helper (Renderer) --type=renderer` | `/usr/bin/less /Users/u/cursor-notes.txt` |
| `uv-cache` | `/opt/homebrew/bin/uv tool uvx --from some-mcp some-mcp` | `/usr/bin/python3 -m venv .venv` |

Port lookups for `claude-mem` return empty output with exit error in the "must not match" case, so it tests the process pattern alone.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/busy/`
Expected: FAIL (missing tools not busy; `vscode-cache` matches `node /Users/u/code/...`)

- [ ] **Step 3: Implement the table in `busy.go`; set `vscode-cache` busy to `processes: ["Visual Studio Code.app", "/share/code/code"]`**

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/busy internal/rules/builtin/editors.yaml
git commit -m "fix(busy): treat failed checks as busy; tighten VS Code pattern"
```

---

### Task 6: Cancellation and exit 130

**Files:**
- Modify: `internal/size/size.go`, `internal/size/size_test.go`, `internal/audit/audit.go`, `internal/audit/audit_test.go`, `internal/audit/provider_test.go`, `internal/scan/scan.go`, `internal/cli/root.go`, `internal/cli/root_test.go`, `internal/cli/audit.go`, `internal/cli/inspect.go`

**Interfaces:**
- Produces:
  - `func Measure(ctx context.Context, root string, opt Options) (Result, error)` returns `Result{}, ctx.Err()` when `ctx` is done by the time the walk ends.
  - `func Run(ctx context.Context, rs []rules.Rule, env Env) (Report, error)` in `internal/audit` returns `Report{}, ctx.Err()` when any `Measure` returns a context error or `ctx.Err() != nil` before it returns. Cut-short paths are never recorded as unreadable.
  - `func exitCode(err error) int` in `internal/cli/root.go`: `nil` → 0, `errors.Is(err, context.Canceled)` → 130, otherwise 1.
  - `Execute` uses `signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)` and `ExecuteContext`, and prints `interrupted` to stderr on 130.

- [ ] **Step 1: Write the failing tests**
  - `size_test.go` `TestMeasureCancelled`: a pre-cancelled context on a tree with files → `errors.Is(err, context.Canceled)`.
  - `audit_test.go` `TestAuditRunCancelled`: a pre-cancelled context and a rule with real files → `errors.Is(err, context.Canceled)`, empty report.
  - `provider_test.go` `TestAuditCancelledDuringProvider` (Review Focus 3): a fake provider whose `Collect` cancels the context and returns no candidates, with no rules → `Run` returns `context.Canceled`.
  - `root_test.go` `TestExitCode`: `nil` → 0; `context.Canceled` → 130; `fmt.Errorf("audit: %w", context.Canceled)` → 130; `errors.New("x")` → 1.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/size/ ./internal/audit/ ./internal/cli/`
Expected: FAIL (build errors on new signatures)

- [ ] **Step 3: Implement**

In `Measure`'s worker loop, a worker that pops a directory after `ctx` is done skips scanning it and adds no subdirectories. `pending` then drains, and the existing exit path runs. Update every caller (`audit.go`, `scan.go`, tests) to the new signatures; `cli/audit.go` and `cli/inspect.go` return `Run`'s error.

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal
git commit -m "feat(cli): stop on Ctrl-C without a partial report (exit 130)"
```

---

### Task 7: Age filter before ownership

**Files:**
- Modify: `internal/size/size.go`, `internal/size/size_test.go`, `internal/audit/audit.go`, `internal/audit/audit_test.go`

**Interfaces:**
- Consumes: `size.Measure(ctx, …)` (Task 6).
- Produces: `func Newest(ctx context.Context, root string, skip []string, after time.Time) (time.Time, error)` in `internal/size`. It returns the newest regular-file mtime under `root`, never following symlinks, never crossing filesystems, and never entering `skip`. It returns as soon as it sees an mtime after `after`. A cancelled `ctx` returns `ctx.Err()`.

- [ ] **Step 1: Write the failing tests**
  - `size_test.go` `TestNewest`: files aged 10 days and 1 day → `Newest(..., time.Time{})` equals the 1-day mtime. `Newest(..., now-5d)` returns an mtime after `now-5d`.
  - `audit_test.go` `TestAuditAgeFilterOrderIndependent`:
    - Setup: rule `A` is each_child on `~/a` with `MinAgeDays: 30`; child `~/a/new` holds file `f` (1 MiB, mtime now). Rule `C` points at `~/c`, which holds a hard link to `~/a/new/f`.
    - For both rule orders `[A, C]` and `[C, A]`: item `C` is ≈1 MiB (`near`), there is no item `A/new`, and `A` has the skip `newer than 30 days`.
  - `audit_test.go` `TestAuditAgeDroppedChildCountedByParent`:
    - Setup: rule `A` is each_child on `~/p` with `MinAgeDays: 30`; rule `P` points at `~/p` (normal). New child `~/p/new` holds 1 MiB.
    - For both orders: `P` includes the child's bytes (≈1 MiB).

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/size/ ./internal/audit/`
Expected: FAIL (`Newest` undefined; hard link counted by `A`'s child in one order)

- [ ] **Step 3: Implement**

In `audit.Run`, for each child target whose rule has `MinAgeDays > 0`, call `size.Newest(ctx, path, paths.CloudDirs(env.Home), threshold)` before the "children owned outright" filter. If the result is after the threshold, record `newer than N days` and remove the target, so it is never in ownership, exclusions or the inode set. Delete the old post-measure age check. A `Newest` error other than a context error keeps the target, which then shows as unreadable when measured.

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/size internal/audit
git commit -m "fix(audit): decide min_age before a child claims paths or inodes"
```

---

### Task 8: Provider engine checks

**Files:**
- Modify: `internal/audit/audit.go`, `internal/audit/provider.go`, `internal/audit/provider_test.go`

**Interfaces:**
- Produces:
  - unexported `Env.warn func(reason string)`;
  - `func (e Env) Warn(reason string)`, a no-op when `warn` is nil;
  - `func WithWarn(e Env, f func(reason string)) Env`, which returns a copy with `warn` set.
  - `collectProviders` calls each provider with `WithWarn(env, func(r string) { addSkip(base, r) })`.
  - A candidate whose `Risk` is not `safe`/`review`/`backup` is dropped and records `invalid risk "<x>"`.
  - A nil entry in `env.Providers` is ignored everywhere `Run` reads providers.

- [ ] **Step 1: Write the failing tests**
  - `TestProviderWarnBecomesSkip`: a fake provider calls `env.Warn("not readable: /x")` → skip `not readable: /x` on that provider, and no `empty` skip for it.
  - `TestProviderInvalidRiskDropped`: a candidate with `Risk: "maybe"` → no item; skip `invalid risk "maybe"`.
  - `TestNilProviderIgnored`: `Providers: []Provider{nil, fake(...)}` → no panic, and the fake's item is present.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/audit/`
Expected: FAIL

- [ ] **Step 3: Implement**

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/audit
git commit -m "fix(audit): provider warnings, risk validation, nil providers"
```

---

### Task 9: Xcode, Android and Docker providers

**Files:**
- Modify: `internal/providers/xcode/simulators.go`, `internal/providers/xcode/runtimes.go`, `internal/providers/xcode/xcode_test.go`, `internal/providers/android/avds.go`, `internal/providers/android/avds_test.go`, `internal/providers/docker/docker.go`, `internal/providers/docker/docker_test.go`

**Interfaces:**
- Produces (busy reasons and clean commands):
  - Simulator busy when `State != "Shutdown"`: reason `simulator is <lowercased state>` (`simulator is booted`, `simulator is booting`, `simulator is shutting down`).
  - Runtime busy when any device on it is not `Shutdown`: reason `a simulator on this runtime is running`. If the device list fails, every runtime is busy: `could not check running simulators`.
  - The "Simulators on removed runtimes" group's `Clean` is `xcrun simctl delete <udid>…`, listing its in-scope devices in the same order as `Paths`.
  - AVD folder accepted only when `os.Lstat` says it is a directory, not a symlink.
  - AVD `ps` failure: every AVD busy with `could not check running emulators`.
  - Docker stopped containers: only `State` `exited`, `created` or `dead`.

- [ ] **Step 1: Write the failing tests**
  - `TestSimulatorsScopeNegative` (inline JSON, not a fixture file). None of these `dataPath` values yields a candidate or a member of the unavailable group:
    - `Library/Developer/CoreSimulator/Devices/GGGG/data` (relative);
    - `@HOME@/Library/Developer/CoreSimulator/Devices/../../outside/EEEE/data`;
    - `@HOME@/Library/Developer/CoreSimulator/Devices/data` (the root itself);
    - `@HOME@/Library/Developer/CoreSimulator/Devices/FFFF/sub/data` (nested).
  - `TestSimulatorsBusyStates`: states `Booting` and `Shutting Down` → busy with `simulator is booting` and `simulator is shutting down`.
  - Update `TestSimulatorsUnavailableGrouped`: `Clean` equals `[xcrun simctl delete CCCC-3333 DDDD-4444]`.
  - `TestRuntimesBusyWhenDevicesFail`: `simctl list -j devices` errors → every runtime busy with `could not check running simulators`.
  - `TestAVDSymlinkedDirSkipped`: the `.ini` points at a symlink inside the root → no candidate.
  - Replace `TestAVDPsFailureNotBusy` with `TestAVDPsFailureBusy`: the reason is `could not check running emulators`.
  - `TestDockerStoppedStates` (inline `df -v` JSON): containers in states `exited 1MB`, `created 2MB`, `dead 4MB`, `paused 8MB`, `restarting 16MB`, `running 32MB` → the stopped-containers candidate is named `Docker stopped containers (3)` with `Bytes` = 7 MB as parsed by `ParseSize`.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/providers/...`
Expected: FAIL

- [ ] **Step 3: Implement**

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/providers
git commit -m "fix(providers): fail-closed busy checks and tighter scope for simulators, AVDs and Docker"
```

---

### Task 10: Stale projects

**Files:**
- Modify: `internal/size/size_unix.go`, `internal/providers/projects/stale.go`, `internal/providers/projects/stale_test.go`

**Interfaces:**
- Consumes: `audit.Env.Warn`, `audit.WithWarn` (Task 8).
- Produces:
  - `func Device(fi fs.FileInfo) (dev uint64, ok bool)` in `internal/size` (unix).
  - Last activity is the newest of three signals, checked in order with early exit once one is after the threshold:
    1. commit time, from `git -C <dir> log -1 --format=%ct`, only when dev tools are usable and `<dir>/.git` exists;
    2. the mtimes of `<dir>/.git/index` and `<dir>/.git/HEAD` (stat errors ignored, so a `.git` file is fine);
    3. `walkNewest`.

    The "Untouched for N days" note uses this combined value.
  - Discovery (`walker.walk`) and `walkNewest` never enter a directory whose `Device` differs from the root's.
  - Marker files count only when `DirEntry.Type().IsRegular()`.
  - A `ReadDir` error other than not-exist during discovery calls `env.Warn("not readable: " + dir)`.

- [ ] **Step 1: Write the failing tests**

Add a helper `age(t, p, d)` that runs `os.Chtimes` on an existing path (for `.git/index` and `HEAD`). The fake git key is `git -C <p> log -1 --format=%ct`.
- Replace `TestGitDateWins` with `TestGitStale`: all files, `.git/index` and `.git/HEAD` aged 200 days, commit 200 days → one candidate with `200 days` in `Notes`.
- `TestUncommittedEditIsActivity`: commit 200 days, `.git/index` and `HEAD` 200 days, `src/a.js` 5 days → no candidates.
- `TestGitIndexIsActivity`: commit and files 200 days, `.git/index` 2 days → no candidates.
- `TestGitFileWorktree`: `.git` is a file containing `gitdir: /elsewhere`, commit and files 200 days → one candidate.
- `TestSymlinkedMarkerIgnored`: `package.json` is a symlink to a real file elsewhere, with `node_modules` present and everything old → no candidates.
- `TestUnreadableFolderWarned`: skip when `os.Geteuid() == 0`. A folder `code/locked` with mode `0o000` and `t.Cleanup` restoring `0o755`. Collect with `audit.WithWarn` capturing reasons → reasons contain `not readable: <root>/code/locked`.
- `size_test.go` `TestDevice`: `Lstat` of a temp file → `ok` is true and `dev` is non-zero.

- [ ] **Step 2: Run them and confirm they fail**

Run: `go test ./internal/providers/projects/ ./internal/size/`
Expected: FAIL (`TestUncommittedEditIsActivity`, `TestGitIndexIsActivity` and `TestSymlinkedMarkerIgnored` find a candidate; `Device` undefined)

- [ ] **Step 3: Implement**

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS. If an older stale test now fails because its fixture files have current mtimes, age them with `write(..., age)`. Don't loosen the assertion.

- [ ] **Step 5: Commit**

```bash
git add internal/size internal/providers/projects
git commit -m "fix(providers): stale projects count uncommitted work as activity"
```

---

### Task 11: How each item is cleaned

**Files:**
- Modify: `internal/cli/audit.go`, `internal/cli/inspect.go`, `internal/cli/audit_test.go`

**Interfaces:**
- Produces: `func cleanHow(it audit.Item) string` in `internal/cli/audit.go`:
  1. the clean command, space-joined, when there is one;
  2. `move to trash` for backup items with paths;
  3. `export to trash` for backup items with no paths;
  4. `delete` otherwise.

  `how` (the audit HOW column) still shows `in use: <reason>` first for busy items, then `cleanHow`. `printItem` in inspect uses `cleanHow`.

- [ ] **Step 1: Write the failing test** `TestCleanHow`

| Item | Expected |
| --- | --- |
| `Clean: [uv cache prune]`, risk `safe` | `uv cache prune` |
| risk `backup`, `Paths: [/x]`, no clean | `move to trash` |
| risk `backup`, no paths, no clean | `export to trash` |
| risk `review`, paths, no clean | `delete` |

- [ ] **Step 2: Run it and confirm it fails**

Run: `go test ./internal/cli/ -run TestCleanHow`
Expected: FAIL (`cleanHow` undefined)

- [ ] **Step 3: Implement; use `cleanHow` in `how` and `printItem`**

- [ ] **Step 4: Run everything**

Run: `go test ./... && golangci-lint run`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/cli
git commit -m "fix(cli): say move/export to trash for backup items"
```

---

### Task 12: Docs and a real-machine check

**Files:**
- Modify: `README.md`, `CONTRIBUTING.md` (its rule-writing section, if it lists rule fields), `docs/superpowers/specs/2026-11-30-devsweep-design.md`, `docs/superpowers/followups/2026-11-30-readonly-core-followups.md`

- [ ] **Step 1: README**
  - **stale-projects bullet:** "untouched for `stale_days`" now explains activity as the newest of the last commit, the git index or HEAD, and any file outside build folders.
  - **Install:** drop the version from the `gh release download` example (with no tag it downloads the latest), and change "replace the version and platform" to "replace the platform".
  - **Adding a rule:** a rule with `each_child: true` and several paths gives each path a `key` (lowercase), which becomes part of the item IDs (`<rule>/<key>/<child>`). Unknown fields make devsweep skip the rule with a warning. Busy `processes` entries are matched anywhere in a process's command line, so use a distinctive fragment such as an install path.
- [ ] **Step 2: CONTRIBUTING.md**

Mirror the "Adding a rule" changes in its rule-field description, if it has one.
- [ ] **Step 3: Design spec**

Under "Resolved after builder review" item 4, add one line: `Superseded for last activity by 2026-12-08-devsweep-hardening-design.md (combined activity signal).`
- [ ] **Step 4: Follow-ups file**
  - Add a section **"Resolved by plan 3a (hardening)"** listing each item this plan closed. Include the owner's decision verbatim in spirit: busy matching stays a whole-command-line search, because exact names miss interpreter-run tools such as `bun …/worker-service.cjs`; failures to check count as busy.
  - Rename the remaining must-fix list to **"Must fix in plan 3b (clean)"** and keep only these: re-collect and re-check after symlink resolution, never trusting stored audit JSON; no-paths/no-clean items never count as deleted; clean only the measured set.
  - Add to "Later": Linux busy patterns for Cursor (AppImage, deb) are missing; a user rules file using YAML merge keys (`<<:`) is rejected by strict fields.
  - Remove the two absorbed polish items (one bad list element drops the file; `Expand` re-expands `$` in HOME).
- [ ] **Step 5: Real-machine check**

```bash
git worktree add /tmp/devsweep-main main
(cd /tmp/devsweep-main && go build -o /tmp/devsweep-old ./cmd/devsweep)
go build -o /tmp/devsweep-new ./cmd/devsweep
/tmp/devsweep-old audit --json > /tmp/audit-old.json
/tmp/devsweep-new audit --json > /tmp/audit-new.json
/tmp/devsweep-new audit
git worktree remove /tmp/devsweep-main
```

Compare item IDs, busy flags and skip reasons between the two JSON files.

Expected: the only differences are:
- device-support IDs with `/ios/` or `/watchos/`;
- HOW wording for backup items;
- items newly busy with a `could not check` or tightened reason;
- new skip reasons (`unsafe path`, `unset variable`, `duplicate id`, `invalid risk`, `not readable`);
- stale projects that turned fresh because of recent edits.

Any other difference is a bug: stop and report it. Also press Ctrl-C during `/tmp/devsweep-new audit` and confirm that `interrupted` is printed, nothing else is, and `echo $?` prints `130`.
- [ ] **Step 6: Final gate**

Run: `go vet ./... && go test ./... && golangci-lint run`
Expected: PASS
- [ ] **Step 7: Commit**

```bash
git add README.md CONTRIBUTING.md docs
git commit -m "docs: document hardening changes and update follow-ups"
```
