<div align="center">

# s3stat

*Fast, read-only AWS S3 storage analysis CLI — single static binary, zero runtime dependencies*

[![CI](https://img.shields.io/github/actions/workflow/status/blissfulcat/coveo-online-assessment/ci.yml?branch=main&style=flat-square&label=CI)](https://github.com/blissfulcat/coveo-online-assessment/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/blissfulcat/coveo-online-assessment?style=flat-square)](https://github.com/blissfulcat/coveo-online-assessment/releases)
[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/License-MIT-blue?style=flat-square)](LICENSE)

[Features](#features) • [Installation](#installation) • [Usage](#usage) • [Data sources](#data-sources) • [Cost estimation](#cost-estimation) • [AWS credentials & IAM](#aws-credentials--iam) • [Troubleshooting](#troubleshooting)

</div>

`s3stat` reports per-bucket creation date, object counts, size, last-modified timestamp, storage-class breakdown, and estimated monthly storage cost across your AWS account. Distributed as a single static binary for Linux, macOS, and Windows with no Python, AWS CLI, or external libraries required.

> [!NOTE]
> `s3stat` is **strictly read-only** — it never creates, modifies, or deletes S3 buckets, Inventory configurations, or CloudWatch resources. Unavailable or partial values are reported as `n/a` with an explicit reason, **never** silently coerced to `0`.

## Features

- **Three data sources (`metrics`, `inventory`, `live`)** — defaults to daily CloudWatch metrics so accounts with millions of objects return in seconds; switch to existing S3 Inventory reports or concurrent live scans when object-level detail is needed.
- **Monthly storage cost estimation** — fetches AWS's public unauthenticated Price List JSON (`AmazonS3` and on-demand `AmazonS3GlacierDeepArchive`) and allocates regional volume-tiered rates proportionally across observed buckets.
- **Flexible filtering & grouping** — scope by bucket name glob or `s3://bucket/prefix*`, storage class (`std`, `ia`, `onezone`, `rr`, `it`, `glacier_ir`, `glacier`, `deep_archive`, `express`), region, object version (`current` or `all`), and `--group-by-region`.
- **Table & stable JSON output** — aligned human-readable tables with footnotes, or schema-versioned JSON with raw integer bytes; diagnostics always go to `stderr` so `stdout` stays valid JSON.
- **Explicit uncertainty semantics** — missing, denied, stale, or unsupported fields surface as `n/a` / `partial` with reasons and exit code `1` while preserving results for accessible buckets.
- **Zero-dependency cross-platform binary** — statically compiled (`CGO_ENABLED=0`) for `linux`, `darwin`, and `windows` on both `amd64` and `arm64`.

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

## Usage

### Quick start

```bash
# Default fast path: CloudWatch daily storage metrics (seconds even for millions of objects)
s3stat

# Group by region and display binary GiB
s3stat --group-by-region --unit GiB

# Filter by bucket glob and storage class, output stable JSON
s3stat --bucket 'logs-*' --storage-class ia,rr --format json

# Export RFC 4180 CSV (includes raw bytes and formatted size column)
s3stat --group-by-region --unit GiB --csv > s3-report.csv

# Exact per-object scan with prefix filter and newest object timestamps
s3stat --source live --bucket 's3://mybucket/logs/2026*'

# Count previous object versions (inventory or live source)
s3stat --source live --versions all

# Read existing S3 Inventory reports (CSV/GZIP, Parquet, ORC)
s3stat --source inventory --group-by-region
```

### Example output

Running `s3stat --group-by-region --unit GiB` produces regional groups, storage-class breakdowns, and explicit footnotes for unavailable or partial fields:

```text
Region: eu-west-1
BUCKET                       CREATED     OBJECTS      SIZE  MODIFIED  AS OF              COST/MO  STATUS
alpha-data                   2022-03-01        0  0.00 GiB  n/a [1]   2026-12-23 00:00Z    $0.00  ok
Total (eu-west-1): 1 bucket                    0  0.00 GiB  n/a [1]                        $0.00

Region: us-west-2
BUCKET                        CREATED            OBJECTS           SIZE  MODIFIED  AS OF                 COST/MO  STATUS
locked-bucket                 2022-03-01         n/a [2]        n/a [2]  n/a [1]   n/a [3]               n/a [4]  failed [5]
zeta-logs                     2022-03-01       1,234,567       6.80 GiB  n/a [1]   2026-12-23 00:00Z       $0.17  ok
  STANDARD                                       n/a [6]       4.66 GiB
  STANDARD_IA                                    n/a [6]       2.14 GiB
Total (us-west-2): 2 buckets              1,234,567+ [7]  6.80 GiB+ [7]  n/a [1]                      $0.17+ [7]

All regions: 3 buckets, 1,234,567+ [8] objects, 6.80 GiB+ [8], $0.17+ [8]/month

Source: metrics | Generated: 2026-12-24 21:00Z
Note: CloudWatch values are daily and billing-oriented; they include noncurrent versions.
Issue (region:ap-south-1): AccessDenied listing buckets; coverage is incomplete
[1] not provided by CloudWatch metrics; use --source live or inventory
[2] no CloudWatch data point in the last 3 days
[3] no data point
[4] size unavailable
[5] cloudwatch:GetMetricData denied
[6] per-class counts need --source live or inventory
[7] covers 1 of 2 buckets; the rest are unavailable
[8] covers 2 of 3 buckets; the rest are unavailable
```

### Flags

| Flag | Default | Description |
|---|---|---|
| `--source` | `metrics` | Data source: `metrics`, `inventory`, or `live` |
| `--unit` | `auto` | Display unit: `auto`, `bytes`, `kB`, `MB`, `GB`, `TB` (decimal) or `KiB`, `MiB`, `GiB`, `TiB` (binary) |
| `--bucket` | *(all)* | Bucket name glob, or `s3://bucket-glob/key-prefix[*]` |
| `--prefix` | *(none)* | Literal key prefix (`inventory` and `live` sources only) |
| `--storage-class` | *(all)* | Filter by storage class (`std`, `ia`, `onezone`, `rr`, `it`, `glacier_ir`, `glacier`, `deep_archive`, `express`); repeatable or comma-separated |
| `--group-by-region` | `false` | Group buckets by AWS region with per-region totals |
| `--format` | `table` | Output format: `table`, `json`, or `csv` |
| `--csv` | `false` | Shorthand for `--format csv` |
| `--profile` | *(default chain)* | AWS shared-config profile name |
| `--region` | *(all discovered)* | Restrict to these AWS regions; repeatable or comma-separated |
| `--concurrency` | `16` | Maximum concurrent AWS requests (1–256) |
| `--versions` | `current` | Object versions to count: `current` or `all` (`inventory` and `live` sources only) |
| `--verbose` | `false` | Show methodology, directory-bucket, and pricing notes below the table |
| `--version` | `false` | Print version and exit |

> [!TIP]
> Invalid flag combinations fail fast with exit code `2` and actionable errors (for example, `--prefix` or `--versions all` with `--source metrics`, specifying a prefix in both `--bucket` and `--prefix`, or mid-prefix globs).

### Units

- **Decimal (SI, powers of 1000):** `kB`, `MB`, `GB`, `TB` (also used by `auto`).
- **Binary (IEC, powers of 1024):** `KiB`, `MiB`, `GiB`, `TiB`.
- **`bytes`:** exact integer byte counts.
- **`--format json`:** always outputs raw integer bytes regardless of `--unit`.
- **`--format csv` / `--csv`:** emits both `size_bytes` (raw integer) and `size` (formatted with `--unit`). Bucket summary rows use `storage_class=ALL`; per-class rows leave bucket-only fields (`created_at`, `last_modified`, `as_of`, `est_monthly_cost`, `currency`, `issues`) empty so sums do not double-count, and unavailable values are empty strings (never `0`).

### Exit codes & output contract

| Code | Meaning |
|---|---|
| `0` | Complete result |
| `1` | Failure, or incomplete/partial coverage (available results are still printed) |
| `2` | Invalid CLI usage |

Diagnostics and warnings always go to `stderr`, keeping `stdout` strictly valid JSON under `--format json` and valid RFC 4180 CSV under `--format csv` / `--csv`.

## Data sources

See [docs/architecture.md](docs/architecture.md) for the full design rationale, concurrency model, and trade-offs.

| Source | Scaling | Freshness | `LastModified` & per-class counts | `--prefix` / `--versions all` | Best for |
|---|---|---|---|---|---|
| `metrics` *(default)* | O(buckets + streams) | Daily (~24h lag) | `n/a` | Rejected | Fast account-wide overview, even at millions of objects |
| `inventory` | O(manifest files / rows) | Daily or weekly snapshot | When optional fields exist | When config covers scope | Exact/near-exact reporting at scale without `LIST` scans |
| `live` | O(objects / 1,000) | Real-time (non-snapshot) | Exact | Supported (GP buckets) | Small/medium buckets, prefix filters, immediate results |

- **`metrics` (default):** Reads S3's daily CloudWatch storage metrics (`BucketSizeBytes`, `NumberOfObjects`). Runtime is independent of object count, values are **billing-oriented** (can include noncurrent versions, delete markers, and incomplete multipart uploads), and `AS OF` shows the oldest latest data point used. Directory buckets and newly created/empty buckets without published metrics are reported as incomplete (`exit 1`).
- **`inventory`:** Reads existing enabled S3 Inventory reports in **CSV/GZIP**, **Parquet** (Snappy/Gzip/Zstd), and **ORC** (ZLIB/Snappy/None). Delete markers are excluded, `AS OF` shows manifest creation time, and missing optional fields (`Size`, `LastModifiedDate`, `StorageClass`) are reported explicitly as unavailable/partial.
- **`live`:** Streams `ListObjectsV2` (or `ListObjectVersions` with `--versions all`) directly with bounded concurrency and zero `HeadObject` calls. Delete markers are excluded. Directory buckets reject `--versions all` and filter non-slash prefixes client-side.

> [!IMPORTANT]
> `--source inventory` is strictly read-only: it never creates or modifies inventory configurations and **never silently falls back** to a live object scan. Missing manifests or incompatible prefix/version/class configs are reported as failures rather than empty buckets.

> [!WARNING]
> Live scans are non-snapshot-consistent (concurrent writes or deletes can affect totals). On multi-million-object buckets, `--source live` can be slow and incur S3 `LIST` request charges — prefer `--source metrics` or `--source inventory`.

## Cost estimation

- Fetches AWS's public unauthenticated Price List JSON (`AmazonS3` and, when Deep Archive bytes are present, `AmazonS3GlacierDeepArchive`) once per `(offer, region)` per invocation — no IAM permissions required.
- AWS bills storage in **binary GiB-months** (`1024^3` bytes) in USD. Volume-tiered rates (e.g. Standard 0–50 TiB / 50–500 TiB / 500+ TiB) are allocated proportionally across observed buckets per region.
- **Included overhead:** CloudWatch billing overhead streams in `metrics` mode; 128 KiB minimum billable size padding (`STANDARD_IA`, `ONEZONE_IA`, `GLACIER_IR`) and 40 KiB/object metadata overhead (`GLACIER`, `DEEP_ARCHIVE`) in `inventory`/`live` modes.

> [!NOTE]
> Estimates cover storage components only and are **not** a bill. Omitted charges include API requests, data retrieval/restore, data transfer, Intelligent-Tiering monitoring/automation, minimum storage duration/early deletion, replication, S3 Inventory/Tags, Free Tier, and custom discounts. Active filters and consolidated multi-account billing also make filtered totals estimates.

**Operational AWS charges from running `s3stat`:**
- `metrics`: CloudWatch `GetMetricData` (billed per 1,000 metrics requested; typically fractions of a cent).
- `live`: S3 `ListObjectsV2` / `ListObjectVersions` (billed per 1,000 requests — 1 request per 1,000 objects).
- `inventory`: S3 `LIST` + `GET` requests for manifest and inventory data files.

## AWS credentials & IAM

`s3stat` uses the standard AWS SDK for Go v2 credential chain (`AWS_PROFILE`/`--profile`, `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`, SSO, IAM roles).

A ready-to-use least-privilege policy covering all three modes is provided in [docs/iam-policy.json](docs/iam-policy.json). Replace the placeholder inventory destination bucket ARN if using `--source inventory`, and remove the optional `DirectoryBucketLiveRead` (`s3express:CreateSession`) statement if you do not scan S3 Express One Zone directory buckets with `--source live`.

> [!NOTE]
> AWS documents that a bucket's `CreationDate` can change when bucket configuration changes (such as editing its bucket policy).

## Development & testing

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

> [!NOTE]
> These benchmarks measure local CPU and memory throughput only and are **not** an end-to-end AWS wall-clock guarantee.

### Project layout

- `cmd/s3stat/`: thin CLI entrypoint (flag parsing, signal handling, rendering, exit codes)
- `internal/`: private application packages (`app`, `awsclient`, `config`, `cost`, `discovery`, `inventory`, `live`, `metrics`, `model`, `render`, `storageclass`, `units`) and side-by-side unit tests
- `docs/`: [architecture.md](docs/architecture.md) and [iam-policy.json](docs/iam-policy.json)
- `.github/`: `workflows/` (CI, PR title check, Release), `goreleaser.yaml`, `release-please-config.json`, `release-please-manifest.json`, and `dependabot.yml`

## Troubleshooting

- **`no usable AWS credentials`:** Set `AWS_PROFILE`/`--profile`, export `AWS_ACCESS_KEY_ID` + `AWS_SECRET_ACCESS_KEY`, or run `aws sso login`.
- **Newly created or empty bucket shows `n/a` in `metrics` mode:** CloudWatch publishes `BucketSizeBytes` and `NumberOfObjects` once per day (~00:00 UTC) and omits streams for empty buckets. Use `--source live` for immediate results.
- **`AccessDenied` on one region or bucket:** `s3stat` preserves results for accessible buckets, reports the gap in `STATUS`/`issues`, and exits with code `1`. Grant the missing permission from [docs/iam-policy.json](docs/iam-policy.json) or scope with `--region` / `--bucket`.
- **Directory buckets missing or unsupported:** By default, directory buckets are searched in the default region and regions holding general-purpose buckets; pass `--region` to search others. Use `--source live` (not `metrics`) to inspect objects inside them.
- **`no compatible S3 Inventory configuration found`:** `--source inventory` only reads existing enabled configs covering the requested prefix, version scope, and `--storage-class` requirement. Check the reason in the output or use `--source live`.
- **Price list unavailable / offline environment:** Sizes and counts are still reported; cost is marked `n/a` with the HTTP/network error reason and exit code `1`.
