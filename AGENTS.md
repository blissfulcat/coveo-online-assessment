# AGENTS.md

Project rules for coding agents working in `s3stat`.

## Architecture & invariants
- Standalone Go 1.27 CLI (`cmd/s3stat`, `internal/*`) built as a single static binary (`CGO_ENABLED=0`).
- **Strictly read-only AWS access**: never create, modify, or delete S3 buckets, Inventory configurations, or CloudWatch resources.
- **No silent zeroes**: represent unavailable or partial values with `model.Optional[T]` and an explicit reason. Never report missing data as `0`.
- **Output contract**: write diagnostics to `stderr` so `stdout` stays valid JSON under `--format json`. Exit codes: `0` (complete), `1` (failure or incomplete result), `2` (usage error).

## Code & test rules
- Preserve exported godoc comments (`revive` is enforced in `.golangci.yml`).
- Preserve `//nolint:` justifications and rationale comments explaining AWS API behavior or concurrency invariants.
- Do not modify `internal/render/testdata/*.golden` unless intentionally changing output formatting.
- Keep unit tests offline and deterministic (use narrow interfaces/fakes or `t.Setenv` isolation with `AWS_EC2_METADATA_DISABLED=true`; no live AWS calls).

## Commits & CI
- PR titles must follow Conventional Commits (`feat:`, `fix:`, `refactor:`, `chore:`, `docs:`); `release-please` derives versions from squash-merge titles.
- Before finalizing code changes, run checks matching `.github/workflows/ci.yml`:
  - `gofmt -l .` (must be empty)
  - `go vet ./...`
  - `go test -race -count=1 ./...` (omit `-race` on Windows without CGO)
  - `golangci-lint run` (v2.16 config; 0 issues)
  - `govulncheck ./...` (no vulnerabilities found)
  - `make bench` when touching hot paths (`metrics`, `live`, `inventory`, `cost`)
  - `make cross` (all 6 release targets: `linux`/`darwin`/`windows` × `amd64`/`arm64`)

## Workspace skills
Repo-native cleanup skills live under `.agents/skills/` (`slop-clean`, `code-cleanup`, `deslop`). See [`.agents/skills/README.md`](.agents/skills/README.md).
