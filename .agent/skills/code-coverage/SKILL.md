---
name: code-coverage
description: >-
  Coverage targets and exclusions for this repo (Go for pkg, cmd, and frontend
  server; TypeScript/Vue for frontend), and why coverage should be treated as a
  signal rather than a target. Use when assessing whether a change has adequate
  test coverage, or when coverage drops in CI.
metadata:
  audience: coding-agent
  version: "0.2.0"
---

# Code coverage

Coverage is a signal for finding untested code, not a target to write
tests against. Don't add a test whose only purpose is moving the number.

## Targets

- Go packages (`pkg/`, `cmd/`, `frontend/server/`): **80% line coverage**, measured with
  `go test -race ./pkg/... ./cmd/... ./frontend/server/... -coverprofile=coverage.out && go tool cover -func=coverage.out`
- `frontend/` (Vue/TS): **60% line coverage**, advisory rather than
  enforced — UI code has a lower ratio of logic to markup, so the number
  is less meaningful here
- The Reviewer/Critic and HITL approval path specifically: treat as
  needing coverage closer to 100%, regardless of the module-wide target —
  this is the governance surface the whole demo depends on being
  trustworthy

## Exclusions

Don't count against the target, and don't chase coverage on:
- Generated code
- `main.go` / wiring and dependency-injection setup with no branching logic
- Thin wrappers around external SDKs with no logic of their own

## Where enforced

Run coverage locally before opening a PR (CI runs path-filtered Go, frontend, and Python script suites on PRs, and all suites on push to `main`):

```bash
go test -race ./pkg/... ./cmd/... ./frontend/server/... -cover
cd frontend && npm run test -- --coverage
```

## When coverage drops

Treat a coverage regression as a prompt to ask "what code just got added
without a test," not as a number to patch. If the honest answer is "this
line genuinely doesn't need a test" (e.g. a trivial getter), that's a
valid outcome — say so in the PR rather than padding with a low-value test.
