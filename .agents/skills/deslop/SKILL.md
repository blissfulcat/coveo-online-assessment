---
name: deslop
description: >-
  Runs a structural file-level refactoring pass on oversized Go source files
  (typically >350-400 lines) by splitting distinct responsibilities into cohesive
  files within the same package and extracting shared helpers across sibling
  adapters. Use when the user asks to split large files, untangle overgrown
  packages, or improve module structure in s3stat.
---

# deslop (s3stat)

Structural refactoring pass tailored for the `s3stat` Go codebase (Go 1.27, `golangci-lint` v2.16, `goreleaser` v2).

## Targets

Measure file sizes before proposing splits:

```sh
git ls-files '*.go' | xargs wc -l | sort -n
```

Focus only on production files exceeding roughly 350–400 lines that mix distinct responsibilities, such as:
- Orchestration vs. per-source bucket adaptation (`internal/app/`).
- Manifest/config discovery vs. parsing/reading (`internal/inventory/`).
- Input conversion adapters vs. pricing/tier allocation (`internal/cost/`).
- API pagination/concurrency vs. streaming aggregation (`internal/live/`).

## Checklist

1. **Cohesive same-package splits**
   - Move tightly related types and functions into a sibling file inside the same package (e.g., `manifest.go`, `input.go`, `aggregate.go`).
   - Do not create new single-file packages just to shorten a file.
2. **Shared helpers across sibling adapters**
   - When multiple source adapters repeat identical setup or failure handling (e.g., populating `CreatedAt`, default `Status`, or marking `ObjectCount`/`SizeBytes`/`LastModified`/`AsOf` unavailable), extract small unexported helpers in the package's entry file.
3. **Idiomatic naming and minimal diffs**
   - Keep function and file names concise and aligned with Go conventions and existing repo naming.
   - Move code cleanly without changing logic during the same commit.

## Guardrails

- **Do not over-fragment**: Leave files under ~300 lines intact unless they clearly mix unrelated concerns.
- **Preserve all public APIs and contracts**: Exported types/functions, CLI flags, JSON schema (`schema_version`), table columns, `internal/render/testdata/*.golden`, and exit codes (`0`/`1`/`2`) must remain identical.
- **Keep `revive` godoc comments** on all exported symbols and maintain read-only AWS semantics.

## Verification

Run every check matching `.github/workflows/ci.yml`:

```sh
gofmt -l .                  # must be empty
go vet ./...
go test -race -count=1 ./... # omit -race on Windows without CGO
golangci-lint run           # expects v2.16 config; 0 issues
govulncheck ./...           # no vulnerabilities found
CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -o /dev/null ./cmd/s3stat
CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -trimpath -o /dev/null ./cmd/s3stat
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o /dev/null ./cmd/s3stat
```

On Windows PowerShell, build to a temporary file path outside the repo and delete it afterward instead of `/dev/null`.
