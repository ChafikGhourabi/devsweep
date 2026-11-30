## What and why

<!-- What does this change, and why is it needed? Link issues with "Closes #123". -->

## How it was tested

<!-- Commands run, platforms, before/after numbers for size or speed changes. -->

## Checklist

- [ ] PR title follows Conventional Commits (`feat:`, `fix:`, …): it becomes the squash commit and drives the release
- [ ] Tests added or updated; `go test -race ./...` passes
- [ ] Builds for Linux too (`GOOS=linux go build ./...`)
- [ ] New or changed rules: risk level justified, clean command uses the tool's own cleaner where one exists
