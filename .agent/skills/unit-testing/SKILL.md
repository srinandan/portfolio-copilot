---
name: unit-testing
description: >-
  Testing conventions for this repo: 1:1 file and behavior-based naming,
  table-driven Go tests for pkg, cmd, and frontend server, Vitest conventions
  for the Vue frontend, stdlib unittest for Python scripts, and golden, error,
  and governance coverage. Use when writing or reviewing any new function,
  handler, or component with logic beyond pure markup.
metadata:
  audience: coding-agent
  version: "0.3.0"
---

# Unit testing

Applies to all code in this repo. Every new exported function, HTTP handler, or Vue component with logic beyond pure markup needs a test before the PR is considered done, not added later.

## File and test naming

- Mirror production files 1:1:
  - Go: put tests for `foo.go` in `foo_test.go`. Split a test file only when it grows past roughly 700 lines, using a topic suffix such as `foo_<topic>_test.go`. Put shared package fakes and helpers in `test_helpers_test.go`.
  - Vue and TypeScript: match the exact source filename (`services/api.ts` -> `api.test.ts`, `DashboardView.vue` -> `DashboardView.test.ts`).
  - Python scripts: put tests for `scripts/foo.py` in `scripts/test_foo.py` using stdlib `unittest`.
- Append new tests and regression cases to the matching existing test file, even when running parallel fix branches. Reconcile merge conflicts at merge time rather than leaving permanent sidecar files behind.
- Never name test files, `Test*` functions, `t.Run` subtests, `describe`/`it` labels, or `test_*` methods after process artifacts, audit-finding IDs, PR or issue numbers, or vague umbrella labels (`batch1`, `track2`, `secfix`, `hardening`, `guards`, `review_remediation`, `reliability`, `h11`, `m23`, `m24`, `issue28`, `pr455`). Name tests after the observable behavior and invariant they verify.
- Mention an ADR, control ID, or issue in a short comment only when it explains *why* a non-obvious invariant exists.

## Go (`pkg/`, `cmd/`, and `frontend/server/`)

- Write table-driven tests co-located as `*_test.go` next to the code under test. Use standard library `testing` rather than adding new `testify` imports.
- Test behavior, not implementation: assert on outputs and side effects, not on internal call sequences, unless the sequence itself is the contract (for example, Reviewer must run before execution).
- Put external calls (Alpaca, BigQuery, Firestore, Agent Registry, A2A agents) behind small interfaces at the point of use, with fakes for tests. Reuse existing fakes in `test_helpers_test.go` before adding another stub.
- Contract validation: test validation failures explicitly (such as an out-of-enum `risk_tolerance` or integrity ceiling breach) and populate all unrelated required fields so the test reaches the rule it claims to verify.
- Minimum per function: one golden-path case and one error-path case. Add edge cases (empty input, boundary values) where the domain has them.
- For the Reviewer/Critic and HITL gate specifically: test rejection paths as thoroughly as the approval path, and assert the specific rejection rule rather than only `overall_pass == false`.
- Keep tests isolated and deterministic: use `t.Setenv`, restore global state (`slog.Default()`, OpenTelemetry propagators) via `t.Cleanup`, close started servers, synchronize goroutines with channels instead of `time.Sleep`, and never call `t.Fatalf` from a non-test goroutine or while holding a mutex.
- Run with the race detector (`go test -race ./...`).

## TypeScript / Vue (`frontend/`)

- Use Vitest and Testing Library. Test user-visible behavior (what renders, what a click does, XSS filtering, secret clearing), not component internals or Tailwind class names.
- Every component that renders conditionally (for example, approval card approve/edit/reject states) needs a test matching each state its title claims to cover.
- Rely on shared `afterEach(cleanup)` in `frontend/src/tests/setup.ts`. Stub globals with `vi.stubGlobal` and restore via `vi.unstubAllGlobals()`. Use `vi.useFakeTimers()` instead of wall-clock `Date.now()`.
- Verify sorting tests pass unsorted input, and assert row-scoped badges rather than `.some()` across the whole DOM.

## Python (`scripts/`)

- Use stdlib `unittest` with zero third-party dependencies so `python3 -m unittest discover -s scripts -p 'test_*.py'` runs cleanly in CI.
- Include the Apache-2.0 `Copyright 2026 Google LLC` header on every new Go, TypeScript, and Python test file.

## What to avoid

- Do not write a test just to move a coverage number. See [code-coverage/SKILL.md](../code-coverage/SKILL.md).
- Do not let test fakes or test routers drift from real production wiring (such as `frontend/server/main.go`).
- Do not test framework or stdlib code (struct field assignment, `encoding/json` round-trips without custom marshalers, `argparse` rejecting unknown flags, constant-to-constant equality, or docstring prose).
