# Architecture

## Why `metrics` is the default fast path

Calling `ListObjectsV2` sequentially on a bucket with 50 million objects requires 50,000 HTTP round-trips (1,000 keys per page). At ~50–100 ms per round-trip that takes hours, triggers throttling, and incurs S3 `LIST` request charges.

By contrast, S3 publishes daily storage metrics (`BucketSizeBytes` per `StorageType` and `NumberOfObjects`) to CloudWatch regardless of bucket size. Using `ListMetrics` to discover active streams and batched `GetMetricData` (up to 500 queries per call) per region lets `s3stat` report on buckets containing millions or billions of objects in seconds.

The trade-off is explicit and documented in both CLI output and JSON: CloudWatch metrics are updated once a day, are billing-oriented (they can include noncurrent versions, delete markers, and incomplete multipart uploads), and do not report `LastModified` timestamps or per-class object counts.

## Data source comparison

| Capability | `metrics` (default) | `inventory` | `live` |
|---|---|---|---|
| Runtime scaling | O(buckets + streams) | O(manifest files / rows) | O(objects / 1,000) |
| Data freshness | Daily (~24h lag) | Daily or weekly snapshot (`AS OF`) | Real-time (non-snapshot) |
| Population | Billing-oriented (incl. noncurrent, delete markers, MPU) | Configurable (`Current` or `All`) | `current` or `all` (delete markers excluded) |
| `LastModified` | Unavailable (`n/a`) | When optional field is present | Exact (among matched objects) |
| Per-class object counts | Unavailable (`n/a`) | When optional field is present | Exact |
| `--prefix` / `--versions all` | Rejected (per-bucket billing metric) | Supported when config covers scope | Supported (GP buckets; directory buckets reject `--versions all`) |
| Directory buckets | Unsupported (`n/a`, use `live`) | Supported if configured | Supported (parent `/` prefix + client filter) |
| AWS API cost | CloudWatch `ListMetrics` + batched `GetMetricData` | `ListBucketInventoryConfigurations` + `ListObjectsV2` + `GetObject` | `ListObjectsV2` / `ListObjectVersions` (billed per 1,000 objects) |

## Package layout

| Path | Responsibility |
|---|---|
| `cmd/s3stat` | Thin CLI entrypoint: parses flags, handles `Ctrl+C`, renders output, and maps outcomes to exit codes `0`/`1`/`2` |
| `internal/app` | Orchestrates discovery, the selected source (`metrics`, `inventory`, `live`), and cost estimation via narrow interfaces |
| `internal/awsclient` | Loads the standard AWS credential chain with adaptive retries and creates region-bound S3/CloudWatch clients |
| `internal/config` | Parses and validates CLI flags, `s3://bucket/prefix` targets, storage classes, units, and cross-flag rules |
| `internal/cost` | Fetches/caches AWS public Price List JSON and allocates regional tiered storage costs per bucket |
| `internal/discovery` | Lists general-purpose and directory buckets across regions, resolving missing regions via `HeadBucket` |
| `internal/inventory` | Scores existing S3 Inventory configs, locates manifests, and streams CSV/GZIP, Parquet, and ORC files |
| `internal/live` | Concurrently streams `ListObjectsV2` / `ListObjectVersions` with safe top-level prefix sharding |
| `internal/metrics` | Discovers S3 CloudWatch streams and batches `GetMetricData` queries per region |
| `internal/model` | Defines `Optional[T]` (no silent zeroes), `Report`, `BucketReport`, sorting, region grouping, and totals |
| `internal/render` | Formats aligned tables (with footnotes) and schema-versioned JSON output |
| `internal/storageclass` | Canonical S3 storage classes, CLI aliases, and 128 KiB minimum billable size overhead rules |
| `internal/units` | Parses and formats `auto`, `bytes`, decimal (SI), and binary (IEC) byte sizes |

## Concurrency & streaming memory design

- **Global bounded semaphore:** Every AWS API call (`live` page listings, `inventory` config/manifest/data fetches) acquires a slot from a single shared semaphore sized by `--concurrency` (1–256, default 16). Slots are held only for individual I/O calls, never across spawning or waiting on child goroutines, preventing deadlocks.
- **Flat memory aggregation:** All three sources stream directly into per-class `map[storageclass.Class]*ClassStat` accumulators (O(storage classes) memory, not O(objects)).
- **Safe single-page prefix sharding (`live`):** When `--concurrency > 1`, general-purpose buckets issue one delimited probe (`Delimiter: "/"`, `MaxKeys: 1000`). If the probe is not truncated, sibling common prefixes fan out concurrently with local lock-free accumulators merged once on completion; the first error cancels sibling shards. If the probe is truncated (flat high-fanout bucket), the probe is discarded and the bucket falls back to a sequential un-delimited listing to prevent prefix amplification and duplicate counting.
- **Format-aware inventory streaming:**
  - **CSV / GZIP:** Streams directly from `GetObject.Body` through magic-byte/suffix gzip detection and `encoding/csv` with `ReuseRecord = true`, decoding percent-encoded keys via `url.PathUnescape` (preserving literal `+`).
  - **Parquet (Snappy/Gzip/Zstd):** Streams to a bounded temp file (removed via `defer`) and reads fixed 512-row batches via `parquet-go`, resolving logical `TIMESTAMP` units (`MILLIS`/`MICROS`/`NANOS`).
  - **ORC (ZLIB/Snappy/None):** Streams to a bounded temp file and iterates stripes/rows via `scritchley/orc` with column projection (`Select`).
- **Explicit uncertainty:** Every optional metric uses `model.Optional[T]` (`available`, `partial`, `value`, `reason`). Missing, denied, stale, or unsupported fields are never coerced to zero.

## Cost estimation

- Queries AWS's unauthenticated per-region public Price List endpoints (`AmazonS3` and, only when Deep Archive bytes are present, `AmazonS3GlacierDeepArchive`) — no IAM permissions required.
- Caches responses per `(offer, region)` for the duration of the invocation with concurrent in-flight deduplication.
- Strips regional usage-type prefixes (e.g. `CAN1-`) and verifies `volumeType` so non-bucket products (`Tables`, `Vectors`, `Files`, `Annotations`) are ignored.
- Uses AWS's binary GiB-month basis (`1024^3` bytes; matching tier boundaries `51200` = 50 TiB, `512000` = 500 TiB).
- Pools regional bytes per dimension (and pools `Standard` + `Intelligent-Tiering Frequent Access` when their tier schedules match), evaluates the tiered regional total, and allocates cost proportionally across observed buckets.
- Includes known storage overhead bytes (CloudWatch overhead streams for `metrics`; 128 KiB minimum billable size padding for IA/Glacier IR and 40 KiB/object metadata overhead for Glacier/Deep Archive for `inventory`/`live`).
- Explicitly discloses omitted charges (API requests, data retrieval/restore, data transfer, Intelligent-Tiering monitoring/automation, minimum storage duration/early deletion, replication, S3 Inventory/Tags, Free Tier, custom discounts) and marks Intelligent-Tiering access-tier ambiguity on object listings as partial/unpriceable.

## Synthetic benchmarks

Measured locally on **Windows amd64 (`AMD Ryzen 5 1600 Six-Core Processor`, Go 1.27.5)** with mocked AWS services and synthetic datasets (`make bench` / `-benchtime=1x`):

| Benchmark | Workload | Time | Bytes/op | Allocs/op |
|---|---|---|---|---|
| `BenchmarkCollect1000Buckets` | 1,000 buckets across 4 regions (batched `GetMetricData`) | 5.61 ms | 3.92 MB | 58,596 |
| `BenchmarkScan1MObjects` | 1,000 pages × 1,000 objects streamed | 30.51 ms | 435 KB | 11,742 |
| `BenchmarkParseCSVGzip100kRows` | 100,000 gzipped CSV rows streamed | 86.72 ms | 6.46 MB | 100,073 |
| `BenchmarkParseParquet100kRows` | 100,000 Snappy Parquet rows | 48.89 ms | 5.91 MB | 203,051 |
| `BenchmarkEstimate1000Buckets` | 1,000 buckets across 4 regions (tiered) | 1.00 ms | 78.7 KB | 72 |

> **Important:** These benchmarks measure local CPU and memory throughput against synthetic mocked data. They are **not** an end-to-end AWS wall-clock guarantee; real runtimes depend on bucket count, object count, network bandwidth, inventory file size, and AWS throttling.
