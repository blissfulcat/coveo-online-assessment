# s3stat

Fast S3 storage analysis CLI: per-bucket size, object counts, storage-class breakdown and estimated monthly cost.

> Work in progress. Implemented: CLI, discovery (incl. directory buckets), CloudWatch `metrics` source, S3 `inventory` source (CSV/GZIP, Parquet, ORC), `live` scan, monthly storage cost estimation, table/JSON output.
> Coming next: benchmarks, opt-in integration tests, and full documentation.

## Usage

```
s3stat                                   # all buckets, CloudWatch metrics (fast)
s3stat --bucket 'logs-*' --unit GiB
s3stat --group-by-region --format json
s3stat --storage-class ia,rr --region eu-west-1
s3stat --help
```

Distributed as a single static binary (Linux, macOS, Windows). It is read-only and uses the standard AWS
credential chain (`AWS_PROFILE`/`--profile`, environment variables, SSO, instance roles).

## How the default `metrics` source works

It reads S3's daily CloudWatch storage metrics (`BucketSizeBytes`, `NumberOfObjects`), so runtime is independent
of how many objects a bucket holds. Know the caveats, which the tool also prints:

- Values are refreshed **once a day**; the `AS OF` column shows the timestamp of the data used.
- They are **billing-oriented**: they can include noncurrent versions, delete markers and incomplete multipart uploads,
  so they are not the current-file count or payload size.
- Last-modified time and per-class object counts are **not available** from CloudWatch and are shown as `n/a`
  with the reason, never as zero. Use `--source live` or `--source inventory` (coming) for those.
- Buckets with no published metrics (new/empty) are reported as incomplete, and the process exits non-zero.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Complete result |
| 1 | Failure, or incomplete result (partial output is still printed) |
| 2 | Invalid usage |

Diagnostics go to stderr; stdout stays valid JSON with `--format json`.

## Required AWS permissions (read-only, metrics source)

`s3:ListAllMyBuckets`, `s3:GetBucketLocation` (region fallback), `s3:ListBucket` on buckets only for `HeadBucket`
region lookup, `s3express:ListAllMyDirectoryBuckets`, `cloudwatch:ListMetrics`, `cloudwatch:GetMetricData`.

## License

MIT
