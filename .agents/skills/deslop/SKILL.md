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

Structural refactoring pass tailored for `s3stat` (Go 1.27, `golangci-lint` v2.16, `goreleaser` v2). Follow the shared project invariants in [`AGENTS.md`](../../../AGENTS.md).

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

## Stop conditions

- Leave files under ~300 lines intact unless they clearly mix unrelated concerns.
- **Do not split** if doing so requires exporting previously unexported symbols or introducing circular imports.

## Verification

Run every check matching `.github/workflows/ci.yml` and `Makefile`:

```sh
gofmt -l .                   # must be empty
go vet ./...
go test -race -count=1 ./... # omit -race on Windows without CGO
golangci-lint run            # expects v2.16 config; 0 issues
govulncheck ./...            # no vulnerabilities found
make bench                   # when touching hot paths (metrics, live, inventory, cost)
make cross                   # all 6 release targets: linux/darwin/windows x amd64/arm64
```

*(On Windows PowerShell without `make`, run the 6 `CGO_ENABLED=0 GOOS=... GOARCH=... go build -trimpath -o <temp> ./cmd/s3stat` commands targeting a temp directory outside the repo and delete it afterward.)*
