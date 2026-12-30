---
name: code-cleanup
description: >-
  Runs a diff-based cleanup pass against main (or an explicit full-repo audit)
  to remove narrating comments, commented-out code, stale markers, and
  redundant boilerplate, while converting comment-delimited test scenarios into
  t.Run subtests. Use when the user asks to tidy a PR diff, strip redundant
  comments, or clean up boilerplate in s3stat.
---

# code-cleanup (s3stat)

Diff-focused comment and boilerplate cleanup tailored for `s3stat` (Go 1.27, `golangci-lint` v2.16). Follow the shared project invariants in [`AGENTS.md`](../../../AGENTS.md).

## Scope

- Default to the current branch diff against `main`:
  ```sh
  git diff main...HEAD -- '*.go'
  ```
  *(On Windows PowerShell, use double quotes: `git diff main...HEAD -- "*.go"`.)*
- Only scan the entire repo when the user explicitly requests a full-repo audit.

## Checklist

1. **Narrating and numbered comments**
   - Remove comments that merely restate the next line of code (e.g., `// 1. No config at all.`).
   - In test functions with sequential comment-separated scenarios, replace each narrating header comment with a descriptive `t.Run("...", func(t *testing.T) { ... })` subtest while keeping every assertion identical.
2. **Commented-out code and stale markers**
   - Delete dead commented-out code blocks and resolved `TODO`/`FIXME` comments.
3. **Redundant boilerplate**
   - Simplify verbose clamping (`if limit < 1 { limit = 1 }`) to `max(1, limit)`.
   - Remove redundant `else` branches after early returns when doing so improves readability.

## Skill-specific guardrails

- Only remove comments that restate *what* the code does; keep comments explaining *why* (AWS API caveats, concurrency invariants/gates, `//nolint:` reasons).

## Verification

Run after applying changes:

```sh
gofmt -l .                   # must be empty
go vet ./...
go test -race -count=1 ./... # omit -race on Windows without CGO
golangci-lint run            # expects v2.16 config; 0 issues
```
