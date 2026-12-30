---
name: slop-clean
description: >-
  Runs a bounded, behavior-preserving cleanup pass on this Go repository to
  remove duplicate types or logic, unnecessary wrappers, duplicated domain
  rules, and weak or missing offline unit tests. Supports a read-only
  `--review` mode. Use when the user asks to clean up AI slop, deduplicate
  code, remove dead wrappers, or review test gaps in s3stat.
---

# slop-clean (s3stat)

Bounded cleanup pass tailored for the `s3stat` Go codebase (Go 1.27, `golangci-lint` v2.16, `govulncheck`).

## Modes

- **`--review`**: Read-only audit. Report prioritized findings with file paths, line ranges, and proposed minimal changes. Do not edit files.
- **Default (apply)**: Implement safe, minimal fixes strictly within the agreed scope.

## Checklist

1. **Duplicate types and helpers**
   - Merge structurally identical local/package structs (e.g., identical timestamp/value types in the same package).
   - Collapse identical `switch`/`if` branches performing the same cleanup or return logic.
2. **Unnecessary wrappers vs. Go 1.27 stdlib**
   - Inline 1-line helpers that only forward to stdlib functions (`slices.Equal`, `slices.Contains`, `slices.Chunk`, `maps`, `max`/`min`).
3. **Duplicated domain rules**
   - Centralize shared S3 rules (such as storage-class metadata or minimum-billable-size calculations) in `internal/storageclass` or the owning package instead of copying constants across sources.
4. **Dead code and weak tests**
   - Check for packages with no unit tests (`go test ./...` showing `[no test files]`) and add deterministic offline tests using narrow interfaces/mocks or `t.Setenv` isolation (`AWS_EC2_METADATA_DISABLED=true`, temp config/credentials paths).
   - Verify tests check unavailable/partial semantics explicitly, never treating missing metrics as zero.

## Guardrails

- **Preserve exported godoc comments**: `revive` is enabled in `.golangci.yml` and CI will fail if exported symbols lose doc comments.
- **Preserve `//nolint:` justifications** and genuine rationale comments (AWS caveats, concurrency determinism gates).
- **Do not touch golden fixtures** (`internal/render/testdata/*.golden`) or change CLI flags, JSON schema, table columns, or exit codes (`0` ok, `1` failure/incomplete, `2` usage).
- **Read-only AWS invariant**: Never introduce mutating AWS SDK calls or live AWS calls in unit tests.

## Verification

Run every check before finishing (match `.github/workflows/ci.yml`):

```sh
gofmt -l .                  # must be empty
go vet ./...
go test -race -count=1 ./... # omit -race on Windows without CGO
golangci-lint run           # expects v2.16 config; 0 issues
govulncheck ./...           # no vulnerabilities found
```
