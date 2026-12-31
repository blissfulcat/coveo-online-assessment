# s3stat

Fast, read-only AWS S3 storage analysis CLI reporting per-bucket creation date, object counts, size, last-modified timestamp, storage-class breakdown, and estimated monthly storage cost.

Distributed as a single static binary for Linux, macOS, and Windows with **no runtime dependencies** (no Python, AWS CLI, or external libraries required).

## Quick start

```bash
# Default fast path: CloudWatch daily storage metrics (seconds even for millions of objects)
s3stat

# Group by region and display binary GiB
s3stat --group-by-region --unit GiB

# Filter by bucket glob and storage class, output stable JSON
s3stat --bucket 'logs-*' --storage-class ia,rr --format json

# Exact per-object scan with prefix filter and newest object timestamps
s3stat --source live --bucket 's3://mybucket/logs/2026*'

# Count previous object versions (inventory or live source)
s3stat --source live --versions all

# Read existing S3 Inventory reports (CSV/GZIP, Parquet, ORC)
s3stat --source inventory --group-by-region
```

## Installation

### Prebuilt binaries

Download the archive for your OS and architecture (`linux`/`darwin`/`windows`, `amd64`/`arm64`) from [GitHub Releases](https://github.com/blissfulcat/coveo-online-assessment/releases), verify against `checksums.txt`, extract, and place `s3stat` (or `s3stat.exe`) on your `PATH`.

### Build from source

Requires Go 1.27+:

```bash
go install github.com/blissfulcat/coveo-online-assessment/cmd/s3stat@latest
```

Or clone and build locally (`bin/s3stat.exe` on Windows):

```bash
git clone https://github.com/blissfulcat/coveo-online-assessment.git
cd coveo-online-assessment
go build -trimpath -o bin/s3stat ./cmd/s3stat
```

## Flags

| Flag | Default | Description |
|---|---|---|
| `--source` | `metrics` | Data source: `metrics`, `inventory`, or `live` |
| `--unit` | `auto` | Display unit: `auto`, `bytes`, `kB`, `MB`, `GB`, `TB` (decimal) or `KiB`, `MiB`, `GiB`, `TiB` (binary) |
| `--bucket` | *(all)* | Bucket name glob, or `s3://bucket-glob/key-prefix[*]` |
| `--prefix` | *(none)* | Literal key prefix (`inventory` and `live` sources only) |
| `--storage-class` | *(all)* | Filter by storage class (`std`, `ia`, `onezone`, `rr`, `it`, `glacier_ir`, `glacier`, `deep_archive`, `express`); repeatable or comma-separated |
| `--group-by-region` | `false` | Group buckets by AWS region with per-region totals |
| `--format` | `table` | Output format: `table` or `json` (JSON always uses raw bytes) |
| `--profile` | *(default chain)* | AWS shared-config profile name |
| `--region` | *(all discovered)* | Restrict to these AWS regions; repeatable or comma-separated |
| `--concurrency` | `16` | Maximum concurrent AWS requests (1–256) |
| `--versions` | `current` | Object versions to count: `current` or `all` (`inventory` and `live` sources only) |
| `--version` | `false` | Print version and exit |

Invalid combinations are rejected with actionable errors (for example, `--prefix` or `--versions all` with `--source metrics`, specifying a prefix in both `--bucket` and `--prefix`, or mid-prefix globs).

## Data sources & caveats

See [docs/architecture.md](docs/architecture.md) for the full design rationale and trade-off comparison.

- **`metrics` (default):** Reads S3's daily CloudWatch storage metrics (`BucketSizeBytes`, `NumberOfObjects`). Runtime is independent of object count.
  - Updated **once a day** (`AS OF` shows the oldest latest data point used).
  - **Billing-oriented population:** counts/bytes can include noncurrent versions, delete markers, and incomplete multipart uploads.
  - `LastModified` and per-class object counts are not provided by CloudWatch and render as `n/a` with a footnote reason — **never zero**.
  - Directory buckets and newly created/empty buckets without published metrics are reported as incomplete (`exit 1`).
- **`inventory`:** Discovers existing enabled S3 Inventory configurations (read-only; never creates or modifies configs, and never silently falls back to `live`). Supports **CSV/GZIP**, **Parquet** (Snappy/Gzip/Zstd), and **ORC** (ZLIB/Snappy/None).
  - Eventually consistent snapshots (`AS OF` shows manifest creation time).
  - Delete markers are excluded. Missing optional fields (`Size`, `LastModifiedDate`, `StorageClass`) are reported explicitly as unavailable/partial.
  - Missing manifests or incompatible prefix/version/class configs are reported as failures rather than empty buckets.
- **`live`:** Streams `ListObjectsV2` (or `ListObjectVersions` with `--versions all`) directly with bounded concurrency and zero `HeadObject` calls.
  - Provides exact counts, payload bytes, per-class counts, and `LastModified`.
  - Non-snapshot-consistent (concurrent writes/deletes can affect totals).
  - Multi-million-object scans can be slow and incur S3 `LIST` request charges.
  - Delete markers are excluded. Directory buckets reject `--versions all` and filter non-slash prefixes client-side.

## Units

- **Decimal (SI, powers of 1000):** `kB`, `MB`, `GB`, `TB` (also used by `auto`).
- **Binary (IEC, powers of 1024):** `KiB`, `MiB`, `GiB`, `TiB`.
- **`bytes`:** exact integer byte counts.
- **`--format json`:** always outputs raw integer bytes regardless of `--unit`.

## Cost estimation & operational charges

- Storage cost estimates fetch AWS's public unauthenticated Price List JSON (`AmazonS3` and on-demand `AmazonS3GlacierDeepArchive`) once per `(offer, region)` per invocation — no IAM permissions required.
- AWS bills storage in **binary GiB-months** (`1024^3` bytes) in USD. Volume-tiered rates (e.g. Standard 0–50 TiB / 50–500 TiB / 500+ TiB) are allocated proportionally across observed buckets per region.
- **Included overhead:** CloudWatch billing overhead streams in `metrics` mode; 128 KiB minimum billable size padding (`STANDARD_IA`, `ONEZONE_IA`, `GLACIER_IR`) and 40 KiB/object metadata overhead (`GLACIER`, `DEEP_ARCHIVE`) in `inventory`/`live` modes.
- **Omitted charges (not a bill):** API requests, data retrieval/restore, data transfer, Intelligent-Tiering monitoring/automation, minimum storage duration/early deletion, replication, S3 Inventory/Tags, Free Tier, and custom discounts. Active filters and consolidated multi-account billing make filtered totals estimates.
- **Operational AWS charges from running `s3stat`:**
  - `metrics`: CloudWatch `GetMetricData` (billed per 1,000 metrics requested; typically fractions of a cent).
  - `live`: S3 `ListObjectsV2` / `ListObjectVersions` (billed per 1,000 requests — 1 request per 1,000 objects).
  - `inventory`: S3 `LIST` + `GET` requests for manifest and inventory data files.

## AWS credentials & least-privilege IAM

`s3stat` uses the standard AWS SDK for Go v2 credential chain (`AWS_PROFILE`/`--profile`, `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`, SSO, IAM roles). It is strictly read-only.

A ready-to-use least-privilege policy covering all three modes is provided in [docs/iam-policy.json](docs/iam-policy.json) (replace the placeholder inventory destination bucket ARN if using `--source inventory`, and remove the optional `DirectoryBucketLiveRead` / `s3express:CreateSession` statement if you do not scan S3 Express One Zone directory buckets with `--source live`).

Note on bucket creation dates: AWS documents that a bucket's `CreationDate` can change when bucket configuration changes (such as editing its bucket policy).

## Exit codes & output contract

| Code | Meaning |
|---|---|
| `0` | Complete result |
| `1` | Failure, or incomplete/partial coverage (available results are still printed) |
| `2` | Invalid CLI usage |

Diagnostics and warnings always go to `stderr`, keeping `stdout` strictly valid JSON when `--format json` is used.

## Testing, benchmarks & integration checks

```bash
# Unit & fixture tests (no AWS credentials or network required)
go test -race ./... # (omit -race on Windows without CGO)

# Synthetic large-dataset benchmarks
make bench

# Opt-in read-only integration tests against a real AWS test account
S3STAT_INTEGRATION_TEST=1 S3STAT_TEST_BUCKET='my-test-bucket-*' go test -v -tags=integration ./internal/app
# Optional env vars: S3STAT_TEST_PROFILE, S3STAT_TEST_REGION, S3STAT_TEST_INVENTORY=1
```

Sample synthetic benchmark results on Windows amd64 (`AMD Ryzen 5 1600`, Go 1.27.5, mocked AWS):

| Benchmark | Time | Bytes/op |
|---|---|---|
| `BenchmarkCollect1000Buckets` | 5.61 ms | 3.92 MB |
| `BenchmarkScan1MObjects` | 30.51 ms | 435 KB |
| `BenchmarkParseCSVGzip100kRows` | 86.72 ms | 6.46 MB |
| `BenchmarkParseParquet100kRows` | 48.89 ms | 5.91 MB |
| `BenchmarkEstimate1000Buckets` | 1.00 ms | 78.7 KB |

These measure local CPU/memory throughput only and are **not** an end-to-end AWS wall-clock guarantee.

## Troubleshooting

- **`no usable AWS credentials`:** Set `AWS_PROFILE`/`--profile`, export `AWS_ACCESS_KEY_ID` + `AWS_SECRET_ACCESS_KEY`, or run `aws sso login`.
- **Newly created or empty bucket shows `n/a` in `metrics` mode:** CloudWatch publishes `BucketSizeBytes` and `NumberOfObjects` once per day (~00:00 UTC) and omits streams for empty buckets. Use `--source live` for immediate results.
- **`AccessDenied` on one region or bucket:** `s3stat` preserves results for accessible buckets, reports the gap in `STATUS`/`issues`, and exits with code `1`. Grant the missing permission from [docs/iam-policy.json](docs/iam-policy.json) or scope with `--region` / `--bucket`.
- **Directory buckets missing or unsupported:** By default, directory buckets are searched in the default region and regions holding general-purpose buckets; pass `--region` to search others. Use `--source live` (not `metrics`) to inspect objects inside them.
- **`no compatible S3 Inventory configuration found`:** `--source inventory` only reads existing enabled configs covering the requested prefix, version scope, and `--storage-class` requirement. Check the reason in the output or use `--source live`.
- **Price list unavailable / offline environment:** Sizes and counts are still reported; cost is marked `n/a` with the HTTP/network error reason and exit code `1`.

## Project layout

- `cmd/s3stat/`: thin CLI entrypoint (flag parsing, signal handling, rendering, exit codes)
- `internal/`: private application packages (`app`, `awsclient`, `config`, `cost`, `discovery`, `inventory`, `live`, `metrics`, `model`, `render`, `storageclass`, `units`) and side-by-side unit tests
- `docs/`: [architecture.md](docs/architecture.md) and [iam-policy.json](docs/iam-policy.json)
- `.github/`: `workflows/` (CI, PR title check, Release), `goreleaser.yaml`, `release-please-config.json`, `release-please-manifest.json`, and `dependabot.yml`

## License

[MIT](LICENSE)
